package ggcef

import (
	"context"
	"errors"
	"fmt"
)

// SidePanel is the page an extension has beside the tabs.
type SidePanel struct {
	Extension string // its id
	Name      string // the extension's
	URL       string // empty if it has none for the tab
	Tab       *View  // the only one it is for, or nil for all
}

// SidePanel is what an extension's panel is to show while tab is. A host that has it
// open asks again once another tab is shown and with ExtensionHandler.ActionsChanged.
func (x *Extensions) SidePanel(ctx context.Context, extension string, tab *View) (SidePanel, error) {
	id, err := tab.TabID(ctx)
	if err != nil {
		return SidePanel{}, err
	}
	x.mu.Lock()
	a := x.agents[extension]
	x.mu.Unlock()
	if a == nil {
		return SidePanel{}, fmt.Errorf("ggcef: no extension %q", extension)
	}
	var is struct {
		URL string `json:"url"`
		Own bool   `json:"own"`
	}
	if err := a.v.Eval(ctx, fmt.Sprintf(`ggcef.panel(%d)`, id), &is); err != nil {
		return SidePanel{}, err
	}
	p := SidePanel{Extension: extension, Name: a.about.Name, URL: is.URL}
	if is.Own {
		p.Tab = tab
	}
	return p, nil
}

func (x *Extensions) openPanel(ctx context.Context, a *agent, tab *View) error {
	if x.h.OpenSidePanel == nil {
		return errUnsupported
	}
	p, err := x.SidePanel(ctx, a.id, tab)
	if err != nil {
		return err
	}
	if p.URL == "" {
		return errors.New("No active side panel for the tab.") //nolint:staticcheck // Chrome's words
	}
	if err := x.h.OpenSidePanel(ctx, p); err != nil {
		return err
	}
	x.tellPanel("panelOpened", p)
	return nil
}

func (x *Extensions) closePanel(ctx context.Context, a *agent, tab *View) error {
	if x.h.CloseSidePanel == nil {
		return errUnsupported
	}
	return x.h.CloseSidePanel(ctx, a.id, tab)
}

// SidePanelClosed is for the host to call when a panel is not shown any more.
func (x *Extensions) SidePanelClosed(p SidePanel) { x.tellPanel("panelClosed", p) }

func (x *Extensions) tellPanel(event string, p SidePanel) {
	tab := 0
	if p.Tab != nil {
		p.Tab.mu.Lock()
		tab = p.Tab.tabID
		p.Tab.mu.Unlock()
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if a := x.agents[p.Extension]; a != nil {
		a.post("emit", map[string]any{"event": event, "tab": tab, "path": p.URL})
	}
}
