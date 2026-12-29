package ggcef

import (
	"testing"
)

// What a widget around a view needs to hear and send to be typed in.
func TestInputIsReportedAndEdits(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	active, bounds := make(chan bool, 100), make(chan Rect, 100)
	v, err := p.Default.NewView(ctx, ViewOptions{
		URL: serve(t, `<body style="margin:0;height:3000px">text<input id=i style="position:absolute;left:30px;top:20px;width:300px;height:30px">
<script>window.keys=[];for (const t of ["keydown","keypress","keyup"]) addEventListener(t, e => keys.push([t,e.code,e.key,e.keyCode,e.repeat,e.isTrusted].join()));
window.menus=0;addEventListener("contextmenu",()=>menus++)</script>`),
		Width: 400, Height: 300,
		Handler: Handler{
			TextInput:   func(a bool) { active <- a },
			Composition: func(r Rect) { bounds <- r },
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	eventually(ctx, t, v, `document.readyState === "complete" && performance.getEntriesByName("first-contentful-paint").length > 0 || null`, &ok)
	click := func(x, y int, b Button) {
		_ = v.MouseButton(MouseEvent{X: x, Y: y}, b, false, 1)
		_ = v.MouseButton(MouseEvent{X: x, Y: y}, b, true, 1)
	}
	_ = v.SetFocus(true)
	click(50, 35, ButtonLeft)
	receive(ctx, t, "focus of a text field", active, func(a bool) bool { return a })

	_ = v.SetComposition("한", 1)
	r := receive(ctx, t, "place of the composition", bounds, func(r Rect) bool { return r.Width > 0 })
	if r.X < 30 || r.X > 60 || r.Y < 20 || r.Y > 50 || r.Height < 8 || r.Height > 40 {
		t.Errorf("the composition is at %+v", r)
	}
	_ = v.CommitText("한")
	_ = v.Key(KeyEvent{Type: KeyDown, Code: "KeyB", Key: "b", WindowsKeyCode: 'B'})
	_ = v.Key(KeyEvent{Type: KeyChar, Text: "b"})
	_ = v.Key(KeyEvent{Type: KeyDown, Code: "KeyB", Key: "b", WindowsKeyCode: 'B', Repeat: true})
	_ = v.Key(KeyEvent{Type: KeyChar, Text: "b"})
	_ = v.Key(KeyEvent{Type: KeyUp, Code: "KeyB", Key: "b", WindowsKeyCode: 'B'})
	var got string
	eventually(ctx, t, v, `i.value === "한bb" ? i.value : null`, &got)
	eventually(ctx, t, v, `keys.length === 5 ? keys.join(" ") : null`, &got)
	if want := "keydown,KeyB,b,66,false,true keypress,,,98,false,true keydown,KeyB,b,66,true,true keypress,,,98,false,true keyup,KeyB,b,66,false,true"; got != want {
		t.Errorf("keys\n%s, want\n%s", got, want)
	}
	_ = v.Key(KeyEvent{Type: KeyDown, Code: "KeyA", Key: "a", WindowsKeyCode: 'A', Modifiers: ModCommand, Commands: []string{"selectAll"}})
	eventually(ctx, t, v, `i.selectionStart === 0 && i.selectionEnd === 3 || null`, &ok)
	_ = v.Key(KeyEvent{Type: KeyDown, Code: "Backspace", Key: "Backspace", WindowsKeyCode: 8})
	eventually(ctx, t, v, `i.value === "" || null`, &ok)

	click(200, 200, ButtonRight) // CEF's own menu would hold the helper up
	eventually(ctx, t, v, `menus === 1 || null`, &ok)
	click(200, 200, ButtonLeft)
	receive(ctx, t, "blur of the text field", active, func(a bool) bool { return !a })
}
