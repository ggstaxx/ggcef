package webview

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/widget"
)

// prompt is something the user is asked in the window that shows the page. It
// waits for the page to be seen, so nobody is asked by one in the background.
type prompt struct {
	done    <-chan struct{} // closed when there is nothing to ask any more
	overlay func() ui.DialogOverlay
	dismiss func() // the user has closed it without an answer
}

// ask queues p. The user sees one at a time.
func (v *View) ask(p *prompt) {
	v.mu.Lock()
	v.prompts = append(v.prompts, p)
	v.mu.Unlock()
	v.changed()
	go func() {
		select {
		case <-p.done:
		case <-v.Done():
		}
		v.mu.Lock()
		for i, q := range v.prompts {
			if q == p {
				v.prompts = append(v.prompts[:i:i], v.prompts[i+1:]...)
				break
			}
		}
		v.mu.Unlock()
		v.changed()
	}()
}

// showPrompt has the window show what is first in the queue, if the page is seen.
func (n *node) showPrompt(u ggui.UI) {
	var first *prompt
	n.v.mu.Lock()
	if len(n.v.prompts) > 0 && n.v.visible {
		first = n.v.prompts[0]
	}
	n.v.mu.Unlock()
	if n.prompt == first {
		return
	}
	n.hidePrompt()
	if first == nil {
		return
	}
	n.prompt = first
	n.overlay = u.Present(first.overlay().Dismissible(false).CloseButton(false).OnDismiss(func() {
		if n.prompt == first { // or it was taken down, with the page
			first.dismiss()
		}
	}))
}

func (n *node) hidePrompt() {
	if n.prompt != nil {
		n.prompt = nil
		n.overlay.Dismiss()
	}
}

// site is who the page at address is, to a user who should not take what it says
// for the application's.
func site(address string) string {
	if u, err := url.Parse(address); err == nil && u.Host != "" {
		return u.Host
	}
	return "This page"
}

// brief is text a page chose, short enough to leave room for the buttons.
func brief(text string) string {
	const runes, lines = 1000, 15
	short := text
	if utf8.RuneCountInString(short) > runes {
		short = string([]rune(short)[:runes])
	}
	if l := strings.SplitN(short, "\n", lines+1); len(l) > lines {
		short = strings.Join(l[:lines], "\n")
	}
	if short != text {
		short += "…"
	}
	return short
}

func answer(label string, f func() error) *ui.ButtonWidget {
	return ui.Button(label, func(ggui.UI) { _ = f() })
}

// ShowJSDialog shows a dialog of the page's. It is what happens when the
// application's Handler has no JSDialog, and does not block.
func (v *View) ShowJSDialog(d *ggcef.JSDialog) {
	text := ggui.State(d.Default)
	accept := func() error { return d.Accept("") }
	v.ask(&prompt{done: d.Done(), dismiss: func() { _ = d.Dismiss() }, overlay: func() ui.DialogOverlay {
		says := site(d.URL) + " says"
		switch d.Kind {
		case ggcef.Alert:
			return ui.Dialog(says, nil).Description(brief(d.Message)).Footer(answer("OK", accept))
		case ggcef.Prompt:
			field := widget.AutoFocus(ui.TextField(text).OnSubmit(func(s string) { _ = d.Accept(s) }))
			return ui.Dialog(says, field).Description(brief(d.Message)).Footer(
				answer("Cancel", d.Dismiss).Outline(), ui.Button("OK", func(u ggui.UI) { _ = d.Accept(u.Peek(text)) }))
		case ggcef.BeforeUnload:
			title, leave := "Leave this page?", "Leave"
			if d.Reload {
				title, leave = "Reload this page?", "Reload"
			}
			return ui.Dialog(title, nil).Description("Changes you made may not be saved.").Footer(
				answer("Cancel", d.Dismiss).Outline(), answer(leave, accept))
		}
		return ui.Dialog(says, nil).Description(brief(d.Message)).Footer(answer("Cancel", d.Dismiss).Outline(), answer("OK", accept))
	}})
}

var wants = map[ggcef.PermissionKind]string{
	ggcef.Microphone:        "use your microphone",
	ggcef.Camera:            "use your camera",
	ggcef.Screen:            "see everything on your screen",
	ggcef.SystemAudio:       "hear what this computer plays",
	ggcef.Geolocation:       "know your location",
	ggcef.Notifications:     "show notifications",
	ggcef.Clipboard:         "see text and images copied to the clipboard",
	ggcef.LocalFonts:        "see the fonts on this computer",
	ggcef.MIDI:              "control and reprogram your MIDI devices",
	ggcef.MultipleDownloads: "download several files",
	ggcef.WindowManagement:  "manage windows on all your displays",
	ggcef.StorageAccess:     "use cookies and site data it has saved",
	ggcef.LocalNetwork:      "reach devices on your local network",
	ggcef.LoopbackNetwork:   "reach other programs on this computer",
	ggcef.IdleDetection:     "know when you are using this computer",
	ggcef.PointerLock:       "hide and take over the pointer",
	ggcef.KeyboardLock:      "take over the keyboard",
}

// AskPermission asks the user whether the site may do what it wants. It is what
// happens when the application's Handler has no Permission, and does not block.
func (v *View) AskPermission(q *ggcef.Permission) {
	v.ask(&prompt{done: q.Done(), dismiss: func() { _ = q.Dismiss() }, overlay: func() ui.DialogOverlay {
		var list []string
		for _, k := range q.Kinds {
			what := wants[k]
			if what == "" {
				what = "use: " + strings.ReplaceAll(string(k), "_", " ")
			}
			list = append(list, "• "+strings.ToUpper(what[:1])+what[1:])
		}
		return ui.Dialog(site(q.Origin)+" wants to", nil).Description(strings.Join(list, "\n")).Footer(
			answer("Block", q.Deny).Outline(), answer("Allow", q.Allow))
	}})
}

// AskUnresponsive asks the user whether to wait for a page that hangs. It is
// what happens when the application's Handler has no Unresponsive, and does not
// block.
func (v *View) AskUnresponsive(q *ggcef.Unresponsive) {
	v.ask(&prompt{done: q.Done(), dismiss: func() { _ = q.Wait() }, overlay: func() ui.DialogOverlay {
		return ui.Dialog("This page is not responding", nil).Description("You can wait for it, or end it and load it anew.").Footer(
			answer("End Page", q.End).Outline(), answer("Wait", q.Wait))
	}})
}

// ShowCrash offers to load a page anew whose process has ended. It is what happens
// when the application's Handler has no Crashed, and does not block.
func (v *View) ShowCrash(ggcef.Crash) {
	over := make(chan struct{})
	v.mu.Lock()
	if v.crash != nil {
		close(v.crash)
	}
	v.crash = over
	v.mu.Unlock()
	v.ask(&prompt{done: over, dismiss: func() { v.crashOver(over) }, overlay: func() ui.DialogOverlay {
		return ui.Dialog("This page has crashed", nil).Footer(
			answer("Close", func() error { v.crashOver(over); return nil }).Outline(),
			answer("Reload", func() error { v.crashOver(over); return v.Reload(false) }))
	}})
}

// crashOver takes the crash away that over is of, or any for nil.
func (v *View) crashOver(over chan struct{}) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.crash != nil && (over == nil || v.crash == over) {
		close(v.crash)
		v.crash = nil
	}
}
