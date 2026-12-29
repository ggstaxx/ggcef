package ggcef

import (
	"os"
	"os/exec"
)

// link is the connection to a helper: a socket, and a Mach port for the surfaces
// of its frames.
type link struct {
	*os.File
	theirs *os.File
	ports  *surfacePort // the reading goroutine's
}

func newLink() (*link, error) {
	ports, err := newSurfacePort()
	if err != nil {
		return nil, err
	}
	ours, theirs, err := socketPair()
	if err != nil {
		ports.close()
		return nil, err
	}
	return &link{ours, theirs, ports}, nil
}

// attach gives cmd, not started yet, the helper's end.
func (l *link) attach(cmd *exec.Cmd) {
	inherit(cmd, l.theirs)
	cmd.Env = append(cmd.Env, "GGCEF_PORT="+l.ports.name)
}

// attached is called when cmd was started or has failed to.
func (l *link) attached() { _ = l.theirs.Close() }

func (l *link) close() {
	l.ports.close()
	_ = l.Close()
}

// surface takes what came with the frame message h, which was just read.
func (l *link) surface(helper *os.Process, h frameHeader) (surface, error) {
	s, err := l.ports.receive(helper.Pid)
	if err != nil {
		return 0, err
	}
	if w, hgt := s.size(); h.kind != surfaceIOSurface || w != h.width || hgt != h.height {
		s.release()
		return 0, badSurface(h)
	}
	return s, nil
}
