package ggcef

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ViewOptions are a new view's.
type ViewOptions struct {
	URL           string
	Width, Height int     // in logical pixels
	Scale         float64 // physical pixels per logical one; 0 is 1
	FPS           int     // the most frames per second; 0 is 60
	// Textures has frames stay on the GPU where the helper can, for a host that
	// draws them with it. On Linux and Windows their pixels can not be read then;
	// a frame may still come in memory. See StopTextures.
	Textures bool
	// Fit has the view be as large as its page wants, as the popup of an
	// extension's action is, instead of Width and Height. Resize is not for it.
	Fit     *Fit
	Handler Handler
}

// Fit is how small and how large such a view may be, in logical pixels.
type Fit struct {
	MinWidth  int `json:"min_width"`
	MinHeight int `json:"min_height"`
	MaxWidth  int `json:"max_width"`
	MaxHeight int `json:"max_height"`
}

// Handler receives what happens in a view. Its functions run one at a time on
// the goroutine that reads from the helper, so they must not wait for the
// helper: no CDP or NewView in them. Any may be nil.
type Handler struct {
	// Opened is the first call.
	Opened func(*View)
	// Frame gets each painted frame and must have it released once it is no
	// longer shown. The view goes on with up to two unreleased ones; with
	// three it waits, and then gives its latest picture.
	Frame       func(*Frame)
	PopupHidden func()
	// Fitted is told the size that ViewOptions.Fit gave the view, in logical pixels.
	Fitted    func(width, height int)
	URL       func(string)
	Title     func(string)
	Loading   func(Loading)
	LoadError func(LoadError)
	Console   func(Console)
	Cursor    func(CursorType)
	// TextInput is told whether what has the focus in the page takes text.
	TextInput func(active bool)
	// Composition is told where the text of SetComposition is shown.
	Composition func(Rect)
	// Popup is asked what becomes of a tab or window the page or its user
	// opens: see Popup.Open. Without it there are none.
	Popup func(*Popup)
	// PopupBlocked is told of one that a script wanted to open by itself. It
	// was not, as in any browser.
	PopupBlocked func(url string)
	// JSDialog is asked for one by a script, and by a page that is about to be
	// left. Without it there is none, and pages are left.
	JSDialog func(*JSDialog)
	// Permission is asked what a site may do. Without it, nothing.
	Permission func(*Permission)
	// Unresponsive is asked what to do about a page that has not taken the
	// user's input for 15 seconds. Without it, to wait.
	Unresponsive func(*Unresponsive)
	// Crashed is told that the page's process has ended. The view shows its last
	// picture until Reload or LoadURL.
	Crashed func(Crash)
	// Navigation is asked before a page is loaded, in a frame too, and for each
	// address it is redirected to. Without it all are. It is not asked of
	// about:blank, of what the back button still has, and of a page that a
	// service worker its site left here answers for: what must not be reached at
	// all is for a Proxy to refuse.
	Navigation func(*Navigation)
	// External is told of a link to another program, such as mailto:. Nothing
	// is started.
	External func(ExternalLink)
	// CertificateError is asked whether to go on to a site whose certificate is
	// bad. Without it none is.
	CertificateError func(*CertificateError)
	// Download is asked where to save a file. Without it nothing is downloaded.
	Download        func(*Download)
	DownloadUpdated func(DownloadUpdate)
	// FileDialog is asked for the files a page is to get. Without it there are none.
	FileDialog func(*FileDialog)
	// ContextMenu is asked for one. Without it there is none.
	ContextMenu func(*ContextMenu)
	// CDPEvent gets the events of the DevTools domains enabled over CDP.
	CDPEvent func(method string, params json.RawMessage)
	// Closed is the last call.
	Closed func()

	// sessionEvent is told of the events of other targets the view is attached to.
	sessionEvent func(session, method string)
}

type Loading struct {
	Loading      bool `json:"loading"`
	CanGoBack    bool `json:"can_go_back"`
	CanGoForward bool `json:"can_go_forward"`
}

type LoadError struct {
	Code int    `json:"code"` // a Chromium net error
	Text string `json:"text"`
	URL  string `json:"url"`
}

type Console struct {
	Level   int    `json:"level"`
	Message string `json:"message"`
	Source  string `json:"source"`
	Line    int    `json:"line"`
}

// Rect is in the view's logical pixels.
type Rect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ExternalLink is an address some other program is for.
type ExternalLink struct {
	URL         string `json:"url"`
	MainFrame   bool   `json:"main_frame"` // or in a frame of the page
	UserGesture bool   `json:"user_gesture"`
}

// CursorType is CEF's cef_cursor_type_t, of which these are the common ones.
type CursorType int

const (
	CursorPointer    CursorType = 0
	CursorCross      CursorType = 1
	CursorHand       CursorType = 2
	CursorIBeam      CursorType = 3
	CursorEResize    CursorType = 6
	CursorNResize    CursorType = 7
	CursorNEResize   CursorType = 8
	CursorNWResize   CursorType = 9
	CursorSResize    CursorType = 10
	CursorSEResize   CursorType = 11
	CursorSWResize   CursorType = 12
	CursorWResize    CursorType = 13
	CursorNSResize   CursorType = 14
	CursorEWResize   CursorType = 15
	CursorNESWResize CursorType = 16
	CursorNWSEResize CursorType = 17
	CursorColResize  CursorType = 18
	CursorRowResize  CursorType = 19
	CursorMove       CursorType = 29
	CursorNoDrop     CursorType = 35
	CursorNotAllowed CursorType = 38
	CursorGrab       CursorType = 41
	CursorGrabbing   CursorType = 42
)

// View is an off-screen browser.
type View struct {
	p       *Process
	profile *Profile
	id      uint32
	h       Handler

	opened chan struct{}
	done   chan struct{}

	mu         sync.Mutex
	calls      map[int64]chan cdpReply
	last       int64
	tabID      int // 0 until asked for
	url, title string
	loading    bool
	shimmed    bool                 // see shim
	asked      map[uint32]*Question // those open that Question.Done tells of
}

func newView(pr *Profile, h Handler) *View {
	return &View{
		p: pr.p, profile: pr, h: h,
		opened: make(chan struct{}), done: make(chan struct{}),
		calls: map[int64]chan cdpReply{}, asked: map[uint32]*Question{},
	}
}

// params are o's as the helper takes them, but for the URL.
func (o ViewOptions) params() map[string]any {
	params := map[string]any{"width": o.Width, "height": o.Height}
	if o.Scale != 0 {
		params["scale"] = o.Scale
	}
	if o.FPS != 0 {
		params["fps"] = o.FPS
	}
	if o.Textures {
		params["textures"] = true
	}
	if o.Fit != nil {
		params["fit"] = o.Fit
	}
	if o.Handler.Navigation != nil {
		params["navigations"] = true
	}
	if o.Handler.Popup != nil {
		params["popups"] = true
	}
	return params
}

// NewView opens a view in the profile and waits until it can be driven. The pages of
// extensions are opened by it too, after StartExtensions.
func (pr *Profile) NewView(ctx context.Context, o ViewOptions) (*View, error) {
	if !strings.HasPrefix(o.URL, extensionScheme) || pr.extensions.Load() == nil {
		return pr.newView(ctx, o)
	}
	url := o.URL
	o.URL = "" // the shim has to be there before the page is
	v, err := pr.newView(ctx, o)
	if err != nil {
		return nil, err
	}
	if err = v.shimmedFirst(ctx); err == nil {
		err = v.navigate(ctx, url)
	}
	if err != nil {
		_ = v.Close()
		return nil, err
	}
	return v, nil
}

func (pr *Profile) newView(ctx context.Context, o ViewOptions) (*View, error) {
	p := pr.p
	v := newView(pr, o.Handler)
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	p.lastID++
	v.id = p.lastID
	p.views[v.id] = v
	p.mu.Unlock()

	params := o.params()
	params["profile"] = pr.id
	if o.URL != "" {
		params["url"] = o.URL
	}
	if err := p.call(ctx, v.id, "create", params); err != nil {
		// A create that was only given up on may still succeed.
		if ctx.Err() != nil {
			_ = v.Close()
		} else {
			p.forget(v.id)
		}
		return nil, err
	}
	select {
	case <-v.opened:
		return v, nil
	case <-v.done:
		return nil, ErrClosed
	case <-ctx.Done():
		_ = v.Close()
		return nil, ctx.Err()
	}
}

// Done is closed when the view has closed.
func (v *View) Done() <-chan struct{} { return v.done }

func (v *View) post(method string, params any) error {
	select {
	case <-v.done:
		return ErrClosed
	default:
		return v.p.post(v.id, method, params)
	}
}

// Close closes the view, whatever the page says. One that is closed already, as by
// its page, stays so.
func (v *View) Close() error {
	if err := v.post("close", nil); !errors.Is(err, ErrClosed) {
		return err
	}
	return nil
}

// RequestClose closes the view unless the page has something to lose: then its
// JSDialog of BeforeUnload is next, and the view stays if that is dismissed.
func (v *View) RequestClose() error { return v.post("request_close", nil) }

func (v *View) LoadURL(url string) error {
	if strings.HasPrefix(url, extensionScheme) {
		v.shimmedSoon()
	}
	return v.post("load_url", map[string]any{"url": url})
}

func (v *View) Back() error    { return v.post("back", nil) }
func (v *View) Forward() error { return v.post("forward", nil) }
func (v *View) Stop() error    { return v.post("stop", nil) }

// StopTextures has the view give its frames in memory from now on, the present
// one again too. It is for a host whose GPU can not use the textures after all.
func (v *View) StopTextures() error { return v.post("stop_textures", nil) }

func (v *View) Reload(ignoreCache bool) error {
	return v.post("reload", map[string]any{"ignore_cache": ignoreCache})
}

// Resize sets the size in logical pixels and the scale.
func (v *View) Resize(width, height int, scale float64) error {
	return v.post("resize", map[string]any{"width": width, "height": height, "scale": scale})
}

// SetHidden stops the painting of a view that can not be seen.
func (v *View) SetHidden(hidden bool) error {
	return v.post("set_hidden", map[string]any{"hidden": hidden})
}

func (v *View) SetFocus(focus bool) error {
	return v.post("set_focus", map[string]any{"focus": focus})
}

// Modifiers are CEF's EVENTFLAG bits: the keys and mouse buttons held.
type Modifiers uint32

const (
	ModShift        Modifiers = 1 << 1
	ModControl      Modifiers = 1 << 2
	ModAlt          Modifiers = 1 << 3
	ModLeftButton   Modifiers = 1 << 4
	ModMiddleButton Modifiers = 1 << 5
	ModRightButton  Modifiers = 1 << 6
	ModCommand      Modifiers = 1 << 7
	// ModPrecise is set for a wheel event that says how far fingers moved on
	// a trackpad, which the page follows without easing.
	ModPrecise Modifiers = 1 << 14
)

type Button string

const (
	ButtonLeft   Button = "left"
	ButtonMiddle Button = "middle"
	ButtonRight  Button = "right"
)

// MouseEvent positions are in logical pixels.
type MouseEvent struct {
	X         int       `json:"x"`
	Y         int       `json:"y"`
	Modifiers Modifiers `json:"modifiers"`
}

func (v *View) MouseMove(e MouseEvent) error { return v.post("mouse_move", e) }

func (v *View) MouseLeave(e MouseEvent) error {
	return v.post("mouse_move", struct {
		MouseEvent
		Leave bool `json:"leave"`
	}{e, true})
}

func (v *View) MouseButton(e MouseEvent, b Button, up bool, clicks int) error {
	return v.post("mouse_button", struct {
		MouseEvent
		Button Button `json:"button"`
		Up     bool   `json:"up"`
		Clicks int    `json:"clicks"`
	}{e, b, up, clicks})
}

func (v *View) MouseWheel(e MouseEvent, dx, dy int) error {
	return v.post("mouse_wheel", struct {
		MouseEvent
		DX int `json:"dx"`
		DY int `json:"dy"`
	}{e, dx, dy})
}

type KeyEventType string

const (
	KeyDown KeyEventType = "rawKeyDown"
	KeyUp   KeyEventType = "keyUp"
	// KeyChar is the text a key typed, after its KeyDown.
	KeyChar KeyEventType = "char"
)

// KeyEvent is a key going down or up, or the text it typed.
type KeyEvent struct {
	Type      KeyEventType
	Modifiers Modifiers // of these the keys
	Code      string    // the key by its place, as KeyboardEvent.code: "KeyA"
	Key       string    // what it means, as KeyboardEvent.key: "a"
	// WindowsKeyCode is KeyboardEvent.keyCode, by which Chromium knows the
	// keys that edit and scroll.
	WindowsKeyCode int
	Text           string // of a KeyChar
	Repeat         bool
	// Commands are Chromium's editing commands the KeyDown stands for, such
	// as "selectAll": what Cocoa makes of a chord on macOS, where Chromium
	// does not do so itself.
	Commands []string
}

func (v *View) Key(e KeyEvent) error {
	mods := 0
	for i, m := range []Modifiers{ModAlt, ModControl, ModCommand, ModShift} {
		if e.Modifiers&m != 0 {
			mods |= 1 << i
		}
	}
	params := map[string]any{"type": e.Type, "modifiers": mods}
	for k, s := range map[string]string{"code": e.Code, "key": e.Key, "text": e.Text} {
		if s != "" {
			params[k] = s
		}
	}
	if e.WindowsKeyCode != 0 {
		params["windowsVirtualKeyCode"] = e.WindowsKeyCode
	}
	if e.Repeat {
		params["autoRepeat"] = true
	}
	if len(e.Commands) > 0 {
		params["commands"] = e.Commands
	}
	// DevTools keys, unlike CEF's, are the same on every OS. Nobody waits for
	// the reply.
	return v.postCDP("", "Input.dispatchKeyEvent", params)
}

// SetComposition shows text the input method is still composing, with the
// caret cursor UTF-16 units into it.
func (v *View) SetComposition(text string, cursor int) error {
	return v.post("ime_set_composition", map[string]any{"text": text, "cursor": cursor})
}

// CommitText ends the composition, if any, with text.
func (v *View) CommitText(text string) error {
	return v.post("ime_commit", map[string]any{"text": text})
}

// FinishComposition keeps the composition as it is.
func (v *View) FinishComposition() error { return v.post("ime_finish", nil) }

func (v *View) CancelComposition() error { return v.post("ime_cancel", nil) }

// CDPError is a failure DevTools reports for a method.
type CDPError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *CDPError) Error() string { return fmt.Sprintf("ggcef: cdp: %s (%d)", e.Message, e.Code) }

type cdpReply struct {
	result json.RawMessage
	err    error
}

// CDP runs a method of the Chrome DevTools Protocol on the view and stores its
// result in result unless that is nil.
func (v *View) CDP(ctx context.Context, method string, params, result any) error {
	return v.cdpSession(ctx, "", method, params, result)
}

// cdpSession is CDP on another target the view is attached to.
func (v *View) cdpSession(ctx context.Context, session, method string, params, result any) error {
	ch := make(chan cdpReply, 1)
	v.mu.Lock()
	v.last++
	id := v.last
	v.calls[id] = ch
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		delete(v.calls, id)
		v.mu.Unlock()
	}()
	if params == nil {
		params = struct{}{}
	}
	if err := v.sendCDP(id, session, method, params); err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(r.result, result)
	case <-v.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// postCDP is cdpSession for what nobody waits for.
func (v *View) postCDP(session, method string, params any) error {
	v.mu.Lock()
	v.last++
	id := v.last
	v.mu.Unlock()
	if params == nil {
		params = struct{}{}
	}
	return v.sendCDP(id, session, method, params)
}

func (v *View) sendCDP(id int64, session, method string, params any) error {
	request := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		request["sessionId"] = session
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return v.p.send(message{kind: kindCDP, view: v.id, body: body})
}

// Eval runs JavaScript in the page, waits for the promise it may give, and
// stores the JSON value in result unless that is nil.
func (v *View) Eval(ctx context.Context, expression string, result any) error {
	return v.evalSession(ctx, "", expression, result)
}

func (v *View) evalSession(ctx context.Context, session, expression string, result any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	err := v.cdpSession(ctx, session, "Runtime.evaluate", map[string]any{
		"expression": expression, "awaitPromise": true, "returnByValue": true,
	}, &r)
	if err != nil {
		return err
	}
	if e := r.Exception; e != nil {
		return fmt.Errorf("ggcef: eval: %s %s", e.Text, e.Exception.Description)
	}
	if result == nil || r.Result.Value == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, result)
}

// ---- from the helper, on the reading goroutine ----

func (v *View) frame(f *Frame) {
	if v.h.Frame == nil {
		f.Release()
		return
	}
	v.h.Frame(f)
}

func (v *View) cdp(b []byte) {
	var m struct {
		ID     int64           `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *CDPError       `json:"error"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		// Set on what comes from another target, which is not the view's.
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(b, &m) != nil {
		return
	}
	if m.Method != "" {
		if m.SessionID != "" {
			if v.h.sessionEvent != nil {
				v.h.sessionEvent(m.SessionID, m.Method)
			}
		} else if v.h.CDPEvent != nil {
			v.h.CDPEvent(m.Method, m.Params)
		}
		return
	}
	v.mu.Lock()
	ch := v.calls[m.ID]
	delete(v.calls, m.ID)
	v.mu.Unlock()
	if ch != nil {
		r := cdpReply{result: m.Result}
		if m.Error != nil {
			r.err = m.Error
		}
		ch <- r
	}
}

// crashed ends what waits for the page: DevTools answers nothing of it any more.
func (v *View) crashed(c Crash) {
	v.mu.Lock()
	calls := v.calls
	v.calls = map[int64]chan cdpReply{}
	v.mu.Unlock()
	for _, ch := range calls {
		ch <- cdpReply{err: ErrCrashed}
	}
	call(v.h.Crashed, c)
}

func (v *View) event(name string, params json.RawMessage) {
	switch name {
	case "opened":
		call(v.h.Opened, v)
		close(v.opened)
	case "closed":
		v.p.forget(v.id)
		v.closed()
	case "popup_hidden":
		if v.h.PopupHidden != nil {
			v.h.PopupHidden()
		}
	case "url":
		var p struct{ URL string }
		deliver(params, &p, func() {
			v.mu.Lock()
			v.url = p.URL
			v.mu.Unlock()
			if strings.HasPrefix(p.URL, extensionScheme) {
				v.shimmedSoon() // it may have been led there by an extension
			}
			call(v.h.URL, p.URL)
			v.tellExtensions(event{Event: "updated", URL: true})
		})
	case "title":
		var p struct{ Title string }
		deliver(params, &p, func() {
			v.mu.Lock()
			v.title = p.Title
			v.mu.Unlock()
			call(v.h.Title, p.Title)
			v.tellExtensions(event{Event: "updated", Title: true})
		})
	case "loading":
		var p Loading
		deliver(params, &p, func() {
			call(v.h.Loading, p)
			v.mu.Lock()
			v.loading = p.Loading
			v.mu.Unlock()
			v.tellExtensions(event{Event: "updated", Status: status(p.Loading)})
		})
	case "committed":
		v.tellExtensions(event{Event: "committed"})
	case "fitted":
		var p struct{ Width, Height int }
		deliver(params, &p, func() {
			if v.h.Fitted != nil {
				v.h.Fitted(p.Width, p.Height)
			}
		})
	case "load_error":
		var p LoadError
		deliver(params, &p, func() { call(v.h.LoadError, p) })
	case "console":
		var p Console
		deliver(params, &p, func() { call(v.h.Console, p) })
	case "cursor":
		var p struct{ Type CursorType }
		deliver(params, &p, func() { call(v.h.Cursor, p.Type) })
	case "text_input":
		var p struct{ Active bool }
		deliver(params, &p, func() { call(v.h.TextInput, p.Active) })
	case "composition":
		var p Rect
		deliver(params, &p, func() { call(v.h.Composition, p) })
	case "popup":
		v.askPopup(params)
	case "popup_blocked":
		var p struct{ URL string }
		deliver(params, &p, func() { call(v.h.PopupBlocked, p.URL) })
	case "js_dialog":
		v.askJSDialog(params)
	case "permission":
		v.askPermission(params)
	case "unresponsive":
		v.askUnresponsive(params)
	case "withdrawn":
		var p struct{ ID uint32 }
		deliver(params, &p, func() { v.withdraw(p.ID) })
	case "crashed":
		var p Crash
		deliver(params, &p, func() { v.crashed(p) })
	case "navigation":
		v.askNavigation(params)
	case "external":
		var p ExternalLink
		deliver(params, &p, func() { call(v.h.External, p) })
	case "certificate_error":
		v.askCertificate(params)
	case "download":
		v.askDownload(params)
	case "download_updated":
		var p DownloadUpdate
		deliver(params, &p, func() { call(v.h.DownloadUpdated, p) })
	case "file_dialog":
		v.askFileDialog(params)
	case "context_menu":
		v.askContextMenu(params)
	case "login":
		v.askLogin(params)
	}
}

func (v *View) tellExtensions(e event) {
	if x := v.profile.extensions.Load(); x != nil {
		x.viewEvent(v, e)
	}
}

// shows is the page of the view.
func (v *View) shows() (url, title string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.url, v.title
}

func deliver(b json.RawMessage, p any, f func()) {
	if json.Unmarshal(b, p) == nil {
		f()
	}
}

func call[T any](f func(T), v T) {
	if f != nil {
		f(v)
	}
}

func (v *View) closed() {
	close(v.done)
	v.withdrawAll()
	if v.h.Closed != nil {
		v.h.Closed()
	}
}
