package ggcef

import (
	"bytes"
	"testing"
)

func FuzzReadMessage(f *testing.F) {
	f.Add(appendMessage(nil, message{kindControl, 7, []byte(`{"event":"ready"}`)}))
	f.Add(appendMessage(nil, message{kindFrame, 1, make([]byte, frameLen)}))
	f.Add([]byte{1, 0, 0, 0, 9, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) >= 4 && b[3] != 0 {
			t.Skip("only a large allocation")
		}
		m, err := readMessage(bytes.NewReader(b))
		if err != nil {
			return
		}
		if got := appendMessage(nil, m); !bytes.Equal(got, b[:len(got)]) {
			t.Fatalf("read %+v from %x, which encodes as %x", m, b, got)
		}
		if m.kind == kindFrame {
			if h, err := parseFrame(m.body); err == nil && h.element > ElementPopup {
				t.Fatalf("frame of element %d", h.element)
			}
		}
	})
}
