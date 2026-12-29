package ggcef

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func gone(ctx context.Context, t *testing.T, what string, q *Question) {
	t.Helper()
	select {
	case <-q.Done():
	case <-ctx.Done():
		t.Fatalf("%s still waits for an answer", what)
	}
}

func TestJSDialogs(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	url := serve(t, `<title>dialogs</title>text`)
	dialogs := make(chan *JSDialog, 10)
	v := openAt(ctx, t, p, url, Handler{JSDialog: func(d *JSDialog) { dialogs <- d }})
	ask := func(expression string, kind JSDialogKind) *JSDialog {
		t.Helper()
		// The evaluation of one that waits would not end.
		if err := v.Eval(ctx, `void setTimeout(() => window.got = `+expression+`)`, nil); err != nil {
			t.Fatal(err)
		}
		d := receive(ctx, t, "a dialog", dialogs, func(*JSDialog) bool { return true })
		if d.Kind != kind || d.URL != url {
			t.Errorf("%s asked with %+v", expression, d)
		}
		return d
	}
	for _, c := range []struct {
		js     string
		kind   JSDialogKind
		answer func(*JSDialog) error
		want   string
	}{
		{`alert("안녕") ?? "after"`, Alert, func(d *JSDialog) error { return d.Accept("") }, "after"},
		{`confirm("안녕")`, Confirm, func(d *JSDialog) error { return d.Accept("") }, "true"},
		{`confirm("안녕")`, Confirm, (*JSDialog).Dismiss, "false"},
		{`prompt("안녕", "default")`, Prompt, func(d *JSDialog) error { return d.Accept("글 \"😀\"") }, `글 "😀"`},
		{`prompt("안녕", "default")`, Prompt, (*JSDialog).Dismiss, "null"},
	} {
		d := ask(c.js, c.kind)
		if d.Message != "안녕" || d.Kind == Prompt && d.Default != "default" {
			t.Errorf("%s asked with %+v", c.js, d)
		}
		if err := c.answer(d); err != nil {
			t.Fatal(err)
		}
		gone(ctx, t, c.js, d.Question)
		becomes(ctx, t, v, `got`, c.want)
	}

	// The view can be sent elsewhere meanwhile, which takes the question back.
	d := ask(`alert(1)`, Alert)
	if err := v.LoadURL(serve(t, `<title>elsewhere</title><script>onbeforeunload = e => e.preventDefault()</script>text`)); err != nil {
		t.Fatal(err)
	}
	gone(ctx, t, "the dialog of a page that was left", d.Question)
	becomes(ctx, t, v, `document.title + performance.getEntriesByName("first-contentful-paint").length`, "elsewhere1")

	// A page the user has touched may ask them to stay.
	clickAt(t, v, 100, 100, ButtonLeft)
	becomes(ctx, t, v, `navigator.userActivation.hasBeenActive`, "true")
	if err := v.RequestClose(); err != nil {
		t.Fatal(err)
	}
	d = receive(ctx, t, "a question", dialogs, func(d *JSDialog) bool { return d.Kind == BeforeUnload && !d.Reload })
	if err := d.Dismiss(); err != nil {
		t.Fatal(err)
	}
	becomes(ctx, t, v, `document.title`, "elsewhere")
	if err := v.Reload(false); err != nil {
		t.Fatal(err)
	}
	d = receive(ctx, t, "a question", dialogs, func(d *JSDialog) bool { return d.Kind == BeforeUnload && d.Reload })
	if err := d.Dismiss(); err != nil {
		t.Fatal(err)
	}
	becomes(ctx, t, v, `document.title`, "elsewhere") // or both would have the one answer
	if err := v.RequestClose(); err != nil {
		t.Fatal(err)
	}
	if err := receive(ctx, t, "a question", dialogs, func(*JSDialog) bool { return true }).Accept(""); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "the view's end", v.Done(), func(struct{}) bool { return true })

	// And one can be closed with a dialog open.
	v = openAt(ctx, t, p, url, Handler{JSDialog: func(d *JSDialog) { dialogs <- d }})
	d = ask(`alert(2)`, Alert)
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "the view's end", v.Done(), func(struct{}) bool { return true })
	gone(ctx, t, "the dialog of a view that is closed", d.Question)

	// Without a handler nothing waits.
	v = openAt(ctx, t, p, url, Handler{})
	becomes(ctx, t, v, `[alert(1), confirm(2), prompt(3)]`, ",false,")
}

func TestPermissions(t *testing.T) {
	ctx, p := startHelper(t, Options{Args: []string{"--use-fake-device-for-media-stream"}})
	url := serve(t, `<title>permissions</title>text`)
	asked := make(chan *Permission, 10)
	v := openAt(ctx, t, p, url, Handler{Permission: func(q *Permission) { asked <- q }})
	ask := func(expression string, kinds ...PermissionKind) *Permission {
		t.Helper()
		act(ctx, t, v, `got = undefined; void (async () => window.got = await (`+expression+`))().catch(e => window.got = e.name)`)
		q := receive(ctx, t, "a question", asked, func(*Permission) bool { return true })
		if q.Origin != url || !slices.Equal(q.Kinds, kinds) {
			t.Errorf("%s asked with %+v", expression, q)
		}
		return q
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const notify = `Notification.requestPermission()`
	must(ask(notify, Notifications).Dismiss())
	becomes(ctx, t, v, `got`, "default")
	must(ask(notify, Notifications).Allow())
	becomes(ctx, t, v, `got`, "granted")
	becomes(ctx, t, v, `Notification.permission`, "granted")
	must(p.Default.SetPermission(ctx, url, Notifications, PermissionAsk))
	must(ask(notify, Notifications).Deny())
	becomes(ctx, t, v, `got`, "denied")
	must(p.Default.SetPermission(ctx, url, Notifications, PermissionAllow))
	becomes(ctx, t, v, `Notification.permission`, "granted")
	must(ask(`new Promise(r => navigator.geolocation.getCurrentPosition(() => r("found"), e => r("no " + e.code)))`, Geolocation).Deny())
	becomes(ctx, t, v, `got`, "no 1")
	if err := p.Default.SetPermission(ctx, url, Camera, PermissionAllow); err == nil {
		t.Error("the camera was allowed for good")
	}

	const both = `navigator.mediaDevices.getUserMedia({audio: true, video: true}).then(s => s.getTracks().map(t => t.kind).sort().join())`
	must(ask(both, Microphone, Camera).Deny())
	becomes(ctx, t, v, `got`, "NotAllowedError")
	must(ask(both, Microphone, Camera).Allow())
	becomes(ctx, t, v, `got`, "audio,video")
	q := ask(both, Microphone, Camera)
	must(v.LoadURL(url + "?elsewhere"))
	gone(ctx, t, "the question of a page that was left", q.Question)

	none := openAt(ctx, t, p, strings.Replace(url, "127.0.0.1", "localhost", 1), Handler{})
	var got string
	if err := none.Eval(ctx, `navigator.mediaDevices.getUserMedia({video: true}).catch(e => e.name)`, &got); err != nil || got != "NotAllowedError" {
		t.Errorf("a camera nobody was asked about: %q, %v", got, err)
	}
}

func TestAPageThatCrashesIsLoadedAnew(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	frames, crashes := make(chan *Frame, 1000), make(chan Crash, 10)
	url := serve(t, `<body style="background:#1080f0">text`)
	v, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 200, Height: 100, Handler: Handler{
		Frame:   func(f *Frame) { frames <- f },
		Crashed: func(c Crash) { crashes <- c },
	}})
	if err != nil {
		t.Fatal(err)
	}
	blue := func(f *Frame) bool {
		defer f.Release()
		px := make([]byte, f.Width*f.Height*4)
		return f.ReadPixels(px) == nil && px[0] == 0xf0 && px[1] == 0x80 && px[2] == 0x10
	}
	for range 2 {
		receive(ctx, t, "a frame", frames, blue)
		failed := make(chan error, 1)
		go func() { failed <- v.Eval(ctx, `new Promise(() => {})`, nil) }()
		time.Sleep(50 * time.Millisecond)
		go func() { _ = v.CDP(ctx, "Page.crash", nil, nil) }()
		if c := receive(ctx, t, "a crash", crashes, func(Crash) bool { return true }); c.Reason != CrashCrashed && c.Reason != CrashAbnormal && c.Reason != CrashKilled || c.Code == 0 {
			t.Errorf("told of %+v", c)
		}
		if err := receive(ctx, t, "an end of the evaluation", failed, func(error) bool { return true }); err != ErrCrashed {
			t.Errorf("an evaluation in it ended with %v", err)
		}
		for len(frames) > 0 {
			(<-frames).Release()
		}
		if err := v.Reload(false); err != nil {
			t.Fatal(err)
		}
	}
	receive(ctx, t, "a frame", frames, blue)
	becomes(ctx, t, v, `document.body.innerText`, "text")
	select {
	case <-p.Done():
		t.Error("the helper ended too")
	default:
	}
}

func TestAPageThatHangs(t *testing.T) {
	// hang has a page wait for a server, and take no click meanwhile.
	hang := func(t *testing.T) (ctx context.Context, v *View, u *Unresponsive, crashes chan Crash, goOn func()) {
		t.Helper()
		answer := make(chan struct{})
		goOn = sync.OnceFunc(func() { close(answer) })
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow" {
				select {
				case <-answer:
				case <-r.Context().Done():
				}
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>hangs</title>text`)
		}))
		t.Cleanup(s.Close)
		t.Cleanup(goOn)
		ctx, p := startHelper(t, Options{})
		asked := make(chan *Unresponsive, 10)
		crashes = make(chan Crash, 10)
		v = openAt(ctx, t, p, s.URL, Handler{
			Unresponsive: func(u *Unresponsive) { asked <- u },
			Crashed:      func(c Crash) { crashes <- c },
		})
		if err := v.Eval(ctx, `void setTimeout(() => { const r = new XMLHttpRequest(); r.open("GET", "/slow", false); r.send(); })`, nil); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		clickAt(t, v, 10, 10, ButtonLeft)
		return ctx, v, receive(ctx, t, "a question", asked, func(*Unresponsive) bool { return true }), crashes, goOn
	}
	t.Run("and is ended", func(t *testing.T) {
		ctx, v, u, crashes, _ := hang(t)
		if err := u.End(); err != nil {
			t.Fatal(err)
		}
		receive(ctx, t, "a crash", crashes, func(Crash) bool { return true })
		if err := v.Reload(false); err != nil {
			t.Fatal(err)
		}
		becomes(ctx, t, v, `document.title`, "hangs")
	})
	t.Run("and goes on", func(t *testing.T) {
		ctx, v, u, _, goOn := hang(t)
		goOn()
		gone(ctx, t, "a page that goes on", u.Question)
		becomes(ctx, t, v, `document.title`, "hangs")
	})
}

func TestViewsOutliveTheGPUProcess(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	frames := make(chan *Frame, 1000)
	v, err := p.Default.NewView(ctx, ViewOptions{URL: serve(t, `<body style="background:#1080f0">text`), Width: 200, Height: 100,
		Handler: Handler{Frame: func(f *Frame) { frames <- f }}})
	if err != nil {
		t.Fatal(err)
	}
	colored := func(b, g, r byte) func(*Frame) bool {
		return func(f *Frame) bool {
			defer f.Release()
			px := make([]byte, f.Width*f.Height*4)
			return f.ReadPixels(px) == nil && px[0] == b && px[1] == g && px[2] == r
		}
	}
	receive(ctx, t, "a frame", frames, colored(0xf0, 0x80, 0x10))
	if err := v.CDP(ctx, "Browser.crashGpuProcess", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Eval(ctx, `document.body.style.background = "#30b020"`, nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "a frame after", frames, colored(0x20, 0xb0, 0x30))
}

func TestAHelperThatWasKilledIsStartedAgain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, p := launch(t, Options{DataDir: dir})
	closed := make(chan bool, 1)
	v, err := p.Default.NewView(ctx, ViewOptions{URL: serve(t, `text`), Width: 100, Height: 100, Handler: Handler{Closed: func() { closed <- p.Err() != nil }}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !receive(ctx, t, "the view's end", closed, func(bool) bool { return true }) {
		t.Error("the view was told before the process")
	}
	if err := v.Reload(false); err == nil {
		t.Error("the view still takes commands")
	}
	ctx, p = start(t, Options{DataDir: dir})
	if v, err = p.Default.NewView(ctx, ViewOptions{URL: serve(t, `<title>again</title>`), Width: 100, Height: 100}); err != nil {
		t.Fatal(err)
	}
	becomes(ctx, t, v, `document.title`, "again")
}
