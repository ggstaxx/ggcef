//go:build linux || windows

package ggcef

import (
	"errors"
	"fmt"
)

// surface is memory the helper has written and this process has mapped to read,
// or a texture, which this process has a handle of.
type surface struct {
	bgra   []byte // nil for a texture
	stride int
	handle uintptr // of a texture
}

func (s surface) ioSurface() uintptr { return 0 }

func (s surface) read(f func(bgra []byte, stride int)) error {
	if s.bgra == nil {
		return fmt.Errorf("ggcef: the frame is a texture: %w", errors.ErrUnsupported)
	}
	f(s.bgra, s.stride)
	return nil
}
