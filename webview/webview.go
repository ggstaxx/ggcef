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
	size    *ggui.StateValue[ggui.Size] // what the page wants; empty for all there is

	mu          sync.Mutex
	scale       float64
	editable    bool // what has the focus in the page takes text
	composition ggcef.Rect
	loading     ggcef.Loading
	now         struct { // what the states above are to become
		cursor  ggui.CursorShape
		popupAt ggui.Rect
		size    ggui.Size // of a view with a Fit
	}
	visible bool
	prompts []*prompt
	crash   chan struct{} // closed once the page is loaded anew; nil if it did not crash
	node    *node         // the widget mounted, if any
	port    ggui.Port
}

// New opens a view in the profile p. Its size and scale become those of the widget once that
// is shown; until then it is hidden, as a page in a background tab is.
//
// o.Handler is the application's to use, but for Frame, which is not called:
// the widget takes the frames. What the user has to be asked is asked by View's
// own AskDownload, AskFiles, ShowMenu, ShowJSDialog, AskPermission,
// AskUnresponsive and ShowCrash where the Handler has nothing for it.
func New(ctx context.Context, p *ggcef.Profile, o ggcef.ViewOptions) (*View, error) {
	v := prepare(&o)
	if _, err := p.NewView(ctx, o); err != nil {
		v.closeWidget()
		return nil, err
	}
	return v, v.SetHidden(true)
}

// Open is New for a popup, called in Handler.Popup. It does not wait. The page may
// close itself: Handler.Closed is then the time for View.Close.
func Open(p *ggcef.Popup, o ggcef.ViewOptions) (*View, error) {
	if o.Width == 0 && o.Height == 0 {
		o.Width, o.Height = p.Width, p.Height
	}
	v := prepare(&o)
	view, err := p.Open(o)
	if err != nil {
		v.closeWidget()
		return nil, err
	}
	v.View = view
	return v, v.SetHidden(true)
}

// prepare makes the widget's part, and o what its view is to have.
func prepare(o *ggcef.ViewOptions) *View {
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
		size:    ggui.State(ggui.Size{}),
	}
	if o.Fit != nil {
		v.fitted(o.Fit.MinWidth, o.Fit.MinHeight)
		o.Handler.Fitted = v.fitted
	}
	// FitNone, so that a page that is still being laid out for a new size is
	// not stretched meanwhile.
	v.page = ggui.NewTextureViewController(ggui.TextureViewConfig{Fit: ggui.FitNone, OnSlot: v.slot})
	v.popup = ggui.NewTextureViewController(ggui.TextureViewConfig{Fit: ggui.FitNone})
	o.Handler.Opened = func(view *ggcef.View) {
		if v.View == nil { // Open has it already, and the widget may be shown
			v.View = view
		}
		if v.app.Opened != nil {
			v.app.Opened(view)
		}
	}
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
	if o.Handler.JSDialog == nil {
		o.Handler.JSDialog = v.ShowJSDialog
	}
	if o.Handler.Permission == nil {
		o.Handler.Permission = v.AskPermission
	}
	if o.Handler.Unresponsive == nil {
		o.Handler.Unresponsive = v.AskUnresponsive
	}
	if o.Handler.Crashed == nil {
		o.Handler.Crashed = v.ShowCrash
	}
	o.Textures = takesTextures()
	return v
}

func (v *View) closeWidget() {
	v.page.Close()
	v.popup.Close()
}

// Close closes the page. The widget shows nothing from then on.
func (v *View) Close() error {
	err := v.View.Close()
	v.closeWidget()
	return err
}

// Widget shows the page in the room it is given, or as large as the page wants if the
// view has a Fit, and takes the pointer, the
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
		fits := v.now.size
		v.mu.Unlock()
		width, height := int(math.Ceil(float64(s.Pixels.X)/s.Scale)), int(math.Ceil(float64(s.Pixels.Y)/s.Scale))
		if fits != (ggui.Size{}) {
			width, height = int(fits.W), int(fits.H) // the page's to say
		}
		_ = v.Resize(width, height, s.Scale)
	}
	_ = v.SetHidden(!s.Visible)
	v.mu.Lock()
	was := v.visible
	v.visible = s.Visible
	v.mu.Unlock()
	if was != s.Visible {
		v.changed() // the user is asked only by a page they see
	}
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
	if l.Loading {
		v.crashOver(nil)
	}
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

func (v *View) fitted(width, height int) {
	v.mu.Lock()
	v.now.size = ggui.Sz(float64(width), float64(height))
	v.mu.Unlock()
	v.changed()
	if v.app.Fitted != nil {
		v.app.Fitted(width, height)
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
		u.Set(v.size, now.size)
		n.showPrompt(u)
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
