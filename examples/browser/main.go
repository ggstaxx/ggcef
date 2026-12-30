// Command browser is a window with tabs, an address field and what extensions show: their
// buttons, menus, side panels and notifications.
//
//	zig build && go run ./examples/browser https://example.com
package main

import (
	"cmp"
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ggstaxx/ggcef"
	"github.com/ggstaxx/ggcef/webview"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"
)

func main() {
	helper := flag.String("app", filepath.Join("zig-out", ggcef.AppName()), "the helper's `path`")
	data := flag.String("data", "", "the profile's `directory`; none keeps nothing")
	extensions := flag.String("extensions", "", "`directories` of unpacked extensions, separated by commas")
	flag.Parse()
	url := "https://example.com"
	if flag.NArg() > 0 {
		url = address(flag.Arg(0))
	}
	if err := run(*helper, *data, *extensions, url); err != nil {
		log.Fatal(err)
	}
}

// address is what was typed as a URL.
func address(s string) string {
	if s = strings.TrimSpace(s); !strings.Contains(s, ":") {
		return "https://" + s
	}
	return s
}

func run(helper, data, extensions, url string) error {
	app, err := filepath.Abs(helper)
	if err != nil {
		return err
	}
	o := ggcef.Options{App: app, DataDir: data, Stderr: os.Stderr}
	if extensions != "" {
		o.Extensions = strings.Split(extensions, ",")
	}
	if data == "" {
		o.MockKeychain = true // no cookies to protect
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := ggcef.Start(ctx, o)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = p.Close(ctx)
	}()

	b, err := newBrowser(ctx, p.Default, len(o.Extensions) > 0)
	if err != nil {
		return err
	}
	if _, err := b.newTab(ctx, url, -1, true); err != nil {
		return err
	}
	return ggui.NewApp(ggui.AppConfig{
		ID: "io.github.ggstaxx.ggcef.browser", Title: "ggcef", Width: 1200, Height: 800, Resizable: true,
	}, b.build).Run()
}

func newBrowser(ctx context.Context, profile *ggcef.Profile, extensions bool) (b *browser, err error) {
	b = &browser{
		profile: profile,
		field:   ggui.State(""), noBack: ggui.State(true), noForward: ggui.State(true),
		tabs: ggui.State(&tabRow{}), shown: ggui.State[*page](nil),
		actions: ggui.State(&actionRow{}), popup: ggui.State[*page](nil), popupOpen: ggui.State(false),
		side: ggui.State[*panel](nil), notes: map[*ggcef.Notification]ui.ToastHandle{},
		events: make(chan func(ggui.UI), 64),
	}
	if extensions {
		b.mu.Lock() // no tabs until there is something to tell of them
		defer b.mu.Unlock()
		b.extensions, err = profile.StartExtensions(ctx, b.extensionHandler())
	}
	return b, err
}

// browser is a window of tabs, and of the buttons of extensions.
type browser struct {
	profile    *ggcef.Profile
	extensions *ggcef.Extensions // nil without any

	mu     sync.Mutex // held while extensions are told of a change, for them to hear of one at a time
	pages  []*page
	active *page
	panel  *panel // beside the page, or nil

	// The UI goroutine's.
	field             *ggui.StateValue[string]
	noBack, noForward *ggui.StateValue[bool]
	tabs              *ggui.StateValue[*tabRow]
	shown             *ggui.StateValue[*page]
	actions           *ggui.StateValue[*actionRow]
	popup             *ggui.StateValue[*page] // of an action
	popupOpen         *ggui.StateValue[bool]
	side              *ggui.StateValue[*panel]
	notes             map[*ggcef.Notification]ui.ToastHandle
	events            chan func(ggui.UI) // what is to be done there, until there is a window to do it in
}

// What a row shows. Another is made for each change.
type (
	tabRow struct {
		pages []*page
		shown *page
	}
	actionRow struct{ actions []ggcef.Action }
)

// panel is the side panel of an extension.
type panel struct {
	ggcef.SidePanel
	*page
}

type page struct {
	*webview.View

	// The UI goroutine's.
	url, title string
	loading    ggcef.Loading
}

// ---- tabs, on any goroutine but the UI's and that of a Handler ----

func (b *browser) newTab(ctx context.Context, url string, index int, show bool) (*page, error) {
	p := &page{url: url}
	view, err := webview.New(ctx, b.profile, ggcef.ViewOptions{URL: url, Handler: b.handler(p)})
	if err != nil {
		return nil, err
	}
	p.View = view
	b.put(p, index, show)
	return p, nil
}

func (b *browser) put(p *page, index int, show bool) {
	b.change(func() {
		if index < 0 || index > len(b.pages) {
			index = len(b.pages)
		}
		b.pages = slices.Insert(b.pages, index, p)
		if show || b.active == nil {
			b.active = p
		}
	})
}

// drop takes a tab away, whose neighbor is shown then.
func (b *browser) drop(p *page) {
	b.change(func() {
		i := slices.Index(b.pages, p)
		if i < 0 {
			return
		}
		b.pages = slices.Delete(b.pages, i, i+1)
		if b.active == p {
			b.active = nil
			if len(b.pages) > 0 {
				b.active = b.pages[min(i, len(b.pages)-1)]
			}
		}
	})
	_ = p.Close()
}

// change has the window and the extensions follow what f does to the tabs.
func (b *browser) change(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f()
	pages, active := slices.Clone(b.pages), b.active
	b.events <- func(u ggui.UI) {
		u.Set(b.tabs, &tabRow{pages: pages})
		if active != u.Peek(b.shown) {
			u.Set(b.popupOpen, false)
		}
		u.Set(b.shown, active)
		b.refresh(u)
	}
	if b.extensions == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	t := ggcef.Tabs{}
	for _, p := range pages {
		t.Views = append(t.Views, p.View.View)
	}
	if active != nil {
		t.Active = active.View.View
	}
	if err := b.extensions.SetTabs(ctx, t); err != nil {
		log.Print(err)
	}
	b.showActions(ctx, active)
}

func (b *browser) handler(p *page) ggcef.Handler {
	later := func(f func()) { b.events <- func(u ggui.UI) { f(); b.refresh(u) } }
	return ggcef.Handler{
		URL:     func(s string) { later(func() { p.url = s }) },
		Title:   func(s string) { later(func() { p.title = s }) },
		Loading: func(l ggcef.Loading) { later(func() { p.loading = l }) },
		Popup: func(q *ggcef.Popup) {
			opened := &page{url: q.URL}
			view, err := webview.Open(q, ggcef.ViewOptions{Handler: b.handler(opened)})
			if err != nil {
				log.Print(err)
				return
			}
			opened.View = view
			go b.put(opened, -1, q.Disposition != ggcef.BackgroundTab)
		},
		Closed: func() { go b.drop(p) },
	}
}

// ---- extensions ----

func (b *browser) extensionHandler() ggcef.ExtensionHandler {
	find := func(v *ggcef.View) *page {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, p := range b.pages {
			if p.View.View == v {
				return p
			}
		}
		return nil
	}
	return ggcef.ExtensionHandler{
		OpenTab: func(ctx context.Context, t ggcef.NewTab) (*ggcef.View, error) {
			p, err := b.newTab(ctx, cmp.Or(t.URL, "about:blank"), t.Index, t.Active)
			if err != nil {
				return nil, err
			}
			return p.View.View, nil
		},
		ActivateTab: func(_ context.Context, v *ggcef.View) error {
			if p := find(v); p != nil {
				b.change(func() { b.active = p })
			}
			return nil
		},
		MoveTab: func(_ context.Context, v *ggcef.View, index int) error {
			if p := find(v); p != nil {
				b.change(func() {
					b.pages = slices.DeleteFunc(b.pages, func(q *page) bool { return p == q })
					if index < 0 || index > len(b.pages) {
						index = len(b.pages)
					}
					b.pages = slices.Insert(b.pages, index, p)
				})
			}
			return nil
		},
		OpenPopup: func(ctx context.Context, extension string) error { return b.click(ctx, extension) },
		OpenSidePanel: func(ctx context.Context, p ggcef.SidePanel) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			return b.showPanel(ctx, p)
		},
		CloseSidePanel: func(ctx context.Context, extension string, _ *ggcef.View) error {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.panel != nil && b.panel.Extension == extension {
				return b.showPanel(ctx, ggcef.SidePanel{})
			}
			return nil
		},
		Notify:            b.notify,
		CloseNotification: func(n *ggcef.Notification) { b.events <- func(ggui.UI) { b.unnotify(n) } },
		ActionsChanged: func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			b.mu.Lock()
			defer b.mu.Unlock()
			b.showActions(ctx, b.active)
		},
	}
}

// showActions has the buttons be those for p. The caller holds mu.
func (b *browser) showActions(ctx context.Context, p *page) {
	if p == nil || b.extensions == nil {
		return
	}
	actions, err := b.extensions.Actions(ctx, p.View.View)
	if err != nil {
		log.Print(err)
	}
	b.events <- func(u ggui.UI) { u.Set(b.actions, &actionRow{actions}) }
	if b.panel == nil {
		return
	}
	// The panel may be another for this tab, or none.
	is, err := b.extensions.SidePanel(ctx, b.panel.Extension, p.View.View)
	if err == nil {
		err = b.showPanel(ctx, is)
	}
	if err != nil {
		log.Print(err)
	}
}

// showPanel has a panel take the place of the one shown, or none without a URL. The
// caller holds mu.
func (b *browser) showPanel(ctx context.Context, is ggcef.SidePanel) error {
	was := b.panel
	if was != nil && was.URL == is.URL {
		return nil
	}
	var next *panel
	if is.URL != "" {
		view, err := webview.New(ctx, b.profile, ggcef.ViewOptions{URL: is.URL})
		if err != nil {
			return err
		}
		next = &panel{is, &page{View: view}}
	}
	b.panel = next
	b.events <- func(u ggui.UI) {
		u.Set(b.side, next)
		if was != nil {
			_ = was.page.Close()
		}
	}
	if was != nil {
		b.extensions.SidePanelClosed(was.SidePanel)
	}
	return nil
}

// notify shows a notification in the window. A browser would have the system do it.
func (b *browser) notify(n *ggcef.Notification) {
	tell := func(f func(context.Context) error) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := f(ctx); err != nil {
				log.Print(err)
			}
		}()
	}
	b.events <- func(u ggui.UI) {
		for old := range b.notes {
			if old.Extension == n.Extension && old.ID == n.ID {
				b.unnotify(old)
			}
		}
		t := ui.Toast(cmp.Or(n.Title, n.Name), n.Message).Duration(8 * time.Second)
		if n.Stays {
			t = t.Duration(0)
		}
		if len(n.Buttons) > 0 {
			t = t.Action(n.Buttons[0], func(ggui.UI) {
				tell(func(ctx context.Context) error { return n.ClickButton(ctx, 0) })
			})
		} else {
			t = t.Action("Open", func(ggui.UI) { tell(n.Click) })
		}
		b.notes[n] = t.Show(u)
		var watch func(ggui.UI)
		watch = func(ggui.UI) {
			shown, ok := b.notes[n]
			switch {
			case !ok: // the extension took it away
			case shown.Active():
				time.AfterFunc(time.Second, func() { b.events <- watch })
			default:
				delete(b.notes, n)
				tell(func(ctx context.Context) error { return n.Closed(ctx, n.Stays) })
			}
		}
		watch(u)
	}
}

func (b *browser) unnotify(n *ggcef.Notification) {
	b.notes[n].Dismiss()
	delete(b.notes, n)
}

// click is the user's on the button of an extension.
func (b *browser) click(ctx context.Context, extension string) error {
	b.mu.Lock()
	p := b.active
	b.mu.Unlock()
	if p == nil {
		return nil
	}
	url, err := b.extensions.Click(ctx, extension, p.View.View)
	if err != nil || url == "" {
		return err
	}
	popup := &page{}
	popup.View, err = webview.New(ctx, b.profile, ggcef.ViewOptions{
		URL: url, Fit: &ggcef.Fit{MinWidth: 25, MinHeight: 25, MaxWidth: 800, MaxHeight: 600},
		Handler: ggcef.Handler{Closed: func() {
			b.events <- func(u ggui.UI) {
				if u.Peek(b.popup) == popup {
					u.Set(b.popupOpen, false)
				}
			}
		}},
	})
	if err != nil {
		return err
	}
	b.events <- func(u ggui.UI) {
		b.closePopup(u)
		u.Set(b.popup, popup)
		u.Set(b.popupOpen, true)
	}
	return nil
}

func (b *browser) closePopup(u ggui.UI) {
	if p := u.Peek(b.popup); p != nil {
		u.Set(b.popup, nil)
		_ = p.Close()
	}
}

// ---- the window ----

// refresh has the bar follow the page shown.
func (b *browser) refresh(u ggui.UI) {
	p := u.Peek(b.shown)
	u.Set(b.tabs, &tabRow{u.Peek(b.tabs).pages, p}) // for their titles
	if p == nil {
		return
	}
	u.Set(b.field, p.url)
	u.Set(b.noBack, !p.loading.CanGoBack)
	u.Set(b.noForward, !p.loading.CanGoForward)
}

func (b *browser) build(build ggui.Build) ggui.Widget {
	port := build.Port()
	go func() {
		for f := range b.events {
			port.Post(f)
		}
	}()
	with := func(f func(*page) error) func(ggui.UI) {
		return func(u ggui.UI) {
			if p := u.Peek(b.shown); p != nil {
				_ = f(p)
			}
		}
	}
	tabs := at(b.tabs, func(t *tabRow) ggui.Widget {
		var row []ggui.Widget
		for _, p := range t.pages {
			row = append(row, ui.Button(short(cmp.Or(p.title, p.url)), func(ggui.UI) {
				go b.change(func() { b.active = p })
			}).Ghost().Selected(p == t.shown), ui.Button("×", func(ggui.UI) { _ = p.RequestClose() }).Ghost())
		}
		row = append(row, ui.Button("+", func(ggui.UI) {
			go func() {
				if _, err := b.newTab(context.Background(), "about:blank", -1, true); err != nil {
					log.Print(err)
				}
			}()
		}).Ghost())
		return widget.Row(row...).Space(2)
	})
	actions := at(b.actions, func(r *actionRow) ggui.Widget {
		var row []ggui.Widget
		for _, a := range r.actions {
			row = append(row, ui.Tooltip(b.button(a), cmp.Or(a.Title, a.Name)))
		}
		return widget.Row(row...).Space(2)
	})
	popup := widget.Popup(actions, at(b.popup, func(p *page) ggui.Widget {
		if p == nil {
			return widget.Column()
		}
		return p.Widget()
	})).BindOpen(b.popupOpen).Align(widget.PopupEnd).Modal(false)
	popup.OnClose(func() { b.events <- b.closePopup })
	return widget.Column(
		widget.Box(tabs).Pad(8, 8, 0, 8),
		widget.Box(widget.Row(
			ui.Button("Back", with(func(p *page) error { return p.Back() })).Outline().BindDisabled(b.noBack),
			ui.Button("Forward", with(func(p *page) error { return p.Forward() })).Outline().BindDisabled(b.noForward),
			ui.Button("Reload", with(func(p *page) error { return p.Reload(false) })).Outline(),
			widget.Expanded(ui.TextField(b.field).OnSubmit(func(s string) {
				b.events <- with(func(p *page) error { return p.LoadURL(address(s)) })
			})),
			popup,
		).Space(2)).Pad(8),
		widget.Expanded(widget.Row(
			widget.Expanded(at(b.shown, func(p *page) ggui.Widget {
				if p == nil {
					return widget.Column()
				}
				return p.Widget()
			})),
			at(b.side, b.beside),
		)),
	)
}

// beside is a side panel with its name.
func (b *browser) beside(p *panel) ggui.Widget {
	if p == nil {
		return widget.Column()
	}
	return widget.Box(widget.Column(
		widget.Box(widget.Row(
			widget.Expanded(widget.Text(p.Name)),
			ui.Button("×", func(ggui.UI) {
				go func() {
					b.mu.Lock()
					defer b.mu.Unlock()
					_ = b.showPanel(context.Background(), ggcef.SidePanel{})
				}()
			}).Ghost(),
		)).Pad(4, 8),
		widget.Expanded(p.Widget()),
	)).Width(360)
}

// button is that of an extension.
func (b *browser) button(a ggcef.Action) ggui.Widget {
	var face []ggui.Widget
	if icon, err := widget.DecodeImage(a.Icon); err == nil {
		face = append(face, widget.Image(icon).Size(16, 16))
	} else {
		face = append(face, widget.Text(short(a.Name)))
	}
	if a.Badge != "" {
		face = append(face, widget.Text(a.Badge))
	}
	button := ui.ButtonWith(widget.Row(face...).Space(1), func(ggui.UI) {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := b.click(ctx, a.Extension); err != nil {
				log.Print(err)
			}
		}()
	}).Ghost().Disabled(!a.Enabled).Name(a.Name)
	return ui.NativeContextMenuFunc(button, func() []ggui.MenuItem {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.active == nil {
			return nil
		}
		return webview.ExtensionItems(b.extensions.ActionMenu(a.Extension, b.active.View.View))
	})
}

func short(s string) string {
	if r := []rune(s); len(r) > 20 {
		return string(r[:19]) + "…"
	}
	return s
}

// at shows what build makes of the value, without a transition to the next.
func at[K comparable](value ggui.Readable[K], build func(K) ggui.Widget) ggui.Widget {
	return widget.Switcher(value, build).Duration(0)
}
