package ggcef

import (
	"bytes"
	"testing"
)

func FuzzReadMessage(f *testing.F) {
	f.Add(appendMessage(nil, message{kindControl, 7, []byte(`{"event":"ready"}`)}))
	f.Add(appendMessage(nil, message{kindFrame, 1, make([]byte, frameHeaderLen+16)}))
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
		if m.kind != kindFrame {
			return
		}
		if fr, err := parseFrame(m.body); err == nil && fr.Width*fr.Height*4 != len(fr.BGRA) {
			t.Fatalf("%dx%d frame with %d bytes", fr.Width, fr.Height, len(fr.BGRA))
		}
	})
}
