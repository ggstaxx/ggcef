//go:build !darwin

package ggcef

import "errors"

type surfacePort struct{ name string }

func newSurfacePort() (*surfacePort, error) {
	return nil, errors.New("ggcef: only macOS is supported so far")
}

func (*surfacePort) receive(int) (surface, error) { panic("unreachable") }
func (*surfacePort) close()                       {}

type surface uintptr

func (surface) size() (width, height int)   { return 0, 0 }
func (surface) read([]byte, int, int) error { return errors.ErrUnsupported }
func (surface) release()                    {}
