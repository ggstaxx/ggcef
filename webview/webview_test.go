package webview

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/dev/uitest"
	"github.com/ironpark/ggui/platform"
)

func TestMain(m *testing.M) { uitest.Main(m) }

// window is a page shown in part of a window, over red.
type window struct {
	*ggui.WindowProbe
	t    *testing.T
	ctx  context.Context
	p    *ggcef.Process
	view *View
	at   *ggui.StateValue[ggui.Rect] // where the page is; empty for nowhere
	last *image.RGBA
	im   *composer
}

// These run the real helper: the app of `zig build`, or GGCEF_APP.
func open(t *testing.T, body string) *window { return openWith(t, ggcef.Handler{}, body) }

// openWith is open for an application that has h.
func openWith(t *testing.T, h ggcef.Handler, body string, extensions ...string) *window {
	t.Helper()
	app := os.Getenv("GGCEF_APP")
	if app == "" {
		app = filepath.Join("..", "zig-out", ggcef.AppName())
	}
	if _, err := os.Stat(app); err != nil {
		t.Skip("no helper; run zig build")
	}
	app, err := filepath.Abs(app)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	p, err := ggcef.Start(ctx, ggcef.Options{App: app, DataDir: t.TempDir(), MockKeychain: true, Stderr: os.Stderr, Extensions: extensions, Args: strings.Fields(os.Getenv("GGCEF_TEST_ARGS"))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // as in the tests of ggcef
		defer cancel()
		if err := p.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html>"+body)
	}))
	t.Cleanup(s.Close)
	v, err := New(ctx, p.Default, ggcef.ViewOptions{URL: s.URL, Handler: h})
	if err != nil {
		t.Fatal(err)
	}
	w := &window{t: t, ctx: ctx, p: p, view: v, at: ggui.State(ggui.Rct(ggui.Pt(20, 30), ggui.Sz(400, 300))), im: &composer{}}
	t.Cleanup(ggui.SetIME(func(h ggui.IMEHandler) ggui.IME { w.im.h = h; return w.im }))
	page := v.Widget()
	w.WindowProbe = ggui.NewWindowProbe(func() ggui.Widget {
		return ggui.Custom(func(m *ggui.Mount) *frame { return &frame{page: m.Slot(page), at: w.at} })
	}, ggui.Sz(600, 500))
	t.Cleanup(func() { w.Close(); _ = v.Close() })
	w.until("a page", func() bool {
		return w.js(`document.readyState === "complete" && innerWidth === 400 && innerHeight === 300 &&
			performance.getEntriesByName("first-contentful-paint").length > 0`) == "true"
	})
	return w
}

type frame struct {
	page ggui.ChildSlot
	at   *ggui.StateValue[ggui.Rect]
}

func (f *frame) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	if r := lc.Get(f.at); !r.Empty() {
		lc.Measure(f.page, ggui.Tight(r.Size))
		lc.Place(f.page, r.Origin)
	}
	return c.Max()
}

func (f *frame) Paint(pc *ggui.Paint) {
	pc.Canvas().FillRect(pc.Rect(), color.NRGBA{R: 255, A: 255})
	if !pc.Get(f.at).Empty() {
		pc.Child(f.page)
	}
}

// step runs a frame and, as a window does, what the frame drew.
func (w *window) step() {
	if w.Step(8*time.Millisecond).Painted != ggui.FrameSkipped {
		w.last = uitest.RenderWindow(w.WindowProbe)
	}
}

func (w *window) until(what string, ok func() bool) {
	w.t.Helper()
	for w.ctx.Err() == nil {
		w.step()
		if ok() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	w.t.Fatalf("never %s", what)
}

func (w *window) js(expression string) string {
	var r json.RawMessage
	if err := w.view.Eval(w.ctx, expression, &r); err != nil {
		return err.Error()
	}
	var v any
	_ = json.Unmarshal(r, &v)
	var b strings.Builder
	enc := json.NewEncoder(&b) // which leaves Korean readable
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSpace(b.String())
}

// becomes waits for expression to have the JSON value want.
func (w *window) becomes(expression, want string) {
	w.t.Helper()
	var got string
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		w.step()
		if got = w.js(expression); got == want {
			return
		}
	}
	w.t.Fatalf("%s is %s, want %s", expression, got, want)
}

func (w *window) shows(x, y int, want color.RGBA) {
	w.t.Helper()
	w.until(fmt.Sprintf("%v at %d,%d", want, x, y), func() bool { return w.last != nil && w.last.RGBAAt(x, y) == want })
}

func (w *window) click(x, y float64) {
	w.Move(ggui.Pt(x, y))
	w.step()
	w.Click(ggui.Pt(x, y))
	w.step()
	w.step()
}

// composer is an input method that does as the test says.
type composer struct {
	h     ggui.IMEHandler
	on    int // times updated
	caret image.Rectangle
}

func (c *composer) Update(r image.Rectangle) (bool, error) { c.on++; c.caret = r; return false, nil }
func (c *composer) Confirm()                               {}
func (c *composer) Cancel()                                {}
func (c *composer) Rebase(string, string)                  {}
func (c *composer) Typed(s string)                         { c.h.Commit(s) }

var (
	red   = color.RGBA{255, 0, 0, 255}
	green = color.RGBA{0, 128, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	white = color.RGBA{255, 255, 255, 255}
)

func TestAPageIsShownAndTakesThePointer(t *testing.T) {
	w := open(t, `<style>html{scrollbar-width:none}body{margin:0;background:blue;height:4000px}#g{position:absolute;top:1000px;width:100%;height:3000px;background:green}</style>.<div id=g></div>
<script>window.got=[];for (const n of ["mousedown","mouseup","dblclick","contextmenu","mouseleave"]) document.documentElement.addEventListener(n,e=>got.push(n+" "+e.clientX+","+e.clientY+" "+e.button+" "+e.detail))</script>`)
	w.shows(200, 200, blue)
	w.shows(10, 200, red) // and nothing of it outside
	w.shows(425, 200, red)
	w.shows(20+399, 30+299, blue)

	w.click(120, 80)
	w.click(120, 80)
	w.becomes(`got.join()`, `"mousedown 100,50 0 1,mouseup 100,50 0 1,mousedown 100,50 0 2,mouseup 100,50 0 2,dblclick 100,50 0 2"`)

	w.Trackpad(ggui.Pt(120, 80), ggui.Pt(0, -1500))
	w.shows(200, 200, green)
	w.becomes(`scrollY`, `1500`)
	for range 10 { // a slow scroll adds up
		w.Trackpad(ggui.Pt(120, 80), ggui.Pt(0, 0.5))
		w.step()
	}
	w.becomes(`scrollY`, `1495`)

	ggui.RunAction(ggui.SetTo(w.at, ggui.Rct(ggui.Pt(0, 0), ggui.Sz(500, 451))))
	w.shows(490, 440, green)
	w.shows(510, 440, red)
	w.becomes(`[innerWidth, innerHeight].join()`, `"500,451"`)

	w.becomes(`document.visibilityState`, `"visible"`)
	ggui.RunAction(ggui.SetTo(w.at, ggui.Rect{}))
	w.shows(200, 200, red)
	w.becomes(`document.visibilityState`, `"hidden"`)
	ggui.RunAction(ggui.SetTo(w.at, ggui.Rct(ggui.Pt(20, 30), ggui.Sz(400, 300))))
	w.shows(200, 200, green)
	w.becomes(`document.visibilityState`, `"visible"`)
}

// Whether it is so depends on the computer: GGCEF_TEST_TEXTURES says it has to be.
func TestFramesAreDrawnWithoutACopy(t *testing.T) {
	w := open(t, `<style>html{scrollbar-width:none}</style><body style="background:blue">text`)
	w.shows(200, 200, blue)
	if !w.view.shared.Load() {
		if why := w.view.noTextures.Load(); os.Getenv("GGCEF_TEST_TEXTURES") != "" {
			t.Fatalf("they come in memory: %v", why)
		}
		t.Skip("they are not here")
	}
	// Nor is anything lost when that has to end.
	if err := w.view.StopTextures(); err != nil {
		t.Fatal(err)
	}
	w.until("in memory", func() bool { return runtime.GOOS == "darwin" || !w.view.shared.Load() })
	w.becomes(`(document.body.style.background = "green", 1)`, `1`)
	w.shows(200, 200, green)
}

func TestScrolling(t *testing.T) {
	w := open(t, `<body style="margin:0;width:5000px;height:5000px">text<script>scrollTo(500, 500)</script>`)
	w.becomes(`[scrollX, scrollY]`, `[500,500]`)
	over := ggui.Pt(20+60, 30+50)
	w.Trackpad(over, ggui.Pt(0, -30))
	w.step() // as the content moves: up, to what is below
	w.becomes(`[scrollX, scrollY]`, `[500,530]`)
	w.Trackpad(over, ggui.Pt(20, 0))
	w.step()
	w.becomes(`[scrollX, scrollY]`, `[480,530]`)
	for range 8 { // slower than a pixel at a time
		w.Trackpad(over, ggui.Pt(0, 0.25))
		w.step()
	}
	w.becomes(`[scrollX, scrollY]`, `[480,528]`)
	w.Wheel(over, ggui.Pt(0, -2), 100)
	w.becomes(`[scrollX, scrollY]`, `[480,728]`)
}

func TestTyping(t *testing.T) {
	w := open(t, `<body style="margin:0">text<textarea id=i style="position:absolute;left:50px;top:40px;width:200px;height:60px"></textarea>
<script>window.got=[];for (const n of ["keydown","keypress","keyup"]) addEventListener(n,e=>got.push(n+" "+e.code+" "+e.key))</script>`)

	// With no text field the keys are the page's and no input method is on.
	w.click(20+300, 30+200)
	w.Key("j")
	w.Text("j")
	w.step()
	w.becomes(`got.sort().join()`, `"keydown KeyJ j,keypress KeyJ j,keyup KeyJ j"`)
	if w.im.on != 0 {
		t.Error("the input method is on with no text field")
	}

	w.click(20+60, 30+50)
	w.until("the input method on", func() bool { return w.im.on > 0 })
	w.js(`got.length = 0`)
	w.im.h.Commit("a") // as macOS has it: the text, and never the key
	w.im.h.Commit("!")
	w.im.h.Composition("하", 3)
	w.im.h.Composition("한", 3)
	w.becomes(`i.value`, `"a!한"`)
	w.until("the caret at the composition", func() bool {
		w.Window().Repaint()
		return w.im.caret.Min.X > 20+50+5 && w.im.caret.Min.X < 20+50+50 && w.im.caret.Min.Y >= 30+40 && w.im.caret.Max.Y < 30+75
	})
	w.im.h.Composition("하", 3)
	w.im.h.Composition("", 0) // taken back
	w.becomes(`i.value`, `"a!"`)
	w.im.h.Composition("글", 3)
	w.im.h.Commit("글")
	w.im.h.Composition("", 0)
	w.im.h.Commit("😀")
	w.becomes(`i.value`, `"a!글😀"`)
	w.becomes(`got.slice(0,4).join()`, `"keydown KeyA a,keypress KeyA a,keydown Digit1 !,keypress Digit1 !"`)

	w.Key("enter")
	w.step()
	w.im.h.Commit("abc def")
	w.step()
	w.becomes(`i.value`, `"a!글😀\nabc def"`)
	w.Key("backspace")
	w.step()
	w.becomes(`i.value`, `"a!글😀\nabc de"`)
	w.Key("left")
	w.step()
	w.becomes(`i.value.length - i.selectionStart`, `1`)
	if runtime.GOOS == "darwin" {
		for _, c := range []struct{ chord, want string }{
			{"alt+left", `[10,10]`}, {"meta+left", `[6,6]`}, {"meta+shift+right", `[6,12]`}, {"up", `[5,5]`}, {"ctrl+a", `[0,0]`}, {"ctrl+e", `[5,5]`}, {"meta+a", `[0,12]`},
		} {
			w.Key(c.chord)
			w.step()
			w.becomes(`[i.selectionStart, i.selectionEnd]`, c.want)
		}
		w.Key("backspace")
		w.Key("meta+z")
		w.step()
		w.becomes(`i.value.length`, `12`)
	}
}

// macOS's Korean input method replaces what it typed instead of composing.
// This is what it was seen to do.
func TestTypingKoreanOnMacOS(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip()
	}
	w := open(t, `<body style="margin:0">text<textarea id=i style="position:absolute;left:50px;top:40px;width:200px;height:60px"></textarea>
<script>window.ended=[];i.addEventListener("compositionend",e=>ended.push(e.data))</script>`)
	w.click(20+60, 30+50)
	w.until("the input method on", func() bool { return w.im.on > 0 })
	before := func(want string) {
		t.Helper()
		if _, got, _ := w.im.h.Session(); got != want {
			t.Fatalf("the input method is told of %q, not %q", got, want)
		}
	}
	w.im.h.Commit("ㅎ")
	w.im.h.Replace("", "하", "")
	w.im.h.Replace("", "한", "")
	before("한")
	w.becomes(`i.value + ended.length`, `"한0"`)
	w.im.h.Replace("", "하", "") // 한 and ㅏ
	w.im.h.Commit("나")
	before("하나")
	w.im.h.Replace("하", "난", "")
	w.im.h.Commit(" ")
	w.becomes(`i.value + ended.join()`, `"하난 하,난"`)
	w.im.h.Commit("글")
	w.im.h.Replace("하난 ", "그", "") // a backspace of its own
	w.im.h.Replace("하난 ", "", "")
	w.becomes(`i.value`, `"하난 "`)
	w.im.h.Commit("글")
	w.Key("left") // which is not typing
	w.step()
	before("")
	w.im.h.Commit("e")
	w.im.h.Replace("", "é", "")
	w.becomes(`i.value`, `"하난 é글"`)
}

func TestAContextMenu(t *testing.T) {
	w := open(t, `<body style="margin:0">text<style>body>*{position:absolute;left:50px;width:200px;height:40px}</style>
		<a href="https://example.com/link" style="top:40px">link</a><input id=i value="some words" style="top:100px">`)
	pick := func(x, y float64, label string) {
		t.Helper()
		w.Move(ggui.Pt(x, y))
		w.step()
		for _, up := range []bool{false, true} { // a probe has only a left button
			if err := w.view.MouseButton(ggcef.MouseEvent{X: int(x) - 20, Y: int(y) - 30}, ggcef.ButtonRight, up, 1); err != nil {
				t.Fatal(err)
			}
		}
		var item ggui.Found
		w.until(label+" in the menu", func() (ok bool) { item, ok = w.Find(label); return ok })
		w.click(item.Rect.Center().X, item.Rect.Center().Y)
		w.until("the menu closed", func() bool { _, open := w.Find(label); return !open })
	}
	pick(20+60, 30+50, "Copy Link")
	if got := w.Window().Clipboard().Read(); got != "https://example.com/link" {
		t.Errorf("copied %q", got)
	}
	w.click(20+60, 30+110)
	w.becomes(`document.activeElement.id`, `"i"`)
	pick(20+60, 30+110, "Select All")
	w.becomes(`[i.selectionStart, i.selectionEnd]`, `[0,10]`)
	w.until("the input method on", func() bool { return w.im.on > 0 })
	w.im.h.Commit("new") // the keys are the page's again
	w.becomes(`i.value`, `"new"`)
	w.Key("backspace")
	w.becomes(`i.value`, `"ne"`)
}

func TestFilesAreAskedForAndSaved(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.png"), filepath.Join(dir, "out.txt")
	if err := os.WriteFile(in, []byte("picture"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := open(t, `<body style="margin:0">text<style>body>*{position:absolute;left:50px;width:200px;height:40px}</style>
		<input id=f type=file accept=".png" style="top:40px"><a href="data:text/plain,saved" download="page.txt" style="top:100px">save</a>`)
	ask := &platform.StubFilePicker{Paths: []string{in}}
	w.Window().SetDialogs(ask)
	w.click(20+60, 30+50)
	w.becomes(`f.files[0]?.name`, `"in.png"`)
	if len(ask.Asked) != 1 || len(ask.Asked[0].Filters) != 1 || !slices.Equal(ask.Asked[0].Filters[0].Extensions, []string{"png"}) {
		t.Errorf("asked with %+v", ask.Asked)
	}
	ask = &platform.StubFilePicker{Paths: []string{out}}
	w.Window().SetDialogs(ask)
	w.click(20+60, 30+110)
	w.until("a file saved", func() bool { b, _ := os.ReadFile(out); return string(b) == "saved" })
	if len(ask.Asked) != 1 || ask.Asked[0].FileName != "page.txt" {
		t.Errorf("asked with %+v", ask.Asked)
	}
}

func TestASelectOpensOverThePage(t *testing.T) {
	w := open(t, `<body style="margin:0;background:white">text<select id=s style="position:absolute;left:50px;top:40px;width:120px;height:30px;font-size:16px"><option>one<option style="background:blue">two</select>`)
	w.click(20+100, 30+55)
	var at image.Point
	w.until("the list", func() bool {
		for y := 30 + 72; w.last != nil && y < 30+160; y++ {
			if w.last.RGBAAt(20+150, y) == blue {
				at = image.Pt(20+150, y+4)
				return true
			}
		}
		return false
	})
	w.click(float64(at.X), float64(at.Y))
	w.becomes(`s.value`, `"two"`)
	w.shows(at.X, at.Y, white)
}

func TestAViewThatFitsItsPage(t *testing.T) {
	w := open(t, "text")
	v, err := New(w.ctx, w.p.Default, ggcef.ViewOptions{
		URL: `data:text/html,<!doctype html><body style="margin:0"><div style="width:200px;height:120px">`,
		Fit: &ggcef.Fit{MinWidth: 25, MinHeight: 25, MaxWidth: 300, MaxHeight: 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	page := v.Widget()
	var size ggui.Size
	probe := ggui.NewWindowProbe(func() ggui.Widget {
		return ggui.Custom(func(m *ggui.Mount) *measured { return &measured{page: m.Slot(page), size: &size} })
	}, ggui.Sz(600, 500))
	defer probe.Close()
	fits := func(want ggui.Size) {
		t.Helper()
		w.until(fmt.Sprintf("of the size %v", want), func() bool {
			probe.Step(8 * time.Millisecond)
			var inside [2]float64
			err := v.Eval(w.ctx, `[innerWidth, innerHeight]`, &inside)
			return err == nil && size == want && inside == [2]float64{want.W, want.H}
		})
	}
	fits(ggui.Sz(200, 120))
	if err := v.Eval(w.ctx, `void (document.querySelector("div").style.height = "1000px")`, nil); err != nil {
		t.Fatal(err)
	}
	w.until("as high as it may be", func() bool { probe.Step(8 * time.Millisecond); return size.H == 200 })
}

// measured tells how large the page wants to be.
type measured struct {
	page ggui.ChildSlot
	size *ggui.Size
}

func (f *measured) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	*f.size = lc.Measure(f.page, ggui.Constraints{MaxW: c.MaxW, MaxH: c.MaxH})
	lc.Place(f.page, ggui.Pt(0, 0))
	return c.Max()
}

func (f *measured) Paint(pc *ggui.Paint) { pc.Child(f.page) }

// Extensions have items in the page's menu, and take their keys before the page does.
func TestMenusAndKeysOfExtensions(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("..", "testdata", "ext-menu"))
	if err != nil {
		t.Fatal(err)
	}
	w := openWith(t, ggcef.Handler{}, `<title>one</title><body style="margin:0"><input id=i style="width:200px;height:40px"><p>text<script>var seen = [];
		addEventListener("keydown", e => seen.push(e.code))</script>`, dir)
	notes := make(chan string, 8)
	x, err := w.p.Default.StartExtensions(w.ctx, ggcef.ExtensionHandler{Notify: func(n *ggcef.Notification) { notes <- n.Message }})
	if err != nil {
		t.Fatal(err)
	}
	if err := x.SetTabs(w.ctx, ggcef.Tabs{Views: []*ggcef.View{w.view.View}, Active: w.view.View}); err != nil {
		t.Fatal(err)
	}
	told := func(want string) {
		t.Helper()
		w.until(want, func() bool {
			select {
			case got := <-notes:
				if got != want {
					t.Fatalf("the extension saw %s, not %s", got, want)
				}
				return true
			default:
				return false
			}
		})
	}
	told("installed") // it has its menu by now
	w.Move(ggui.Pt(60, 200))
	w.step()
	for _, up := range []bool{false, true} {
		if err := w.view.MouseButton(ggcef.MouseEvent{X: 40, Y: 170}, ggcef.ButtonRight, up, 1); err != nil {
			t.Fatal(err)
		}
	}
	for _, label := range []string{"ggcef menu", "Page & more"} {
		var item ggui.Found
		w.until(label+" in the menu", func() (ok bool) { item, ok = w.Find(label); return ok })
		w.click(item.Rect.Center().X, item.Rect.Center().Y)
	}
	told("page on one")

	w.click(60, 50)
	w.becomes(`document.activeElement.id`, `"i"`)
	mod := ggui.Mods{Shift: true, Ctrl: runtime.GOOS != "darwin", Meta: runtime.GOOS == "darwin"}
	for range 3 { // held
		w.view.node.HandleKey(ggui.KeyEvent{Kind: ggui.KeyPress, Key: ggui.KeyY, Mods: mod})
	}
	told("go on one")
	w.view.node.HandleKey(ggui.KeyEvent{Kind: ggui.KeyPress, Key: ggui.KeyU, Mods: ggui.Mods{Alt: true, Shift: true}})
	w.view.node.HandleKey(ggui.KeyEvent{Kind: ggui.KeyText, Text: "¨"})
	w.view.node.HandleKeyRelease(ggui.KeyEvent{Kind: ggui.KeyRelease, Key: ggui.KeyU})
	told("click on one")
	w.view.node.HandleKey(ggui.KeyEvent{Kind: ggui.KeyPress, Key: ggui.KeyY})
	w.view.node.HandleKeyRelease(ggui.KeyEvent{Kind: ggui.KeyRelease, Key: ggui.KeyY})
	w.becomes(`[seen.join(), i.value.includes("¨")]`, `["KeyY",false]`)
	if len(notes) > 0 {
		t.Errorf("more came of it: %s", <-notes)
	}
}
