package ggcef

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// ExtensionHandler does what extensions ask of the browser they believe to be in.
// Each function runs on a goroutine of its own and may wait for the helper. ctx ends
// with the profile. What there is no function for fails for the extension.
type ExtensionHandler struct {
	// OpenTab opens a view for chrome.tabs.create, chrome.windows.create and the
	// options of an extension. If it is to be a tab, SetTabs comes before the
	// return; one that is in no Tabs is a window of its own to extensions.
	OpenTab func(ctx context.Context, t NewTab) (*View, error)
	// ActivateTab shows a tab or window to the user. SetTabs tells of it.
	ActivateTab func(ctx context.Context, v *View) error
	// MoveTab puts a tab at an index, or at the end for -1. SetTabs tells of it.
	MoveTab func(ctx context.Context, v *View, index int) error
	// CloseTab closes one. Without it, View.RequestClose does.
	CloseTab func(ctx context.Context, v *View) error
	// OpenPopup shows the popup of the extension's action, as a click on it would.
	OpenPopup func(ctx context.Context, extension string) error
	// ActionsChanged says that Extensions.Actions, SidePanel and Commands may have
	// other answers now.
	ActionsChanged func()
	// OpenSidePanel shows the page of an extension beside the tabs, in place of the one
	// that is there. Chromium lets extensions ask only after the user has done something;
	// here they always can.
	OpenSidePanel func(ctx context.Context, p SidePanel) error
	// CloseSidePanel closes that of an extension while tab is shown.
	CloseSidePanel func(ctx context.Context, extension string, tab *View) error
	// Notify shows a notification. Without it extensions are told that the user wants
	// none.
	Notify func(n *Notification)
	// CloseNotification takes one away that the extension does not want shown any more.
	CloseNotification func(n *Notification)
}

// NewTab is a tab an extension wants.
type NewTab struct {
	Extension string // its id
	URL       string // empty for what the host shows in a new tab
	Active    bool   // whether to show it at once
	Index     int    // where; -1 if the extension does not say
	Opener    *View  // the tab it belongs to, if any
	// Window is set for one that is to be a window.
	Window *TabWindow
}

// TabWindow is of a window an extension wants.
type TabWindow struct {
	Type          string `json:"type"` // "normal" or, without the browser's own bars, "popup"
	Width, Height int    // 0 if it does not say
}

// Tabs are what extensions are to see as the tabs of the one browser window of a
// profile, in order. Chromium knows each off-screen view as a tab but has no window
// to put them in.
type Tabs struct {
	Views  []*View
	Active *View
}

// Extensions are those of a profile, in a browser of the host's.
type Extensions struct {
	p      *Profile
	h      ExtensionHandler
	ctx    context.Context
	cancel context.CancelFunc

	syncMu sync.Mutex // one sync at a time

	mu      sync.Mutex
	agents  map[string]*agent // by the extension's id
	tabs    []int
	active  int
	windows []int         // tabs that are windows of their own
	views   map[int]*View // of all of these
	changed bool          // ActionsChanged is about to be called
	menus   map[string]menu
	notes   map[string]map[string]*Notification // by extension and id
	met     map[string]bool                     // whose agents there have been
}

//go:embed extension_shim.js
var extensionShim string

//go:embed extension_agent.js
var extensionAgent string

// The companion is an extension of our own, in the helper's app. CEF does not
// say which tab id extensions know a view by (its browser identifier is not
// it), but chrome.debugger pairs tab ids with DevTools targets, which it does.
const (
	companionID     = "ghgcocmbbdaiondbpjkcgijciomhncpl"
	extensionScheme = "chrome-extension://"
	// agentBinding is what the pages of ours call to reach us.
	agentBinding = "ggcefHost"
)

var errNoExtensions = errors.New("ggcef: the helper was started without extensions")

func companionDir(app string) string {
	if runtime.GOOS == "darwin" {
		app = filepath.Join(app, "Contents", "Resources")
	}
	return filepath.Join(app, "companion")
}

// StartExtensions gives the extensions of the profile a browser to work in: tabs,
// once SetTabs has told of them, and a toolbar with their actions. It is for once,
// before pages of extensions are opened, which are views as any other.
//
// The workers of extensions are kept running from then on, for DevTools is
// attached to them.
func (p *Profile) StartExtensions(ctx context.Context, h ExtensionHandler) (*Extensions, error) {
	if p.p.extensions == 0 || p.id != 0 && p.name == "" {
		return nil, errNoExtensions
	}
	x := &Extensions{
		p: p, h: h, agents: map[string]*agent{}, views: map[int]*View{},
		menus: map[string]menu{}, notes: map[string]map[string]*Notification{}, met: map[string]bool{},
	}
	x.ctx, x.cancel = context.WithCancel(context.Background())
	if !p.extensions.CompareAndSwap(nil, x) {
		x.cancel()
		return nil, errors.New("ggcef: the profile's extensions have been started")
	}
	if err := x.start(ctx); err != nil {
		x.cancel()
		p.extensions.Store(nil)
		return nil, err
	}
	return x, nil
}

func (x *Extensions) start(ctx context.Context) error {
	go func() {
		select {
		case <-x.p.p.done:
			x.cancel()
		case <-x.ctx.Done(): // by Profile.Close
		}
	}()
	// Those on the command line are still being read, and one that can not be
	// is never there.
	patience := time.Now().Add(5 * time.Second)
	for {
		ids, err := x.installed(ctx)
		if err != nil {
			return err
		}
		if len(ids) >= x.p.p.extensions || time.Now().After(patience) {
			break
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
	return x.sync(ctx)
}

func pause(ctx context.Context) error {
	select {
	case <-time.After(20 * time.Millisecond):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// installed are the ids of the extensions that are enabled.
func (x *Extensions) installed(ctx context.Context) (ids []string, err error) {
	c, err := x.p.companion(ctx)
	if err != nil {
		return nil, err
	}
	err = c.Eval(ctx, `chrome.management.getAll().then(all =>
		all.filter(e => e.enabled && e.type === "extension" && e.id !== chrome.runtime.id).map(e => e.id))`, &ids)
	return ids, err
}

// sync gives each extension its agent.
func (x *Extensions) sync(ctx context.Context) error {
	x.syncMu.Lock()
	defer x.syncMu.Unlock()
	ids, err := x.installed(ctx)
	if err != nil {
		return err
	}
	var gone []*agent
	var notes []*Notification // of extensions that are not there any more
	x.mu.Lock()
	for id, a := range x.agents {
		if !slices.Contains(ids, id) || a.gone() {
			delete(x.agents, id)
			gone = append(gone, a)
			if !slices.Contains(ids, id) {
				delete(x.menus, id)
				delete(x.met, id)
				notes = slices.AppendSeq(notes, maps.Values(x.notes[id]))
				delete(x.notes, id)
			}
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return x.agents[id] != nil })
	x.mu.Unlock()
	for _, a := range gone {
		_ = a.v.Close()
	}
	if x.h.CloseNotification != nil {
		for _, n := range notes {
			x.h.CloseNotification(n)
		}
	}

	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			if err := x.newAgent(ctx, id); err != nil {
				errs[i] = fmt.Errorf("ggcef: extension %s: %w", id, err)
			}
		})
	}
	wg.Wait()
	x.actionsChanged()
	return errors.Join(errs...)
}

// resync follows what has changed of the extensions. Nobody waits for it.
func (x *Extensions) resync() {
	ctx, cancel := context.WithTimeout(x.ctx, 30*time.Second)
	defer cancel()
	_ = x.sync(ctx)
}

// SetTabs says what the tabs are now, and extensions are told what is different.
// Call it when a tab opens, closes, moves or is switched to.
func (x *Extensions) SetTabs(ctx context.Context, t Tabs) error {
	ids, active := make([]int, len(t.Views)), 0
	for i, v := range t.Views {
		if v.profile != x.p {
			return errors.New("ggcef: a tab is of another profile")
		}
		id, err := v.TabID(ctx)
		if err != nil {
			return err
		}
		ids[i] = id
		if v == t.Active {
			active = id
		}
	}
	if t.Active != nil && active == 0 {
		return errors.New("ggcef: the active view is not one of the tabs")
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	events := changes(x.tabs, ids)
	for _, id := range x.tabs {
		delete(x.views, id)
	}
	for i, id := range ids {
		x.views[id] = t.Views[i]
	}
	x.windows = slices.DeleteFunc(x.windows, func(id int) bool { return slices.Contains(ids, id) })
	wasActive := x.active
	x.tabs, x.active = ids, active
	for _, e := range events {
		x.emit(e)
		if e.Event == "created" {
			x.emitPage(x.views[e.Tab], event{Tab: e.Tab})
		}
	}
	if active != wasActive && active != 0 {
		x.emit(event{Event: "activated", Tab: active})
	}
	return nil
}

// changes are what makes the tabs now of those that were, one after the other.
func changes(was, now []int) (events []event) {
	at := slices.DeleteFunc(slices.Clone(was), func(id int) bool {
		gone := !slices.Contains(now, id)
		if gone {
			events = append(events, event{Event: "removed", Tab: id})
		}
		return gone
	})
	to := 0
	for _, id := range now {
		if from := slices.Index(at, id); from >= 0 {
			if from != to {
				at = slices.Insert(slices.Delete(at, from, from+1), to, id)
				events = append(events, event{Event: "moved", Tab: id, From: from, To: to})
			}
			to++
		}
	}
	for i, id := range now {
		if i == len(at) || at[i] != id {
			at = slices.Insert(at, i, id)
			events = append(events, event{Event: "created", Tab: id, To: i})
		}
	}
	return events
}

// event is what the shim makes one of Chrome's of.
type event struct {
	Event  string `json:"event"`
	Tab    int    `json:"tab"`
	Window int    `json:"window,omitempty"` // of a tab that is a window of its own
	From   int    `json:"from"`
	To     int    `json:"to"`
	Status string `json:"status,omitempty"`
	URL    bool   `json:"url,omitempty"` // is another; what it is, is not for each extension to know
	Title  bool   `json:"title,omitempty"`
}

// emit tells the extensions. The caller holds mu, which keeps events in order.
func (x *Extensions) emit(e event) {
	for _, a := range x.agents {
		a.post("emit", e)
	}
}

// emitPage tells what the page of a view that is new to extensions has come to. They
// were not told while it did, and many wait for a tab they opened to be complete.
func (x *Extensions) emitPage(v *View, e event) {
	v.mu.Lock()
	there, loading := v.url != "", v.loading
	v.mu.Unlock()
	if there {
		e.Event, e.Status, e.URL, e.Title = "updated", status(loading), true, true
		x.emit(e)
	}
}

func status(loading bool) string {
	if loading {
		return "loading"
	}
	return "complete"
}

// viewEvent is told, on the reading goroutine, of what happened in a view.
func (x *Extensions) viewEvent(v *View, e event) {
	v.mu.Lock()
	e.Tab = v.tabID
	v.mu.Unlock()
	x.mu.Lock()
	defer x.mu.Unlock()
	if e.Tab == 0 || x.views[e.Tab] != v {
		return
	}
	if slices.Contains(x.windows, e.Tab) {
		e.Window = e.Tab
	}
	if e.Event == "committed" {
		for _, a := range x.agents {
			delete(a.granted, e.Tab)
			a.post("navigated", e.Tab)
		}
		x.changedLocked()
		return
	}
	x.emit(e)
}

func (x *Extensions) actionsChanged() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.changedLocked()
}

// changedLocked has ActionsChanged called, once for what comes together.
func (x *Extensions) changedLocked() {
	if x.h.ActionsChanged == nil || x.changed || x.ctx.Err() != nil {
		return
	}
	x.changed = true
	time.AfterFunc(10*time.Millisecond, func() {
		x.mu.Lock()
		x.changed = false
		x.mu.Unlock()
		x.h.ActionsChanged()
	})
}

// Action is the button of an extension in the toolbar, as it is for one tab.
type Action struct {
	Extension string `json:"-"`     // its id
	Name      string `json:"name"`  // the extension's
	Title     string `json:"title"` // what to show when pointed at
	Enabled   bool   `json:"enabled"`
	Popup     string `json:"popup"` // the page a click opens; empty if the extension is told of it
	Badge     string `json:"badge"` // a few letters over the icon
	// BadgeColor and BadgeTextColor are red, green, blue and alpha. Without
	// alpha the choice is the host's.
	BadgeColor     [4]uint8 `json:"color"`
	BadgeTextColor [4]uint8 `json:"textColor"`
	Icon           []byte   `json:"icon"` // a PNG, or empty
	// Panel is set if a click opens the extension's side panel, not Popup.
	Panel bool `json:"panel"`
}

// Actions are the buttons for the toolbar while tab is shown, by the names of the
// extensions.
func (x *Extensions) Actions(ctx context.Context, tab *View) ([]Action, error) {
	id, err := tab.TabID(ctx)
	if err != nil {
		return nil, err
	}
	x.mu.Lock()
	var agents []*agent
	for _, a := range x.agents {
		if a.about.Action {
			agents = append(agents, a)
		}
	}
	x.mu.Unlock()
	actions, errs := make([]Action, len(agents)), make([]error, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() {
			// One that has just been removed has none.
			now, err := a.action(ctx, id)
			if err != nil && !a.gone() {
				errs[i] = err
			}
			now.Extension = a.id
			actions[i] = now
		})
	}
	wg.Wait()
	actions = slices.DeleteFunc(actions, func(a Action) bool { return a.Name == "" })
	slices.SortFunc(actions, func(a, b Action) int {
		return strings.Compare(a.Name+"\x00"+a.Extension, b.Name+"\x00"+b.Extension)
	})
	return actions, errors.Join(errs...)
}

// Click is the user's on the action of an extension while tab is shown. It returns
// the page to show in a popup, if the action has one: a view of it best has
// ViewOptions.Fit. An action that is disabled does nothing.
//
// One that is to open the extension's side panel does so by the ExtensionHandler.
//
// It lets an extension with the activeTab permission see the tab's address and title
// until the tab goes to another page. Its scripts it can not run there.
func (x *Extensions) Click(ctx context.Context, extension string, tab *View) (popup string, err error) {
	id, err := tab.TabID(ctx)
	if err != nil {
		return "", err
	}
	x.mu.Lock()
	a := x.agents[extension]
	x.mu.Unlock()
	if a == nil || !a.about.Action {
		return "", fmt.Errorf("ggcef: no extension %q with an action", extension)
	}
	now, err := a.action(ctx, id)
	if err != nil || !now.Enabled {
		return "", err
	}
	if now.Panel {
		x.mu.Lock()
		a.grant(id)
		x.mu.Unlock()
		return "", x.openPanel(ctx, a, tab)
	}
	if now.Popup != "" {
		x.mu.Lock()
		defer x.mu.Unlock()
		a.grant(id)
		return now.Popup, nil
	}
	return "", a.invoke(ctx, id, event{Event: "clicked", Tab: id})
}

// ---- what extensions ask ----

type asking struct {
	From   string          `json:"from"`
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (x *Extensions) answer(a *agent, r asking) {
	reply := struct {
		To     string `json:"to"`
		ID     int    `json:"id"`
		Result any    `json:"result,omitempty"`
		Error  string `json:"error,omitempty"`
	}{To: r.From, ID: r.ID}
	var err error
	if reply.Result, err = x.do(a, r); err != nil {
		reply.Result, reply.Error = nil, strings.TrimPrefix(err.Error(), "ggcef: ")
	}
	a.post("reply", reply)
}

var errUnsupported = errors.New("the browser does not support this")

func (x *Extensions) do(a *agent, r asking) (any, error) {
	var p struct {
		URL     string
		Active  bool
		Index   int
		Opener  int
		Window  json.RawMessage
		Tab     int
		Tabs    []int
		Format  string
		Quality int
	}
	if err := json.Unmarshal(r.Params, &p); err != nil {
		return nil, err
	}
	switch r.Method {
	case "menuCreate", "menuUpdate", "menuRemove", "menuRemoveAll":
		x.mu.Lock()
		defer x.mu.Unlock()
		m := x.menus[a.id]
		err := m.change(r.Method, r.Params)
		x.menus[a.id] = m
		return nil, err
	case "menuHas":
		var p struct{ ID json.RawMessage }
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return nil, err
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.menus[a.id].find(p.ID) != nil, nil
	case "notify", "renotify", "unnotify", "notes":
		return x.notify(a, r.Method, r.Params)
	case "mayNotify":
		return x.h.Notify != nil, nil
	case "openPanel", "closePanel":
		v := x.view(p.Tab)
		if p.Tab == 0 {
			v = x.shown()
		}
		if v == nil {
			return nil, noTab(p.Tab)
		}
		if r.Method == "openPanel" {
			return nil, x.openPanel(x.ctx, a, v)
		}
		return nil, x.closePanel(x.ctx, a, v)
	case "installed":
		return a.installed, nil
	case "proxied":
		return x.p.proxied.Load(), nil
	case "proxySet":
		go x.logInAhead()
		return nil, nil
	case "state":
		return x.state(a), nil
	case "changed":
		x.actionsChanged()
		return nil, nil
	case "create":
		t := NewTab{Extension: a.id, URL: p.URL, Active: p.Active, Index: p.Index, Opener: x.view(p.Opener)}
		if len(p.Window) > 0 {
			if err := json.Unmarshal(p.Window, &t.Window); err != nil {
				return nil, err
			}
		}
		return x.open(t)
	case "duplicate":
		v := x.view(p.Tab)
		if v == nil {
			return nil, noTab(p.Tab)
		}
		address, _ := v.shows()
		return x.open(NewTab{Extension: a.id, URL: address, Active: true, Index: -1, Opener: v})
	case "openPopup":
		if x.h.OpenPopup == nil {
			return nil, errUnsupported
		}
		return nil, x.h.OpenPopup(x.ctx, a.id)
	case "capture":
		return x.capture(p.Window, p.Format, p.Quality)
	case "prepare", "activate":
		p.Tabs = []int{p.Tab}
	case "move", "remove":
	default:
		return nil, errUnsupported
	}
	views := make([]*View, len(p.Tabs))
	for i, id := range p.Tabs {
		if views[i] = x.view(id); views[i] == nil {
			return nil, noTab(id)
		}
	}
	for i, v := range views {
		if err := x.change(r.Method, v, p.Index, i); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func noTab(id int) error { return fmt.Errorf("No tab with id: %d.", id) } //nolint:staticcheck // Chrome's words

func (x *Extensions) change(method string, v *View, index, nth int) error {
	switch method {
	case "prepare":
		return v.shimmedFirst(x.ctx)
	case "activate":
		if x.h.ActivateTab == nil {
			return errUnsupported
		}
		return x.h.ActivateTab(x.ctx, v)
	case "move":
		if x.h.MoveTab == nil {
			return errUnsupported
		}
		if index >= 0 {
			index += nth
		}
		return x.h.MoveTab(x.ctx, v, index)
	default:
		if x.h.CloseTab == nil {
			return v.RequestClose()
		}
		return x.h.CloseTab(x.ctx, v)
	}
}

// shown is the tab that is, or nil.
func (x *Extensions) shown() *View {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.views[x.active]
}

func (x *Extensions) view(id int) *View {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.views[id]
}

type page struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

type state struct {
	Tabs    []int        `json:"tabs"`
	Active  *int         `json:"active"`
	Windows []int        `json:"windows"`
	Granted map[int]page `json:"granted"`
}

func (x *Extensions) state(a *agent) state {
	x.mu.Lock()
	defer x.mu.Unlock()
	s := state{Tabs: slices.Clone(x.tabs), Windows: slices.Clone(x.windows), Granted: map[int]page{}}
	if s.Tabs == nil {
		s.Tabs = []int{}
	}
	if s.Windows == nil {
		s.Windows = []int{}
	}
	if x.active != 0 {
		active := x.active
		s.Active = &active
	}
	for id := range a.granted {
		if v := x.views[id]; v != nil {
			address, title := v.shows()
			s.Granted[id] = page{address, title}
		}
	}
	return s
}

// open has the host open a tab, and returns its id.
func (x *Extensions) open(t NewTab) (int, error) {
	if x.h.OpenTab == nil {
		return 0, errUnsupported
	}
	if !mayOpen(t.URL) {
		return 0, fmt.Errorf("Illegal URL: %q.", t.URL) //nolint:staticcheck // Chrome's words
	}
	v, err := x.h.OpenTab(x.ctx, t)
	if err != nil {
		return 0, err
	}
	if v == nil || v.profile != x.p {
		return 0, errors.New("ggcef: OpenTab opened no view of the profile")
	}
	id, err := v.TabID(x.ctx)
	if err != nil {
		return 0, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !slices.Contains(x.tabs, id) && !slices.Contains(x.windows, id) {
		x.windows = append(x.windows, id)
		x.views[id] = v
		x.emit(event{Event: "created", Tab: id, Window: id})
		x.emitPage(v, event{Tab: id, Window: id})
		go x.untilClosed(v, id)
	}
	return id, nil
}

// untilClosed forgets a view that was a window of its own.
func (x *Extensions) untilClosed(v *View, id int) {
	<-v.Done()
	x.mu.Lock()
	defer x.mu.Unlock()
	if i := slices.Index(x.windows, id); i >= 0 { // it did not become a tab
		x.windows = slices.Delete(x.windows, i, i+1)
		delete(x.views, id)
		x.emit(event{Event: "removed", Tab: id, Window: id})
	}
}

// mayOpen is whether an extension may have a tab show this address. Files are for
// the user to open, and Chromium's own pages can end the browser.
func mayOpen(address string) bool {
	if address == "" || address == "about:blank" {
		return true
	}
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https", "chrome-extension", "data":
		return true
	case "blob":
		return strings.HasPrefix(u.Opaque, extensionScheme) || strings.HasPrefix(u.Opaque, "http")
	}
	return false
}

// capture is a picture of the tab shown in a window, as a data URL.
func (x *Extensions) capture(window json.RawMessage, format string, quality int) (string, error) {
	var id int
	if err := json.Unmarshal(window, &id); err != nil {
		return "", err
	}
	x.mu.Lock()
	if !slices.Contains(x.windows, id) {
		id = x.active
	}
	v := x.views[id]
	x.mu.Unlock()
	if v == nil {
		return "", errors.New("No active tab.") //nolint:staticcheck // Chrome's words
	}
	params := map[string]any{"format": format}
	if format == "jpeg" {
		params["quality"] = quality
	}
	var shot struct {
		Data string `json:"data"`
	}
	ctx, cancel := context.WithTimeout(x.ctx, 10*time.Second)
	defer cancel()
	if err := v.CDP(ctx, "Page.captureScreenshot", params, &shot); err != nil {
		return "", err
	}
	return "data:image/" + format + ";base64," + shot.Data, nil
}
