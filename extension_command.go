package ggcef

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Shortcut is keys pressed together. Key is as extensions write it: a letter in upper
// case, a digit, F1 to F12, Comma, Period, Home, End, PageUp, PageDown, Space, Insert,
// Delete, Up, Down, Left, Right, or one of a keyboard's media keys, as MediaPlayPause.
type Shortcut struct {
	Ctrl, Alt, Shift, Meta bool // Meta is Command on macOS
	Key                    string
}

func (s Shortcut) String() string {
	var keys []string
	for _, k := range []struct {
		held bool
		name string
	}{{s.Ctrl, "Ctrl"}, {s.Alt, "Alt"}, {s.Shift, "Shift"}, {s.Meta, "Meta"}, {s.Key != "", s.Key}} {
		if k.held {
			keys = append(keys, k.name)
		}
	}
	return strings.Join(keys, "+")
}

// parseShortcut reads that of a manifest, where Ctrl is Command on macOS.
func parseShortcut(text string, mac bool) (s Shortcut, ok bool) {
	for part := range strings.SplitSeq(text, "+") {
		switch part = strings.TrimSpace(part); part {
		case "Ctrl":
			s.Ctrl, s.Meta = s.Ctrl || !mac, s.Meta || mac
		case "MacCtrl":
			s.Ctrl = true
		case "Command", "Search":
			s.Meta = true
		case "Alt", "Option":
			s.Alt = true
		case "Shift":
			s.Shift = true
		case "":
			return Shortcut{}, false
		default:
			if s.Key != "" {
				return Shortcut{}, false
			}
			s.Key = part
		}
	}
	return s, s.Key != ""
}

// Command is something an extension does on a shortcut.
type Command struct {
	Extension   string // its id
	Name        string
	Description string   // empty for the click on the extension's action
	Shortcut    Shortcut // without a Key if it has none, or another extension has that
	Global      bool     // it is meant to work while another application has the focus
}

// Commands are those of all extensions. Views run them by themselves on the keys that
// webview gives them; a host that has the focus elsewhere can use View.RunShortcut, and
// one that lets its users choose the keys RunCommand.
func (x *Extensions) Commands() []Command {
	x.mu.Lock()
	defer x.mu.Unlock()
	var all []Command
	for _, a := range x.agents {
		for _, c := range a.about.Commands {
			s, _ := parseShortcut(c.Key, a.about.Mac)
			all = append(all, Command{Extension: a.id, Name: c.Name, Description: c.Description, Shortcut: s, Global: c.Global})
		}
	}
	slices.SortFunc(all, func(a, b Command) int {
		return strings.Compare(a.Extension+"\x00"+a.Name, b.Extension+"\x00"+b.Name)
	})
	return all
}

// RunCommand tells an extension that the user wants its command while tab is shown. It
// counts as a click on its action does. That of the action itself is the click, with
// ExtensionHandler.OpenPopup for one that has a popup.
func (x *Extensions) RunCommand(ctx context.Context, extension, name string, tab *View) error {
	x.mu.Lock()
	a := x.agents[extension]
	x.mu.Unlock()
	if a == nil {
		return fmt.Errorf("ggcef: no extension %q", extension)
	}
	id, err := tab.TabID(ctx)
	if err != nil {
		return err
	}
	switch name {
	case "_execute_action", "_execute_browser_action", "_execute_page_action":
		now, err := a.action(ctx, id)
		if err != nil {
			return err
		}
		if now.Popup != "" && now.Enabled && x.h.OpenPopup != nil && !now.Panel {
			return x.h.OpenPopup(ctx, extension)
		}
		_, err = x.Click(ctx, extension, tab)
		return err
	}
	return a.invoke(ctx, id, map[string]any{"event": "command", "tab": id, "name": name})
}

// RunShortcut runs the command that an extension has on these keys, for the tab that is
// shown, and is false if none has. It does not wait, and may be called from anywhere.
func (v *View) RunShortcut(s Shortcut) bool {
	x := v.profile.extensions.Load()
	if x == nil || s.Key == "" {
		return false
	}
	commands := x.Commands()
	i := slices.IndexFunc(commands, func(c Command) bool { return c.Shortcut == s })
	if i < 0 {
		return false
	}
	tab := x.shown()
	if tab == nil {
		return false
	}
	go func() { _ = x.RunCommand(x.ctx, commands[i].Extension, commands[i].Name, tab) }()
	return true
}
