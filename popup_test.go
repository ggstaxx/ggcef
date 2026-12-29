package ggcef

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// act evaluates expression as if the user had just done something.
func act(ctx context.Context, t *testing.T, v *View, expression string) {
	t.Helper()
	if err := v.CDP(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "userGesture": true}, nil); err != nil {
		t.Fatal(err)
	}
}

// becomes waits for expression to be want.
func becomes(ctx context.Context, t *testing.T, v *View, expression, want string) {
	t.Helper()
	var got string
	var err error
	for ctx.Err() == nil {
		if err = v.Eval(ctx, "String("+expression+")", &got); err == nil && got == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s is %q, not %q (%v)", expression, got, want, err)
}

// opened is a popup that a test has taken.
type opened struct {
	*Popup
	v      *View
	asked  chan string // what its Navigation was asked
	closed chan bool
}

// opens has popups taken, each at 200 by 100.
func opens(t *testing.T, to chan<- *opened) func(*Popup) {
	return func(p *Popup) {
		o := &opened{Popup: p, asked: make(chan string, 100), closed: make(chan bool, 1)}
		v, err := p.Open(ViewOptions{Width: 200, Height: 100, Handler: Handler{
			Popup:      opens(t, to),
			Navigation: func(n *Navigation) { o.asked <- n.URL; _ = n.Allow() },
			Closed:     func() { o.closed <- true },
		}})
		if err != nil {
			t.Error(err)
		}
		o.v = v
		to <- o
	}
}

func TestPopups(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			fmt.Fprint(w, `<title>opener</title><body style="margin:0">text<style>body>*{position:absolute;left:0;width:200px;height:50px}</style>
				<a href="/linked" style="top:50px">link</a>
				<form method=post action=/posted target=_blank style="top:100px"><input type=hidden name=n value=7><button>go</button></form>
				<script>addEventListener("message", e => window.heard = e.data)</script>`)
			return
		}
		fmt.Fprintf(w, "<title>%s %s %s</title>text", r.Method, r.URL.Path, r.FormValue("n"))
	}))
	t.Cleanup(s.Close)
	ctx, p := startHelper(t, Options{})
	popups, external := make(chan *opened, 10), make(chan ExternalLink, 10)
	v := openAt(ctx, t, p, s.URL+"/", Handler{
		Popup:    opens(t, popups),
		External: func(l ExternalLink) { external <- l },
	})
	any := func(*opened) bool { return true }

	// A window the page goes on to talk with, as one to sign in with is.
	act(ctx, t, v, `w = open("/child", "name", "width=320,height=240")`)
	o := receive(ctx, t, "a popup", popups, any)
	if o.URL != s.URL+"/child" || o.Disposition != SmallWindow || o.Width != 320 || o.Height != 240 {
		t.Errorf("asked for %+v", o.Popup)
	}
	becomes(ctx, t, o.v, `[document.title, opener.document.title, name, innerWidth, innerHeight]`, "GET /child,opener,name,200,100")
	if got := receive(ctx, t, "its navigation", o.asked, func(string) bool { return true }); got != s.URL+"/child" {
		t.Errorf("asked about %s", got)
	}
	if err := o.v.Eval(ctx, `opener.postMessage("from the popup", "*")`, nil); err != nil {
		t.Fatal(err)
	}
	becomes(ctx, t, v, `heard`, "from the popup")
	act(ctx, t, v, `w.location = "/later"`)
	becomes(ctx, t, o.v, `document.title`, "GET /later")
	act(ctx, t, o.v, `open("/grandchild")`)
	becomes(ctx, t, receive(ctx, t, "a popup's popup", popups, any).v, `document.title`, "GET /grandchild")
	if err := v.Eval(ctx, `w.close()`, nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "its end", o.closed, func(bool) bool { return true })
	becomes(ctx, t, v, `w.closed`, "true")

	act(ctx, t, v, `open("mailto:a@example.com")`)
	receive(ctx, t, "a link", external, func(l ExternalLink) bool { return l.URL == "mailto:a@example.com" && l.UserGesture })

	// Links and forms the user wants beside the page.
	clickAt(t, v, 50, 75, ButtonMiddle)
	o = receive(ctx, t, "a tab", popups, any)
	becomes(ctx, t, o.v, `document.title`, "GET /linked")
	if o.Disposition != BackgroundTab || o.Width != 0 {
		t.Errorf("asked for %+v", o.Popup)
	}
	clickAt(t, v, 10, 110, ButtonLeft)
	o = receive(ctx, t, "a form's tab", popups, any)
	becomes(ctx, t, o.v, `document.title`, "POST /posted 7")
	if err := v.OpenLink(s.URL + "/menu"); err != nil {
		t.Fatal(err)
	}
	o = receive(ctx, t, "a tab", popups, any)
	becomes(ctx, t, o.v, `document.title`, "GET /menu")
	becomes(ctx, t, v, `document.title`, "opener")

	// They outlive the page that opened them.
	act(ctx, t, v, `open("/left")`)
	o = receive(ctx, t, "a popup", popups, any)
	becomes(ctx, t, o.v, `document.title`, "GET /left")
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "the opener's end", v.Done(), func(struct{}) bool { return true })
	becomes(ctx, t, o.v, `[document.title, opener]`, "GET /left,")
}

func TestPopupsOfScriptsAreBlocked(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	memory, err := p.NewProfile(ctx, ProfileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := p.NewProfile(ctx, ProfileOptions{Name: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	url := serve(t, `<title>script</title><script>w = open("/ad")</script>`)
	for name, pr := range map[string]*Profile{"the default": p.Default, "one in memory": memory, "one on disk": kept} {
		blocked := make(chan string, 10)
		v, err := pr.NewView(ctx, ViewOptions{URL: url, Width: 100, Height: 100, Handler: Handler{
			Popup:        func(p *Popup) { t.Errorf("in %s profile %s was opened", name, p.URL) },
			PopupBlocked: func(url string) { blocked <- url },
		}})
		if err != nil {
			t.Fatal(err)
		}
		receive(ctx, t, "a blocked popup in "+name+" profile", blocked, func(s string) bool { return s == url+"ad" })
		becomes(ctx, t, v, `document.title + w`, "scriptnull")
	}
}

func TestPopupsNobodyTakes(t *testing.T) {
	loaded := make(chan string, 10)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loaded <- r.URL.Path
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<body style="margin:0"><a href="/linked" style="position:absolute;left:0;top:0;width:100px;height:100px">link</a>`)
	}))
	t.Cleanup(s.Close)
	ctx, p := startHelper(t, Options{})
	asked := make(chan *Popup, 10)
	refuses := openAt(ctx, t, p, s.URL+"/", Handler{Popup: func(p *Popup) { asked <- p }})
	act(ctx, t, refuses, `w = open("/refused")`)
	q := receive(ctx, t, "a popup", asked, func(*Popup) bool { return true })
	becomes(ctx, t, refuses, `w.closed`, "true")
	if v, err := q.Open(ViewOptions{Width: 1, Height: 1}); err == nil {
		t.Errorf("it was opened too late: %v", v)
	}
	none := openAt(ctx, t, p, s.URL+"/", Handler{})
	act(ctx, t, none, `w = open("/none")`)
	becomes(ctx, t, none, `w`, "null")
	clickAt(t, none, 50, 50, ButtonMiddle)
	time.Sleep(200 * time.Millisecond) // for what should not come
	becomes(ctx, t, none, `location.pathname`, "/")
	for len(loaded) > 0 {
		if path := <-loaded; path != "/" && path != "/favicon.ico" {
			t.Errorf("%s was loaded", path)
		}
	}
}
