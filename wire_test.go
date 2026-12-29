package ggcef

import (
	"bytes"
	"testing"
)

func FuzzReadMessage(f *testing.F) {
	f.Add(appendMessage(nil, message{kindControl, 7, []byte(`{"event":"ready"}`)}))
	f.Add(appendMessage(nil, message{kindFrame, 1, append([]byte{1, 0, 0, 0, 1, 0, 0, 0, 9, 0, 0, 0, 7, 0, 0, 0}, make([]byte, frameLen-16)...)}))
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
			h, err := parseFrame(m.body)
			if err != nil {
				return
			}
			if n, ok := h.memorySize(); h.element > ElementPopup || ok && n < h.width*h.height*4 {
				t.Fatalf("frame %+v in %d bytes", h, n)
			}
		}
	})
}
