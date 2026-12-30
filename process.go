// Package ggcef runs Chromium in a helper process and drives its off-screen
// views. The package itself is pure Go; Chromium is only in the helper.
package ggcef

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ErrClosed is returned once the helper or the view is gone.
var ErrClosed = errors.New("ggcef: closed")

// ErrCrashed is returned by a CDP or an Eval that the page crashed in.
var ErrCrashed = errors.New("ggcef: the page crashed")

// Options configure a helper process.
type Options struct {
	// App is the path of the helper: an application bundle on macOS, a directory
	// elsewhere. See AppName.
	App string
	// DataDir holds the browser profiles. One process may use it at a time.
	// Empty keeps the default profile in memory, and what Chromium must have on disk
	// in a temporary directory until the helper has exited.
	DataDir string
	// Extensions are the directories of unpacked extensions to load.
	Extensions []string
	// KeychainService and KeychainAccount name the item that holds the key
	// cookies are encrypted with. Empty uses Chromium's.
	KeychainService, KeychainAccount string
	// MockKeychain encrypts with a fixed key and leaves the keychain, or the
	// keyring of a Linux desktop, alone. For tests.
	MockKeychain bool
	// NoSandbox gives web pages all that this user can do. It is for containers
	// that forbid the namespaces Chromium's sandbox on Linux is made of.
	NoSandbox bool
	LogFile   string
	// Args are further Chromium switches.
	Args []string
	// Stderr receives the helper's stderr. Nil discards it.
	Stderr io.Writer
}

// AppName is what zig build calls the helper it installs.
func AppName() string {
	if runtime.GOOS == "darwin" {
		return "ggcef.app"
	}
	return "ggcef"
}

// executable is the helper's browser process.
func executable(app string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(app, "Contents", "MacOS", "ggcef")
	case "windows":
		return filepath.Join(app, "ggcef.exe")
	}
	return filepath.Join(app, "ggcef")
}

// environment is this process's own, but for a locale that would have Chromium
// on Linux lose file names that are not ASCII.
func environment() []string {
	env := os.Environ()
	if runtime.GOOS != "linux" {
		return env
	}
	locale := cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG"))
	if l := strings.ToLower(locale); strings.Contains(l, "utf-8") || strings.Contains(l, "utf8") {
		return env
	}
	return append(env, "LC_ALL=C.UTF-8")
}

func (o Options) args() ([]string, error) {
	args := []string{"--disable-chrome-login-prompt"} // or CEF does not ask the helper for logins
	for flag, v := range map[string]string{
		"--ggcef-data-dir": o.DataDir, "--ggcef-log-file": o.LogFile,
		"--ggcef-keychain-service": o.KeychainService, "--ggcef-keychain-account": o.KeychainAccount,
	} {
		if v != "" {
			args = append(args, flag+"="+v)
		}
	}
	if len(o.Extensions) > 0 {
		dirs := append([]string{companionDir(o.App)}, o.Extensions...)
		for _, e := range dirs {
			if strings.Contains(e, ",") {
				return nil, fmt.Errorf("ggcef: extension path %q has a comma", e)
			}
		}
		args = append(args, "--load-extension="+strings.Join(dirs, ","))
	}
	if o.MockKeychain {
		args = append(args, "--use-mock-keychain", "--password-store=basic")
	}
	if o.NoSandbox {
		args = append(args, "--no-sandbox")
	}
	// Chromium's message boxes are not for a helper: nobody answers them, and nothing else
	// happens until then.
	args = append(args, "--noerrdialogs")
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		// A view needs no more. The GPU is reached through a display, and is
		// tried for again and again.
		args = append(args, "--ozone-platform=headless", "--disable-gpu")
	}
	return append(args, o.Args...), nil
}

// Process is a running helper.
type Process struct {
	Info Info
	// Default is the profile there always is, in Options.DataDir.
	Default *Profile

	temp string // removed once the helper has exited; may be empty
	conn *link
	cmd  *exec.Cmd
	wmu  sync.Mutex

	mu          sync.Mutex
	views       map[uint32]*View
	lastID      uint32
	profiles    map[string]*Profile // those open that have a name
	lastProfile uint32
	calls       map[uint64]chan reply
	callID      uint64
	ended       bool

	dataDir    string // absolute, or empty
	extensions int    // how many it was given

	done chan struct{} // closed when the helper has exited
	err  error         // set before done closes
}

// Info is what the helper says of itself.
type Info struct {
	Protocol int    `json:"protocol"`
	CEF      string `json:"cef"`
	Chromium int    `json:"chromium"`
}

type reply struct{ err error }

// Start runs the helper and waits until it can open views.
func Start(ctx context.Context, o Options) (*Process, error) {
	if o.DataDir != "" {
		// CEF wants the directories of profiles to begin with this one's real path.
		dir, err := filepath.Abs(o.DataDir)
		if err == nil {
			err = os.MkdirAll(dir, 0o700)
		}
		if err == nil {
			dir, err = filepath.EvalSymlinks(dir)
		}
		if err != nil {
			return nil, err
		}
		o.DataDir = dir
	}
	args, err := o.args()
	if err != nil {
		return nil, err
	}
	conn, err := newLink()
	if err != nil {
		return nil, err
	}
	var temp string
	if o.DataDir == "" {
		// Chromium's default is shared by every application that uses CEF.
		if temp, err = os.MkdirTemp("", "ggcef-"); err != nil {
			conn.attached()
			conn.close()
			return nil, err
		}
		args = append(args, "--ggcef-temp-dir="+temp)
	}
	cmd := exec.Command(executable(o.App), args...)
	cmd.Env = environment()
	conn.attach(cmd)
	cmd.Stderr = o.Stderr
	// Chromium's children may keep stderr open after the helper itself is gone.
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Start()
	conn.attached()
	if err != nil {
		conn.close()
		removeTemp(temp)
		return nil, fmt.Errorf("ggcef: start helper: %w", err)
	}
	p := &Process{
		temp: temp, conn: conn, cmd: cmd, dataDir: o.DataDir, extensions: len(o.Extensions),
		views: map[uint32]*View{}, profiles: map[string]*Profile{}, calls: map[uint64]chan reply{},
		done: make(chan struct{}),
	}
	p.Default = &Profile{p: p}
	ready := make(chan Info, 1)
	go p.run(ready)
	select {
	case p.Info = <-ready:
		if p.Info.Protocol != protocolVersion {
			p.kill()
			return nil, fmt.Errorf("ggcef: helper speaks protocol %d, not %d", p.Info.Protocol, protocolVersion)
		}
		return p, nil
	case <-p.done:
		return nil, fmt.Errorf("ggcef: helper exited before it was ready: %w", p.Err())
	case <-ctx.Done():
		p.kill()
		return nil, ctx.Err()
	}
}

// Done is closed when the helper has exited, for whatever reason.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err says why the helper exited: ErrClosed after a Close. It is nil until Done.
func (p *Process) Err() error {
	select {
	case <-p.done:
		return p.err
	default:
		return nil
	}
}

// Close closes every view and ends the helper. It kills a helper that has not
// exited when ctx ends.
func (p *Process) Close(ctx context.Context) error {
	p.post(0, "shutdown", nil)
	select {
	case <-p.done:
		if errors.Is(p.err, ErrClosed) {
			return nil
		}
		return p.err
	case <-ctx.Done():
		p.kill()
		return ctx.Err()
	}
}

func (p *Process) kill() {
	_ = p.cmd.Process.Kill()
	<-p.done
}

// removeTemp removes a helper's temporary directory. Chromium's other processes
// end a little after the helper, and may write to it until then.
func removeTemp(dir string) {
	if dir == "" {
		return
	}
	for range 20 {
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (p *Process) run(ready chan<- Info) {
	readErr := p.read(ready)
	p.conn.close() // the helper exits by itself when it loses its host
	waitErr := p.cmd.Wait()
	removeTemp(p.temp)
	switch {
	case errors.Is(readErr, errMalformed):
		p.err = readErr
	case waitErr != nil:
		p.err = fmt.Errorf("ggcef: helper: %w", waitErr)
	default:
		p.err = ErrClosed
	}
	p.mu.Lock()
	p.ended = true
	views := p.views
	p.views = nil
	p.mu.Unlock()
	close(p.done)
	for _, v := range views {
		v.closed()
	}
}

func (p *Process) read(ready chan<- Info) error {
	for {
		m, err := readMessage(p.conn)
		if err != nil {
			return err
		}
		if m.kind == kindControl {
			var c struct {
				ID     uint64          `json:"id"`
				Error  string          `json:"error"`
				Event  string          `json:"event"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(m.body, &c); err != nil {
				return fmt.Errorf("%w: %v", errMalformed, err)
			}
			switch {
			case c.Event == "ready":
				var i Info
				if err := json.Unmarshal(c.Params, &i); err != nil {
					return fmt.Errorf("%w: %v", errMalformed, err)
				}
				ready <- i
			case c.Event != "":
				if v := p.view(m.view); v != nil {
					v.event(c.Event, c.Params)
				}
			default:
				p.mu.Lock()
				ch := p.calls[c.ID]
				delete(p.calls, c.ID)
				p.mu.Unlock()
				if ch != nil {
					var r reply
					if c.Error != "" {
						r.err = fmt.Errorf("ggcef: %s", c.Error)
					}
					ch <- r
				}
			}
			continue
		}
		v := p.view(m.view)
		if m.kind == kindCDP {
			if v != nil {
				v.cdp(m.body)
			}
			continue
		}
		h, err := parseFrame(m.body)
		if err != nil {
			return err
		}
		// Taken for a view that is gone too, or the next would get it.
		s, err := p.conn.surface(p.cmd.Process, h)
		if err != nil {
			return err
		}
		f := &Frame{Element: h.element, Width: h.width, Height: h.height, X: h.x, Y: h.y, surface: s, id: h.surface, view: v}
		if v == nil {
			f.Release()
			continue
		}
		v.frame(f)
	}
}

func (p *Process) view(id uint32) *View {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.views[id]
}

func (p *Process) forget(id uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.views, id)
}

func (p *Process) send(m message) error {
	b := appendMessage(make([]byte, 0, headerLen+len(m.body)), m)
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if _, err := p.conn.Write(b); err != nil {
		return ErrClosed
	}
	return nil
}

type request struct {
	ID     uint64 `json:"id,omitempty"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

// post sends a command nobody waits for.
func (p *Process) post(view uint32, method string, params any) error {
	return p.sendRequest(view, request{Method: method, Params: params})
}

func (p *Process) sendRequest(view uint32, r request) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return err
	}
	return p.send(message{kind: kindControl, view: view, body: b.Bytes()})
}

// call sends a command and waits for the helper to have run it.
func (p *Process) call(ctx context.Context, view uint32, method string, params any) error {
	ch := make(chan reply, 1)
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		return ErrClosed
	}
	p.callID++
	id := p.callID
	p.calls[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.calls, id)
		p.mu.Unlock()
	}()
	if err := p.sendRequest(view, request{ID: id, Method: method, Params: params}); err != nil {
		return err
	}
	select {
	case r := <-ch:
		return r.err
	case <-p.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}
