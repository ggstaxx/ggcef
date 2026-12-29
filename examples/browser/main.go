// Command browser is a window with an address field and a page.
//
//	zig build && go run ./examples/browser https://example.com
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

	b := &browser{
		field: ggui.State(url), noBack: ggui.State(true), noForward: ggui.State(true), shown: ggui.State[*page](nil),
		events: make(chan func(ggui.UI), 64),
	}
	first := &page{}
	first.View, err = webview.New(ctx, p.Default, ggcef.ViewOptions{URL: url, Handler: b.handler(first)})
	if err != nil {
		return err
	}
	b.events <- func(u ggui.UI) { b.open(u, first) }
	return ggui.NewApp(ggui.AppConfig{
		ID: "io.github.ggstaxx.ggcef.browser", Title: "ggcef", Width: 1200, Height: 800, Resizable: true,
	}, b.build).Run()
}

// browser shows one page. What a page opens is shown over it until it is closed.
type browser struct {
	field             *ggui.StateValue[string]
	noBack, noForward *ggui.StateValue[bool]
	shown             *ggui.StateValue[*page] // the last of pages
	pages             []*page
	events            chan func(ggui.UI) // what the pages tell, until there is a window to do it in
}

type page struct {
	*webview.View
	url     string
	loading ggcef.Loading
}

func (b *browser) handler(p *page) ggcef.Handler {
	return ggcef.Handler{
		URL:     func(s string) { b.events <- func(u ggui.UI) { p.url = s; b.show(u) } },
		Loading: func(l ggcef.Loading) { b.events <- func(u ggui.UI) { p.loading = l; b.show(u) } },
		Popup: func(q *ggcef.Popup) {
			opened := &page{url: q.URL}
			view, err := webview.Open(q, ggcef.ViewOptions{Handler: b.handler(opened)})
			if err != nil {
				log.Print(err)
				return
			}
			opened.View = view
			b.events <- func(u ggui.UI) { b.open(u, opened) }
		},
		Closed: func() { b.events <- func(u ggui.UI) { b.closed(u, p) } },
	}
}

func (b *browser) open(u ggui.UI, p *page) {
	b.pages = append(b.pages, p)
	b.show(u)
}

func (b *browser) closed(u ggui.UI, p *page) {
	b.pages = slices.DeleteFunc(b.pages, func(q *page) bool { return p == q })
	b.show(u)
	_ = p.Close()
}

func (b *browser) show(u ggui.UI) {
	if len(b.pages) == 0 {
		u.Set(b.shown, nil)
		return
	}
	p := b.pages[len(b.pages)-1]
	u.Set(b.shown, p)
	u.Set(b.field, p.url)
	u.Set(b.noBack, !p.loading.CanGoBack && len(b.pages) == 1)
	u.Set(b.noForward, !p.loading.CanGoForward)
}

// back goes back in the page, or to the one that opened it.
func (b *browser) back(p *page) error {
	if !p.loading.CanGoBack {
		return p.RequestClose()
	}
	return p.Back()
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
	return widget.Column(
		widget.Box(widget.Row(
			ui.Button("Back", with(b.back)).Outline().BindDisabled(b.noBack),
			ui.Button("Forward", with(func(p *page) error { return p.Forward() })).Outline().BindDisabled(b.noForward),
			ui.Button("Reload", with(func(p *page) error { return p.Reload(false) })).Outline(),
			widget.Expanded(ui.TextField(b.field).OnSubmit(func(s string) {
				b.events <- with(func(p *page) error { return p.LoadURL(address(s)) })
			})),
		).Space(2)).Pad(8),
		widget.Expanded(widget.Switcher(b.shown, func(p *page) ggui.Widget {
			if p == nil {
				return widget.Column()
			}
			return p.Widget()
		})),
	)
}
