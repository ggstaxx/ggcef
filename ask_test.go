package ggcef

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// openAt opens a page and waits until it can be clicked.
func openAt(ctx context.Context, t *testing.T, p *Process, url string, h Handler) *View {
	t.Helper()
	h.Frame = nil
	v, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 400, Height: 300, Handler: h})
	if err != nil {
		t.Fatal(err)
	}
	var ready bool
	for ctx.Err() == nil && !ready {
		eventually(ctx, t, v, `location.href !== "about:blank" && document.readyState === "complete" && performance.getEntriesByName("first-contentful-paint").length > 0`, &ready)
		time.Sleep(10 * time.Millisecond)
	}
	return v
}

func clickAt(t *testing.T, v *View, x, y int, b Button) {
	t.Helper()
	e := MouseEvent{X: x, Y: y}
	for _, err := range []error{v.SetFocus(true), v.MouseMove(e), v.MouseButton(e, b, false, 1), v.MouseButton(e, b, true, 1)} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestDownloads(t *testing.T) {
	content := bytes.Repeat([]byte("ggcef 다운로드\n"), 20000)
	more := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file":
			w.Header().Set("Content-Disposition", `attachment; filename="report.txt"; filename*=UTF-8''%EB%B3%B4%EA%B3%A0%EC%84%9C.txt`)
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", fmt.Sprint(len(content)))
			_, _ = w.Write(content)
		case "/slow":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(content)
			w.(http.Flusher).Flush()
			select {
			case <-more:
			case <-r.Context().Done():
			}
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<body style="margin:0"><a href="/file" style="position:absolute;left:0;top:0;width:100px;height:100px">file</a>`)
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(more) })
	ctx, p := startHelper(t, Options{})
	asked, updates := make(chan *Download, 8), make(chan DownloadUpdate, 256)
	v := openAt(ctx, t, p, s.URL, Handler{
		Download:        func(d *Download) { asked <- d },
		DownloadUpdated: func(u DownloadUpdate) { updates <- u },
	})
	any := func(*Download) bool { return true }
	is := func(d *Download, s DownloadState) func(DownloadUpdate) bool {
		return func(u DownloadUpdate) bool { return u.ID == d.ID && u.State == s }
	}
	dir := t.TempDir()

	clickAt(t, v, 50, 50, ButtonLeft)
	d := receive(ctx, t, "a download", asked, any)
	if d.Name != "보고서.txt" || d.URL != s.URL+"/file" || d.MIME != "text/plain" || d.Size != int64(len(content)) {
		t.Errorf("asked to save %+v", d)
	}
	path := filepath.Join(dir, "저장한 파일.txt")
	if err := d.Save(path); err != nil {
		t.Fatal(err)
	}
	u := receive(ctx, t, "its end", updates, is(d, DownloadComplete))
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) || u.Path != path || u.Received != int64(len(content)) {
		t.Errorf("saved %d bytes (%v); told %+v", len(got), err, u)
	}

	// One that is refused leaves nothing, and neither does one ended midway.
	if err := v.StartDownload(s.URL + "/file"); err != nil {
		t.Fatal(err)
	}
	if err := receive(ctx, t, "a second download", asked, any).Cancel(); err != nil {
		t.Fatal(err)
	}
	if err := v.StartDownload(s.URL + "/slow"); err != nil {
		t.Fatal(err)
	}
	d = receive(ctx, t, "a third download", asked, any)
	if err := d.Save(filepath.Join(dir, "slow")); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "progress", updates, func(u DownloadUpdate) bool { return u.ID == d.ID && u.Received == int64(len(content)) })
	for _, step := range []struct {
		do   func() error
		then DownloadState
	}{{d.Pause, DownloadPaused}, {d.Resume, Downloading}, {d.Cancel, DownloadCanceled}} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		receive(ctx, t, string(step.then), updates, is(d, step.then))
	}
	var left []string
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		all, _ := os.ReadDir(dir)
		if left = left[:0]; len(all) == 1 {
			return
		}
		for _, e := range all {
			left = append(left, e.Name())
		}
	}
	t.Errorf("there are %q", left)
}

func TestFileDialogs(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	asked := make(chan *FileDialog, 8)
	v := openAt(ctx, t, p, serve(t, `<body style="margin:0">files
		<style>input{position:absolute;left:0;width:200px;height:50px}</style>
		<input id=one type=file accept="image/png,.txt" style="top:50px">
		<input id=many type=file multiple style="top:100px">
		<input id=dir type=file webkitdirectory style="top:150px">
		<script>window.canceled=0;one.addEventListener("cancel",()=>canceled++);
		window.heard=[];dir.onchange=()=>heard.push([...dir.files].map(f=>f.webkitRelativePath.split("/").length).sort().join("-"));dir.oncancel=()=>heard.push("cancel")</script>`),
		Handler{FileDialog: func(d *FileDialog) { asked <- d }})
	ask := func(y int, mode FileDialogMode) *FileDialog {
		t.Helper()
		clickAt(t, v, 20, y, ButtonLeft)
		d := receive(ctx, t, "a file dialog", asked, func(*FileDialog) bool { return true })
		if d.Mode != mode {
			t.Fatalf("asked with %+v, want %s", d, mode)
		}
		return d
	}
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"가.txt", "b.txt"} {
		paths = append(paths, filepath.Join(dir, name))
		if err := os.WriteFile(paths[len(paths)-1], []byte("내용 "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	is := func(expression, want string) {
		t.Helper()
		var got string
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if err := v.Eval(ctx, expression, &got); err == nil && got == want {
				return
			}
		}
		t.Fatalf("%s is %q, want %q", expression, got, want)
	}

	d := ask(75, OpenFile)
	if len(d.Accept) != 2 || d.Accept[0].Filter != "image/png" || !slices.Contains(d.Accept[0].Extensions, ".png") ||
		d.Accept[1].Filter != ".txt" || !slices.Equal(d.Accept[1].Extensions, []string{".txt"}) {
		t.Errorf("asked for %+v", d.Accept)
	}
	if err := d.Cancel(); err != nil {
		t.Fatal(err)
	}
	is(`String(canceled)`, "1")
	if err := ask(75, OpenFile).Choose(paths[0]); err != nil {
		t.Fatal(err)
	}
	is(`one.files[0]?.text() ?? ""`, "내용 가.txt")
	if err := ask(125, OpenFiles).Choose(paths...); err != nil {
		t.Fatal(err)
	}
	is(`[...many.files].map(f => f.name).sort().join()`, "b.txt,가.txt")
	deep := filepath.Join(dir, "sub")
	if err := os.Mkdir(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "c"), []byte("deep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ask(175, OpenFolder).Choose(dir); err != nil {
		t.Fatal(err)
	}
	is(`[...dir.files].map(f => f.webkitRelativePath).sort().join()`, strings.ReplaceAll("*/b.txt,*/sub/c,*/가.txt", "*", filepath.Base(dir)))
	is(`heard.join()`, "2-2-3")
}

func TestContextMenus(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	asked := make(chan *ContextMenu, 8)
	url := serve(t, `<body style="margin:0">menus<style>body>*{position:absolute;left:0;width:200px;height:50px}</style>
		<a href="https://example.com/link" style="top:50px">link</a>
		<img src="data:image/gif;base64,R0lGODlhAQABAIAAAP8AAP///yH5BAAAAAAALAAAAAABAAEAAAICRAEAOw==" style="top:100px">
		<input id=i value="some words" style="top:150px">`)
	v := openAt(ctx, t, p, url, Handler{ContextMenu: func(m *ContextMenu) { asked <- m }})
	ask := func(y int) *ContextMenu {
		t.Helper()
		clickAt(t, v, 5, y, ButtonRight)
		m := receive(ctx, t, "a context menu", asked, func(*ContextMenu) bool { return true })
		if m.X != 5 || m.Y != y {
			t.Errorf("asked for a menu at %d,%d", m.X, m.Y)
		}
		return m
	}
	if m := ask(75); m.LinkURL != "https://example.com/link" || m.Media != MediaNone || m.Editable || strings.TrimSuffix(m.PageURL, "/") != strings.TrimSuffix(url, "/") {
		t.Errorf("on a link: %+v", m)
	} // left open: the next one takes its place
	m := ask(125)
	if m.LinkURL != "" || m.Media != MediaImage || !strings.HasPrefix(m.SourceURL, "data:image/gif") {
		t.Errorf("on an image: %+v", m)
	}
	if err := m.Cancel(); err != nil {
		t.Fatal(err)
	}
	m = ask(175)
	if !m.Editable || m.Can&CanSelectAll == 0 {
		t.Errorf("on a field: %+v", m)
	}
	if err := m.Run(CommandSelectAll); err != nil {
		t.Fatal(err)
	}
	var selected bool
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && !selected; time.Sleep(10 * time.Millisecond) {
		_ = v.Eval(ctx, `i.selectionStart === 0 && i.selectionEnd === 10`, &selected)
	}
	if !selected {
		t.Error("the command did not select the text")
	}
	if m := ask(175); m.Selection != "some words" || m.Can&CanCopy == 0 {
		t.Errorf("on a selection: %+v", m)
	}
}
