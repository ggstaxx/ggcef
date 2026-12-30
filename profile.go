package ggcef

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
)

// Profile is what its views have in common and others do not see: cookies,
// storage, the cache, logins, extensions and the way to the network.
type Profile struct {
	p    *Process
	id   uint32 // 0 is the default
	name string
	dir  string // empty if it is in memory

	companionMu   sync.Mutex
	companionView *View
	extensions    atomic.Pointer[Extensions] // nil until StartExtensions
	proxied       atomic.Bool                // there is a Proxy, which extensions are to leave alone
}

// ProfileOptions are a new profile's.
type ProfileOptions struct {
	// Name has the profile kept in Options.DataDir, under this name: lower case
	// letters, digits, - and _. Without one it is in memory, and gone once it
	// is closed. Extensions run only in profiles that are kept.
	Name string
	// Proxy is there before the first request. Nil goes as the system does.
	Proxy *Proxy
}

// Proxy is a server everything goes through, also what is asked of this
// computer (localhost, 127.0.0.1), which a proxy usually is not. WebRTC, which
// has a way of its own, is without it.
//
// Extensions are told that they can not change it, as where an administrator has set
// one. Those of a VPN work in a profile without a Proxy.
type Proxy struct {
	URL string // http, https or socks5, a host and a port
	// Username and Password are for a proxy that asks for them. One of socks5
	// can not. The first request of a profile has to be a view's for them to be
	// given: extensions and other workers are refused until then.
	Username, Password string
}

var (
	profileName = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

	errProxy = errors.New("ggcef: a proxy is http, https or socks5, a host and a port")
)

type proxyParams struct {
	Server   string `json:"server"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

func (x *Proxy) params() (*proxyParams, error) {
	if x == nil {
		return nil, nil
	}
	// The errors do not show the URL, which may have a password in it.
	u, err := url.Parse(x.URL)
	if err != nil || u.Port() == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errProxy
	}
	switch u.Scheme {
	case "http", "https":
	case "socks5":
		if x.Username != "" {
			return nil, errors.New("ggcef: Chromium logs in to no socks5 proxy")
		}
	default:
		return nil, errProxy
	}
	// Put together anew: Chromium reads a list where there are separators.
	for _, r := range u.Hostname() {
		if r <= ' ' || r == ',' || r == ';' || r == '=' {
			return nil, errProxy
		}
	}
	return &proxyParams{u.Scheme + "://" + net.JoinHostPort(u.Hostname(), u.Port()), x.Username, x.Password}, nil
}

// NewProfile opens a profile. One that is kept may be open once at a time.
func (p *Process) NewProfile(ctx context.Context, o ProfileOptions) (*Profile, error) {
	proxy, err := o.Proxy.params()
	if err != nil {
		return nil, err
	}
	pr := &Profile{p: p, name: o.Name}
	pr.proxied.Store(proxy != nil)
	params := map[string]any{"proxy": proxy}
	if o.Name != "" {
		if !profileName.MatchString(o.Name) {
			return nil, fmt.Errorf("ggcef: %q can not be a profile's name", o.Name)
		}
		if p.dataDir == "" {
			return nil, errors.New("ggcef: a profile can not be kept without Options.DataDir")
		}
		// Chromium has directories of its own beside it.
		pr.dir = filepath.Join(p.dataDir, "profile-"+o.Name)
		params["path"] = pr.dir
	}
	p.mu.Lock()
	if p.ended {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	if p.profiles[o.Name] != nil {
		p.mu.Unlock()
		return nil, fmt.Errorf("ggcef: the profile %q is open already", o.Name)
	}
	p.lastProfile++
	pr.id = p.lastProfile
	if o.Name != "" {
		p.profiles[o.Name] = pr
	}
	p.mu.Unlock()
	params["profile"] = pr.id
	err = p.call(ctx, 0, "create_profile", params)
	if proxyTaken(err) {
		// It was open without a Proxy before, and only what is open can be changed.
		params["proxy"] = nil
		if err = p.call(ctx, 0, "create_profile", params); err == nil {
			err = pr.SetProxy(ctx, o.Proxy)
		}
	}
	if err != nil {
		// It may still have been made, if only ctx ended.
		_ = p.post(0, "close_profile", map[string]any{"profile": pr.id})
		pr.forget()
		return nil, err
	}
	return pr, nil
}

// SetProxy has the profile's requests go through another proxy, or as the
// system's do for nil, from now on. Connections there are, are ended.
func (pr *Profile) SetProxy(ctx context.Context, proxy *Proxy) error {
	params, err := proxy.params()
	if err != nil {
		return err
	}
	was := pr.proxied.Swap(proxy != nil) // no extension sets one from here on
	set := func() error {
		return pr.p.call(ctx, 0, "set_proxy", map[string]any{"profile": pr.id, "proxy": params})
	}
	err = set()
	if proxyTaken(err) {
		if err = pr.takeProxyBack(ctx); err == nil {
			err = set()
		}
	}
	if err != nil {
		pr.proxied.Store(was)
	}
	return err
}

// proxyTaken is of a proxy that can not be set, for an extension has set one.
func proxyTaken(err error) bool { return err != nil && strings.Contains(err.Error(), "ProxyTaken") }

// takeProxyBack has every extension let go of the proxy it has set, which nobody else can
// do.
func (pr *Profile) takeProxyBack(ctx context.Context) error {
	c, err := pr.companion(ctx)
	if err != nil {
		return err
	}
	var ids []string
	if err := c.Eval(ctx, `chrome.management.getAll().then(all => all.filter(e =>
		e.enabled && e.permissions.some(p => p === "proxy" || p === "privacy")).map(e => e.id))`, &ids); err != nil {
		return err
	}
	for _, id := range ids {
		v, err := pr.hiddenPage(ctx, id+"/manifest.json", Handler{})
		if err != nil {
			return err
		}
		err = v.Eval(ctx, letGoOfProxy, nil)
		_ = v.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// letGoOfProxy is for a page of an extension.
const letGoOfProxy = `Promise.all([chrome.proxy?.settings, chrome.privacy?.network?.webRTCIPHandlingPolicy].map(s => s?.clear({}))).then(() => 0)`

// Close closes the profile's views and then the profile, and returns once all of it is
// on disk and can be opened again. On Windows that is mostly within a second, but takes
// many on a slow disk. The default one goes only with the process.
func (pr *Profile) Close(ctx context.Context) error {
	if pr.id == 0 {
		return errors.New("ggcef: the default profile can not be closed")
	}
	if x := pr.extensions.Load(); x != nil {
		x.cancel()
	}
	pr.p.mu.Lock()
	var views []*View
	for _, v := range pr.p.views {
		if v.profile == pr {
			views = append(views, v)
		}
	}
	pr.p.mu.Unlock()
	for _, v := range views {
		_ = v.Close()
	}
	for _, v := range views {
		select {
		case <-v.Done():
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// Answered once its cookies are on disk, for the next to open it.
	err := pr.p.call(ctx, 0, "close_profile", map[string]any{"profile": pr.id})
	if err == nil && pr.dir != "" {
		err = released(ctx, pr.dir)
	}
	pr.forget()
	return err
}

// forget has the name be free for another.
func (pr *Profile) forget() {
	pr.p.mu.Lock()
	defer pr.p.mu.Unlock()
	if pr.p.profiles[pr.name] == pr {
		delete(pr.p.profiles, pr.name)
	}
}
