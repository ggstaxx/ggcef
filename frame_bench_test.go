//go:build linux || windows

package ggcef

import "testing"

func BenchmarkRGBA(b *testing.B) {
	const w, h = 3200, 2000
	f := &Frame{Width: w, Height: h, surface: testSurface(make([]byte, w*h*4), w*4)}
	b.SetBytes(w * h * 4)
	for b.Loop() {
		if _, err := f.RGBA(); err != nil {
			b.Fatal(err)
		}
	}
}
