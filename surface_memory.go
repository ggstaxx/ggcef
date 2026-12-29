//go:build linux || windows

package ggcef

// surface is memory the helper has written and this process has mapped to read.
type surface struct {
	bgra   []byte
	stride int
}

func (s surface) ioSurface() uintptr { return 0 }

func (s surface) read(f func(bgra []byte, stride int)) error {
	f(s.bgra, s.stride)
	return nil
}
