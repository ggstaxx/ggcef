package ggcef

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

const menuDir = "ext-menu"

// outline is a menu as text: > for a menu, - for a line, ! for what is disabled.
func outline(items []MenuItem) string {
	var all []string
	for _, i := range items {
		s := i.Title
		switch {
		case i.Separator:
			s = "-"
		case len(i.Items) > 0:
			s += ">(" + outline(i.Items) + ")"
		case i.Checkable && i.Checked:
			s += "[x]"
		case i.Checkable:
			s += "[ ]"
		}
		if i.Disabled {
			s = "!" + s
		}
		all = append(all, s)
	}
	return strings.Join(all, ",")
}

func item(t *testing.T, items []MenuItem, path ...string) MenuItem {
	t.Helper()
	for _, i := range items {
		if i.Title != path[0] {
			continue
		}
		if len(path) == 1 {
			return i
		}
		return item(t, i.Items, path[1:]...)
	}
	t.Fatalf("no %q in %s", path[0], outline(items))
	return MenuItem{}
}

func TestMenusOfExtensions(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, menuDir)})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" {
			fmt.Fprint(w, `<title>frame</title>`)
			return
		}
		fmt.Fprint(w, `<title>menus</title><body style="margin:0"><style>body>*{position:absolute;left:0;width:200px;height:50px;display:block;border:0}</style>
			<a style="top:0" href="/two">two</a><a style="top:50px" href="/three">three</a><iframe style="top:100px" src="/frame"></iframe>`)
	}))
	t.Cleanup(s.Close)
	w := openWindow(ctx, t, p.Default)
	asked := make(chan *ContextMenu, 8)
	v := openView(ctx, t, p.Default, s.URL+"/", Handler{ContextMenu: func(m *ContextMenu) { asked <- m }})
	if err := w.set(ctx, func(t *Tabs) { t.Views, t.Active = []*View{v}, v }); err != nil {
		t.Fatal(err)
	}
	if err := v.Resize(300, 300, 1); err != nil {
		t.Fatal(err)
	}
	var there bool
	eventually(ctx, t, v, `document.readyState === "complete" && innerHeight === 300 || null`, &there)
	a := w.agent(ctx, t, menuDir)
	a.want(ctx, t, `seen.map(([e, d]) => e + " " + d.reason).join()`, `"installed install"`)
	a.want(ctx, t, `new Promise(r => chrome.contextMenus.update("page", {}, r)).then(() => 1)`, `1`) // all were made

	ask := func(y int) *ContextMenu {
		t.Helper()
		clickAt(t, v, 20, y, ButtonRight)
		m := receive(ctx, t, "a context menu", asked, func(*ContextMenu) bool { return true })
		t.Cleanup(func() { _ = m.Cancel() })
		return m
	}
	is := func(got []MenuItem, want string) {
		t.Helper()
		if s := outline(got); s != want {
			t.Errorf("the menu is %s, not %s", s, want)
		}
	}
	const more = "More>(On[ ],-,a[x],b[ ])"
	page := ask(200)
	is(page.ExtensionItems(), "ggcef menu>(Page & more,"+more+")")
	is(ask(20).ExtensionItems(), "Open")
	is(ask(70).ExtensionItems(), "")
	is(w.x.ActionMenu(a.id, v), "Elsewhere,"+more)

	click := func(i MenuItem) {
		t.Helper()
		if err := i.Click(ctx); err != nil {
			t.Fatal(err)
		}
	}
	last := func(want string) {
		t.Helper()
		a.want(ctx, t, `(([e, i, t]) => [e, i.menuItemId, i.parentMenuItemId, i.checked, i.wasChecked, i.frameId, new URL(i.pageUrl).pathname, t.title, t.windowId].join())(seen.at(-1))`, `"`+want+`"`)
	}
	click(item(t, page.ExtensionItems(), "ggcef menu", "Page & more"))
	last("onClicked,page,,,,0,/,menus,1") // with the title, for it was invoked on the tab
	click(item(t, page.ExtensionItems(), "ggcef menu", "More", "On"))
	last("onClicked,on,more,true,false,0,/,menus,1")
	click(item(t, page.ExtensionItems(), "ggcef menu", "More", "b"))
	last("onClicked,b,more,true,false,0,/,menus,1")
	is(w.x.ActionMenu(a.id, v), "Elsewhere,More>(On[x],-,a[ ],b[x])")

	// The frame's id is that which chrome.scripting takes.
	frame := ask(120)
	if frame.FrameURL != s.URL+"/frame" {
		t.Errorf("the frame is %q", frame.FrameURL)
	}
	click(item(t, frame.ExtensionItems(), "ggcef menu", "Page & more"))
	a.want(ctx, t, `(i => i.frameId > 0 && new URL(i.frameUrl).pathname)(seen.at(-1)[1])`, `"/frame"`)

	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	const failed = `.then(() => "no error", e => e.message)`
	do(`new Promise(r => chrome.contextMenus.create({id: "page", title: "again"}, () => r(chrome.runtime.lastError.message)))`, `"Cannot create item with duplicate id page"`)
	do(`chrome.contextMenus.update("none", {title: "x"})`+failed, `"Cannot find menu item with id none"`)
	do(`chrome.contextMenus.update("page", {title: "P", enabled: false}).then(() => chrome.contextMenus.remove("more"))`, "")
	is(page.ExtensionItems(), "!P")
	// It is common not to wait for one before the next.
	do(`(chrome.contextMenus.removeAll(), chrome.contextMenus.create({id: "page", title: "New"}), chrome.contextMenus.update("page", {title: "Newer"}))`, "")
	is(page.ExtensionItems(), "Newer")
	do(`chrome.contextMenus.removeAll()`, "")
	is(page.ExtensionItems(), "")
}

func TestCommandsOfExtensions(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, menuDir, probeDir)})
	w := openWindow(ctx, t, p.Default)
	v := w.open(ctx, t, site(t)+"one")
	becomes(ctx, t, v, `document.title`, "one")
	a, other := w.agent(ctx, t, menuDir), w.agent(ctx, t, probeDir)
	var got []string
	for _, c := range w.x.Commands() {
		if c.Extension == a.id {
			got = append(got, c.Name+"="+c.Shortcut.String())
		}
	}
	keys := Shortcut{Shift: true, Ctrl: !a.about.Mac, Meta: a.about.Mac, Key: "Y"}
	if s, want := strings.Join(got, " "), "_execute_action=Alt+Shift+U go="+keys.String()+" quiet="; s != want {
		t.Errorf("the commands are %s, not %s", s, want)
	}
	if v.RunShortcut(Shortcut{Shift: true, Key: "Y"}) {
		t.Error("other keys ran a command")
	}
	if !v.RunShortcut(keys) {
		t.Error("the keys ran no command")
	}
	a.want(ctx, t, `seen.filter(([e]) => e === "onCommand").map(([e, name, t]) => name + " " + t.title).join()`, `"go one"`)
	if !v.RunShortcut(Shortcut{Alt: true, Shift: true, Key: "U"}) {
		t.Error("the action has no keys")
	}
	a.want(ctx, t, `seen.filter(([e]) => e === "onClicked").map(([e, t]) => t.title).join()`, `"one"`)
	// One with a popup has the host open it.
	if err := w.x.RunCommand(ctx, other.id, "_execute_action", v); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if strings.Join(w.popups, " ") != other.id {
		t.Errorf("popups of %q", w.popups)
	}
}

func TestPanelsOfExtensions(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, menuDir)})
	w := openWindow(ctx, t, p.Default)
	base := site(t)
	one, two := w.open(ctx, t, base+"one"), w.open(ctx, t, base+"two")
	a := w.agent(ctx, t, menuDir)
	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	is := func(tab *View, path string, own bool) SidePanel {
		t.Helper()
		got, err := w.x.SidePanel(ctx, a.id, tab)
		if err != nil {
			t.Fatal(err)
		}
		if path != "" {
			path = extensionScheme + a.id + "/" + path
		}
		if got.URL != path || own != (got.Tab == tab) {
			t.Errorf("the panel is %+v, not %s", got, path)
		}
		return got
	}
	opened := func(n int) (last SidePanel) {
		t.Helper()
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.panels) != n {
			t.Fatalf("panels opened: %+v", w.panels)
		}
		return w.panels[n-1]
	}
	is(two, "panel.html", false)
	do(`chrome.sidePanel.open({windowId: 1})`, "")
	if got := opened(1); got.Name != "ggcef menu" || got.Tab != nil {
		t.Errorf("opened %+v", got)
	}
	do(`chrome.tabs.query({index: 0}).then(([t]) => chrome.sidePanel.setOptions({tabId: t.id, path: "panel.html?one"}).then(() => chrome.sidePanel.open({tabId: t.id})))`, "")
	if got := opened(2); got.Tab != one {
		t.Errorf("opened %+v", got)
	}
	is(one, "panel.html?one", true)
	is(two, "panel.html", false)

	// What it shows is a page of the extension that is no tab.
	page := openView(ctx, t, p.Default, is(two, "panel.html", false).URL, Handler{})
	var got string
	eventually(ctx, t, page, `document.title === "panel" ? Promise.all([chrome.tabs.getCurrent(), chrome.tabs.query({active: true, currentWindow: true})]).then(([own, [t]]) => [own === undefined, t.windowId].join()) : null`, &got)
	if got != "true,1" {
		t.Errorf("a page in the panel is told %s", got)
	}

	do(`chrome.sidePanel.setPanelBehavior({openPanelOnActionClick: true})`, "")
	if popup, err := w.x.Click(ctx, a.id, two); err != nil || popup != "" {
		t.Errorf("a click: %q, %v", popup, err)
	}
	opened(3)
	do(`seen.filter(([e]) => e === "onClicked").length`, `0`)
	do(`chrome.sidePanel.setOptions({enabled: false})`, "")
	is(two, "", false)
	do(`chrome.sidePanel.open({windowId: 1}).catch(e => e.message)`, `"No active side panel for the tab."`)
}

func TestNotificationsOfExtensions(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, menuDir)})
	w := openWindow(ctx, t, p.Default)
	a := w.agent(ctx, t, menuDir)
	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	shown := func() *Notification {
		t.Helper()
		return receive(ctx, t, "a notification", w.notes, func(n *Notification) bool { return n.Title != "seen" })
	}
	do(`chrome.notifications.getPermissionLevel()`, `"granted"`)
	do(`chrome.notifications.create("n", {type: "basic", iconUrl: "icon.png", title: "T", message: "M", buttons: [{title: "Yes"}, {title: "No"}], requireInteraction: true})`, `"n"`)
	n := shown()
	if n.Name != "ggcef menu" || n.ID != "n" || n.Title != "T" || n.Message != "M" || strings.Join(n.Buttons, "") != "YesNo" || !n.Stays || !strings.HasPrefix(string(n.Icon), "\x89PNG") {
		t.Errorf("shown is %+v", n)
	}
	do(`chrome.notifications.update("n", {message: "again"})`, `true`)
	if next := shown(); next.Message != "again" || next.Title != "T" || len(next.Icon) != len(n.Icon) {
		t.Errorf("then it is %+v", next)
	} else {
		if err := n.Closed(ctx, true); err != nil { // the other is in its place
			t.Fatal(err)
		}
		n = next
	}
	do(`chrome.notifications.getAll()`, `{"n":true}`)
	if err := n.Click(ctx); err != nil {
		t.Fatal(err)
	}
	if err := n.ClickButton(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := n.Closed(ctx, true); err != nil {
		t.Fatal(err)
	}
	a.want(ctx, t, `seen.filter(([e]) => e !== "installed").map(e => e.join(" ")).join()`, `"onClicked n,onButtonClicked n 1,onClosed n true"`)
	do(`chrome.notifications.getAll()`, `{}`)
	do(`chrome.notifications.create({type: "basic", iconUrl: "none.png", title: "T", message: "M"}).then(id => chrome.notifications.clear(id).then(was => [id.length > 9, was]))`, `[true,true]`)
	if gone := receive(ctx, t, "its end", w.unnoted, func(n *Notification) bool { return n.Title != "seen" }); gone != shown() || len(gone.Icon) > 0 {
		t.Errorf("%+v is gone", gone)
	}
	do(`chrome.notifications.create("last", {type: "basic", iconUrl: "icon.png", title: "T", message: "M"})`, `"last"`)
	defer func() { // it goes with its extension
		c, err := p.Default.companion(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Eval(ctx, `chrome.management.setEnabled("`+a.id+`", false).then(() => 0)`, nil); err != nil {
			t.Fatal(err)
		}
		receive(ctx, t, "its end", w.unnoted, func(n *Notification) bool { return n.ID == "last" })
	}()
	do(`chrome.notifications.create({type: "basic", title: "T"}).catch(e => e.message.startsWith("Some of the required"))`, `true`)
}

func TestParseShortcut(t *testing.T) {
	for _, c := range []struct{ text, mac, other string }{
		{"Ctrl+Shift+Y", "Shift+Meta+Y", "Ctrl+Shift+Y"}, {"MacCtrl+Comma", "Ctrl+Comma", "Ctrl+Comma"},
		{"Alt+Up", "Alt+Up", "Alt+Up"}, {"MediaPlayPause", "MediaPlayPause", "MediaPlayPause"},
		{"", "", ""}, {"Ctrl+", "", ""}, {"Ctrl+A+B", "", ""}, {"Ctrl", "", ""},
	} {
		for mac, want := range map[bool]string{true: c.mac, false: c.other} {
			s, ok := parseShortcut(c.text, mac)
			if ok != (want != "") || ok && s.String() != want {
				t.Errorf("%q (macOS %t) is %q, %t", c.text, mac, s, ok)
			}
		}
	}
}

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		pattern, url string
		want         bool
	}{
		{"<all_urls>", "https://a.test/x", true}, {"<all_urls>", "about:blank", false}, {"<all_urls>", "file:///x", true},
		{"*://*/*", "http://a.test", true}, {"*://*/*", "ftp://a.test/", false},
		{"https://*.a.test/*", "https://a.test/", true}, {"https://*.a.test/*", "https://b.A.test/", true}, {"https://*.a.test/*", "https://ba.test/", false},
		{"https://a.test/x*y", "https://a.test/x/1/y", true}, {"https://a.test/x*y", "https://a.test/xz", false},
		{"https://a.test/*q=1", "https://a.test/p?q=1", true}, {"https://a.test/p", "https://a.test/p?q=1", false},
		{"http://a.test:81/*", "http://a.test:81/", true}, {"http://a.test:81/*", "http://a.test/", false}, {"http://a.test:80/*", "http://a.test/", true},
		{"http://a.test/*", "http://a.test:81/", true}, {"file:///*", "file:///etc/hosts", true}, {"http://[::1]/*", "http://[::1]:3/", true},
		{"nonsense", "http://a.test/", false}, {"http://a.test", "http://a.test/", false},
	} {
		if got := matches(c.pattern, c.url); got != c.want {
			t.Errorf("%s of %s: %t", c.url, c.pattern, got)
		}
	}
}

func FuzzGlob(f *testing.F) {
	f.Add("/a*b*", "/a/x/b")
	f.Fuzz(func(t *testing.T, pattern, s string) {
		if len(pattern) > 40 || len(s) > 200 || !utf8.ValidString(pattern) || !utf8.ValidString(s) {
			return
		}
		re := regexp.MustCompile(`(?s)\A` + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, `.*`) + `\z`)
		if got, want := glob(pattern, s), re.MatchString(s); got != want {
			t.Errorf("%q of %q: %t, not %t", s, pattern, got, want)
		}
	})
}

// FuzzMenu does what an extension may to a menu: each item has a parent that is there,
// and of radio items next to each other exactly one is on.
func FuzzMenu(f *testing.F) {
	f.Add([]byte{0, 1, 0, 2, 0, 3, 9, 9, 1, 2})
	f.Fuzz(func(t *testing.T, ops []byte) {
		var m menu
		for i := 0; i+1 < len(ops); i += 2 {
			op, of := ops[i], int(ops[i+1])
			var parent any
			if of%3 == 1 {
				parent = of % 5
			}
			if id, ok := parent.(int); ok && m.find(json.RawMessage(fmt.Sprint(id))) == nil {
				parent = nil
			}
			props := map[string]any{"type": []string{"radio", "radio", "checkbox", "normal"}[of%4], "checked": of&64 != 0, "title": "x"}
			method := []string{"menuCreate", "menuCreate", "menuUpdate", "menuRemove"}[op%4]
			id := i / 2
			if method == "menuCreate" {
				props["id"], props["parentId"] = id, parent
			} else {
				id = of % (i/2 + 1)
			}
			b, _ := json.Marshal(map[string]any{"id": id, "props": props})
			_ = m.change(method, b)
		}
		check := func(parent json.RawMessage) {
			run, on := 0, 0
			end := func() {
				if run > 0 && on != 1 {
					t.Errorf("%d of %d radio items are on", on, run)
				}
				run, on = 0, 0
			}
			for _, i := range m.children(parent) {
				if i.Type != "radio" {
					end()
					continue
				}
				run++
				if i.Checked {
					on++
				}
			}
			end()
		}
		check(nil)
		for _, i := range m {
			if i.Parent != nil && m.find(i.Parent) == nil {
				t.Errorf("%s is without its parent", i.ID)
			}
			check(i.ID)
		}
	})
}
