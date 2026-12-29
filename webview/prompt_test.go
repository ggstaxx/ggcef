package webview

import (
	"testing"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggui"
)

const fullButton = `<body style="margin:0">text<button id=b style="position:absolute;left:0;top:0;width:400px;height:300px">b</button>`

// asks has the page run js at a click of the user's, and waits for the window to
// show label.
func (w *window) asks(js, label string) {
	w.t.Helper()
	w.js(`void (b.onclick = async () => { window.got = "waits"; window.got = String(await (` + js + `)) })`)
	w.click(20+300, 30+280)
	w.sees(label)
}

func (w *window) sees(label string) {
	w.t.Helper()
	w.until("saw "+label, func() bool { return w.reads(label) })
}

func (w *window) misses(label string) {
	w.t.Helper()
	w.until("lost "+label, func() bool { return !w.reads(label) })
}

func (w *window) reads(label string) bool {
	for _, n := range w.Window().Semantics().All() {
		if n.Name == label || n.Value == label {
			return true
		}
	}
	return false
}

func (w *window) tap(label string) {
	w.t.Helper()
	var f ggui.Found
	still := 0 // frames, for a dialog moves as it opens
	w.until("a button "+label, func() bool {
		now, ok := w.Find(label)
		if still++; !ok || now != f {
			f, still = now, 0
		}
		return still == 10
	})
	w.click(f.Rect.Center().X, f.Rect.Center().Y)
}

func TestDialogsOfThePage(t *testing.T) {
	w := open(t, fullButton)
	host := w.js(`location.host`)
	host = host[1 : len(host)-1]

	w.asks(`alert("first") ?? "after"`, "first")
	w.sees(host + " says")
	w.tap("OK")
	w.misses("first")
	w.becomes(`got`, `"after"`)

	w.asks(`confirm("second")`, "second")
	w.tap("Cancel")
	w.becomes(`got`, `"false"`)
	w.asks(`confirm("third")`, "third")
	w.Key("escape")
	w.becomes(`got`, `"false"`)
	w.misses("third")

	w.asks(`prompt("fourth", "text")`, "fourth")
	w.Key("end")
	w.Text("!")
	w.step()
	w.tap("OK")
	w.becomes(`got`, `"text!"`)
	w.misses("fourth")

	// Nobody is asked by a page they do not see, and not twice by one that they do.
	w.asks(`confirm("fifth")`, "fifth")
	ggui.RunAction(ggui.SetTo(w.at, ggui.Rect{}))
	w.misses("fifth")
	ggui.RunAction(ggui.SetTo(w.at, ggui.Rct(ggui.Pt(20, 30), ggui.Sz(400, 300))))
	w.sees("fifth")
	w.tap("OK")
	w.becomes(`got`, `"true"`)

	// The page can go meanwhile.
	w.asks(`confirm("sixth")`, "sixth")
	if err := w.view.Reload(false); err != nil {
		t.Fatal(err)
	}
	w.misses("sixth")
	w.becomes(`[typeof got, document.readyState]`, `["undefined","complete"]`)
}

func TestPermissionsAreAskedFor(t *testing.T) {
	w := open(t, fullButton)
	w.asks(`Notification.requestPermission()`, "• Show notifications")
	w.Key("escape")
	w.becomes(`got`, `"default"`)
	w.misses("• Show notifications")
	w.asks(`Notification.requestPermission()`, "• Show notifications")
	w.tap("Allow")
	w.becomes(`got`, `"granted"`)
	w.asks(`new Promise(r => navigator.geolocation.getCurrentPosition(() => r("found"), e => r(e.code)))`, "• Know your location")
	w.tap("Block")
	w.becomes(`got`, `"1"`)
}

func TestACrashedPageIsReloaded(t *testing.T) {
	w := open(t, fullButton)
	crash := func() {
		t.Helper()
		go func() { _ = w.view.CDP(w.ctx, "Page.crash", nil, nil) }()
		w.sees("This page has crashed")
	}
	crash()
	w.tap("Reload")
	w.misses("This page has crashed")
	w.becomes(`document.body?.innerText.trim().slice(0, 4)`, `"text"`)
	crash()
	if err := w.view.Reload(false); err != nil { // as by a button of the application's
		t.Fatal(err)
	}
	w.misses("This page has crashed")
	w.becomes(`document.body?.innerText.trim().slice(0, 4)`, `"text"`)
}

func TestAPopupIsAViewOfItsOwn(t *testing.T) {
	popups, closed := make(chan *View, 1), make(chan bool, 1)
	w := openWith(t, ggcef.Handler{Popup: func(p *ggcef.Popup) {
		v, err := Open(p, ggcef.ViewOptions{Handler: ggcef.Handler{Closed: func() { closed <- true }}})
		if err != nil {
			t.Error(err)
		}
		popups <- v
	}}, fullButton)
	w.js(`void (b.onclick = () => window.w = open("/child"))`)
	w.click(20+300, 30+280)
	var child *View
	w.until("a popup", func() bool {
		select {
		case child = <-popups:
			return true
		default:
			return false
		}
	})
	probe := ggui.NewWindowProbe(child.Widget, ggui.Sz(320, 240))
	defer probe.Close()
	w.until("laid out", func() bool {
		probe.Step(8e6)
		var got bool
		err := child.Eval(w.ctx, `!!opener && innerWidth === 320 && innerHeight === 240 && document.visibilityState === "visible"`, &got)
		return err == nil && got
	})
	w.js(`void w.close()`)
	w.until("closed", func() bool { return len(closed) > 0 })
	if err := child.Close(); err != nil {
		t.Error(err)
	}
}
