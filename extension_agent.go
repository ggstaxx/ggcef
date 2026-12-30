package ggcef

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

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
	var v *View
	changed := func() {
		if x := p.extensions.Load(); x != nil {
			go x.resync()
		}
	}
	_, err := p.hiddenPage(ctx, companionID+"/page.html", Handler{
		Opened: func(opened *View) { v = opened },
		CDPEvent: func(method string, _ json.RawMessage) {
			if method == "Runtime.bindingCalled" {
				changed()
			}
		},
		// The next to ask for it gets another.
		Crashed: func(Crash) { _ = v.Close(); changed() },
	})
	if err == nil {
		err = v.Eval(ctx, `for (const e of ["onInstalled", "onUninstalled", "onEnabled", "onDisabled"])
			chrome.management[e].addListener(() => `+agentBinding+`("changed"))`, nil)
	}
	if err != nil {
		if v != nil {
			_ = v.Close()
		}
		return nil, err
	}
	p.companionView = v
	return v, nil
}

// hiddenPage is a view of a page of an extension that nobody sees, once Chromium's
// functions are there. The page reaches the handler's CDPEvent by agentBinding.
func (p *Profile) hiddenPage(ctx context.Context, path string, h Handler) (*View, error) {
	v, err := p.newView(ctx, ViewOptions{Width: 1, Height: 1, Handler: h})
	if err != nil {
		return nil, err
	}
	err = v.SetHidden(true)
	if err == nil {
		err = v.navigate(ctx, extensionScheme+path)
	}
	for ready := false; err == nil && !ready; {
		if err = v.Eval(ctx, `location.protocol === "chrome-extension:" && !!globalThis.chrome?.tabs`, &ready); lostContext(err) {
			err = nil
		}
		if err == nil && !ready {
			err = pause(ctx)
		}
	}
	if err == nil {
		err = v.CDP(ctx, "Runtime.addBinding", map[string]any{"name": agentBinding}, nil)
	}
	if err != nil {
		_ = v.Close()
		return nil, err
	}
	return v, nil
}

// lostContext is of a script whose page was replaced by the next.
func lostContext(err error) bool {
	return err != nil && strings.Contains(err.Error(), "context")
}

// navigate goes to an address and waits until the page is there, but not yet loaded.
func (v *View) navigate(ctx context.Context, url string) error {
	var r struct {
		ErrorText string `json:"errorText"`
	}
	if err := v.CDP(ctx, "Page.navigate", map[string]any{"url": url}, &r); err != nil {
		return err
	}
	if r.ErrorText != "" {
		return fmt.Errorf("ggcef: %s: %s", url, r.ErrorText)
	}
	return nil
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
	if v.p.extensions == 0 {
		return 0, errNoExtensions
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
	err = c.Eval(ctx, fmt.Sprintf(`chrome.debugger.getTargets().then(all => all.find(t => t.id === %s)?.tabId ?? 0)`, want), &id)
	if err != nil {
		return 0, err
	}
	if id == 0 {
		// It does not tell that of a page of an extension, which knows it itself.
		err := v.Eval(ctx, `(chrome.tabs.__ggcef?.own ?? chrome.tabs.getCurrent)().then(t => t.id)`, &id)
		if err != nil {
			return 0, fmt.Errorf("ggcef: the view has no tab id: %w", err)
		}
	}
	v.mu.Lock()
	v.tabID = id
	v.mu.Unlock()
	return id, nil
}

// agent is a hidden page of an extension, which has the extension's powers without
// its scripts. DevTools attaches to the extension's worker through it, and stops that
// before its first line: only a page of the same origin has it do so.
type agent struct {
	x     *Extensions
	id    string // the extension's
	v     *View
	about struct {
		Worker    bool `json:"worker"`
		Action    bool `json:"action"`
		ActiveTab bool `json:"activeTab"`
	}
	granted map[int]bool // the tabs activeTab lets it see; guarded by Extensions.mu

	mu     sync.Mutex
	worker string                   // our session with the worker, if it runs
	ready  chan struct{}            // closed once that has the shim
	pauses map[string]chan struct{} // of workers that are starting, by session
}

func (x *Extensions) newAgent(ctx context.Context, id string) error {
	a := &agent{x: x, id: id, granted: map[int]bool{}, ready: make(chan struct{}), pauses: map[string]chan struct{}{}}
	_, err := x.p.hiddenPage(ctx, id+"/manifest.json", Handler{
		Opened:   func(v *View) { a.v = v },
		CDPEvent: a.event, sessionEvent: a.workerEvent,
		// The worker is in the same process. Both start again.
		Crashed: func(Crash) { _ = a.v.Close(); go x.resync() },
	})
	if err != nil {
		return err
	}
	if err := a.start(ctx); err != nil {
		_ = a.v.Close()
		return err
	}
	return nil
}

func (a *agent) start(ctx context.Context) error {
	if err := a.v.Eval(ctx, "("+extensionAgent+")()", &a.about); err != nil {
		return err
	}
	// It is told of tabs from here on, and may ask of them.
	a.x.mu.Lock()
	a.x.agents[a.id] = a
	a.x.mu.Unlock()
	if !a.about.Worker {
		return nil
	}
	err := a.v.CDP(ctx, "Target.setAutoAttach", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
		"filter": []map[string]any{{"type": "service_worker"}},
	}, nil)
	if err != nil {
		return err
	}
	// One that does not start, for an error in it, is the extension's trouble.
	short, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := a.wake(short); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (a *agent) gone() bool {
	select {
	case <-a.v.Done():
		return true
	default:
		return false
	}
}

// post calls a function of the agent's page. Nobody waits for it.
func (a *agent) post(function string, arg any) {
	b, err := json.Marshal(arg)
	if err != nil {
		return
	}
	_ = a.v.postCDP("", "Runtime.evaluate", map[string]any{"expression": "ggcef." + function + "(" + string(b) + ")"})
}

// event runs on the reading goroutine.
func (a *agent) event(method string, params json.RawMessage) {
	var p struct {
		Payload   string `json:"payload"`
		SessionID string `json:"sessionId"`
		Waiting   bool   `json:"waitingForDebugger"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	switch method {
	case "Runtime.bindingCalled":
		var r asking
		if json.Unmarshal([]byte(p.Payload), &r) == nil {
			go a.x.answer(a, r)
		}
	case "Target.attachedToTarget":
		pauses := make(chan struct{}, 16)
		a.mu.Lock()
		a.pauses[p.SessionID] = pauses
		a.mu.Unlock()
		go a.workerStarted(p.SessionID, p.Waiting, pauses)
	case "Target.detachedFromTarget":
		a.workerEnded(p.SessionID)
	}
}

// workerEvent runs on the reading goroutine.
func (a *agent) workerEvent(session, method string) {
	switch method {
	case "Debugger.paused":
		a.mu.Lock()
		pauses := a.pauses[session]
		a.mu.Unlock()
		select {
		case pauses <- struct{}{}:
		default: // nobody is waiting
		}
	case "Inspector.targetCrashed": // or it was stopped
		a.workerEnded(session)
		// The next one is then attached to as this was, before its first line.
		_ = a.v.postCDP("", "Target.detachFromTarget", map[string]any{"sessionId": session})
	}
}

func (a *agent) workerEnded(session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.pauses, session)
	if a.worker == session {
		a.worker, a.ready = "", make(chan struct{})
	}
}

// workerStarted gives a worker the shim, before its first line if it is waiting.
func (a *agent) workerStarted(session string, waiting bool, pauses <-chan struct{}) {
	ctx, cancel := context.WithTimeout(a.x.ctx, 10*time.Second)
	defer cancel()
	var err error
	if waiting {
		err = a.shimAtStart(ctx, session, pauses)
	} else {
		err = a.shimLate(ctx, session)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, there := a.pauses[session]; !there || err != nil {
		return // it is gone again, or fails by itself
	}
	delete(a.pauses, session)
	a.worker = session
	close(a.ready)
}

func (a *agent) shimAtStart(ctx context.Context, session string, pauses <-chan struct{}) error {
	// Lets it run, whatever happens here.
	defer a.v.postCDP(session, "Runtime.runIfWaitingForDebugger", nil)
	defer a.v.postCDP(session, "Debugger.disable", nil)
	// Chromium's functions come only right before the script.
	for _, c := range []struct {
		method string
		params any
	}{
		{"Debugger.enable", nil},
		{"Debugger.setInstrumentationBreakpoint", map[string]any{"instrumentation": "beforeScriptExecution"}},
		{"Runtime.runIfWaitingForDebugger", nil},
	} {
		if err := a.v.cdpSession(ctx, session, c.method, c.params, nil); err != nil {
			return err
		}
	}
	for {
		select {
		case <-pauses:
		case <-ctx.Done():
			return ctx.Err()
		}
		done, err := a.shim(ctx, session)
		if err != nil || done {
			return err
		}
		if err := a.v.cdpSession(ctx, session, "Debugger.resume", nil, nil); err != nil {
			return err
		}
	}
}

// shimLate is for a worker that was running before we came. One that is only
// starting has no chrome object yet, and does not run timers either.
func (a *agent) shimLate(ctx context.Context, session string) error {
	for {
		done, err := a.shim(ctx, session)
		if err != nil || done {
			return err
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
}

// shim gives the shim to a worker, if that can take it yet. A worker that is
// stopped answers this, but settles no promise.
func (a *agent) shim(ctx context.Context, session string) (done bool, err error) {
	var r struct {
		Result struct {
			Value bool `json:"value"`
		} `json:"result"`
	}
	err = a.v.cdpSession(ctx, session, "Runtime.evaluate", map[string]any{
		"expression": "!!globalThis.chrome?.tabs && ((" + extensionShim + ")(), true)", "returnByValue": true,
	}, &r)
	return r.Result.Value, err
}

// wake waits until the worker runs, and has it started if it does not.
func (a *agent) wake(ctx context.Context) error {
	if !a.about.Worker {
		return nil
	}
	if err := a.v.CDP(ctx, "ServiceWorker.enable", nil, nil); err != nil {
		return err
	}
	defer a.v.postCDP("", "ServiceWorker.disable", nil)
	for {
		a.mu.Lock()
		worker, starting, ready := a.worker, len(a.pauses) > 0, a.ready
		a.mu.Unlock()
		if worker != "" {
			return nil
		}
		if !starting {
			// Of one just installed Chromium may not know yet.
			if err := a.v.CDP(ctx, "ServiceWorker.startWorker", map[string]any{"scopeURL": extensionScheme + a.id + "/"}, nil); err != nil {
				return err
			}
		}
		select {
		case <-ready:
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// shim has what an extension finds in chrome.tabs also be in the pages of extensions
// that the view goes to from now on, and in the one it shows. call is CDP or postCDP:
// where it does not wait, a page that comes at once may be without it for a moment.
func (v *View) shim(call func(method string, params any) error) error {
	if v.profile.extensions.Load() == nil {
		return nil
	}
	v.mu.Lock()
	was := v.shimmed
	v.shimmed = true
	v.mu.Unlock()
	if was {
		return nil
	}
	script := "(" + extensionShim + ")()"
	for _, c := range []struct {
		method string
		params any
	}{
		{"Page.enable", nil},
		{"Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": script}},
		{"Runtime.evaluate", map[string]any{"expression": script}},
	} {
		if err := call(c.method, c.params); err != nil {
			return err
		}
	}
	return nil
}

// shimmedFirst is shim for a page that is to come once this returns.
func (v *View) shimmedFirst(ctx context.Context) error {
	return v.shim(func(method string, params any) error { return v.CDP(ctx, method, params, nil) })
}

// shimmedSoon is shim where nothing may be waited for.
func (v *View) shimmedSoon() {
	_ = v.shim(func(method string, params any) error { return v.postCDP("", method, params) })
}
