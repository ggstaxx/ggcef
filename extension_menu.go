package ggcef

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// MenuItem is what an extension has added to a menu.
type MenuItem struct {
	Extension string // its id
	Title     string
	Separator bool
	Disabled  bool
	Checkable bool // a checkbox or one of several choices, of which Checked are on
	Checked   bool
	Items     []MenuItem // of a menu in the menu, which can not be clicked itself

	click func(context.Context) error
}

// Click tells the extension that the user has chosen the item. It counts as a click
// on the extension's action does: see Extensions.Click.
func (i MenuItem) Click(ctx context.Context) error {
	if i.click == nil || i.Disabled {
		return nil
	}
	return i.click(ctx)
}

// menuItem is one as the extension made it. Its ids are JSON, for 1 is not "1".
type menuItem struct {
	ID       json.RawMessage `json:"id"`
	Parent   json.RawMessage `json:"parentId"`
	Type     string          `json:"type"`
	Title    string          `json:"title"`
	Contexts []string        `json:"contexts"`
	Enabled  bool            `json:"enabled"`
	Visible  bool            `json:"visible"`
	Checked  bool            `json:"checked"`
	Pages    []string        `json:"documentUrlPatterns"`
	Targets  []string        `json:"targetUrlPatterns"`
}

func newMenuItem() *menuItem {
	return &menuItem{Type: "normal", Contexts: []string{"page"}, Enabled: true, Visible: true}
}

func (i *menuItem) is(contexts ...string) bool {
	return slices.ContainsFunc(i.Contexts, func(c string) bool { return slices.Contains(contexts, c) })
}

func (i *menuItem) checkable() bool { return i.Type == "checkbox" || i.Type == "radio" }

// menu is all that an extension has added, each after its parent.
type menu []*menuItem

func (m menu) find(id json.RawMessage) *menuItem {
	if len(id) == 0 {
		return nil
	}
	if i := slices.IndexFunc(m, func(i *menuItem) bool { return bytes.Equal(i.ID, id) }); i >= 0 {
		return m[i]
	}
	return nil
}

func (m menu) children(parent json.RawMessage) (items menu) {
	for _, i := range m {
		if bytes.Equal(i.Parent, parent) {
			items = append(items, i)
		}
	}
	return items
}

// settle has one of each run of radio items be on: that which just was turned on, or
// the last of those that are, or the first.
func (m menu) settle(parent json.RawMessage, on *menuItem) {
	var run menu
	end := func() {
		if len(run) == 0 {
			return
		}
		is := run[0]
		for _, i := range run {
			if i.Checked {
				is = i
			}
		}
		if on != nil && on.Checked && slices.Contains(run, on) {
			is = on
		}
		for _, i := range run {
			i.Checked = i == is
		}
		run = nil
	}
	for _, i := range m.children(parent) {
		if i.Type != "radio" {
			end()
			continue
		}
		run = append(run, i)
	}
	end()
}

func (m menu) without(id json.RawMessage) menu {
	for _, c := range m.children(id) {
		m = m.without(c.ID)
	}
	return slices.DeleteFunc(m, func(i *menuItem) bool { return bytes.Equal(i.ID, id) })
}

// change is what chrome.contextMenus does. Chromium has checked it before.
func (m *menu) change(method string, params json.RawMessage) error {
	var p struct {
		ID    json.RawMessage `json:"id"`
		Props json.RawMessage `json:"props"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return err
	}
	set := func(i *menuItem) error {
		if err := json.Unmarshal(p.Props, i); err != nil {
			return err
		}
		if string(i.Parent) == "null" {
			i.Parent = nil
		}
		return nil
	}
	switch method {
	case "menuCreate":
		i := newMenuItem()
		if err := set(i); err != nil {
			return err
		}
		*m = append(*m, i)
		m.settle(i.Parent, i)
	case "menuUpdate":
		i := m.find(p.ID)
		if i == nil {
			return fmt.Errorf("Cannot find menu item with id %s", strings.Trim(string(p.ID), `"`)) //nolint:staticcheck // Chrome's words
		}
		was := i.Parent
		if err := set(i); err != nil {
			return err
		}
		i.ID = p.ID
		m.settle(was, nil)
		m.settle(i.Parent, i)
	case "menuRemove":
		if i := m.find(p.ID); i != nil {
			*m = m.without(p.ID)
			m.settle(i.Parent, nil)
		}
	case "menuRemoveAll":
		*m = nil
	}
	return nil
}

// ExtensionItems are what extensions have added to the menu: an item each, which has a
// menu of its own if there are several. The tabs are to be known by Extensions.SetTabs.
func (m *ContextMenu) ExtensionItems() []MenuItem {
	x := m.view.profile.extensions.Load()
	if x == nil {
		return nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	var items []MenuItem
	for id, all := range x.menus {
		a := x.agents[id]
		if a == nil {
			continue
		}
		b := menuBuilder{x: x, a: a, all: all, selection: m.Selection, info: m.clicked(), view: m.view, frame: m.frame(), shows: m.has}
		items = append(items, b.entry()...)
	}
	slices.SortFunc(items, func(a, b MenuItem) int {
		return strings.Compare(a.Title+"\x00"+a.Extension, b.Title+"\x00"+b.Extension)
	})
	return items
}

// ActionMenu are the items of an extension for a menu of its action, on a right click.
func (x *Extensions) ActionMenu(extension string, tab *View) []MenuItem {
	address, _ := tab.shows()
	x.mu.Lock()
	defer x.mu.Unlock()
	a := x.agents[extension]
	if a == nil {
		return nil
	}
	b := menuBuilder{
		x: x, a: a, all: x.menus[extension], view: tab, info: map[string]any{"pageUrl": address, "editable": false},
		shows: func(i *menuItem) bool { return i.is("all", "action", "browser_action", "page_action") },
	}
	const most = 6 // chrome.contextMenus.ACTION_MENU_TOP_LEVEL_LIMIT
	items := b.build(nil)
	return items[:min(most, len(items))]
}

func (m *ContextMenu) frame() string {
	if m.FrameURL == m.PageURL {
		return ""
	}
	return m.FrameURL
}

// has is whether an item is for what is under the pointer.
func (m *ContextMenu) has(i *menuItem) bool {
	page := m.PageURL
	if m.FrameURL != "" {
		page = m.FrameURL
	}
	return m.hasContext(i) && matchesAny(i.Pages, page)
}

func (m *ContextMenu) hasContext(i *menuItem) bool {
	if i.is("all") || m.Selection != "" && i.is("selection") || m.Editable && i.is("editable") || m.frame() != "" && i.is("frame") {
		return true
	}
	if m.LinkURL != "" && i.is("link") && matchesAny(i.Targets, m.LinkURL) {
		return true
	}
	if kind := m.Media.kind(); kind != "" && i.is(kind) && matchesAny(i.Targets, m.SourceURL) {
		return true
	}
	return m.LinkURL == "" && m.Selection == "" && !m.Editable && m.Media == MediaNone && i.is("page")
}

func (t MediaType) kind() string {
	return map[MediaType]string{MediaImage: "image", MediaVideo: "video", MediaAudio: "audio"}[t]
}

// clicked is what a listener of onClicked is told of where it was.
func (m *ContextMenu) clicked() map[string]any {
	info := map[string]any{"pageUrl": m.PageURL, "editable": m.Editable}
	for key, s := range map[string]string{
		"mediaType": m.Media.kind(), "linkUrl": m.LinkURL, "srcUrl": m.SourceURL, "frameUrl": m.frame(), "selectionText": m.Selection,
	} {
		if s != "" {
			info[key] = s
		}
	}
	return info
}

type menuBuilder struct {
	x         *Extensions
	a         *agent
	all       menu
	shows     func(*menuItem) bool
	selection string
	info      map[string]any
	view      *View
	frame     string // the address of the frame, if it is not the page itself
}

// entry is the extension's one place in the menu of a page.
func (b menuBuilder) entry() []MenuItem {
	items := b.build(nil)
	if len(items) == 0 || len(items) == 1 && !items[0].Checkable {
		return items
	}
	return []MenuItem{{Extension: b.a.id, Title: b.a.about.Name, Items: items}}
}

func (b menuBuilder) build(parent json.RawMessage) (items []MenuItem) {
	for _, i := range b.all.children(parent) {
		if !i.Visible || !b.shows(i) {
			continue
		}
		if i.Type == "separator" {
			if n := len(items); n > 0 && !items[n-1].Separator {
				items = append(items, MenuItem{Extension: b.a.id, Separator: true})
			}
			continue
		}
		item := MenuItem{
			Extension: b.a.id, Title: i.shown(b.selection), Disabled: !i.Enabled,
			Checkable: i.checkable(), Checked: i.Checked, Items: b.build(i.ID),
		}
		if len(item.Items) == 0 {
			item.click = func(ctx context.Context) error { return b.click(ctx, i.ID) }
		}
		items = append(items, item)
	}
	if n := len(items); n > 0 && items[n-1].Separator {
		items = items[:n-1]
	}
	return items
}

// shown is the title without its marks for keys, and with what is selected for %s.
func (i *menuItem) shown(selection string) string {
	var s strings.Builder
	marked := false
	for _, r := range i.Title {
		if r == '&' && !marked {
			marked = true
			continue
		}
		marked = false
		s.WriteRune(r)
	}
	return shorten(strings.ReplaceAll(s.String(), "%s", shorten(selection, 50)), 75)
}

// shorten cuts s between words, to at most n characters.
func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	r = r[:n-1]
	for i := len(r) - 1; i > n/2; i-- {
		if unicode.IsSpace(r[i]) {
			r = r[:i]
			break
		}
	}
	return string(r) + "…"
}

func (b menuBuilder) click(ctx context.Context, id json.RawMessage) error {
	x, tab := b.x, 0
	if tabID, err := b.view.TabID(ctx); err == nil && x.view(tabID) != nil { // a popup is no tab
		tab = tabID
	}
	info := map[string]any{"menuItemId": id}
	for k, v := range b.info {
		info[k] = v
	}
	if tab != 0 {
		if frame, err := x.frameID(ctx, tab, b.frame); err == nil {
			info["frameId"] = frame
		}
	}
	x.mu.Lock()
	all := x.menus[b.a.id]
	i := all.find(id)
	if i == nil {
		x.mu.Unlock()
		return errors.New("ggcef: the item is gone")
	}
	if i.Parent != nil {
		info["parentMenuItemId"] = i.Parent
	}
	if i.checkable() {
		info["wasChecked"] = i.Checked
		i.Checked = i.Type == "radio" || !i.Checked
		info["checked"] = i.Checked
		all.settle(i.Parent, i)
	}
	x.mu.Unlock()
	return b.a.invoke(ctx, tab, map[string]any{"event": "menu", "tab": tab, "info": info})
}

// frameID is what extensions know the frame at an address by. The page itself is 0.
func (x *Extensions) frameID(ctx context.Context, tab int, address string) (id int, err error) {
	if address == "" {
		return 0, nil
	}
	c, err := x.p.companion(ctx)
	if err != nil {
		return 0, err
	}
	is, _ := json.Marshal(address)
	err = c.Eval(ctx, fmt.Sprintf(`chrome.webNavigation.getAllFrames({tabId: %d}).then(all => all.find(f => f.frameId && f.url === %s).frameId)`, tab, is), &id)
	return id, err
}

// ---- match patterns ----

func matchesAny(patterns []string, address string) bool {
	return len(patterns) == 0 || slices.ContainsFunc(patterns, func(p string) bool { return matches(p, address) })
}

// matches is whether an address is of a match pattern, as extensions write them:
// scheme://host/path, with a * for anything.
func matches(pattern, address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if pattern == "<all_urls>" {
		return slices.Contains([]string{"http", "https", "file", "ftp", "chrome-extension"}, scheme)
	}
	of, rest, ok := strings.Cut(pattern, "://")
	if !ok || of != scheme && (of != "*" || scheme != "http" && scheme != "https") {
		return false
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return false
	}
	host, path := strings.ToLower(rest[:slash]), rest[slash:]
	port := "*"
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
		host, port = host[:i], host[i+1:]
	}
	is := strings.ToLower(u.Hostname())
	if strings.Contains(is, ":") {
		is = "[" + is + "]"
	}
	switch suffix, sub := strings.CutPrefix(host, "*."); {
	case host == "*":
	case sub && (is == suffix || strings.HasSuffix(is, "."+suffix)):
	case !sub && is == host:
	default:
		return false
	}
	if port != "*" && port != u.Port() && (u.Port() != "" || port != map[string]string{"http": "80", "https": "443"}[scheme]) {
		return false
	}
	at := u.EscapedPath()
	if at == "" {
		at = "/"
	}
	if u.RawQuery != "" || u.ForceQuery {
		at += "?" + u.RawQuery
	}
	return glob(path, at)
}

// glob matches all of s, with * for any number of characters.
func glob(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	first, last := parts[0], parts[len(parts)-1]
	if len(parts) == 1 {
		return s == pattern
	}
	if len(s) < len(first)+len(last) || !strings.HasPrefix(s, first) || !strings.HasSuffix(s, last) {
		return false
	}
	s = s[len(first) : len(s)-len(last)]
	for _, p := range parts[1 : len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return true
}
