package ggcef

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
)

const vpnDir = "ext-vpn"

func TestExtensionsOfAVPN(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, vpnDir)})
	vpn := newWebProxy(t, "vpn", "pass:word", map[string]string{
		"http://site.test/": `<title>through it</title><script>navigator.serviceWorker</script>`, "http://site.test/worker": "to a worker",
	})
	u, err := url.Parse(vpn.URL)
	if err != nil {
		t.Fatal(err)
	}
	w := openWindow(ctx, t, p.Default)
	a := w.agent(ctx, t, vpnDir)
	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	do(`chrome.proxy.settings.get({}).then(s => s.levelOfControl)`, `"controllable_by_this_extension"`)
	do(fmt.Sprintf(`connect(%s).then(() => chrome.proxy.settings.get({})).then(s => s.levelOfControl)`, u.Port()), `"controlled_by_this_extension"`)
	// Its worker is let through before any page was.
	a.want(ctx, t, `fetch("http://site.test/worker").then(r => r.text())`, `"to a worker"`)
	do(`asked.map(d => [d.isProxy, d.challenger.host, d.challenger.port === `+u.Port()+`, d.statusCode].join())[0]`, `"true,127.0.0.1,true,407"`)
	v := w.open(ctx, t, "http://site.test/")
	becomes(ctx, t, v, `document.title`, "through it")
	vpn.mu.Lock()
	if vpn.wrong > 0 {
		t.Errorf("%d wrong logins", vpn.wrong)
	}
	vpn.mu.Unlock()

	do(`chrome.proxy.settings.clear({}).then(() => chrome.proxy.settings.get({})).then(s => s.value.mode)`, `"system"`)
}

// A proxy of the host's is not for extensions to change, nor its password to know.
func TestExtensionsLeaveTheProxyAlone(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, vpnDir)})
	pages := func(title string) map[string]string {
		return map[string]string{"http://site.test/": "<title>" + title + "</title>", "http://site.test/again": "<title>" + title + "</title>"}
	}
	own, other := newWebProxy(t, "host", "secret", pages("own")), newWebProxy(t, "vpn", "pass:word", pages("other"))
	u, err := url.Parse(other.URL)
	if err != nil {
		t.Fatal(err)
	}
	pr := newProfile(ctx, t, p, ProfileOptions{Name: "a"})
	w := openWindow(ctx, t, pr)
	a := w.agent(ctx, t, vpnDir)
	do := func(js, want string) {
		t.Helper()
		var r json.RawMessage
		if err := a.evalWorker(ctx, js, &r); err != nil || string(r) != want {
			t.Errorf("%s = %s, %v; want %s", js, r, err, want)
		}
	}
	do(`connect(`+u.Port()+`)`, "")
	v := w.open(ctx, t, "http://site.test/")
	becomes(ctx, t, v, `document.title`, "other")
	if err := pr.SetProxy(ctx, own.proxy()); err != nil {
		t.Fatal(err)
	}
	if err := v.LoadURL("http://site.test/again"); err != nil {
		t.Fatal(err)
	}
	becomes(ctx, t, v, `document.title`, "own")
	do(`chrome.proxy.settings.get({}).then(s => s.levelOfControl)`, `"not_controllable"`)
	do(`connect(`+u.Port()+`).then(() => "changed", () => "refused")`, `"refused"`)
	do(`asked.some(d => d.challenger.port !== `+u.Port()+`)`, `false`)

	// One that gets around that, as a page without the shim could, is not told the password.
	set := fmt.Sprintf(`chrome.proxy.settings.set({value: {mode: "fixed_servers", rules: {singleProxy: {host: "127.0.0.1", port: %s}}}}).then(() => 1)`, u.Port())
	other.mu.Lock()
	other.username, other.password = "changed", "since"
	other.mu.Unlock()
	pr.proxied.Store(false)
	if err := a.v.Eval(ctx, set, nil); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan Loading, 100)
	openView(ctx, t, pr, "http://site.test/once", Handler{Loading: func(l Loading) { stopped <- l }})
	receive(ctx, t, "start", stopped, func(l Loading) bool { return l.Loading })
	receive(ctx, t, "end", stopped, func(l Loading) bool { return !l.Loading })
	other.mu.Lock()
	defer other.mu.Unlock()
	for _, login := range other.logins {
		if login == own.login() {
			t.Error("the extension's proxy was told the login of the profile's")
		}
	}
}

// What an extension has set is there again with the profile, which a host can still open
// with a proxy of its own.
func TestAProfileWithAVPNIsOpenedAnew(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, vpnDir)})
	pages := func(title string) map[string]string {
		return map[string]string{"http://site.test/": "<title>" + title + "</title>"}
	}
	own, vpn := newWebProxy(t, "host", "secret", pages("own")), newWebProxy(t, "vpn", "pass:word", pages("vpn"))
	u, err := url.Parse(vpn.URL)
	if err != nil {
		t.Fatal(err)
	}
	pr := newProfile(ctx, t, p, ProfileOptions{Name: "a"})
	w := openWindow(ctx, t, pr)
	if err := w.agent(ctx, t, vpnDir).evalWorker(ctx, `connect(`+u.Port()+`)`, nil); err != nil {
		t.Fatal(err)
	}
	for _, o := range []struct {
		proxy *Proxy
		want  string
	}{{nil, "vpn"}, {own.proxy(), "own"}} {
		if err := pr.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if pr, err = p.NewProfile(ctx, ProfileOptions{Name: "a", Proxy: o.proxy}); err != nil {
			t.Fatal(err)
		}
		w = openWindow(ctx, t, pr)
		becomes(ctx, t, w.open(ctx, t, "http://site.test/"), `document.title`, o.want)
	}
}
