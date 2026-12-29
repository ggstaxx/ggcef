package ggcef

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// Question is something that waits for an answer, of which only the first counts.
type Question struct {
	id   uint32
	view *View
	done chan struct{}
}

// Done is closed once there is nothing to answer any more: it was answered, or
// the page that asked is gone.
func (q *Question) Done() <-chan struct{} { return q.done }

func (v *View) question(id uint32) *Question {
	q := &Question{id: id, view: v, done: make(chan struct{})}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.asked[id] = q
	return q
}

// withdraw reports whether the question was open.
func (v *View) withdraw(id uint32) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	q := v.asked[id]
	if q == nil {
		return false
	}
	delete(v.asked, id)
	close(q.done)
	return true
}

func (v *View) withdrawAll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, q := range v.asked {
		close(q.done)
	}
	clear(v.asked)
}

// answer posts params with the question's id, unless it is too late.
func (q *Question) answer(method string, params map[string]any) error {
	if !q.view.withdraw(q.id) {
		return nil
	}
	params["id"] = q.id
	return q.view.post(method, params)
}

// Download is a file a page or its user wants to save. It waits, and nothing is
// kept of it, until Save.
type Download struct {
	URL  string `json:"url"`
	Name string `json:"name"` // what to call it, without a directory
	MIME string `json:"mime"`
	Size int64  `json:"size"` // 0 when the server did not say

	ID   uint32 `json:"id"` // which DownloadUpdates are its
	view *View
}

// Save downloads to path, over a file that is there.
func (d *Download) Save(path string) error {
	return d.view.post("save_download", map[string]any{"id": d.ID, "path": path})
}

// Cancel ends the download, before or after Save, and removes what there is of
// the file.
func (d *Download) Cancel() error { return d.control("cancel") }

func (d *Download) Pause() error { return d.control("pause") }

// Resume goes on with a download that was paused or interrupted.
func (d *Download) Resume() error { return d.control("resume") }

func (d *Download) control(action string) error {
	return d.view.post("control_download", map[string]any{"id": d.ID, "action": action})
}

type DownloadState string

const (
	Downloading         DownloadState = "downloading"
	DownloadPaused      DownloadState = "paused"
	DownloadInterrupted DownloadState = "interrupted" // by the network or the disk; it may be resumed
	DownloadComplete    DownloadState = "complete"
	DownloadCanceled    DownloadState = "canceled"
)

// DownloadUpdate is how far a Download is. Closing its view cancels a download,
// which no update tells of.
type DownloadUpdate struct {
	ID       uint32        `json:"id"`
	State    DownloadState `json:"state"`
	Path     string        `json:"path"`
	Received int64         `json:"received"`
	Size     int64         `json:"size"`   // 0 when the server did not say
	Speed    int64         `json:"speed"`  // bytes per second
	Reason   int           `json:"reason"` // CEF's cef_download_interrupt_reason_t
}

type FileDialogMode string

const (
	OpenFile   FileDialogMode = "open"
	OpenFiles  FileDialogMode = "open_multiple"
	OpenFolder FileDialogMode = "open_folder"
	SaveFile   FileDialogMode = "save"
)

// FileDialog is a page asking for files. The page waits for Choose or Cancel.
type FileDialog struct {
	Mode   FileDialogMode
	Title  string // empty for the usual one
	Path   string // what to begin with: a name, a directory or both
	Accept []FileType

	id       uint32
	view     *View
	answered atomic.Bool
}

// FileType is one kind of file a page takes.
type FileType struct {
	Filter      string   // as the page wrote it: "image/*" or ".png"
	Extensions  []string // the filter's, with their dots, where they are known
	Description string   // may be empty
}

// Choose gives the page the files, or the one directory for OpenFolder. Only the
// first answer counts.
func (d *FileDialog) Choose(paths ...string) error {
	if d.answered.Swap(true) {
		return nil
	}
	if d.Mode == OpenFolder && len(paths) > 0 {
		go d.chooseFolder(paths[0])
		return nil
	}
	return d.answer(paths)
}

func (d *FileDialog) answer(paths []string) error {
	return d.view.post("answer_file_dialog", map[string]any{"id": d.id, "paths": append([]string{}, paths...)})
}

func (d *FileDialog) Cancel() error { return d.Choose() }

// chooseFolder gives the page the files in a directory. CEF does not say where in
// the directory each is, so that is written on them before the page hears of
// them. A form the page has Chromium submit still goes without.
func (d *FileDialog) chooseFolder(dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var files, names []string
	root := filepath.Dir(filepath.Clean(dir))
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil // what can not be read is left out, as Chromium does
		}
		name, err := filepath.Rel(root, path)
		files, names = append(files, path), append(names, filepath.ToSlash(name))
		return err
	})
	if err == nil && len(files) > 0 {
		err = d.nameFiles(ctx, names)
	}
	if err != nil {
		files = nil // rather than have a page take a folder for loose files
	}
	_ = d.answer(files)
}

// nameFiles has the input that asked give its next files these webkitRelativePaths.
func (d *FileDialog) nameFiles(ctx context.Context, names []string) error {
	type object struct {
		ObjectID string `json:"objectId"`
	}
	const group = "ggcef-folder"
	var proto struct{ Result object }
	err := d.view.CDP(ctx, "Runtime.evaluate", map[string]any{"expression": "HTMLInputElement.prototype", "objectGroup": group}, &proto)
	if err != nil {
		return err
	}
	defer d.view.CDP(ctx, "Runtime.releaseObjectGroup", map[string]any{"objectGroup": group}, nil)
	// The input may be in no document, so it is looked for among all there are.
	var inputs struct{ Objects object }
	err = d.view.CDP(ctx, "Runtime.queryObjects", map[string]any{"prototypeObjectId": proto.Result.ObjectID, "objectGroup": group}, &inputs)
	if err != nil {
		return err
	}
	var found struct{ Result struct{ Value bool } }
	err = d.view.CDP(ctx, "Runtime.callFunctionOn", map[string]any{
		"objectId": inputs.Objects.ObjectID, "returnByValue": true, "arguments": []any{map[string]any{"value": names}},
		"functionDeclaration": `function (names) {
			const all = this.filter(i => i.type === "file" && i.webkitdirectory);
			for (const input of all) input.addEventListener("input", () => {
				[...input.files].forEach((f, i) => Object.defineProperty(f, "webkitRelativePath", {value: names[i], configurable: true}));
			}, {capture: true, once: true});
			return all.length > 0;
		}`,
	}, &found)
	if err == nil && !found.Result.Value {
		err = errors.New("ggcef: the input is in another frame")
	}
	return err
}

// MediaType is what a context menu was asked for on.
type MediaType int

const (
	MediaNone MediaType = iota
	MediaImage
	MediaVideo
	MediaAudio
	MediaCanvas
	MediaFile
	MediaPlugin
)

// EditState are the editing commands that would do something.
type EditState uint32

const (
	CanUndo EditState = 1 << iota
	CanRedo
	CanCut
	CanCopy
	CanPaste
	CanDelete
	CanSelectAll
)

// MenuCommand is a command that Chromium runs where the menu was asked for.
type MenuCommand int

const (
	CommandBack            MenuCommand = 100
	CommandForward         MenuCommand = 101
	CommandReload          MenuCommand = 102
	CommandUndo            MenuCommand = 110
	CommandRedo            MenuCommand = 111
	CommandCut             MenuCommand = 112
	CommandCopy            MenuCommand = 113
	CommandPaste           MenuCommand = 114
	CommandPasteMatchStyle MenuCommand = 115
	CommandDelete          MenuCommand = 116
	CommandSelectAll       MenuCommand = 117
	CommandAddToDictionary MenuCommand = 206

	commandSuggestion MenuCommand = 200
)

// CommandSuggestion puts ContextMenu.Suggestions[i] in place of the misspelled word.
func CommandSuggestion(i int) MenuCommand { return commandSuggestion + MenuCommand(i) }

// ContextMenu is a page asking for one, with what is under the pointer. The page
// waits for Run or Cancel.
type ContextMenu struct {
	X           int       `json:"x"` // in the view's logical pixels
	Y           int       `json:"y"`
	PageURL     string    `json:"page"`
	FrameURL    string    `json:"frame"`
	LinkURL     string    `json:"link"` // empty when it is not on a link
	Media       MediaType `json:"media"`
	SourceURL   string    `json:"source"` // of Media
	Selection   string    `json:"selection"`
	Editable    bool      `json:"editable"`
	Can         EditState `json:"can"`
	Misspelled  string    `json:"misspelled"`
	Suggestions []string  `json:"suggestions"` // for Misspelled, five at most

	id       uint32
	view     *View
	answered atomic.Bool
}

// Run ends the menu with a command. Only the first answer counts.
func (m *ContextMenu) Run(c MenuCommand) error {
	return m.answer(map[string]any{"id": m.id, "command": c})
}

// Cancel ends the menu with none, also when what was chosen is not Chromium's.
func (m *ContextMenu) Cancel() error { return m.answer(map[string]any{"id": m.id}) }

func (m *ContextMenu) answer(params any) error {
	if m.answered.Swap(true) {
		return nil
	}
	return m.view.post("answer_context_menu", params)
}

// StartDownload downloads url as if the page had asked to: Handler.Download is next.
func (v *View) StartDownload(url string) error {
	return v.post("start_download", map[string]any{"url": url})
}

// ---- from the helper, on the reading goroutine ----

func (v *View) askDownload(params json.RawMessage) {
	d := &Download{view: v}
	deliver(params, d, func() {
		if v.h.Download == nil {
			_ = d.Cancel()
			return
		}
		v.h.Download(d)
	})
}

func (v *View) askFileDialog(params json.RawMessage) {
	var p struct {
		ID                                uint32
		Mode                              FileDialogMode
		Title, Path                       string
		Filters, Extensions, Descriptions []string
	}
	deliver(params, &p, func() {
		d := &FileDialog{Mode: p.Mode, Title: p.Title, Path: p.Path, id: p.ID, view: v}
		at := func(list []string, i int) string {
			if i < len(list) {
				return list[i]
			}
			return ""
		}
		for i, filter := range p.Filters {
			t := FileType{Filter: filter, Description: at(p.Descriptions, i)}
			if e := at(p.Extensions, i); e != "" {
				t.Extensions = strings.Split(e, ";")
			} else if strings.HasPrefix(filter, ".") {
				t.Extensions = []string{filter}
			}
			d.Accept = append(d.Accept, t)
		}
		if v.h.FileDialog == nil {
			_ = d.Cancel()
			return
		}
		v.h.FileDialog(d)
	})
}

func (v *View) askContextMenu(params json.RawMessage) {
	var id struct{ ID uint32 }
	m := &ContextMenu{view: v}
	deliver(params, &id, func() {
		m.id = id.ID
		deliver(params, m, func() {
			if v.h.ContextMenu == nil {
				_ = m.Cancel()
				return
			}
			v.h.ContextMenu(m)
		})
	})
}

// Decision is a question with two answers.
type Decision struct{ *Question }

func (d Decision) Allow() error { return d.answer("answer", map[string]any{"yes": true}) }
func (d Decision) Deny() error  { return d.answer("answer", map[string]any{"yes": false}) }

// Navigation is a page that is about to be loaded.
type Navigation struct {
	URL       string
	MainFrame bool // or in a frame of the page
	Decision
}

func (v *View) askNavigation(params json.RawMessage) {
	var p struct {
		ID        uint32 `json:"id"`
		URL       string `json:"url"`
		MainFrame bool   `json:"main_frame"`
	}
	deliver(params, &p, func() {
		n := &Navigation{URL: p.URL, MainFrame: p.MainFrame, Decision: Decision{v.question(p.ID)}}
		if v.h.Navigation == nil { // a popup's first is asked for all the same
			_ = n.Allow()
			return
		}
		v.h.Navigation(n)
	})
}

// CertificateError is a site whose certificate does not prove who it is. Once
// allowed, Chromium does not ask again for that certificate on that host until
// the profile is closed, whichever view goes there.
type CertificateError struct {
	URL         string
	Code        int    // a Chromium net error
	Certificate []byte // as DER; may be empty
	Decision
}

func (e *CertificateError) Error() string {
	if s := certificateErrors[e.Code]; s != "" {
		return "ggcef: the certificate " + s
	}
	return fmt.Sprintf("ggcef: the certificate is bad (%d)", e.Code)
}

// Those of cef_net_error_list.h a user may meet.
var certificateErrors = map[int]string{
	-200: "is for another host",
	-201: "has expired or is not valid yet",
	-202: "is not from an authority this computer trusts",
	-206: "has been revoked",
	-207: "is invalid",
	-208: "has a weak signature",
	-211: "has a weak key",
	-213: "is valid for too long",
}

func (v *View) askCertificate(params json.RawMessage) {
	var p struct {
		ID          uint32 `json:"id"`
		URL         string `json:"url"`
		Code        int    `json:"code"`
		Certificate []byte `json:"certificate"`
	}
	deliver(params, &p, func() {
		e := &CertificateError{URL: p.URL, Code: p.Code, Certificate: p.Certificate, Decision: Decision{v.question(p.ID)}}
		if v.h.CertificateError == nil {
			_ = e.Deny()
			return
		}
		v.h.CertificateError(e)
	})
}
