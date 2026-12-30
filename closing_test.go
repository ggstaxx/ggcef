package ggcef

import (
	"testing"
)

// A view may be closed before Chromium has made it, and take nothing else along.
func TestAViewIsClosedAsItOpens(t *testing.T) {
	ctx, p := startHelper(t, Options{})
	other := openView(ctx, t, p.Default, serve(t, `<title>there</title>`), Handler{})
	for id := uint32(1000); id < 1020; id++ {
		if err := p.post(id, "create", map[string]any{"width": 10, "height": 10, "scale": 1, "fps": 60, "url": "about:blank", "profile": 0}); err != nil {
			t.Fatal(err)
		}
		if err := p.post(id, "close", nil); err != nil {
			t.Fatal(err)
		}
	}
	becomes(ctx, t, other, `document.title`, "there")
}
