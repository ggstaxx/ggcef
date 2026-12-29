package ggcef

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func corner(t *testing.T, f *Frame) [4]byte {
	t.Helper()
	b := make([]byte, f.Width*f.Height*4)
	if err := f.ReadPixels(b); err != nil {
		t.Fatal(err)
	}
	return [4]byte(b)
}

// A frame is not painted over until it is released, however many the page has
// since painted, and the first to come after a release is up to date.
func TestAHeldFrameKeepsItsPicture(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	url := serve(t, `<body style="margin:0;height:100vh;background:#fff">`)
	frames := make(chan *Frame, 1000)
	v, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 64, Height: 64, Handler: Handler{
		Frame: func(f *Frame) { frames <- f },
	}})
	if err != nil {
		t.Fatal(err)
	}
	var loaded bool
	eventually(ctx, t, v, `location.href === "`+url+`" && document.readyState === "complete" || null`, &loaded)
	paint := func(color string) {
		t.Helper()
		js := `new Promise(r => { document.body.style.background = "` + color + `"; requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(r, 100))) })`
		if err := v.Eval(ctx, js, nil); err != nil {
			t.Fatal(err)
		}
	}
	var held []*Frame
	var pictures [][4]byte
	for i := 0; len(held) < 3; i++ {
		paint([]string{"#010203", "#111213"}[i%2])
		for len(held) < 3 && len(frames) > 0 {
			f := <-frames
			held, pictures = append(held, f), append(pictures, corner(t, f))
		}
	}
	paint("#313233")
	paint("#414243")
	latest := [4]byte{0x43, 0x42, 0x41, 255}
	time.Sleep(500 * time.Millisecond) // for a slow computer to have painted it
	if len(frames) != 0 {
		t.Fatalf("%d more frames given while 3 are held", len(frames))
	}
	for i, f := range held {
		if got := corner(t, f); got != pictures[i] {
			t.Errorf("held frame %d changed from %v to %v", i, pictures[i], got)
		}
	}
	held[0].Release()
	held[0].Release() // again does nothing
	last := receive(ctx, t, "frame after a release", frames, func(*Frame) bool { return true })
	if got := corner(t, last); got != latest {
		t.Errorf("the frame after a release is %v, not the latest", got)
	}

	// What is held outlives the view and the helper.
	closing, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.Close(closing); err != nil {
		t.Fatal(err)
	}
	if got := corner(t, last); got != latest {
		t.Errorf("the frame is %v once the helper is gone", got)
	}
	for _, f := range append(held, last) {
		f.Release()
	}
}

func TestAFrameIsPaintedWithoutAGPU(t *testing.T) {
	ctx, p := startHelper(t, Options{Args: []string{"--disable-gpu"}})
	frames := make(chan *Frame, 1000)
	if _, err := p.Default.NewView(ctx, ViewOptions{
		URL: serve(t, `<body style="background:#1080f0">`), Width: 101, Height: 57,
		Handler: Handler{Frame: func(f *Frame) { frames <- f }},
	}); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "blue frame", frames, func(f *Frame) bool {
		defer f.Release()
		return corner(t, f) == [4]byte{0xf0, 0x80, 0x10, 255}
	})
}

func TestAnOpenSelectIsAFrameOfItsOwn(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	frames, hidden := make(chan *Frame, 1000), make(chan bool, 10)
	v, err := p.Default.NewView(ctx, ViewOptions{
		URL:   serve(t, `<body style="margin:0"><select id=s style="position:absolute;left:20px;top:10px;width:120px;height:30px"><option>a<option>b</select>`),
		Width: 300, Height: 200,
		Handler: Handler{Frame: func(f *Frame) { frames <- f }, PopupHidden: func() { hidden <- true }},
	})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	eventually(ctx, t, v, `document.readyState === "complete" && !!window.s || null`, &ok)
	// Chromium drops input to a page that has not been painted.
	eventually(ctx, t, v, `performance.getEntriesByName("first-contentful-paint").length > 0 || null`, &ok)
	at := MouseEvent{X: 40, Y: 25}
	_ = v.SetFocus(true)
	_ = v.MouseButton(at, ButtonLeft, false, 1)
	_ = v.MouseButton(at, ButtonLeft, true, 1)
	receive(ctx, t, "popup frame", frames, func(f *Frame) bool {
		defer f.Release()
		return f.Element == ElementPopup && f.X >= 10 && f.X <= 20 && f.Y >= 30 && f.Width >= 120
	})
	_ = v.Key(KeyEvent{Type: KeyDown, WindowsKeyCode: 0x1b, Key: "Escape"})
	receive(ctx, t, "end of the popup", hidden, func(bool) bool { return true })
}

// Whether there are textures depends on the computer: GGCEF_TEST_TEXTURES says
// there have to be.
func TestTexturesComeInMemoryOnceStopped(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	frames := make(chan *Frame, 1000)
	v, err := p.Default.NewView(ctx, ViewOptions{
		URL: serve(t, `<body style="background:#1080f0">`), Width: 101, Height: 57, Textures: true,
		Handler: Handler{Frame: func(f *Frame) { frames <- f }},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := receive(ctx, t, "frame", frames, func(*Frame) bool { return true })
	_, dmaBuf := f.DMABuf()
	texture := f.D3DTexture() != 0 || dmaBuf || f.IOSurface() != 0
	if err := f.ReadPixels(make([]byte, 101*57*4)); texture && f.IOSurface() == 0 && !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("a texture was read: %v", err)
	}
	f.Release()
	if !texture {
		if os.Getenv("GGCEF_TEST_TEXTURES") != "" {
			t.Fatal("the frame is no texture")
		}
		t.Skip("there are none here")
	}
	if err := v.StopTextures(); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "blue frame in memory", frames, func(f *Frame) bool {
		defer f.Release()
		b := make([]byte, f.Width*f.Height*4)
		return f.ReadPixels(b) == nil && [4]byte(b) == [4]byte{0xf0, 0x80, 0x10, 255}
	})
}
