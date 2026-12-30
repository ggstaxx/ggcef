package ggcef

import (
	"context"
	"encoding/json"
)

// Notification is what an extension tells its user outside of any page. One with the
// Extension and ID of another takes its place.
type Notification struct {
	Extension string `json:"-"` // its id
	Name      string `json:"-"` // the extension's
	ID        string `json:"-"`

	Title    string             `json:"title"`
	Message  string             `json:"message"`
	Context  string             `json:"contextMessage"` // less important than Message
	Icon     []byte             `json:"icon"`           // a PNG; empty if it could not be read
	Image    []byte             `json:"image"`          // one more, larger
	Buttons  []string           `json:"buttons"`        // two at most
	Items    []NotificationItem `json:"items"`
	Progress *int               `json:"progress"`           // in percent
	Priority int                `json:"priority"`           // from -2 to 2
	Stays    bool               `json:"requireInteraction"` // until the user has done something about it
	Silent   bool               `json:"silent"`

	x *Extensions
}

// NotificationItem is a line of a list.
type NotificationItem struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

// Click tells the extension that the user has clicked on it.
func (n *Notification) Click(ctx context.Context) error {
	return n.tell(ctx, map[string]any{"event": "noteClicked"})
}

// ClickButton is Click for one of Buttons.
func (n *Notification) ClickButton(ctx context.Context, i int) error {
	return n.tell(ctx, map[string]any{"event": "noteButton", "button": i})
}

// Closed tells the extension that it is not shown any more, by the user or by itself.
func (n *Notification) Closed(ctx context.Context, byUser bool) error {
	n.x.mu.Lock()
	is := n.x.notes[n.Extension][n.ID] == n
	if is {
		delete(n.x.notes[n.Extension], n.ID)
	}
	n.x.mu.Unlock()
	if !is {
		return nil // another has taken its place, or the extension did it
	}
	return n.tell(ctx, map[string]any{"event": "noteClosed", "byUser": byUser})
}

func (n *Notification) tell(ctx context.Context, e map[string]any) error {
	n.x.mu.Lock()
	a := n.x.agents[n.Extension]
	n.x.mu.Unlock()
	if a == nil {
		return nil
	}
	e["id"] = n.ID
	return a.tell(ctx, e)
}

// notify is what chrome.notifications does.
func (x *Extensions) notify(a *agent, method string, params json.RawMessage) (any, error) {
	var p struct {
		ID   string          `json:"id"`
		Note json.RawMessage `json:"note"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	n := &Notification{Extension: a.id, Name: a.about.Name, ID: p.ID, x: x}
	x.mu.Lock()
	was := x.notes[a.id][p.ID]
	switch method {
	case "notes":
		defer x.mu.Unlock()
		ids := map[string]bool{}
		for id := range x.notes[a.id] {
			ids[id] = true
		}
		return ids, nil
	case "unnotify":
		delete(x.notes[a.id], p.ID)
		x.mu.Unlock()
		if was != nil && x.h.CloseNotification != nil {
			x.h.CloseNotification(was)
		}
		return was != nil, nil
	case "renotify":
		if was == nil {
			x.mu.Unlock()
			return false, nil
		}
		*n = *was // but for what is said to be different
	}
	x.mu.Unlock()
	if err := json.Unmarshal(p.Note, n); err != nil {
		return nil, err
	}
	if x.h.Notify == nil {
		return true, nil // as where the user has them turned off
	}
	x.mu.Lock()
	if x.notes[a.id] == nil {
		x.notes[a.id] = map[string]*Notification{}
	}
	x.notes[a.id][p.ID] = n
	x.mu.Unlock()
	x.h.Notify(n)
	return true, nil
}
