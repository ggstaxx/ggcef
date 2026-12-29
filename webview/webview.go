// Package webview shows ggcef's views in ggui windows.
package webview

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggfx"
	"github.com/ironpark/ggfx/host"
	"github.com/ironpark/ggui"
)

// View is a page and the widget it is shown by. It lives on while no window
// shows it, and is shown in one place at a time.
type View struct {
	*ggcef.View
	app ggcef.Handler // the application's own

	page, popup *ggui.TextureViewController
	shared      atomic.Bool           // whether the last frame was drawn without a copy
	noTextures  atomic.Pointer[error] // why frames are to come in memory, if they are

	// The UI goroutine's.
	cursor  *ggui.StateValue[ggui.CursorShape]
	popupAt *ggui.StateValue[ggui.Rect] // in the view; empty for no popup
	menuOn  *ggui.StateValue[bool]

	mu          sync.Mutex
	scale       float64
	editable    bool // what has the focus in the page takes text
	composition ggcef.Rect
	loading     ggcef.Loading
	now         struct { // what the states above are to become
		cursor  ggui.CursorShape
		popupAt ggui.Rect
	}
	node *node // the widget mounted, if any
	port ggui.Port
}

// New opens a view in the profile p. Its size and scale become those of the widget once that
// is shown; until then it is hidden, as a page in a background tab is.
//
// o.Handler is the application's to use, but for Frame, which is not called:
// the widget takes the frames. Without its Download, FileDialog or ContextMenu
// the user is asked as AskDownload, AskFiles and ShowMenu do.
func New(ctx context.Context, p *ggcef.Profile, o ggcef.ViewOptions) (*View, error) {
	if o.Width == 0 || o.Height == 0 {
		o.Width, o.Height = 1280, 800
	}
	if o.Scale == 0 {
		o.Scale = 1
	}
	v := &View{
		app: o.Handler, scale: o.Scale,
		cursor:  ggui.State(ggui.CursorShapeDefault),
		popupAt: ggui.State(ggui.Rect{}),
		menuOn:  ggui.State(false),
	}
	// FitNone, so that a page that is still being laid out for a new size is
	// not stretched meanwhile.
	v.page = ggui.NewTextureViewController(ggui.TextureViewConfig{Fit: ggui.FitNone, OnSlot: v.slot})
	v.popup = ggui.NewTextureViewController(ggui.TextureViewConfig{Fit: ggui.FitNone})
	o.Handler.Frame = v.frame
	o.Handler.PopupHidden = v.popupHidden
	o.Handler.Cursor = v.cursorChanged
	o.Handler.TextInput = v.textInput
	o.Handler.Composition = v.compositionMoved
	o.Handler.Loading = v.loadingChanged
	if o.Handler.Download == nil {
		o.Handler.Download = v.AskDownload
	}
	if o.Handler.FileDialog == nil {
		o.Handler.FileDialog = v.AskFiles
	}
	if o.Handler.ContextMenu == nil {
		o.Handler.ContextMenu = func(m *ggcef.ContextMenu) { v.ShowMenu(m, v.MenuItems(m)) }
	}
	o.Textures = takesTextures()
	view, err := p.NewView(ctx, o)
	if err != nil {
		v.page.Close()
		v.popup.Close()
		return nil, err
	}
	v.View = view
	return v, view.SetHidden(true)
}

// Close closes the page. The widget shows nothing from then on.
func (v *View) Close() error {
	err := v.View.Close()
	v.page.Close()
	v.popup.Close()
	return err
}

// Widget shows the page in the room it is given, and takes the pointer, the
// keys and the input method for it. Tab moves the focus within the page. The
// application's shortcuts run ahead of the page, except those that edit text.
func (v *View) Widget() ggui.Widget {
	return ggui.Custom(func(m *ggui.Mount) *node { return newNode(m, v) }).Key(v)
}

// slot is told of the page's place in a window. UI goroutine.
func (v *View) slot(s ggui.TextureSlot) {
	if s.Pixels.X > 0 && s.Pixels.Y > 0 && s.Scale > 0 {
		v.mu.Lock()
		v.scale = s.Scale
		v.mu.Unlock()
		_ = v.Resize(int(math.Ceil(float64(s.Pixels.X)/s.Scale)), int(math.Ceil(float64(s.Pixels.Y)/s.Scale)), s.Scale)
	}
	_ = v.SetHidden(!s.Visible)
}

// ---- from the page, on the goroutine that reads from the helper ----

func (v *View) frame(f *ggcef.Frame) {
	to := v.page
	if f.Element == ggcef.ElementPopup {
		to = v.popup
	}
	v.show(to, f)
	if f.Element == ggcef.ElementPopup {
		v.mu.Lock()
		v.now.popupAt = ggui.Rct(ggui.Pt(float64(f.X), float64(f.Y)),
			ggui.Sz(float64(f.Width)/v.scale, float64(f.Height)/v.scale))
		v.mu.Unlock()
		v.changed()
	}
}

// show gives f to where it is shown, and has it released once it is not.
func (v *View) show(to *ggui.TextureViewController, f *ggcef.Frame) {
	img, err := texture(f)
	v.shared.Store(err == nil)
	if err == nil {
		to.Show(img, nil)
		return
	}
	defer f.Release()
	rgba, unread := f.RGBA()
	if unread != nil {
		// The renderer has another GPU, or can not take the like from another
		// process. The picture comes again in memory.
		if v.noTextures.CompareAndSwap(nil, &err) {
			_ = v.StopTextures()
		}
		return
	}
	to.ShowPixels(rgba)
}

// texture is f as the renderer can draw it without a copy.
func texture(f *ggcef.Frame) (*ggfx.Image, error) {
	if s := f.IOSurface(); s != 0 {
		return ggfx.NewExternalIOSurfaceImage(ggfx.IOSurfaceDesc{Surface: s, Opaque: true}, f.Release)
	}
	if t := f.D3DTexture(); t != 0 {
		return ggfx.NewExternalD3DTextureImage(ggfx.D3DSharedTextureDesc{Handle: t}, f.Release)
	}
	if b, ok := f.DMABuf(); ok {
		const xrgb8888, linear = 'X' | 'R'<<8 | '2'<<16 | '4'<<24, 0
		return ggfx.NewExternalDMABufImage(ggfx.DMABufDesc{
			Width: f.Width, Height: f.Height, FourCC: xrgb8888,
			Planes: []ggfx.DMABufPlane{{FD: b.FD, Stride: uint32(b.Stride), Modifier: linear}},
		}, f.Release)
	}
	return nil, errors.ErrUnsupported
}

// takesTextures is whether the renderer may take textures of the helper's. On
// Linux only that of Vulkan does, which says so once there is a window; elsewhere
// the first frame tells.
func takesTextures() bool {
	return runtime.GOOS != "linux" || host.QueryVulkanDRMInfo().Available
}

func (v *View) loadingChanged(l ggcef.Loading) {
	v.mu.Lock()
	v.loading = l
	v.mu.Unlock()
	if v.app.Loading != nil {
		v.app.Loading(l)
	}
}

func (v *View) popupHidden() {
	v.mu.Lock()
	v.now.popupAt = ggui.Rect{}
	v.mu.Unlock()
	v.popup.Clear()
	v.changed()
	if v.app.PopupHidden != nil {
		v.app.PopupHidden()
	}
}

func (v *View) cursorChanged(c ggcef.CursorType) {
	v.mu.Lock()
	v.now.cursor = cursorShape(c)
	v.mu.Unlock()
	v.changed()
	if v.app.Cursor != nil {
		v.app.Cursor(c)
	}
}

func (v *View) textInput(active bool) {
	v.mu.Lock()
	v.editable = active
	v.mu.Unlock()
	v.changed() // the input method is taken up, or left, in a frame
	if v.app.TextInput != nil {
		v.app.TextInput(active)
	}
}

func (v *View) compositionMoved(r ggcef.Rect) {
	v.mu.Lock()
	v.composition = r
	v.mu.Unlock()
	v.changed()
	if v.app.Composition != nil {
		v.app.Composition(r)
	}
}

// changed has the widget follow what the page said last.
func (v *View) changed() {
	v.mu.Lock()
	n, port := v.node, v.port
	v.mu.Unlock()
	if n == nil {
		return // it will as it is mounted
	}
	port.Post(func(u ggui.UI) {
		v.mu.Lock()
		now := v.now
		v.mu.Unlock()
		u.Set(v.cursor, now.cursor)
		u.Set(v.popupAt, now.popupAt)
	})
}

func (v *View) textField() (editable bool, composition ggcef.Rect) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.editable, v.composition
}

func cursorShape(c ggcef.CursorType) ggui.CursorShape {
	switch c {
	case ggcef.CursorHand, ggcef.CursorGrab, ggcef.CursorGrabbing:
		return ggui.CursorShapePointer
	case ggcef.CursorIBeam:
		return ggui.CursorShapeText
	case ggcef.CursorCross:
		return ggui.CursorShapeCrosshair
	case ggcef.CursorEResize, ggcef.CursorWResize, ggcef.CursorEWResize, ggcef.CursorColResize:
		return ggui.CursorShapeEWResize
	case ggcef.CursorNResize, ggcef.CursorSResize, ggcef.CursorNSResize, ggcef.CursorRowResize:
		return ggui.CursorShapeNSResize
	case ggcef.CursorNEResize, ggcef.CursorSWResize, ggcef.CursorNESWResize:
		return ggui.CursorShapeNESWResize
	case ggcef.CursorNWResize, ggcef.CursorSEResize, ggcef.CursorNWSEResize:
		return ggui.CursorShapeNWSEResize
	case ggcef.CursorMove:
		return ggui.CursorShapeMove
	case ggcef.CursorNoDrop, ggcef.CursorNotAllowed:
		return ggui.CursorShapeNotAllowed
	}
	return ggui.CursorShapeDefault
}
