package ggcef

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func newProfile(ctx context.Context, t *testing.T, p *Process, o ProfileOptions) *Profile {
	t.Helper()
	pr, err := p.NewProfile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	return pr
}

func openView(ctx context.Context, t *testing.T, pr *Profile, url string, h Handler) *View {
	t.Helper()
	v, err := pr.NewView(ctx, ViewOptions{URL: url, Width: 200, Height: 100, Handler: h})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestProfilesShareNothing(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	url := serve(t, `text<script>
localStorage.n = +(localStorage.n || 0) + 1
document.cookie = "n=" + (+(document.cookie.split("=")[1] || 0) + 1) + "; max-age=9999"
</script>`)
	visits := func(pr *Profile, want string) {
		t.Helper()
		v := openView(ctx, t, pr, url, Handler{})
		var got string
		eventually(ctx, t, v, `document.readyState === "complete" && localStorage.n ? localStorage.n + " " + document.cookie : null`, &got)
		if want += " n=" + want; got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
	kept := newProfile(ctx, t, p, ProfileOptions{Name: "kept"})
	visits(p.Default, "1")
	visits(kept, "1")
	visits(newProfile(ctx, t, p, ProfileOptions{Name: "other"}), "1")
	visits(newProfile(ctx, t, p, ProfileOptions{}), "1")
	visits(newProfile(ctx, t, p, ProfileOptions{}), "1")
	visits(kept, "2")
	if _, err := p.NewProfile(ctx, ProfileOptions{Name: "kept"}); err == nil {
		t.Error("a profile was opened twice")
	}
	if err := kept.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := kept.NewView(ctx, ViewOptions{Width: 10, Height: 10}); err == nil {
		t.Error("a closed profile has a view")
	}
	visits(newProfile(ctx, t, p, ProfileOptions{Name: "kept"}), "3")
}

// webProxy is a proxy that is the whole web: it answers all requests itself.
type webProxy struct {
	*httptest.Server
	username, password string
	mu                 sync.Mutex
	asked              []string // of those that logged in
	refused, wrong     int      // without a login, and with another
	logins             []string // all there were
}

func newWebProxy(t *testing.T, username, password string, pages map[string]string) *webProxy {
	x := &webProxy{username: username, password: password}
	x.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		login := r.Header.Get("Proxy-Authorization")
		if login != "" {
			x.logins = append(x.logins, login)
		}
		if x.username != "" && login != x.login() {
			if login == "" {
				x.refused++
			} else {
				x.wrong++
			}
			w.Header().Set("Proxy-Authenticate", `Basic realm="ggcef"`)
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		to := r.URL.String()
		if r.Method == http.MethodConnect {
			to = "CONNECT " + r.Host
		}
		x.asked = append(x.asked, to)
		body, ok := pages[to]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if strings.HasSuffix(to, ".js") {
			w.Header().Set("Content-Type", "text/javascript")
		}
		fmt.Fprint(w, body)
	}))
	t.Cleanup(x.Close)
	return x
}

func (x *webProxy) proxy() *Proxy { return &Proxy{x.URL, x.username, x.password} }

func (x *webProxy) login() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(x.username+":"+x.password))
}

func (x *webProxy) got(url string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Contains(x.asked, url)
}

func TestAProxyGetsEverything(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	direct := make(chan string, 100)
	local := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { direct <- "http " + r.URL.Path }))
	t.Cleanup(local.Close)
	stun, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stun.Close()
	go func() {
		b := make([]byte, 1500)
		for {
			if _, _, err := stun.ReadFrom(b); err != nil {
				return
			}
			direct <- "udp"
		}
	}()
	// All a page can do to get around it. The title says it is through.
	page := func(name string) string {
		return fmt.Sprintf(`<title>loading</title><script>(async () => {
			const settle = (p) => Promise.race([p, new Promise(r => setTimeout(r, 15000))]).catch(() => {})
			await settle(fetch(%[1]q + "/fetched", {mode: "no-cors"}))
			await settle(fetch("https://secure.test/", {mode: "no-cors"}))
			await settle(new Promise(r => { new WebSocket("ws://socket.test/").onerror = r }))
			await settle(navigator.serviceWorker?.register("/worker.js").then(() => navigator.serviceWorker.ready))
			const rtc = new RTCPeerConnection({iceServers: [{urls: "stun:%[2]s"}]})
			rtc.createDataChannel("x")
			const candidates = []
			await settle(new Promise(async r => {
				rtc.onicecandidate = (e) => e.candidate ? candidates.push(e.candidate.candidate) : r()
				await rtc.setLocalDescription()
			}))
			document.title = %[3]q + candidates.length
		})()</script>`, local.URL, stun.LocalAddr(), name)
	}
	const worker = `self.oninstall = (e) => e.waitUntil(fetch("http://from-worker.test/", {mode: "no-cors"}).catch(() => {}))`
	pages := func(name string) map[string]string {
		return map[string]string{
			"http://localhost:3001/": page(name), "http://localhost:3001/worker.js": worker,
			"http://n-a.localhost:3000/": page(name), "http://n-a.localhost:3000/worker.js": worker,
		}
	}
	one, two := newWebProxy(t, "one", "pass:word", pages("one")), newWebProxy(t, "", "", pages("two"))

	load := func(pr *Profile, url, want string) {
		t.Helper()
		titles := make(chan string, 100)
		openView(ctx, t, pr, url, Handler{Title: func(s string) { titles <- s }, LoadError: func(e LoadError) { t.Log(e.Text, e.URL) }, Console: func(c Console) { t.Log(c.Message) }})
		got := receive(ctx, t, "page of "+want, titles, func(s string) bool { return s != "loading" && !strings.Contains(url, s) })
		if got != want+"0" {
			t.Errorf("%s: %q, not the page of %s without WebRTC", url, got, want)
		}
	}
	pr := newProfile(ctx, t, p, ProfileOptions{Name: "one", Proxy: one.proxy()})
	other := newProfile(ctx, t, p, ProfileOptions{Proxy: two.proxy()})
	load(pr, "http://localhost:3001/", "one")
	load(other, "http://n-a.localhost:3000/", "two")
	for _, x := range []*webProxy{one, two} {
		for _, url := range []string{local.URL + "/fetched", "CONNECT secure.test:443", "CONNECT socket.test:80", "http://from-worker.test/"} {
			if !x.got(url) {
				t.Errorf("a proxy did not get %s, but %q", url, x.asked)
			}
		}
	}
	if err := pr.SetProxy(ctx, two.proxy()); err != nil {
		t.Fatal(err)
	}
	load(pr, "http://n-a.localhost:3000/", "two")
	select {
	case s := <-direct:
		t.Errorf("%s went around the proxy", s)
	default:
	}

	// What finds nothing above does find what goes around a proxy.
	v := openView(ctx, t, p.Default, "", Handler{})
	if err := v.Eval(ctx, fmt.Sprintf(`(async () => {
		await fetch(%q, {mode: "no-cors"}).catch(() => {})
		globalThis.rtc = new RTCPeerConnection({iceServers: [{urls: "stun:%s"}]})
		rtc.createDataChannel("x")
		await rtc.setLocalDescription()
	})()`, local.URL+"/seen", stun.LocalAddr()), nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "direct request", direct, func(s string) bool { return s == "http /seen" })
	receive(ctx, t, "direct packet", direct, func(s string) bool { return s == "udp" })

	// One that was kept goes as the system does when it is opened without one.
	if err := pr.Close(ctx); err != nil {
		t.Fatal(err)
	}
	pr = newProfile(ctx, t, p, ProfileOptions{Name: "one"})
	openView(ctx, t, pr, local.URL+"/again", Handler{})
	receive(ctx, t, "request without a proxy", direct, func(s string) bool { return s == "http /again" })
}

func TestAProxyThatRefusesTheLoginIsLeftAlone(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	x := newWebProxy(t, "me", "right", nil)
	pr := newProfile(ctx, t, p, ProfileOptions{Proxy: &Proxy{x.URL, "me", "wrong"}})
	loading := make(chan Loading, 100)
	openView(ctx, t, pr, "http://example.test/", Handler{Loading: func(l Loading) { loading <- l }})
	receive(ctx, t, "start", loading, func(l Loading) bool { return l.Loading })
	receive(ctx, t, "end", loading, func(l Loading) bool { return !l.Loading })
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.asked) > 0 || x.wrong == 0 || x.wrong > 100 {
		t.Errorf("it let %q through and was tried %d times", x.asked, x.wrong)
	}
}

func TestProxyParams(t *testing.T) {
	for in, want := range map[Proxy]string{
		{URL: "http://127.0.0.1:80"}:                    "http://127.0.0.1:80",
		{URL: "https://proxy.test:443/", Username: "a"}: "https://proxy.test:443",
		{URL: "socks5://[::1]:1080"}:                    "socks5://[::1]:1080",
		{URL: "socks5://h:1", Username: "a"}:            "",
		{URL: "http://h"}:                               "",
		{URL: "http://a:b@h:1"}:                         "",
		{URL: "http://h:1/path"}:                        "",
		{URL: "http://h,direct://:1"}:                   "",
		{URL: "http://h%3bftp=x:1"}:                     "",
		{URL: "direct://h:1"}:                           "",
		{URL: "h:1"}:                                    "",
		{}:                                              "",
	} {
		got, err := in.params()
		if want == "" {
			if err == nil {
				t.Errorf("%q is taken as %q", in.URL, got.Server)
			}
		} else if err != nil || got.Server != want {
			t.Errorf("%q: %v, %v", in.URL, got, err)
		}
	}
}

func TestNavigationsAreAskedFor(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	var mu sync.Mutex
	var served []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		served = append(served, strings.TrimSpace(r.URL.Path+" "+string(body)))
		mu.Unlock()
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/bad", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<title>%s</title><iframe src=/bad-frame></iframe><iframe src=/good-frame></iframe><img src=/image>
<form method=post action=/posted><input name=a value=b></form><a href="mailto:a@b.test">mail</a>`, r.URL.Path)
	}))
	t.Cleanup(s.Close)

	asked, external, failed, titles := make(chan *Navigation, 100), make(chan ExternalLink, 10), make(chan LoadError, 100), make(chan string, 100)
	h := Handler{
		Navigation: func(n *Navigation) {
			asked <- n
			if strings.Contains(n.URL, "/wait") {
				return
			}
			if strings.Contains(n.URL, "/bad") {
				_ = n.Deny()
			} else {
				_ = n.Allow()
			}
			_ = n.Allow() // does not count
		},
		External:  func(l ExternalLink) { external <- l },
		LoadError: func(e LoadError) { failed <- e },
		Title:     func(s string) { titles <- s },
	}
	v := openView(ctx, t, p.Default, s.URL+"/first", h)
	question := func(path string, main bool) *Navigation {
		t.Helper()
		return receive(ctx, t, "question for "+path, asked, func(n *Navigation) bool {
			return n.URL == s.URL+path && n.MainFrame == main
		})
	}
	question("/first", true)
	question("/bad-frame", false)
	question("/good-frame", false)
	receive(ctx, t, "title", titles, func(s string) bool { return s == "/first" })

	if err := v.LoadURL(s.URL + "/redirect"); err != nil {
		t.Fatal(err)
	}
	question("/redirect", true)
	question("/bad", true)
	receive(ctx, t, "error", failed, func(e LoadError) bool {
		return strings.HasSuffix(e.URL, "/bad") || strings.HasSuffix(e.URL, "/redirect")
	})

	var ok bool
	eventually(ctx, t, v, `document.title === "/first" && document.readyState === "complete" || null`, &ok) // the page stays
	if err := v.Eval(ctx, `document.querySelector("a").click()`, nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "external link", external, func(l ExternalLink) bool { return l.URL == "mailto:a@b.test" && l.MainFrame })
	if err := v.Eval(ctx, `document.forms[0].submit()`, nil); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "title", titles, func(s string) bool { return s == "/posted" })
	mu.Lock()
	if !slices.Contains(served, "/posted a=b") || !slices.Contains(served, "/image") || slices.ContainsFunc(served, func(s string) bool { return strings.HasPrefix(s, "/bad") }) {
		t.Errorf("the server was asked for %q", served)
	}
	mu.Unlock()

	// A view can be closed over a question, and the answer then is of no use.
	if err := v.LoadURL(s.URL + "/wait"); err != nil {
		t.Fatal(err)
	}
	n := question("/wait", true)
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	receive(ctx, t, "end of the view", v.Done(), func(struct{}) bool { return true })
	_ = n.Allow()
}

func TestBadCertificates(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<title>secret</title>`)
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0) // of handshakes that are to fail
	s.StartTLS()
	t.Cleanup(s.Close)
	open := func(pr *Profile, ask func(*CertificateError)) (<-chan string, <-chan LoadError) {
		titles, failed := make(chan string, 10), make(chan LoadError, 10)
		openView(ctx, t, pr, s.URL, Handler{
			CertificateError: ask, Title: func(s string) { titles <- s }, LoadError: func(e LoadError) { failed <- e },
		})
		return titles, failed
	}
	refused := func(e LoadError) bool { return e.Code <= -200 && e.Code > -220 }
	secret := func(s string) bool { return s == "secret" }

	_, failed := open(p.Default, nil)
	receive(ctx, t, "error", failed, refused)
	asked := make(chan *CertificateError, 10)
	_, failed = open(p.Default, func(e *CertificateError) { asked <- e; _ = e.Deny() })
	receive(ctx, t, "error", failed, refused)
	e := receive(ctx, t, "question", asked, func(*CertificateError) bool { return true })
	if e.URL != s.URL+"/" || !bytes.Equal(e.Certificate, s.Certificate().Raw) || e.Error() != "ggcef: the certificate is not from an authority this computer trusts" {
		t.Errorf("asked of %s, %v, %d bytes", e.URL, e, len(e.Certificate))
	}

	kept := newProfile(ctx, t, p, ProfileOptions{Name: "kept"})
	allow := func(e *CertificateError) { asked <- e; _ = e.Allow() }
	titles, _ := open(kept, allow)
	receive(ctx, t, "page", titles, secret)
	receive(ctx, t, "question", asked, func(*CertificateError) bool { return true })
	titles, _ = open(kept, allow)
	receive(ctx, t, "page", titles, secret)
	if len(asked) != 0 {
		t.Error("asked again for what was allowed")
	}
	_, failed = open(p.Default, nil)
	receive(ctx, t, "error of a profile that did not allow it", failed, refused)
	if err := kept.Close(ctx); err != nil {
		t.Fatal(err)
	}
	_, failed = open(newProfile(ctx, t, p, ProfileOptions{Name: "kept"}), nil)
	receive(ctx, t, "error of a profile opened anew", failed, refused)
}

func TestExtensionsInProfiles(t *testing.T) {
	ctx, p := startHelper(t, Options{Extensions: testExtensions(t, probeDir)})
	const probed = `document.documentElement.dataset.probe ? JSON.parse(document.documentElement.dataset.probe) : null`
	open := func(pr *Profile, title string) (*View, probe) {
		t.Helper()
		v := openView(ctx, t, pr, serve(t, "<title>"+title+"</title>"), Handler{})
		var got probe
		eventually(ctx, t, v, probed, &got)
		return v, got
	}
	names := []string{"one", "two"}
	var of []*Extensions
	var profiles []*Profile
	var views []*View
	var id string
	for _, name := range names {
		pr := newProfile(ctx, t, p, ProfileOptions{Name: name})
		v, got := open(pr, name)
		x, err := pr.StartExtensions(ctx, ExtensionHandler{})
		if err != nil {
			t.Fatal(err)
		}
		if err := x.SetTabs(ctx, Tabs{Views: []*View{v}, Active: v}); err != nil {
			t.Fatal(err)
		}
		of = append(of, x)
		profiles, views, id = append(profiles, pr), append(views, v), got.ID
	}
	for i, pr := range profiles {
		popup, err := pr.NewView(ctx, ViewOptions{URL: "chrome-extension://" + id + "/popup.html", Width: 100, Height: 100})
		if err != nil {
			t.Fatal(err)
		}
		var ready bool
		eventually(ctx, t, popup, `document.title === "probe popup" || null`, &ready)
		var raw json.RawMessage
		const seen = `Promise.all([chrome.tabs.query({}).then(t => t.map(t => t.title).join()), chrome.runtime.sendMessage({type: "active"})])`
		if err := popup.Eval(ctx, seen, &raw); err != nil || string(raw) != fmt.Sprintf(`[%q,%q]`, names[i], names[i]) {
			t.Errorf("the extension in %s sees %s, %v", names[i], raw, err)
		}
	}
	if err := of[0].SetTabs(ctx, Tabs{Views: views}); err == nil {
		t.Error("a profile took a tab of another")
	}

	// It is not in a profile in memory, as in a private window of Chrome's.
	private := openView(ctx, t, newProfile(ctx, t, p, ProfileOptions{}), serve(t, `<title>private</title>`), Handler{})
	var ok bool
	eventually(ctx, t, private, `document.title === "private" && document.readyState === "complete" || null`, &ok)
	time.Sleep(300 * time.Millisecond)
	if err := private.Eval(ctx, `document.documentElement.dataset.probe === undefined`, &ok); err != nil || !ok {
		t.Errorf("an extension runs in a private profile (%v)", err)
	}
}

// One that is opened right after it was closed has all of its databases, and its cookies.
func TestAProfileIsOpenedAnew(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	url := serve(t, `<script>document.cookie = "n=" + (+(document.cookie.split("=")[1] || 0) + 1) + "; max-age=9999"; window.n = document.cookie</script>`)
	watch := openView(ctx, t, p.Default, "about:blank", Handler{})
	for i := range 12 {
		pr := newProfile(ctx, t, p, ProfileOptions{Name: "kept"})
		var got string
		eventually(ctx, t, openView(ctx, t, pr, url, Handler{}), `window.n ?? null`, &got)
		if want := fmt.Sprintf("n=%d", i+1); got != want {
			t.Fatalf("%s, not %s", got, want)
		}
		if err := pr.Close(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// Chromium counts what it could not open.
	var failed struct{ Histograms []json.RawMessage }
	if err := watch.CDP(ctx, "Browser.getHistograms", map[string]any{"query": "Profile.ProfileError2"}, &failed); err != nil {
		t.Fatal(err)
	}
	if len(failed.Histograms) > 0 {
		t.Errorf("a profile was not opened whole: %s", failed.Histograms)
	}
}
