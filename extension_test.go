package ggcef

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	probeDir = "ext-probe"
	clickDir = "ext-click"
)

func testExtensions(t *testing.T, names ...string) (dirs []string) {
	t.Helper()
	for _, n := range names {
		dir, err := filepath.Abs(filepath.Join("testdata", n))
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dir)
	}
	return dirs
}

// site has a page for each path, which is its title.
func site(t *testing.T) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, "<title>%s</title>", strings.TrimPrefix(r.URL.Path, "/"))
	}))
	t.Cleanup(s.Close)
	return s.URL + "/"
}

// window is a browser window with tabs, as a host has one.
type window struct {
	x     *Extensions
	p     *Profile
	mu    sync.Mutex // also keeps SetTabs in order
	tabs  Tabs
	extra []*View // windows that are not of tabs
	slow  bool    // tells of a tab only once its page is there

	popups         []string // whose were to be opened
	panels         []SidePanel
	notes, unnoted chan *Notification
}

func openWindow(ctx context.Context, t *testing.T, p *Profile) *window {
	t.Helper()
	w := &window{p: p, notes: make(chan *Notification, 32), unnoted: make(chan *Notification, 32)}
	w.mu.Lock() // until x is there
	defer w.mu.Unlock()
	x, err := p.StartExtensions(ctx, ExtensionHandler{
		OpenTab: func(ctx context.Context, n NewTab) (*View, error) {
			v, err := p.NewView(ctx, ViewOptions{URL: n.URL, Width: 300, Height: 200})
			if err != nil {
				return nil, err
			}
			if w.slow {
				time.Sleep(300 * time.Millisecond)
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			if n.Window != nil && n.Window.Type == "popup" {
				w.extra = append(w.extra, v)
				return v, nil
			}
			at := n.Index
			if at < 0 || at > len(w.tabs.Views) {
				at = len(w.tabs.Views)
			}
			w.tabs.Views = slices.Insert(w.tabs.Views, at, v)
			if n.Active {
				w.tabs.Active = v
			}
			return v, w.x.SetTabs(ctx, w.tabs)
		},
		ActivateTab: func(ctx context.Context, v *View) error {
			return w.set(ctx, func(t *Tabs) { t.Active = v })
		},
		MoveTab: func(ctx context.Context, v *View, index int) error {
			return w.set(ctx, func(t *Tabs) {
				t.Views = slices.DeleteFunc(t.Views, func(o *View) bool { return o == v })
				if index < 0 {
					index = len(t.Views)
				}
				t.Views = slices.Insert(t.Views, index, v)
			})
		},
		CloseTab: func(ctx context.Context, v *View) error {
			w.mu.Lock()
			tab := slices.Contains(w.tabs.Views, v)
			w.mu.Unlock()
			if tab {
				if err := w.set(ctx, func(t *Tabs) {
					t.Views = slices.DeleteFunc(t.Views, func(o *View) bool { return o == v })
					if t.Active == v {
						t.Active = t.Views[0]
					}
				}); err != nil {
					return err
				}
			}
			return v.Close()
		},
		OpenPopup: func(_ context.Context, extension string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.popups = append(w.popups, extension)
			return nil
		},
		OpenSidePanel: func(_ context.Context, p SidePanel) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.panels = append(w.panels, p)
			return nil
		},
		Notify:            func(n *Notification) { w.notes <- n },
		CloseNotification: func(n *Notification) { w.unnoted <- n },
	})
	if err != nil {
		t.Fatal(err)
	}
	w.x = x
	return w
}

func (w *window) set(ctx context.Context, f func(*Tabs)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	t := Tabs{Views: slices.Clone(w.tabs.Views), Active: w.tabs.Active}
	f(&t)
	w.tabs = t
	return w.x.SetTabs(ctx, t)
}

// open opens a tab at the end and shows it.
func (w *window) open(ctx context.Context, t *testing.T, url string) *View {
	t.Helper()
	v, err := w.p.NewView(ctx, ViewOptions{URL: url, Width: 300, Height: 200})
	if err != nil {
		t.Fatal(err)
	}
	if w.slow {
		var there bool
		eventually(ctx, t, v, `document.readyState === "complete" && location.href !== "about:blank" || null`, &there)
	}
	if err := w.set(ctx, func(t *Tabs) { t.Views, t.Active = append(t.Views, v), v }); err != nil {
		t.Fatal(err)
	}
	return v
}

// the agent of an extension of testdata.
func (w *window) agent(ctx context.Context, t *testing.T, name string) *agent {
	t.Helper()
	w.x.mu.Lock()
	agents := slices.Collect(maps.Values(w.x.agents))
	w.x.mu.Unlock()
	for _, a := range agents {
		var is string
		if err := a.v.Eval(ctx, `chrome.runtime.getManifest().name`, &is); err == nil && is == strings.Replace(name, "ext-", "ggcef ", 1) {
			return a
		}
	}
	t.Fatalf("no agent of %s", name)
	return nil
}

// want has the worker give a value, or come to it.
func (a *agent) want(ctx context.Context, t *testing.T, js, want string) {
	t.Helper()
	var r json.RawMessage
	var err error
	short, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for short.Err() == nil {
		if err = a.evalWorker(short, js, &r); err == nil && string(r) == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("%s = %s, %v; want %s", js, r, err, want)
}

type probe struct {
	ID     string `json:"id"`
	Stored string `json:"stored"`
	Tab    *struct {
		ID int `json:"id"`
	} `json:"tab"`
}

func TestExtensionsSeeTheTabs(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, probeDir)})
	base := site(t)
	w := openWindow(ctx, t, p.Default)
	const probed = `document.documentElement.dataset.probe ? JSON.parse(document.documentElement.dataset.probe) : null`
	var got probe
	other := w.open(ctx, t, base+"other")
	eventually(ctx, t, other, probed, &got)
	page := w.open(ctx, t, base+"page")
	eventually(ctx, t, page, probed, &got)
	if got.Stored != base+"page" {
		t.Errorf("the worker stored %q", got.Stored)
	}
	pageID, err := page.TabID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tab == nil || got.Tab.ID != pageID {
		t.Fatalf("the worker was told of tab %+v, not %d", got.Tab, pageID)
	}
	otherID, err := other.TabID(ctx)
	if err != nil {
		t.Fatal(err)
	}

	popup, err := p.Default.NewView(ctx, ViewOptions{URL: "chrome-extension://" + got.ID + "/popup.html", Width: 300, Height: 200})
	if err != nil {
		t.Fatal(err)
	}
	var ready bool
	eventually(ctx, t, popup, `document.title === "probe popup" || null`, &ready)
	for _, c := range []struct{ js, want string }{
		{`chrome.tabs.query({}).then(t => t.map(t => t.index))`, `[0,1]`},
		{`chrome.tabs.query({active: true, currentWindow: true}).then(t => t.map(t => t.title))`, `["page"]`},
		{`new Promise(r => chrome.tabs.query({active: false}, t => r(t.map(t => t.title))))`, `["other"]`},
		{`chrome.tabs.query({url: "http://127.0.0.1/*", title: "pa?e"}).then(t => t.length)`, `1`},
		{`chrome.tabs.query({url: "https://*/*"}).then(t => t.length)`, `0`},
		{`chrome.windows.getCurrent({populate: true}).then(w => w.tabs.length)`, `2`},
		{`chrome.tabs.getCurrent().then(t => t === undefined)`, `true`},
		{fmt.Sprintf(`chrome.tabs.sendMessage(%d, "title")`, pageID), `"page"`},
		{fmt.Sprintf(`chrome.scripting.executeScript({target: {tabId: %d}, func: () => document.title}).then(r => r[0].result)`, otherID), `"other"`},
		{`chrome.tabs.captureVisibleTab({format: "png"}).then(s => s.slice(0, 22))`, `"data:image/png;base64,"`},
		{`new Promise(r => chrome.tabs.get(1, t => r([t === undefined, typeof chrome.runtime.lastError?.message])))`, `[true,"string"]`},
		{`chrome.runtime.lastError === undefined`, `true`},
	} {
		var r json.RawMessage
		if err := popup.Eval(ctx, c.js, &r); err != nil || string(r) != c.want {
			t.Errorf("%s = %s, %v; want %s", c.js, r, err, c.want)
		}
	}

	const active = `chrome.tabs.query({active: true, currentWindow: true}).then(t => t.map(t => t.title).join())`
	const workers = `chrome.runtime.sendMessage({type: "active"})`
	seen := func(want string) {
		t.Helper()
		for _, js := range []string{active, workers} {
			var r string
			if err := popup.Eval(ctx, js, &r); err != nil || r != want {
				t.Errorf("%s = %q, %v; want %q", js, r, err, want)
			}
		}
	}
	seen("page")
	if err := w.set(ctx, func(t *Tabs) { t.Active = other }); err != nil {
		t.Fatal(err)
	}
	seen("other")
	if err := popup.CDP(ctx, "Page.reload", nil, nil); err != nil {
		t.Fatal(err)
	}
	eventually(ctx, t, popup, `document.readyState === "complete" && !!chrome.tabs.__ggcef || null`, &ready)
	seen("other")

	// A worker that is stopped starts again when it is next needed, and has the
	// tabs from its first line on.
	for _, method := range []string{"ServiceWorker.enable", "ServiceWorker.stopAllWorkers"} {
		if err := popup.CDP(ctx, method, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	eventually(ctx, t, popup, workers+`.then(r => r === "other" || null)`, &ready)
	w.agent(ctx, t, probeDir).want(ctx, t, `first`, `true`)
}

func TestExtensionsDriveTheTabs(t *testing.T) {
	for name, slow := range map[string]bool{"at once": false, "slowly": true} {
		t.Run(name, func(t *testing.T) { testDrive(t, slow) })
	}
}

func testDrive(t *testing.T, slow bool) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, probeDir)})
	base := site(t)
	w := openWindow(ctx, t, p.Default)
	w.slow = slow
	w.open(ctx, t, base+"one")
	a := w.agent(ctx, t, probeDir)
	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	const titles = `chrome.tabs.query({windowId: 1}).then(t => t.map(t => t.title + (t.active ? "*" : "")).join())`
	a.want(ctx, t, titles, `"one*"`)
	a.want(ctx, t, `seen.some(([e, , c]) => e === "onUpdated" && c.title === "one")`, `true`)

	do(fmt.Sprintf(`chrome.tabs.create({url: "%stwo", active: false}).then(t => (two = t.id, [t.index, t.active]))`, base), `[1,false]`)
	a.want(ctx, t, titles, `"one*,two"`)
	a.want(ctx, t, `seen.some(([e, id, c]) => e === "onUpdated" && id === two && c.status === "complete") && (seen.length = 0)`, `0`)
	// Whoever opens a tab hears of its page even if they listen only then.
	do(fmt.Sprintf(`chrome.tabs.create({url: "%sfour", active: false}).then(t => new Promise(r => chrome.tabs.onUpdated.addListener(function f(id, c) {
		if (id !== t.id || c.status !== "complete") return;
		chrome.tabs.onUpdated.removeListener(f);
		chrome.tabs.remove(id).then(() => r(true));
	})))`, base), `true`)
	do(`chrome.tabs.update(two, {active: true}).then(t => t.active)`, `true`)
	a.want(ctx, t, `seen.some(([e, i]) => e === "onActivated" && i.tabId === two)`, `true`)
	do(fmt.Sprintf(`chrome.tabs.update({url: "%sthree"}).then(t => t.id === two)`, base), `true`)
	a.want(ctx, t, titles, `"one,three*"`)
	// That the page before was complete may have been told once more, but only before this.
	a.want(ctx, t, `seen.filter(([e, id, c]) => e === "onUpdated" && id === two && (c.status || c.url)).map(([, , c]) => c.status ?? new URL(c.url).pathname).join().replace(/^complete,/, "")`,
		`"loading,/three,complete"`)
	do(`chrome.tabs.move(two, {index: 0}).then(t => t.index)`, `0`)
	a.want(ctx, t, `seen.some(([e, id, m]) => e === "onMoved" && id === two && m.fromIndex === 1 && m.toIndex === 0)`, `true`)
	do(`chrome.tabs.remove(two).then(() => chrome.tabs.query({})).then(t => t.length)`, `1`)
	a.want(ctx, t, `seen.some(([e, id, i]) => e === "onRemoved" && id === two && !i.isWindowClosing)`, `true`)
	do(`chrome.tabs.remove(two).catch(e => e.message.startsWith("No tab with id"))`, `true`)
	for _, url := range []string{"file:///etc/hosts", "javascript:alert(1)", "chrome://crash"} {
		do(fmt.Sprintf(`chrome.tabs.create({url: "%s"}).catch(e => e.message.startsWith("Illegal URL"))`, url), `true`)
	}

	// Its own pages have the tabs too, and a window of its own is no tab of the others.
	do(`chrome.windows.create({url: "popup.html", type: "popup", width: 200, height: 100}).then(w => (own = w.id, [w.type, w.tabs.length, w.id !== 1]))`, `["popup",1,true]`)
	do(titles, `"one*"`)
	do(`chrome.windows.getAll().then(w => w.length)`, `2`)
	w.mu.Lock()
	own := w.extra[0]
	w.mu.Unlock()
	var got string
	eventually(ctx, t, own, `document.title === "probe popup" ? Promise.all([chrome.windows.getCurrent(), chrome.tabs.getCurrent()]).then(([w, t]) => [w.type, t.windowId === w.id].join()) : null`, &got)
	if got != "popup,true" {
		t.Errorf("the page is in a window that is %s", got)
	}
	do(`chrome.windows.remove(own).then(() => 1)`, `1`)
	a.want(ctx, t, `seen.some(([e, id]) => e === "windowRemoved" && id === own)`, `true`)
	do(`chrome.windows.remove(1).catch(() => "no")`, `"no"`)
}

func (w *window) id(ctx context.Context, t *testing.T, tab int) int {
	t.Helper()
	w.mu.Lock()
	v := w.tabs.Views[tab]
	w.mu.Unlock()
	id, err := v.TabID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestActionsOfExtensions(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, probeDir, clickDir)})
	base := site(t)
	w := openWindow(ctx, t, p.Default)
	page := w.open(ctx, t, base+"page")
	var there bool
	eventually(ctx, t, page, `document.title === "page" || null`, &there)
	click := w.agent(ctx, t, clickDir)
	actions := func() (click, probe Action) {
		t.Helper()
		all, err := w.x.Actions(ctx, page)
		if err != nil || len(all) != 2 || all[0].Name != "ggcef click" || all[1].Name != "ggcef probe" {
			t.Fatalf("the actions are %+v, %v", all, err)
		}
		return all[0], all[1]
	}
	size := func(b []byte) int {
		t.Helper()
		c, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		return c.Width
	}
	now, _ := actions()
	if now.Title != "Click me" || !now.Enabled || now.Badge != "" || now.Popup != "" || size(now.Icon) != 16 {
		t.Errorf("at first the action is %+v", now)
	}

	var r json.RawMessage
	of := fmt.Sprintf(`tabId: %d`, w.id(ctx, t, 0))
	if err := click.evalWorker(ctx, `Promise.all([
		chrome.action.setBadgeText({text: "7", `+of+`}), chrome.action.setBadgeBackgroundColor({color: "#ff8000"}),
		chrome.action.setTitle({title: "again"}), chrome.action.setIcon({imageData: {32: new ImageData(32, 32)}, `+of+`}),
	])`, &r); err != nil {
		t.Fatal(err)
	}
	now, _ = actions()
	if now.Title != "again" || now.Badge != "7" || now.BadgeColor != [4]uint8{255, 128, 0, 255} || size(now.Icon) != 32 {
		t.Errorf("the action is %+v", now)
	}

	// The worker is told of a click, and may see the page for it.
	const url = `chrome.tabs.query({active: true}).then(t => t[0].url ?? null)`
	click.want(ctx, t, url, `null`)
	if popup, err := w.x.Click(ctx, now.Extension, page); err != nil || popup != "" {
		t.Fatalf("a click opens %q, %v", popup, err)
	}
	click.want(ctx, t, `clicked.map(t => t.url)`, `["`+base+`page"]`)
	click.want(ctx, t, url, `"`+base+`page"`)

	// What was for the page is gone with it.
	if err := page.LoadURL(base + "next"); err != nil {
		t.Fatal(err)
	}
	eventually(ctx, t, page, `document.title === "next" || null`, &there)
	click.want(ctx, t, url, `null`)
	now, _ = actions()
	if now.Badge != "" || size(now.Icon) != 16 {
		t.Errorf("on the next page the action is %+v", now)
	}

	if err := click.evalWorker(ctx, `chrome.action.disable()`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.x.Click(ctx, now.Extension, page); err != nil {
		t.Fatal(err)
	}
	click.want(ctx, t, `clicked.length`, `1`)

	// The options are a tab.
	if err := click.evalWorker(ctx, `chrome.runtime.openOptionsPage()`, nil); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	options := w.tabs.Active
	w.mu.Unlock()
	eventually(ctx, t, options, `document.title === "options" && !!chrome.tabs.__ggcef || null`, &there)

	// A popup is as large as its page.
	_, probe := actions()
	popup, err := w.x.Click(ctx, probe.Extension, page)
	if err != nil || !strings.HasSuffix(popup, "/popup.html") {
		t.Fatalf("a click opens %q, %v", popup, err)
	}
	sizes := make(chan [2]int, 100)
	v, err := p.Default.NewView(ctx, ViewOptions{
		URL: popup, Width: 25, Height: 25, Scale: 2, Fit: &Fit{25, 25, 800, 600},
		Handler: Handler{Fitted: func(w, h int) { sizes <- [2]int{w, h} }},
	})
	if err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "size of the popup", sizes, func(s [2]int) bool { return s == [2]int{220, 130} })
	if err := v.Eval(ctx, `void (document.querySelector("div").style.height = "300px")`, nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "new size of the popup", sizes, func(s [2]int) bool { return s == [2]int{220, 300} })
}

func TestExtensionsComeBack(t *testing.T) {
	t.Parallel()
	o := Options{DataDir: t.TempDir(), Extensions: testExtensions(t, probeDir)}
	for range 2 { // the second time the profile knows the worker
		ctx, p := launch(t, o)
		w := openWindow(ctx, t, p.Default)
		a := w.agent(ctx, t, probeDir)
		a.want(ctx, t, `!!chrome.tabs.__ggcef`, `true`)

		// A crash takes the worker and the agent. Both come back.
		_ = a.v.postCDP("", "Page.crash", nil)
		select {
		case <-a.v.Done():
		case <-ctx.Done():
			t.Fatal("the agent outlives its page")
		}
		for {
			w.x.mu.Lock()
			next := w.x.agents[a.id]
			w.x.mu.Unlock()
			if next != nil && next != a {
				next.want(ctx, t, `!!chrome.tabs.__ggcef`, `true`)
				break
			}
			if err := pause(ctx); err != nil {
				t.Fatal("no new agent")
			}
		}

		// So does what tells the ids of tabs.
		c, err := p.Default.companion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.postCDP("", "Page.crash", nil)
		select {
		case <-c.Done():
		case <-ctx.Done():
			t.Fatal("the companion outlives its page")
		}
		w.open(ctx, t, "about:blank")
		if err := p.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExtensionsNeedAProfileThatIsKept(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	if _, err := p.Default.StartExtensions(ctx, ExtensionHandler{}); !errors.Is(err, errNoExtensions) {
		t.Errorf("without extensions: %v", err)
	}
}

func FuzzChanges(f *testing.F) {
	f.Add([]byte{1, 2, 3}, []byte{3, 1, 4})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		ids := func(b []byte) (ids []int) {
			for _, c := range b {
				if !slices.Contains(ids, int(c)) {
					ids = append(ids, int(c))
				}
			}
			return ids
		}
		was, now := ids(a), ids(b)
		at := slices.Clone(was)
		for _, e := range changes(was, now) {
			i := slices.Index(at, e.Tab)
			switch {
			case e.Event == "created" && i < 0:
				at = slices.Insert(at, e.To, e.Tab)
			case e.Event == "removed" && i >= 0:
				at = slices.Delete(at, i, i+1)
			case e.Event == "moved" && i == e.From && e.From != e.To:
				at = slices.Insert(slices.Delete(at, i, i+1), e.To, e.Tab)
			default:
				t.Fatalf("%v to %v: %+v of %v", was, now, e, at)
			}
		}
		if !slices.Equal(at, now) {
			t.Errorf("%v to %v ends at %v", was, now, at)
		}
	})
}
