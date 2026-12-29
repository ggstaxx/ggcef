package ggcef

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Tabs are what extensions are to see as the tabs of the one browser window of a
// profile, in order. Chromium knows each off-screen view as a tab but, having no window
// to put them in, answers chrome.tabs.query and chrome.windows with nothing.
type Tabs struct {
	Views  []*View
	Active *View
}

//go:embed extension_shim.js
var extensionShim string

// The companion is an extension of our own, in the helper's app. CEF does not
// say which tab id extensions know a view by (its browser identifier is not
// it), but chrome.debugger pairs tab ids with DevTools targets, which it does.
const companionID = "ghgcocmbbdaiondbpjkcgijciomhncpl"

func companionDir(app string) string {
	if runtime.GOOS == "darwin" {
		app = filepath.Join(app, "Contents", "Resources")
	}
	return filepath.Join(app, "companion")
}

// companion is a hidden view of the companion's page.
func (p *Profile) companion(ctx context.Context) (*View, error) {
	p.companionMu.Lock()
	defer p.companionMu.Unlock()
	if v := p.companionView; v != nil {
		select {
		case <-v.Done():
		default:
			return v, nil
		}
	}
	var v *View // set before discovery is on, which is what brings the events
	v, err := p.NewView(ctx, ViewOptions{
		URL: "chrome-extension://" + companionID + "/page.html", Width: 1, Height: 1,
		Handler: Handler{CDPEvent: func(method string, params json.RawMessage) {
			var e struct {
				TargetInfo workerTarget `json:"targetInfo"`
			}
			// One of another profile too, which setWorkers leaves alone.
			if method == "Target.targetCreated" && json.Unmarshal(params, &e) == nil && e.TargetInfo.ofExtension() {
				go p.workerStarted(v, "")
			}
		}, sessionEvent: func(session, method string) {
			// A worker that was stopped starts again as the same target.
			if method == "Runtime.executionContextCreated" {
				go p.workerStarted(v, session)
			}
		}},
	})
	if err != nil {
		return nil, err
	}
	_ = v.SetHidden(true)
	if err := v.CDP(ctx, "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		_ = v.Close()
		return nil, err
	}
	p.companionView = v
	return v, nil
}

// TabID is the id extensions know the view by. The process needs to have been
// started with extensions.
func (v *View) TabID(ctx context.Context) (int, error) {
	v.mu.Lock()
	id := v.tabID
	v.mu.Unlock()
	if id != 0 {
		return id, nil
	}
	if !v.p.extensions {
		return 0, errors.New("ggcef: the helper was started without extensions")
	}
	var target struct {
		TargetInfo struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfo"`
	}
	if err := v.CDP(ctx, "Target.getTargetInfo", nil, &target); err != nil {
		return 0, err
	}
	c, err := v.profile.companion(ctx)
	if err != nil {
		return 0, err
	}
	want, _ := json.Marshal(target.TargetInfo.TargetID)
	// The page may still be loading, so chrome.debugger may not be there yet.
	const poll = `(async () => {
		for (let i = 0; i < 200 && !globalThis.chrome?.debugger; i++) await new Promise(r => setTimeout(r, 10));
		return (await chrome.debugger.getTargets()).find(t => t.id === %s)?.tabId ?? 0;
	})()`
	for {
		err = c.Eval(ctx, fmt.Sprintf(poll, want), &id)
		// Evaluated in the blank page the companion's replaced.
		if err == nil || ctx.Err() != nil || !strings.Contains(err.Error(), "context") {
			break
		}
	}
	if err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, errors.New("ggcef: the view has no tab id")
	}
	v.mu.Lock()
	v.tabID = id
	v.mu.Unlock()
	return id, nil
}

func (p *Profile) script(ctx context.Context, t Tabs) (string, error) {
	state := struct {
		Tabs   []int `json:"tabs"`
		Active int   `json:"active"`
	}{Tabs: []int{}, Active: -1}
	for _, v := range t.Views {
		if v.profile != p {
			return "", errors.New("ggcef: a tab is of another profile")
		}
		id, err := v.TabID(ctx)
		if err != nil {
			return "", err
		}
		state.Tabs = append(state.Tabs, id)
		if v == t.Active {
			state.Active = id
		}
	}
	if t.Active != nil && state.Active < 0 {
		return "", errors.New("ggcef: the active view is not one of the tabs")
	}
	b, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return "(" + extensionShim + ")(" + string(b) + ")", nil
}

// setWorker runs the shim in a worker. One that is only starting has no chrome
// object yet, and does not run timers either, so the waiting is done here.
func setWorker(ctx context.Context, c *View, session, script string) error {
	for range 200 {
		var ready bool
		if err := c.evalSession(ctx, session, `!!globalThis.chrome?.tabs`, &ready); err != nil {
			return err
		}
		if ready {
			return c.evalSession(ctx, session, script, nil)
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return errors.New("the worker has no chrome.tabs")
}

// SetTabs says what the tabs are now. Extension views, and the workers of the
// extensions, see the change. Call it when a tab opens, closes or is switched
// to, and before NewExtensionView.
//
// It attaches DevTools to each worker, also to those that start later, which
// keeps the worker running.
func (p *Profile) SetTabs(ctx context.Context, tabs Tabs) error {
	p.tabsMu.Lock()
	defer p.tabsMu.Unlock()
	script, err := p.script(ctx, tabs)
	if err != nil {
		return err
	}
	c, err := p.companion(ctx)
	if err != nil {
		return err
	}
	p.tabsScript = script

	var errs []error
	p.extensionViews = slices.DeleteFunc(p.extensionViews, func(e *extensionView) bool {
		select {
		case <-e.v.Done():
			return true
		default:
			errs = append(errs, e.set(ctx, script))
			return false
		}
	})
	return errors.Join(append(errs, p.setWorkers(ctx, c, true))...)
}

// workerTarget is what DevTools says of a target.
type workerTarget struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Context  string `json:"browserContextId"` // the profile
}

func (t workerTarget) ofExtension() bool {
	return t.Type == "service_worker" && strings.HasPrefix(t.URL, "chrome-extension://")
}

// setWorkers tells the workers of extensions the tabs: all, or only those that
// have not been told of any. The caller holds tabsMu.
func (p *Profile) setWorkers(ctx context.Context, c *View, all bool) error {
	if p.workersOf != c {
		// The sessions were the old companion's.
		p.workersOf, p.workers = c, nil
	}
	var own struct {
		TargetInfo workerTarget `json:"targetInfo"`
	}
	if err := c.CDP(ctx, "Target.getTargetInfo", nil, &own); err != nil {
		return err
	}
	var targets struct {
		TargetInfos []workerTarget `json:"targetInfos"`
	}
	if err := c.CDP(ctx, "Target.getTargets", nil, &targets); err != nil {
		return err
	}
	var errs []error
	live := map[string]string{}
	for _, t := range targets.TargetInfos {
		if !t.ofExtension() || t.Context != own.TargetInfo.Context {
			continue
		}
		session := p.workers[t.TargetID]
		if session != "" && !all {
			live[t.TargetID] = session
			continue
		}
		if session == "" {
			var s struct {
				SessionID string `json:"sessionId"`
			}
			if err := c.CDP(ctx, "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, &s); err != nil {
				errs = append(errs, err)
				continue
			}
			session = s.SessionID
			if err := c.cdpSession(ctx, session, "Runtime.enable", nil, nil); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := setWorker(ctx, c, session, p.tabsScript); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t.URL, err))
			continue // attached anew the next time
		}
		live[t.TargetID] = session
	}
	p.workers = live
	return errors.Join(errs...)
}

// workerStarted tells a worker the tabs: that of a session, or without one those
// that are new. One that is gone again before it was told needs nothing, so
// there is no error to report.
func (p *Profile) workerStarted(c *View, session string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p.tabsMu.Lock()
	defer p.tabsMu.Unlock()
	switch {
	case p.tabsScript == "":
	case session == "":
		_ = p.setWorkers(ctx, c, false)
	default:
		_ = setWorker(ctx, c, session, p.tabsScript)
	}
}

// extensionView is an open page of an extension.
type extensionView struct {
	v        *View
	scriptID string // of the script a new document in it runs
}

func (e *extensionView) set(ctx context.Context, script string) error {
	if e.scriptID != "" {
		if err := e.v.CDP(ctx, "Page.removeScriptToEvaluateOnNewDocument", map[string]any{"identifier": e.scriptID}, nil); err != nil {
			return err
		}
	}
	var r struct {
		Identifier string `json:"identifier"`
	}
	if err := e.v.CDP(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script}, &r); err != nil {
		return err
	}
	e.scriptID = r.Identifier
	return e.v.Eval(ctx, script, nil)
}

// NewExtensionView opens a page of an extension, such as its popup or its
// options, that sees the tabs of SetTabs.
func (p *Profile) NewExtensionView(ctx context.Context, o ViewOptions) (*View, error) {
	url := o.URL
	o.URL = "" // the script has to be there before the page is
	v, err := p.NewView(ctx, o)
	if err != nil {
		return nil, err
	}
	p.tabsMu.Lock()
	defer p.tabsMu.Unlock()
	e := &extensionView{v: v}
	err = v.CDP(ctx, "Page.enable", nil, nil)
	if err == nil && p.tabsScript != "" {
		err = e.set(ctx, p.tabsScript)
	}
	if err == nil {
		err = v.CDP(ctx, "Page.navigate", map[string]any{"url": url}, nil)
	}
	if err != nil {
		_ = v.Close()
		return nil, err
	}
	p.extensionViews = append(p.extensionViews, e)
	return v, nil
}
