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

	field, noBack, noForward := ggui.State(url), ggui.State(true), ggui.State(true)
	events := make(chan func(ggui.UI), 64) // until there is a window to run them in
	var page *webview.View
	page, err = webview.New(ctx, p.Default, ggcef.ViewOptions{URL: url, Handler: ggcef.Handler{
		URL: func(s string) { events <- func(u ggui.UI) { u.Set(field, s) } },
		Loading: func(l ggcef.Loading) {
			events <- func(u ggui.UI) {
				u.Set(noBack, !l.CanGoBack)
				u.Set(noForward, !l.CanGoForward)
			}
		},
		// There are no tabs: what a page opens takes its place.
		Popup:  func(o ggcef.Popup) { events <- func(ggui.UI) { _ = page.LoadURL(o.URL) } },
		Closed: func() { close(events) },
	}})
	if err != nil {
		return err
	}
	defer page.Close()

	return ggui.NewApp(ggui.AppConfig{
		ID: "io.github.ggstaxx.ggcef.browser", Title: "ggcef", Width: 1200, Height: 800, Resizable: true,
	}, func(b ggui.Build) ggui.Widget {
		port := b.Port()
		go func() {
			for f := range events {
				port.Post(f)
			}
		}()
		return widget.Column(
			widget.Box(widget.Row(
				ui.Button("Back", func(ggui.UI) { _ = page.Back() }).Outline().BindDisabled(noBack),
				ui.Button("Forward", func(ggui.UI) { _ = page.Forward() }).Outline().BindDisabled(noForward),
				ui.Button("Reload", func(ggui.UI) { _ = page.Reload(false) }).Outline(),
				widget.Expanded(ui.TextField(field).OnSubmit(func(s string) { _ = page.LoadURL(address(s)) })),
			).Space(2)).Pad(8),
			widget.Expanded(page.Widget()),
		)
	}).Run()
}
