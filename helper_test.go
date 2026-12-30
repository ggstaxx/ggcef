package ggcef

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// These run the real helper: the app of `zig build`, or GGCEF_APP.
func startHelper(t *testing.T, o Options) (context.Context, *Process) {
	t.Parallel()
	t.Helper()
	o.DataDir = t.TempDir()
	return start(t, o)
}

func start(t *testing.T, o Options) (context.Context, *Process) {
	t.Helper()
	ctx, p := launch(t, o)
	t.Cleanup(func() {
		// Chromium writes its profile, for which a slow disk takes a while.
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := p.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return ctx, p
}

// launch is start for a helper that the test ends itself.
func launch(t *testing.T, o Options) (context.Context, *Process) {
	t.Helper()
	o.App = os.Getenv("GGCEF_APP")
	if o.App == "" {
		o.App = filepath.Join("zig-out", AppName())
	}
	if _, err := os.Stat(o.App); err != nil {
		t.Skip("no helper; run zig build")
	}
	app, err := filepath.Abs(o.App)
	if err != nil {
		t.Fatal(err)
	}
	o.App, o.MockKeychain, o.Stderr = app, true, os.Stderr
	o.Args = append(o.Args, strings.Fields(os.Getenv("GGCEF_TEST_ARGS"))...)
	patience := time.Minute
	if end, ok := t.Deadline(); ok {
		patience = min(patience, time.Until(end)-3*time.Second) // to tell what is wrong
	}
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	t.Cleanup(cancel)
	p, err := Start(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, p
}

func serve(t *testing.T, body string) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(s.Close)
	return s.URL + "/"
}

// eventually evaluates expression until it gives a value that is not null.
func eventually(ctx context.Context, t *testing.T, v *View, expression string, result any) {
	t.Helper()
	var last error
	began := time.Now()
	for ctx.Err() == nil {
		var raw json.RawMessage
		if last = v.Eval(ctx, expression, &raw); last == nil && raw != nil && string(raw) != "null" {
			if err := json.Unmarshal(raw, result); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Whether the page is slow or lacks something tells what is wrong.
	late, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var page string
	err := v.Eval(late, `[location.href, document.readyState, Math.round(performance.now()) + " ms old"].join()`, &page)
	t.Fatalf("%s: no value in %v (last error %v); the page: %q, %v", expression, time.Since(began).Round(time.Millisecond), last, page, err)
}

func receive[T any](ctx context.Context, t *testing.T, what string, ch <-chan T, want func(T) bool) T {
	t.Helper()
	for {
		select {
		case v := <-ch:
			if want(v) {
				return v
			}
		case <-ctx.Done():
			t.Fatalf("no %s", what)
		}
	}
}

func TestAPageIsPaintedAndTakesInput(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	url := serve(t, `<title>first</title><style>body{margin:0;background:#1080f0}</style>
text <input id=i style="position:absolute;left:10px;top:10px;width:200px;height:30px">
<script>i.addEventListener("compositionend", e => window.ended = e.data)</script>`)

	frames, titles := make(chan *Frame, 1000), make(chan string, 100)
	v, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 400, Height: 300, Scale: 2, Handler: Handler{
		Frame: func(f *Frame) { frames <- f },
		Title: func(s string) { titles <- s },
	}})
	if err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "title", titles, func(s string) bool { return s == "first" })
	blue := func(w, h int) func(*Frame) bool {
		return func(f *Frame) bool {
			defer f.Release()
			px := make([]byte, f.Width*f.Height*4)
			if err := f.ReadPixels(px); err != nil {
				t.Fatal(err)
			}
			px = px[len(px)-4:]
			return f.Width == w && f.Height == h && px[0] == 0xf0 && px[1] == 0x80 && px[2] == 0x10
		}
	}
	receive(ctx, t, "blue 800x600 frame", frames, blue(800, 600))
	if err := v.Resize(300, 200, 1); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "blue 300x200 frame", frames, blue(300, 200))

	var ok bool
	eventually(ctx, t, v, `performance.getEntriesByName("first-contentful-paint").length > 0 || null`, &ok) // it takes no clicks before
	at := MouseEvent{X: 50, Y: 25}
	_ = v.SetFocus(true)
	_ = v.MouseMove(at)
	_ = v.MouseButton(at, ButtonLeft, false, 1)
	_ = v.MouseButton(at, ButtonLeft, true, 1)
	eventually(ctx, t, v, `document.activeElement === i || null`, &ok)
	for _, r := range "ab" {
		_ = v.Key(KeyEvent{Type: KeyDown, WindowsKeyCode: int(r - 'a' + 'A'), Key: string(r)})
		_ = v.Key(KeyEvent{Type: KeyChar, Text: string(r)})
		_ = v.Key(KeyEvent{Type: KeyUp, WindowsKeyCode: int(r - 'a' + 'A'), Key: string(r)})
	}
	_ = v.SetComposition("하", 1)
	_ = v.SetComposition("한", 1)
	var composing string
	eventually(ctx, t, v, `i.value === "ab한" ? i.value : null`, &composing)
	_ = v.CommitText("한")
	_ = v.CommitText("글")
	var typed string
	eventually(ctx, t, v, `i.value === "ab한글" && window.ended === "한" ? i.value : null`, &typed)

	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	<-v.Done()
}

func TestHelpersWithoutAProfileShareNothing(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp) // on Windows
	url := serve(t, `text<script>localStorage.n = +(localStorage.n || 0) + 1</script>`)
	var all []*Process
	for range 2 {
		ctx, p := start(t, Options{})
		all = append(all, p)
		v, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 100, Height: 100, Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		var n string
		eventually(ctx, t, v, `localStorage.n`, &n)
		if n != "1" {
			t.Fatalf("the page was opened %s times before", n)
		}
	}
	if dirs, _ := filepath.Glob(filepath.Join(tmp, "ggcef-*")); len(dirs) != 2 {
		t.Errorf("the helpers use %q", dirs)
	}
	for _, p := range all {
		if err := p.Close(t.Context()); err != nil {
			t.Error(err)
		}
	}
	if dirs, _ := filepath.Glob(filepath.Join(tmp, "ggcef-*")); len(dirs) != 0 {
		t.Errorf("%q are left", dirs)
	}
}

func TestTheHelperEndsWithItsHost(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	if _, err := p.Default.NewView(ctx, ViewOptions{Width: 100, Height: 100}); err != nil {
		t.Fatal(err)
	}
	p.conn.Close() // what the death of the host looks like from the other end
	select {
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal("the helper outlived its host")
	}
}

// TestPublishedExtensions opens the popups of the unpacked extensions in
// GGCEF_TEST_EXTENSIONS over a page and leaves pictures of both beside them.
// GGCEF_TEST_EXTENSIONS_SEE lists those whose popup names the page's host.
func TestPublishedExtensions(t *testing.T) {
	root := os.Getenv("GGCEF_TEST_EXTENSIONS")
	if root == "" {
		t.Skip("GGCEF_TEST_EXTENSIONS is not set")
	}
	manifests, _ := filepath.Glob(filepath.Join(root, "*", "manifest.json"))
	for _, m := range manifests {
		dir := filepath.Dir(m)
		t.Run(filepath.Base(dir), func(t *testing.T) { testPublished(t, dir) })
	}
}

func testPublished(t *testing.T, dir string) {
	ctx, p := startHelper(t, Options{Extensions: []string{dir}})
	console := func(who string) func(Console) {
		return func(c Console) { t.Logf("%s console[%d]: %.300s (%s:%d)", who, c.Level, c.Message, c.Source, c.Line) }
	}
	page, err := p.Default.NewView(ctx, ViewOptions{
		URL: serve(t, `<title>login</title><body style="background:#fff"><h1>Sign in</h1>
<form><input name=username autocomplete=username><input type=password name=password><button>Go</button></form>`),
		Width: 500, Height: 400, Handler: Handler{Console: console("page")},
	})
	if err != nil {
		t.Fatal(err)
	}
	x, err := p.Default.StartExtensions(ctx, ExtensionHandler{})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.SetTabs(ctx, Tabs{Views: []*View{page}, Active: page}); err != nil {
		t.Fatal(err)
	}
	actions, err := x.Actions(ctx, page)
	if err != nil || len(actions) != 1 {
		t.Fatalf("the actions are %+v, %v", actions, err)
	}
	t.Logf("%s: %q, badge %q, icon of %d bytes", actions[0].Name, actions[0].Title, actions[0].Badge, len(actions[0].Icon))
	url, err := x.Click(ctx, actions[0].Extension, page)
	if err != nil || url == "" {
		t.Fatalf("a click opens %q, %v", url, err)
	}
	popup, err := p.Default.NewView(ctx, ViewOptions{
		URL: url, Width: 25, Height: 25, Fit: &Fit{MinWidth: 25, MinHeight: 25, MaxWidth: 800, MaxHeight: 600},
		Handler: Handler{Console: console("popup")},
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Second) // to settle; the pictures are for a person
	for name, v := range map[string]*View{"page": page, "popup": popup} {
		var shot struct {
			Data []byte `json:"data"`
		}
		if err := v.CDP(ctx, "Page.captureScreenshot", nil, &shot); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"-"+name+".png", shot.Data, 0o644); err != nil {
			t.Fatal(err)
		}
		var text string
		_ = v.Eval(ctx, `document.body.innerText`, &text)
		t.Logf("%s: %.400q", name, text)
		sees := strings.Split(os.Getenv("GGCEF_TEST_EXTENSIONS_SEE"), ",")
		if name == "popup" && slices.Contains(sees, filepath.Base(dir)) && !strings.Contains(text, "127.0.0.1") {
			t.Error("the popup does not know the page")
		}
	}
}
