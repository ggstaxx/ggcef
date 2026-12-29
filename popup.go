package ggcef

import (
	"encoding/json"
	"errors"
	"sync"
)

// Disposition is where a popup is meant to be.
type Disposition int

const (
	ForegroundTab Disposition = 3
	BackgroundTab Disposition = 4
	SmallWindow   Disposition = 5 // without the browser's own bars
	NewWindow     Disposition = 6
)

// Popup is a tab or window that a page or its user opens. It is in the profile of
// the page, which it knows as window.opener where the page wants that.
type Popup struct {
	URL         string
	Disposition Disposition
	// Width and Height are what the page asks for, in logical pixels. 0 if it
	// does not.
	Width, Height int

	view *View
	mu   sync.Mutex
	over bool // the handler has returned
}

// Open takes the popup as a view with these options, of which the URL is the
// popup's own. It does not wait, and has to be called before Handler.Popup
// returns: one that was not taken by then is closed.
//
// A page can close the view it opened, with window.close: see Handler.Closed.
func (p *Popup) Open(o ViewOptions) (*View, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.over {
		return nil, errors.New("ggcef: Handler.Popup has returned, or the popup was opened")
	}
	p.over = true
	p.view.h = o.Handler
	return p.view, p.view.post("adopt", o.params())
}

// OpenLink has Handler.Popup asked for a tab with url in it, as if the user had
// opened a link on the page so.
func (v *View) OpenLink(url string) error {
	return v.post("open_link", map[string]any{"url": url})
}

// askPopup runs on the reading goroutine, which has not seen anything of the
// popup before.
func (v *View) askPopup(params json.RawMessage) {
	var m struct {
		View          uint32
		URL           string
		Disposition   Disposition
		Width, Height int
	}
	deliver(params, &m, func() {
		w := newView(v.profile, Handler{})
		w.id = m.View
		v.p.mu.Lock()
		v.p.views[w.id] = w
		v.p.mu.Unlock()
		p := &Popup{URL: m.URL, Disposition: m.Disposition, Width: m.Width, Height: m.Height, view: w}
		call(v.h.Popup, p)
		p.mu.Lock()
		defer p.mu.Unlock()
		if !p.over {
			p.over = true
			w.h.Navigation = func(n *Navigation) { _ = n.Deny() }
			_ = w.Close()
		}
	})
}
