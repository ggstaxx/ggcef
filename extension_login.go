package ggcef

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// login is a site or a proxy that asks who is there. Only extensions are asked: the
// profile's own proxy never comes here.
type login struct {
	ID     uint32 `json:"id"`
	URL    string `json:"url"`
	Proxy  bool   `json:"proxy"`
	Host   string `json:"host"`
	Port   int    `json:"port"`
	Realm  string `json:"realm"`
	Scheme string `json:"scheme"`
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (v *View) askLogin(params json.RawMessage) {
	var l login
	deliver(params, &l, func() {
		x := v.profile.extensions.Load()
		if x == nil {
			_ = v.post("answer_login", map[string]any{"id": l.ID})
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(x.ctx, time.Minute)
			defer cancel()
			_ = v.post("answer_login", map[string]any{"id": l.ID, "with": x.logIn(ctx, v, l)})
		}()
	})
}

// logIn asks the extensions, one after the other, as listeners of
// chrome.webRequest.onAuthRequired.
func (x *Extensions) logIn(ctx context.Context, v *View, l login) *credentials {
	v.mu.Lock()
	tab := v.tabID
	v.mu.Unlock()
	x.mu.Lock()
	if x.views[tab] == nil {
		tab = -1
	}
	var agents []*agent
	for _, a := range x.agents {
		if a.about.Login {
			agents = append(agents, a)
		}
	}
	x.mu.Unlock()
	slices.SortFunc(agents, func(a, b *agent) int { return strings.Compare(a.id, b.id) })
	details, _ := json.Marshal(map[string]any{
		"requestId": fmt.Sprintf("ggcef-%d-%d", v.id, l.ID), "url": l.URL, "method": "GET", "tabId": tab,
		"frameId": 0, "parentFrameId": -1, "type": "other", "timeStamp": time.Now().UnixMilli(),
		"isProxy": l.Proxy, "scheme": strings.ToLower(l.Scheme), "realm": l.Realm,
		"challenger": map[string]any{"host": l.Host, "port": l.Port},
		"statusCode": map[bool]int{true: 407, false: 401}[l.Proxy],
		"statusLine": map[bool]string{true: "HTTP/1.1 407 Proxy Authentication Required", false: "HTTP/1.1 401 Unauthorized"}[l.Proxy],
	})
	for _, a := range agents {
		var answer struct {
			With   *credentials `json:"with"`
			Cancel bool         `json:"cancel"`
		}
		if err := a.evalWorker(ctx, "chrome.tabs.__ggcef.login("+string(details)+")", &answer); err != nil {
			continue
		}
		if answer.With != nil || answer.Cancel {
			return answer.With
		}
	}
	return nil
}

// logInAhead has the login of a proxy that an extension has set be asked for in a page of
// ours. Chromium remembers it then, and asks nobody for what comes from a worker.
func (x *Extensions) logInAhead() {
	ctx, cancel := context.WithTimeout(x.ctx, 20*time.Second)
	defer cancel()
	if c, err := x.p.companion(ctx); err == nil {
		// There is no such site, which only the proxy finds out.
		_ = c.Eval(ctx, `fetch("http://ggcef.invalid/", {mode: "no-cors", cache: "no-store", signal: AbortSignal.timeout(15000)}).then(() => 0, () => 0)`, nil)
	}
}
