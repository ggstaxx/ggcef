package webview

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ggstaxx/ggcef"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
)

// dialogs are those of the window the page is in, if any.
func (v *View) dialogs() platform.Dialogs {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.node != nil && v.node.host != nil {
		return v.node.host.Dialogs()
	}
	return platform.NativeDialogs()
}

// AskDownload asks the user where to save d. It is what happens to a download
// when the application's Handler has no Download, and does not block.
func (v *View) AskDownload(d *ggcef.Download) {
	go func() {
		path, err := v.dialogs().SaveFile(platform.FileDialog{FileName: d.Name})
		if err != nil {
			_ = d.Cancel()
			return
		}
		_ = d.Save(path)
	}()
}

// AskFiles asks the user for the files a page wants. It is what happens when the
// application's Handler has no FileDialog, and does not block.
func (v *View) AskFiles(d *ggcef.FileDialog) {
	go func() {
		o := platform.FileDialog{Title: d.Title, Filters: filters(d.Accept)}
		if s, err := os.Stat(d.Path); err == nil && s.IsDir() {
			o.Directory = d.Path
		} else if d.Path != "" {
			if dir, name := filepath.Split(d.Path); filepath.IsAbs(dir) {
				o.Directory, o.FileName = dir, name
			} else {
				o.FileName = name
			}
		}
		var paths []string
		var err error
		one := func(ask func(platform.FileDialog) (string, error)) {
			var path string
			if path, err = ask(o); err == nil {
				paths = []string{path}
			}
		}
		switch ask := v.dialogs(); d.Mode {
		case ggcef.OpenFiles:
			paths, err = ask.OpenFiles(o)
		case ggcef.OpenFolder:
			one(ask.PickFolder)
		case ggcef.SaveFile:
			one(ask.SaveFile)
		default:
			one(ask.OpenFile)
		}
		if err != nil {
			paths = nil
		}
		_ = d.Choose(paths...)
	}()
}

// filters is one filter for all a page takes, as Chromium's own dialog has. It is
// none when the extensions of a type are not known.
func filters(accept []ggcef.FileType) []platform.FileFilter {
	var f platform.FileFilter
	var names []string
	for _, t := range accept {
		if len(t.Extensions) == 0 {
			return nil
		}
		for _, e := range t.Extensions {
			f.Extensions = append(f.Extensions, strings.TrimPrefix(e, "."))
		}
		if t.Description != "" {
			names = append(names, t.Description)
		}
	}
	if len(f.Extensions) == 0 {
		return nil
	}
	if f.Name = strings.Join(names, ", "); len(names) < len(accept) {
		f.Name = "*." + strings.Join(f.Extensions, ", *.")
	}
	return []platform.FileFilter{f}
}

// ShowMenu shows a context menu of items where the page asked for one. m is
// canceled when it closes without an answer.
//
// An application's own Handler.ContextMenu can call it, with MenuItems and more.
func (v *View) ShowMenu(m *ggcef.ContextMenu, items []ggui.MenuItem) {
	v.mu.Lock()
	n, port := v.node, v.port
	v.mu.Unlock()
	if n == nil || len(items) == 0 || !port.Post(func(u ggui.UI) { n.showMenu(u, m, items) }) {
		_ = m.Cancel()
	}
}

// ExtensionItems are what extensions have added to a menu, as ggcef's
// ContextMenu.ExtensionItems and Extensions.ActionMenu tell of them.
func ExtensionItems(of []ggcef.MenuItem) []ggui.MenuItem {
	var items []ggui.MenuItem
	for _, i := range of {
		var item ggui.MenuItem
		switch {
		case i.Separator:
			item = ggui.MenuSeparator()
		case len(i.Items) > 0:
			item = ggui.Menu(i.Title, ExtensionItems(i.Items)...)
		default:
			item = ggui.MenuAction(i.Title, "", func() {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					_ = i.Click(ctx)
				}()
			})
		}
		if i.Disabled {
			item.Enabled = ggui.Const(false)
		}
		if i.Checkable {
			item.Checked = ggui.Const(i.Checked)
		}
		items = append(items, item)
	}
	return items
}

// MenuItems is what a browser offers for m, with what extensions have added: the page's
// own when the application's Handler has no ContextMenu.
func (v *View) MenuItems(m *ggcef.ContextMenu) []ggui.MenuItem {
	var items []ggui.MenuItem
	add := func(group ...ggui.MenuItem) {
		if len(group) == 0 {
			return
		}
		if len(items) > 0 {
			items = append(items, ggui.MenuSeparator())
		}
		items = append(items, group...)
	}
	action := func(label string, enabled bool, run func()) ggui.MenuItem {
		i := ggui.MenuAction(label, "", run)
		if !enabled {
			i.Enabled = ggui.Const(false)
		}
		return i
	}
	command := func(label string, enabled bool, c ggcef.MenuCommand) ggui.MenuItem {
		return action(label, enabled, func() { _ = m.Run(c) })
	}
	copied := func(label, text string) ggui.MenuItem {
		return action(label, true, func() { v.copy(text) })
	}
	saved := func(label, url string) ggui.MenuItem {
		return action(label, true, func() { _ = v.StartDownload(url) })
	}

	if m.Misspelled != "" {
		var group []ggui.MenuItem
		for i, s := range m.Suggestions {
			group = append(group, command(s, true, ggcef.CommandSuggestion(i)))
		}
		add(append(group, command("Add to Dictionary", true, ggcef.CommandAddToDictionary))...)
	}
	if m.LinkURL != "" {
		var group []ggui.MenuItem
		if v.app.Popup != nil {
			group = append(group, action("Open Link in New Tab", true, func() { _ = v.OpenLink(m.LinkURL) }))
		}
		add(append(group, saved("Save Link As…", m.LinkURL), copied("Copy Link", m.LinkURL))...)
	}
	if m.SourceURL != "" {
		name := map[ggcef.MediaType]string{ggcef.MediaImage: "Image", ggcef.MediaVideo: "Video", ggcef.MediaAudio: "Audio"}[m.Media]
		if name != "" {
			add(saved("Save "+name+" As…", m.SourceURL), copied("Copy "+name+" Address", m.SourceURL))
		}
	}
	can := func(s ggcef.EditState) bool { return m.Can&s != 0 }
	switch {
	case m.Editable:
		add(command("Undo", can(ggcef.CanUndo), ggcef.CommandUndo), command("Redo", can(ggcef.CanRedo), ggcef.CommandRedo))
		add(command("Cut", can(ggcef.CanCut), ggcef.CommandCut), command("Copy", can(ggcef.CanCopy), ggcef.CommandCopy),
			command("Paste", can(ggcef.CanPaste), ggcef.CommandPaste),
			command("Paste and Match Style", can(ggcef.CanPaste), ggcef.CommandPasteMatchStyle),
			command("Select All", can(ggcef.CanSelectAll), ggcef.CommandSelectAll))
	case m.Selection != "":
		add(command("Copy", can(ggcef.CanCopy), ggcef.CommandCopy))
	case len(items) == 0:
		v.mu.Lock()
		l := v.loading
		v.mu.Unlock()
		add(action("Back", l.CanGoBack, func() { _ = v.Back() }), action("Forward", l.CanGoForward, func() { _ = v.Forward() }),
			action("Reload", true, func() { _ = v.Reload(false) }))
	}
	add(ExtensionItems(m.ExtensionItems())...)
	return items
}

// copy puts text on the clipboard. UI goroutine.
func (v *View) copy(text string) {
	if v.node != nil && v.node.host != nil {
		v.node.host.Clipboard().Write(text)
	}
}
