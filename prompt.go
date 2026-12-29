package ggcef

import (
	"context"
	"encoding/json"
)

type JSDialogKind string

const (
	Alert   JSDialogKind = "alert"
	Confirm JSDialogKind = "confirm"
	Prompt  JSDialogKind = "prompt" // for a text
	// BeforeUnload is whether to leave a page that says it has something to
	// lose. It has no message: a page can not choose one any more.
	BeforeUnload JSDialogKind = "before_unload"
)

// JSDialog is asked for by a script, all of which wait meanwhile. The user should
// see that it is the page's and not the application's.
type JSDialog struct {
	Kind    JSDialogKind
	URL     string // of the page or the frame that asks; none for BeforeUnload
	Message string
	Default string // the text to begin a Prompt with
	Reload  bool   // the page of BeforeUnload is to be loaded anew, not left

	*Question
}

// Accept says OK, with the text for a Prompt, or to leave the page.
func (d *JSDialog) Accept(text string) error {
	return d.answer("answer_js_dialog", map[string]any{"yes": true, "text": text})
}

// Dismiss cancels, or stays on the page.
func (d *JSDialog) Dismiss() error {
	return d.answer("answer_js_dialog", map[string]any{"yes": false})
}

// PermissionKind is something a site has to be allowed. These are the common ones.
type PermissionKind string

const (
	Microphone        PermissionKind = "microphone"
	Camera            PermissionKind = "camera"
	Screen            PermissionKind = "screen" // all of it: there is nothing to choose
	SystemAudio       PermissionKind = "system_audio"
	Geolocation       PermissionKind = "geolocation"
	Notifications     PermissionKind = "notifications"
	Clipboard         PermissionKind = "clipboard" // to read it
	LocalFonts        PermissionKind = "local_fonts"
	MIDI              PermissionKind = "midi"
	MultipleDownloads PermissionKind = "multiple_downloads"
	WindowManagement  PermissionKind = "window_management"
	StorageAccess     PermissionKind = "storage_access" // cookies of its own in a page of another site
	LocalNetwork      PermissionKind = "local_network"
	LoopbackNetwork   PermissionKind = "loopback_network" // this computer
	IdleDetection     PermissionKind = "idle_detection"
	PointerLock       PermissionKind = "pointer_lock"
	KeyboardLock      PermissionKind = "keyboard_lock"
	// OtherPermission is one that this version has no name for.
	OtherPermission PermissionKind = "other"
)

// Permission is a site asking to be allowed all of Kinds.
//
// Chromium remembers Allow and Deny in the profile and does not ask again, but
// for the camera, the microphone and the screen, for which it always does. See
// Profile.SetPermission.
type Permission struct {
	Origin string // "https://example.com/"
	Kinds  []PermissionKind

	*Question
}

func (p *Permission) Allow() error { return p.result("allow") }
func (p *Permission) Deny() error  { return p.result("deny") }

// Dismiss denies it for now. The site may ask again, though Chromium keeps one
// from asking whose questions are always dismissed.
func (p *Permission) Dismiss() error { return p.result("dismiss") }

func (p *Permission) result(r string) error {
	return p.answer("answer_permission", map[string]any{"result": r})
}

type PermissionState string

const (
	PermissionAsk   PermissionState = "ask" // as if it had never been asked for
	PermissionAllow PermissionState = "allow"
	PermissionDeny  PermissionState = "deny"
)

// SetPermission changes what the profile remembers that a site may do. It fails
// for a kind that is not remembered.
func (pr *Profile) SetPermission(ctx context.Context, origin string, kind PermissionKind, state PermissionState) error {
	return pr.p.call(ctx, 0, "set_permission", map[string]any{"profile": pr.id, "origin": origin, "kind": kind, "state": state})
}

// Unresponsive is a page that hangs. The question is withdrawn if it goes on by
// itself.
type Unresponsive struct{ *Question }

// Wait has it asked again if the page still hangs after a while.
func (u *Unresponsive) Wait() error {
	return u.answer("answer_unresponsive", map[string]any{"end": false})
}

// End ends the page's process. Handler.Crashed is next, of each view that the
// process has a page of.
func (u *Unresponsive) End() error {
	return u.answer("answer_unresponsive", map[string]any{"end": true})
}

type CrashReason string

const (
	CrashCrashed      CrashReason = "crashed"
	CrashKilled       CrashReason = "killed" // by the system or the user, or by Unresponsive.End
	CrashOutOfMemory  CrashReason = "out_of_memory"
	CrashLaunchFailed CrashReason = "launch_failed"
	CrashIntegrity    CrashReason = "integrity_failure"
	CrashAbnormal     CrashReason = "abnormal"
)

// Crash is the end of the process that a page ran in.
type Crash struct {
	Reason CrashReason `json:"reason"`
	Code   int         `json:"code"` // an exit code or a signal
	Text   string      `json:"text"` // Chromium's name for it
}

// ---- from the helper, on the reading goroutine ----

func (v *View) askJSDialog(params json.RawMessage) {
	var p struct {
		ID                    uint32
		Kind                  JSDialogKind
		URL, Message, Default string
		Reload                bool
	}
	deliver(params, &p, func() {
		d := &JSDialog{Kind: p.Kind, URL: p.URL, Message: p.Message, Default: p.Default, Reload: p.Reload, Question: v.question(p.ID)}
		switch {
		case v.h.JSDialog != nil:
			v.h.JSDialog(d)
		case d.Kind == BeforeUnload:
			_ = d.Accept("")
		default:
			_ = d.Dismiss()
		}
	})
}

func (v *View) askPermission(params json.RawMessage) {
	var p struct {
		ID     uint32
		Origin string
		Kinds  []PermissionKind
	}
	deliver(params, &p, func() {
		q := &Permission{Origin: p.Origin, Kinds: p.Kinds, Question: v.question(p.ID)}
		if v.h.Permission == nil {
			_ = q.Dismiss()
			return
		}
		v.h.Permission(q)
	})
}

func (v *View) askUnresponsive(params json.RawMessage) {
	var p struct{ ID uint32 }
	deliver(params, &p, func() {
		u := &Unresponsive{v.question(p.ID)}
		if v.h.Unresponsive == nil {
			_ = u.Wait()
			return
		}
		v.h.Unresponsive(u)
	})
}
