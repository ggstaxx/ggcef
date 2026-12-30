package webview

import (
	"image"
	"math"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"
)

// node is the widget mounted. All of it is the UI goroutine's.
type node struct {
	v           *View
	host        ggui.Host // the window, if any
	page, popup ggui.ChildSlot
	rect        ggui.Rect

	menu      *ui.ContextMenuWidget
	menuSlot  ggui.ChildSlot
	menuItems []ggui.MenuItem // what the menu is opened with
	inMenu    bool            // the menu has the focus in place of the page, which is not told

	prompt  *prompt // what the window shows over the page
	overlay ggui.OverlayHandle

	at      ggui.Point // the pointer, in the view
	inside  bool
	buttons ggcef.Modifiers // held
	click   struct {
		button ggui.MouseButton
		at     ggui.Point
		time   time.Time
		count  int
	}
	wheel ggui.Point // less than a pixel, not sent yet

	focused   bool
	ime       ggui.IME
	composing bool                      // the page shows a composition
	before    string                    // what was typed since the caret last moved otherwise, which is before it
	held      map[string]ggcef.KeyEvent // keys the page knows to be down, by code
	shortcut  shortcut                  // the last that an extension took
	untyped   *ggcef.KeyEvent           // the key that went down last, if its text is yet to come
}

// shortcut is a key that ran a command of an extension, which the page is not told of.
type shortcut struct {
	code string    // until the key is let go of, or another goes down
	last time.Time // it went down, or repeated
}

func newNode(m *ggui.Mount, v *View) *node {
	n := &node{
		v: v, host: ggui.CurrentHost(), page: m.Slot(ggui.TextureView(v.page)), popup: m.Slot(ggui.TextureView(v.popup)),
		held: map[string]ggcef.KeyEvent{},
	}
	n.ime = ggui.NewIME(ggui.IMEHandler{
		// Of the page's text only what was typed is known here.
		Session:     func() (image.Rectangle, string, string) { return n.caret(), n.before, "" },
		Composition: n.compose,
		Commit:      n.commit,
		Replace:     n.replace,
		End:         func() {},
	})
	n.menu = ui.NativeContextMenuAt(widget.Column(), func(ggui.Point) []ggui.MenuItem { return n.menuItems })
	n.menuSlot = m.Slot(n.menu)
	v.mu.Lock()
	v.node, v.port = n, m.Port()
	v.mu.Unlock()
	v.changed()
	m.OnCleanup(func() {
		v.mu.Lock()
		if v.node == n {
			v.node = nil
		}
		v.mu.Unlock()
		n.hidePrompt()
		n.blur()
	})
	return n
}

func (n *node) Layout(lc *ggui.Layout, c ggui.Constraints) ggui.Size {
	if fits := lc.Get(n.v.size); fits != (ggui.Size{}) {
		c = ggui.Tight(c.Constrain(fits))
	}
	size := lc.Measure(n.page, c)
	lc.Place(n.page, ggui.Pt(0, 0))
	if r := lc.Get(n.v.popupAt); !r.Empty() {
		lc.Measure(n.popup, ggui.Tight(r.Size))
		lc.Place(n.popup, r.Origin)
	}
	if lc.Get(n.v.menuOn) {
		lc.Measure(n.menuSlot, ggui.Tight(ggui.Size{}))
		lc.Place(n.menuSlot, ggui.Pt(0, 0))
	}
	return size
}

func (n *node) Paint(pc *ggui.Paint) {
	n.rect = pc.Rect()
	c := pc.Canvas()
	c.HitPointer(n.rect, n)
	c.HitKey(n.rect, n)
	c.HitCursor(n.rect, pc.Get(n.v.cursor))
	pc.Child(n.page)
	if !pc.Get(n.v.popupAt).Empty() {
		pc.Child(n.popup)
	}
	if pc.Get(n.v.menuOn) {
		pc.Child(n.menuSlot)
	}
}

// showMenu opens the menu where the page was asked for it.
func (n *node) showMenu(u ggui.UI, m *ggcef.ContextMenu, items []ggui.MenuItem) {
	n.menuItems = items
	closed := func(u ggui.UI) {
		u.Set(n.v.menuOn, false)
		_ = m.Cancel() // unless an item has answered
		if n.inMenu && n.focused {
			ggui.RequestFocus(n)
		}
		n.inMenu = false
	}
	n.inMenu = true
	port := n.v.port
	// An item runs as the menu closes, before or after.
	n.menu.Popup().OnClose(func() { port.Post(closed) })
	u.Set(n.v.menuOn, true)
	n.menu.HandlePointer(ggui.PointerEvent{
		Kind: ggui.PointerDown, Button: ggui.MouseButtonRight,
		Pos: n.rect.Origin.Add(ggui.Pt(float64(m.X), float64(m.Y))),
	})
	if !n.menu.Popup().IsOpen() { // a native one is over by now
		closed(u)
	}
}

// ---- pointer ----

func (n *node) mouse(m ggui.Mods) ggcef.MouseEvent {
	return ggcef.MouseEvent{
		X: int(math.Floor(n.at.X)), Y: int(math.Floor(n.at.Y)),
		Modifiers: modifiers(m) | n.buttons,
	}
}

// CaptureDrag keeps a selection in the page from dragging what it is in.
func (n *node) CaptureDrag() bool { return true }

func (n *node) HandlePointer(ev ggui.PointerEvent) bool {
	was := n.mouse(ggui.Mods{})
	n.at = ggui.Pt(ev.Pos.X-n.rect.Origin.X, ev.Pos.Y-n.rect.Origin.Y)
	switch ev.Kind {
	case ggui.PointerExit:
		n.inside = false
		_ = n.v.MouseLeave(was)
	case ggui.PointerEnter, ggui.PointerMove, ggui.PointerDrag:
		// They come with every frame, moved or not.
		if now := n.mouse(ev.Mods); !n.inside || now.X != was.X || now.Y != was.Y {
			_ = n.v.MouseMove(now)
		}
		n.inside = true
	case ggui.PointerDown:
		b, held := button(ev.Button)
		n.settle() // where it was, not where the click puts the caret
		n.focus()  // before the click, or the page shows no caret for it
		c := &n.click
		if now := time.Now(); ev.Button == c.button && now.Sub(c.time) < 500*time.Millisecond &&
			math.Hypot(n.at.X-c.at.X, n.at.Y-c.at.Y) < 5 {
			c.count, c.time = c.count%3+1, now
		} else {
			c.count, c.time, c.at, c.button = 1, now, n.at, ev.Button
		}
		n.buttons |= held
		_ = n.v.MouseButton(n.mouse(ev.Mods), b, false, c.count)
	case ggui.PointerUp:
		b, held := button(ev.Button)
		n.buttons &^= held
		_ = n.v.MouseButton(n.mouse(ev.Mods), b, true, max(n.click.count, 1))
	case ggui.PointerScroll:
		by := ev.ScrollBy()
		n.wheel = n.wheel.Add(by)
		dx, dy := math.Trunc(n.wheel.X), math.Trunc(n.wheel.Y)
		n.wheel = ggui.Pt(n.wheel.X-dx, n.wheel.Y-dy)
		if dx != 0 || dy != 0 {
			e := n.mouse(ev.Mods)
			if ev.ScrollPixels {
				e.Modifiers |= ggcef.ModPrecise
			}
			_ = n.v.MouseWheel(e, int(dx), int(dy))
		}
	}
	return true
}

func button(b ggui.MouseButton) (ggcef.Button, ggcef.Modifiers) {
	switch b {
	case ggui.MouseButtonRight:
		return ggcef.ButtonRight, ggcef.ModRightButton
	case ggui.MouseButtonMiddle:
		return ggcef.ButtonMiddle, ggcef.ModMiddleButton
	}
	return ggcef.ButtonLeft, ggcef.ModLeftButton
}

func modifiers(m ggui.Mods) (r ggcef.Modifiers) {
	for _, x := range []struct {
		held bool
		mod  ggcef.Modifiers
	}{{m.Shift, ggcef.ModShift}, {m.Ctrl, ggcef.ModControl}, {m.Alt, ggcef.ModAlt}, {m.Meta, ggcef.ModCommand}} {
		if x.held {
			r |= x.mod
		}
	}
	return r
}

// ---- keys ----

func (n *node) focus() {
	if !n.focused {
		n.focused = true
		_ = n.v.SetFocus(true)
	}
}

func (n *node) blur() {
	if !n.focused {
		return
	}
	n.settle()
	n.releaseKeys()
	n.focused = false
	_ = n.v.SetFocus(false)
}

// releaseKeys tells the page that the keys held are up, of which nobody else will.
func (n *node) releaseKeys() {
	for _, e := range n.held {
		n.up(e)
	}
}

// ClaimsChord keeps from the application what a text field of its own would.
func (n *node) ClaimsChord(ev ggui.KeyEvent) bool {
	if ev.Key == ggui.KeyTab {
		return !ev.Mods.Ctrl && !ev.Mods.Meta && !ev.Mods.Alt
	}
	return editsText(ev.Key, ev.Mods)
}

// ConsumesKey is asked after the page was given the key: it may have used it.
func (n *node) ConsumesKey(ggui.KeyEvent) bool { return true }

func (n *node) HandleKey(ev ggui.KeyEvent) {
	switch ev.Kind {
	case ggui.KeyFocus:
		n.focus()
	case ggui.KeyBlur:
		if !n.inMenu {
			n.blur()
		}
	case ggui.KeyPress:
		k, ok := keys[ev.Key]
		if !ok {
			return
		}
		if n.runShortcut(k, ev.Mods) {
			return
		}
		e := ggcef.KeyEvent{
			Modifiers: modifiers(ev.Mods), Code: k.code, WindowsKeyCode: k.vk,
			Key: k.name(ev.Mods.Shift), Commands: editCommands(ev.Key, ev.Mods),
		}
		if !modifierKey(k) {
			n.settle() // it may move the caret, or delete
		}
		n.down(e)
		n.untyped = nil
		if k.vk == 0x0d {
			n.char(e, "\r")
		} else if k.types() && !ev.Mods.Ctrl && !ev.Mods.Meta {
			n.untyped = &e
		}
	case ggui.KeyText:
		if n.shortcut.code != "" {
			return // what Option types on macOS
		}
		if editable, _ := n.v.textField(); editable {
			n.ime.Typed(ev.Text)
		} else {
			n.typed(ev.Text)
		}
	}
}

// runShortcut is whether the key is an extension's. It is once for a key that is held.
func (n *node) runShortcut(k key, m ggui.Mods) bool {
	const repeats = 700 * time.Millisecond // macOS may not tell of the release in between
	now := time.Now()
	if n.shortcut.code == k.code && now.Sub(n.shortcut.last) < repeats {
		n.shortcut.last = now
		return true
	}
	n.shortcut = shortcut{}
	if !n.v.RunShortcut(ggcef.Shortcut{Ctrl: m.Ctrl, Alt: m.Alt, Shift: m.Shift, Meta: m.Meta, Key: k.extensionName()}) {
		return false
	}
	n.shortcut = shortcut{k.code, now}
	n.untyped = nil
	return true
}

func (n *node) HandleKeyRelease(ev ggui.KeyEvent) {
	k, ok := keys[ev.Key]
	if !ok {
		return
	}
	if k.code == n.shortcut.code {
		n.shortcut = shortcut{}
	}
	if e, ok := n.held[k.code]; ok {
		e.Modifiers = modifiers(ev.Mods)
		n.up(e)
	}
	if ev.Key == ggui.KeyMetaLeft || ev.Key == ggui.KeyMetaRight {
		n.releaseKeys() // macOS tells of no key let go of while Command is held
	}
}

func (n *node) down(e ggcef.KeyEvent) {
	e.Type = ggcef.KeyDown
	_, e.Repeat = n.held[e.Code]
	n.held[e.Code] = e
	_ = n.v.Key(e)
}

func (n *node) up(e ggcef.KeyEvent) {
	delete(n.held, e.Code)
	e.Type, e.Repeat, e.Commands = ggcef.KeyUp, false, nil
	_ = n.v.Key(e)
}

// char gives the text that the key e typed.
func (n *node) char(e ggcef.KeyEvent, text string) {
	e.Type, e.Text, e.Commands = ggcef.KeyChar, text, nil
	_ = n.v.Key(e)
}

// typed gives the page text that was typed, not composed. A page is to see
// the key of a character before the character, but an input method that is on
// keeps that from us (on macOS it does so for every one): it is made up from
// the character then.
func (n *node) typed(text string) {
	r, size := utf8.DecodeRuneInString(text)
	if size != len(text) || r < ' ' || r == 0x7f {
		if text != "" {
			_ = n.v.CommitText(text)
		}
		return
	}
	e := ggcef.KeyEvent{}
	if n.untyped != nil {
		e = *n.untyped
	} else if k, shift, ok := keyOf(r); ok {
		e.Code, e.WindowsKeyCode = k.code, k.vk
		if shift {
			e.Modifiers = ggcef.ModShift
		}
	}
	e.Key = text
	if n.untyped == nil {
		if e.Code != "" {
			n.down(e)
		} else { // no key of a US keyboard: nothing will tell of its release
			e.Type = ggcef.KeyDown
			_ = n.v.Key(e)
		}
	}
	n.untyped = nil
	n.char(e, text)
}

// ---- input method ----

// HandleTick runs the input method while a text field of the page has the
// focus. Without one the keys are the page's own, whatever language is on.
func (n *node) HandleTick() bool {
	n.untyped = nil // of an earlier frame: it typed nothing
	if editable, _ := n.v.textField(); !editable || !n.focused {
		n.settle()
		return false
	}
	took, _ := n.ime.Update(n.caret())
	return took
}

// caret is where the input method is to show its candidates.
func (n *node) caret() image.Rectangle {
	_, r := n.v.textField()
	x, y := int(n.rect.Origin.X)+r.X, int(n.rect.Origin.Y)+r.Y
	return image.Rect(x, y, x+max(r.Width, 1), y+max(r.Height, 16))
}

// settle ends what is being composed, as it is, before something else than
// typing happens to the text.
func (n *node) settle() {
	if n.before == "" && !n.composing {
		return
	}
	n.ime.Confirm() // may commit
	n.finish()
	n.before = ""
	n.ime.Rebase("", "")
}

// finish has the page keep the composition it shows.
func (n *node) finish() {
	if n.composing {
		n.composing = false
		_ = n.v.FinishComposition()
	}
}

func (n *node) compose(text string, caret int) {
	if text == "" {
		if n.composing {
			n.composing = false
			_ = n.v.CancelComposition()
		}
		return
	}
	n.composing = true
	units := 0
	for _, r := range text[:min(caret, len(text))] {
		units++
		if r > 0xffff {
			units++
		}
	}
	_ = n.v.SetComposition(text, units)
}

func (n *node) commit(text string) {
	if n.shortcut.code != "" {
		return
	}
	switch {
	case openHangul(n.before) && n.composing:
		n.finish()
		n.insert(text)
	case n.composing:
		n.composing = false
		_ = n.v.CommitText(text)
	default:
		n.insert(text)
	}
	n.before += text
}

// insert gives the page text at the caret. macOS's Korean input method does
// not compose: it types a letter and then replaces it, as in ㅎ, 하, 한. The
// page is shown a composition of the last one all the same, for it can not be
// told to replace what it has.
func (n *node) insert(text string) {
	if !openHangul(text) {
		n.typed(text)
		return
	}
	_, size := utf8.DecodeLastRuneInString(text)
	if done := text[:len(text)-size]; done != "" {
		_ = n.v.CommitText(done)
	}
	n.compose(text[len(text)-size:], size)
}

// replace puts text in place of the end of what was typed.
func (n *node) replace(before, text, _ string) {
	gone := utf8.RuneCountInString(strings.TrimPrefix(n.before, before))
	if n.composing && gone > 0 {
		gone--
		if text == "" || !openHangul(text) {
			n.compose("", 0)
		}
	}
	for range gone { // an accent chosen for a letter, or a correction
		_ = n.v.Key(ggcef.KeyEvent{Type: ggcef.KeyDown, Key: "Backspace", Code: "Backspace", WindowsKeyCode: 8})
		_ = n.v.Key(ggcef.KeyEvent{Type: ggcef.KeyUp, Key: "Backspace", Code: "Backspace", WindowsKeyCode: 8})
	}
	if text != "" {
		n.insert(text)
	}
	n.before = before + text
}

// openHangul reports whether text ends in a letter or syllable that macOS's
// Korean input method may yet replace.
func openHangul(text string) bool {
	r, _ := utf8.DecodeLastRuneInString(text)
	return runtime.GOOS == "darwin" && (r >= 0x3131 && r <= 0x318e || r >= 0xac00 && r <= 0xd7a3)
}
