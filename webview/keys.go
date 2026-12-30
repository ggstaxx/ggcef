package webview

import (
	"runtime"
	"strings"

	"github.com/ironpark/ggui"
)

// key is a key as a page knows it: KeyboardEvent's code, keyCode and key. For
// one that types, plain and shift are what a US layout has on it.
type key struct {
	code         string
	vk           int
	plain, shift string
}

func (k key) types() bool { return len(k.plain) == 1 }

// extensionName is what the shortcuts of extensions call the key, or empty.
func (k key) extensionName() string {
	for _, prefix := range []string{"Key", "Digit", "Arrow"} {
		if name, ok := strings.CutPrefix(k.code, prefix); ok {
			return name
		}
	}
	switch k.code {
	case "Comma", "Period", "Home", "End", "PageUp", "PageDown", "Space", "Insert", "Delete":
		return k.code
	}
	if k.vk >= 0x70 && k.vk <= 0x7b { // F1 to F12
		return k.code
	}
	return ""
}

func modifierKey(k key) bool { return k.vk >= 0x10 && k.vk <= 0x12 || k.vk == 0x5b || k.vk == 0x5c }

func (k key) name(shift bool) string {
	if shift && k.shift != "" {
		return k.shift
	}
	return k.plain
}

var keys = func() map[ggui.KeyboardKey]key {
	named := func(code string, vk int) key { return key{code, vk, code, ""} }
	m := map[ggui.KeyboardKey]key{
		ggui.KeyBackspace: named("Backspace", 0x08), ggui.KeyTab: named("Tab", 0x09), ggui.KeyEnter: named("Enter", 0x0d),
		ggui.KeyPause: named("Pause", 0x13), ggui.KeyCapsLock: named("CapsLock", 0x14), ggui.KeyEscape: named("Escape", 0x1b),
		ggui.KeyPageUp: named("PageUp", 0x21), ggui.KeyPageDown: named("PageDown", 0x22), ggui.KeyEnd: named("End", 0x23), ggui.KeyHome: named("Home", 0x24),
		ggui.KeyArrowLeft: named("ArrowLeft", 0x25), ggui.KeyArrowUp: named("ArrowUp", 0x26),
		ggui.KeyArrowRight: named("ArrowRight", 0x27), ggui.KeyArrowDown: named("ArrowDown", 0x28),
		ggui.KeyPrintScreen: named("PrintScreen", 0x2c), ggui.KeyInsert: named("Insert", 0x2d), ggui.KeyDelete: named("Delete", 0x2e),
		ggui.KeyContextMenu: named("ContextMenu", 0x5d), ggui.KeyNumLock: named("NumLock", 0x90), ggui.KeyScrollLock: named("ScrollLock", 0x91),

		ggui.KeyShiftLeft: {"ShiftLeft", 0x10, "Shift", ""}, ggui.KeyShiftRight: {"ShiftRight", 0x10, "Shift", ""},
		ggui.KeyControlLeft: {"ControlLeft", 0x11, "Control", ""}, ggui.KeyControlRight: {"ControlRight", 0x11, "Control", ""},
		ggui.KeyAltLeft: {"AltLeft", 0x12, "Alt", ""}, ggui.KeyAltRight: {"AltRight", 0x12, "Alt", ""},
		ggui.KeyMetaLeft: {"MetaLeft", 0x5b, "Meta", ""}, ggui.KeyMetaRight: {"MetaRight", 0x5c, "Meta", ""},

		ggui.KeySpace: {"Space", 0x20, " ", ""}, ggui.KeySemicolon: {"Semicolon", 0xba, ";", ":"}, ggui.KeyEqual: {"Equal", 0xbb, "=", "+"},
		ggui.KeyComma: {"Comma", 0xbc, ",", "<"}, ggui.KeyMinus: {"Minus", 0xbd, "-", "_"}, ggui.KeyPeriod: {"Period", 0xbe, ".", ">"},
		ggui.KeySlash: {"Slash", 0xbf, "/", "?"}, ggui.KeyBackquote: {"Backquote", 0xc0, "`", "~"},
		ggui.KeyBracketLeft: {"BracketLeft", 0xdb, "[", "{"}, ggui.KeyBackslash: {"Backslash", 0xdc, `\`, "|"},
		ggui.KeyBracketRight: {"BracketRight", 0xdd, "]", "}"}, ggui.KeyQuote: {"Quote", 0xde, "'", `"`},
		ggui.KeyIntlBackslash: {"IntlBackslash", 0xe2, "<", ">"},

		ggui.KeyNumpadMultiply: {"NumpadMultiply", 0x6a, "*", ""}, ggui.KeyNumpadAdd: {"NumpadAdd", 0x6b, "+", ""},
		ggui.KeyNumpadSubtract: {"NumpadSubtract", 0x6d, "-", ""}, ggui.KeyNumpadDecimal: {"NumpadDecimal", 0x6e, ".", ""},
		ggui.KeyNumpadDivide: {"NumpadDivide", 0x6f, "/", ""}, ggui.KeyNumpadEqual: {"NumpadEqual", 0xbb, "=", ""},
		ggui.KeyNumpadEnter: {"NumpadEnter", 0x0d, "Enter", ""},
	}
	for i, k := range []ggui.KeyboardKey{
		ggui.KeyA, ggui.KeyB, ggui.KeyC, ggui.KeyD, ggui.KeyE, ggui.KeyF, ggui.KeyG, ggui.KeyH, ggui.KeyI,
		ggui.KeyJ, ggui.KeyK, ggui.KeyL, ggui.KeyM, ggui.KeyN, ggui.KeyO, ggui.KeyP, ggui.KeyQ, ggui.KeyR,
		ggui.KeyS, ggui.KeyT, ggui.KeyU, ggui.KeyV, ggui.KeyW, ggui.KeyX, ggui.KeyY, ggui.KeyZ,
	} {
		upper := string(rune('A' + i))
		m[k] = key{"Key" + upper, 'A' + i, strings.ToLower(upper), upper}
	}
	for i, k := range []ggui.KeyboardKey{
		ggui.KeyDigit0, ggui.KeyDigit1, ggui.KeyDigit2, ggui.KeyDigit3, ggui.KeyDigit4,
		ggui.KeyDigit5, ggui.KeyDigit6, ggui.KeyDigit7, ggui.KeyDigit8, ggui.KeyDigit9,
	} {
		digit := string(rune('0' + i))
		m[k] = key{"Digit" + digit, '0' + i, digit, ")!@#$%^&*("[i : i+1]}
	}
	for i, k := range []ggui.KeyboardKey{
		ggui.KeyNumpad0, ggui.KeyNumpad1, ggui.KeyNumpad2, ggui.KeyNumpad3, ggui.KeyNumpad4,
		ggui.KeyNumpad5, ggui.KeyNumpad6, ggui.KeyNumpad7, ggui.KeyNumpad8, ggui.KeyNumpad9,
	} {
		digit := string(rune('0' + i))
		m[k] = key{"Numpad" + digit, 0x60 + i, digit, ""}
	}
	for i, k := range []ggui.KeyboardKey{
		ggui.KeyF1, ggui.KeyF2, ggui.KeyF3, ggui.KeyF4, ggui.KeyF5, ggui.KeyF6, ggui.KeyF7, ggui.KeyF8,
		ggui.KeyF9, ggui.KeyF10, ggui.KeyF11, ggui.KeyF12, ggui.KeyF13, ggui.KeyF14, ggui.KeyF15, ggui.KeyF16,
		ggui.KeyF17, ggui.KeyF18, ggui.KeyF19, ggui.KeyF20, ggui.KeyF21, ggui.KeyF22, ggui.KeyF23, ggui.KeyF24,
	} {
		m[k] = named("F"+itoa(i+1), 0x70+i)
	}
	return m
}()

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}

// typing is the keys outside the numeric pad by what they type.
var typing = func() map[string]key {
	m := map[string]key{}
	for _, k := range keys {
		if !k.types() || strings.HasPrefix(k.code, "Numpad") || k.code == "IntlBackslash" {
			continue
		}
		m[k.plain] = k
		if k.shift != "" {
			m[k.shift] = k
		}
	}
	return m
}()

// keyOf finds the key of a US keyboard that types r, and whether with Shift.
func keyOf(r rune) (k key, shift, ok bool) {
	k, ok = typing[string(r)]
	return k, ok && k.plain != string(r), ok
}

type chord struct {
	key  ggui.KeyboardKey
	mods ggui.Mods
}

// cocoa is what macOS makes of keys in a text field. Chromium leaves that to
// Cocoa, which an off-screen page has none of. Shift extends the selection
// with those that move.
var cocoa = func() map[chord][]string {
	meta, alt, ctrl := ggui.Mods{Meta: true}, ggui.Mods{Alt: true}, ggui.Mods{Ctrl: true}
	m := map[chord][]string{
		{ggui.KeyA, meta}: {"selectAll"}, {ggui.KeyC, meta}: {"copy"}, {ggui.KeyX, meta}: {"cut"}, {ggui.KeyV, meta}: {"paste"},
		{ggui.KeyZ, meta}: {"undo"}, {ggui.KeyZ, ggui.Mods{Meta: true, Shift: true}}: {"redo"},
		{ggui.KeyV, ggui.Mods{Meta: true, Shift: true, Alt: true}}: {"pasteAndMatchStyle"},

		{ggui.KeyBackspace, meta}: {"deleteToBeginningOfLine"}, {ggui.KeyBackspace, alt}: {"deleteWordBackward"},
		{ggui.KeyDelete, alt}: {"deleteWordForward"}, {ggui.KeyK, ctrl}: {"deleteToEndOfParagraph"},
		{ggui.KeyD, ctrl}: {"deleteForward"}, {ggui.KeyH, ctrl}: {"deleteBackward"},
	}
	for c, move := range map[chord]string{
		{ggui.KeyArrowLeft, ggui.Mods{}}: "moveLeft", {ggui.KeyArrowRight, ggui.Mods{}}: "moveRight",
		{ggui.KeyArrowUp, ggui.Mods{}}: "moveUp", {ggui.KeyArrowDown, ggui.Mods{}}: "moveDown",
		{ggui.KeyArrowLeft, meta}: "moveToBeginningOfLine", {ggui.KeyArrowRight, meta}: "moveToEndOfLine",
		{ggui.KeyArrowUp, meta}: "moveToBeginningOfDocument", {ggui.KeyArrowDown, meta}: "moveToEndOfDocument",
		{ggui.KeyArrowLeft, alt}: "moveWordLeft", {ggui.KeyArrowRight, alt}: "moveWordRight",
		{ggui.KeyArrowUp, alt}: "moveParagraphBackward", {ggui.KeyArrowDown, alt}: "moveParagraphForward",
		{ggui.KeyA, ctrl}: "moveToBeginningOfParagraph", {ggui.KeyE, ctrl}: "moveToEndOfParagraph",
		{ggui.KeyF, ctrl}: "moveForward", {ggui.KeyB, ctrl}: "moveBackward", {ggui.KeyN, ctrl}: "moveDown", {ggui.KeyP, ctrl}: "moveUp",
	} {
		m[c] = []string{move}
		c.mods.Shift = true
		m[c] = []string{move + "AndModifySelection"}
	}
	return m
}()

// editCommands are the editing commands a key stands for that Chromium does
// not know of by itself.
func editCommands(k ggui.KeyboardKey, m ggui.Mods) []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return cocoa[chord{k, m}]
}

// editsText reports whether a text field takes the chord ahead of the
// application's shortcuts.
func editsText(k ggui.KeyboardKey, m ggui.Mods) bool {
	if runtime.GOOS == "darwin" {
		return editCommands(k, m) != nil
	}
	if !m.Ctrl || m.Alt || m.Meta {
		return false
	}
	switch k {
	case ggui.KeyA, ggui.KeyC, ggui.KeyV, ggui.KeyX, ggui.KeyY, ggui.KeyZ:
		return true
	}
	return false
}
