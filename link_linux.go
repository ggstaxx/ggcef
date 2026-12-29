package ggcef

import (
	"io"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

// link is the connection to a helper: a socket that also carries descriptors.
type link struct {
	*os.File
	theirs *os.File
	fds    []int // come but not taken yet; the reading goroutine's
}

func newLink() (*link, error) {
	ours, theirs, err := socketPair()
	if err != nil {
		return nil, err
	}
	return &link{File: ours, theirs: theirs}, nil
}

// attach gives cmd, not started yet, the helper's end.
func (l *link) attach(cmd *exec.Cmd) { inherit(cmd, l.theirs) }

// attached is called when cmd was started or has failed to.
func (l *link) attached() { _ = l.theirs.Close() }

func (l *link) close() {
	for _, fd := range l.fds {
		_ = unix.Close(fd)
	}
	l.fds = nil
	_ = l.Close()
}

// Read is that of the socket, and keeps the descriptors that come with the bytes.
func (l *link) Read(b []byte) (n int, err error) {
	raw, err := l.SyscallConn()
	if err != nil {
		return 0, err
	}
	control := make([]byte, unix.CmsgSpace(4))
	var controlLen, flags int
	waited := raw.Read(func(fd uintptr) bool {
		for {
			n, controlLen, flags, _, err = unix.Recvmsg(int(fd), b, control, unix.MSG_CMSG_CLOEXEC)
			if err != unix.EINTR {
				return err != unix.EAGAIN
			}
		}
	})
	if waited != nil {
		return 0, waited
	}
	if err != nil {
		return 0, os.NewSyscallError("recvmsg", err)
	}
	if controlLen > 0 {
		messages, err := unix.ParseSocketControlMessage(control[:controlLen])
		if err != nil {
			return 0, errMalformed
		}
		for _, m := range messages {
			if fds, err := unix.ParseUnixRights(&m); err == nil {
				l.fds = append(l.fds, fds...)
			}
		}
	}
	if flags&unix.MSG_CTRUNC != 0 {
		return 0, errMalformed
	}
	if n == 0 && len(b) > 0 {
		return 0, io.EOF
	}
	return n, nil
}

// surface takes what came with the frame message h, which was just read.
func (l *link) surface(_ *os.Process, h frameHeader) (surface, error) {
	if len(l.fds) == 0 {
		return surface{}, badSurface(h)
	}
	fd := l.fds[0]
	l.fds = l.fds[1:]
	if h.kind == surfaceDMABuf {
		return surface{stride: h.stride, handle: uintptr(fd)}, nil
	}
	defer unix.Close(fd) // the mapping stays
	size, ok := h.memorySize()
	if !ok {
		return surface{}, badSurface(h)
	}
	// It must stay as large as it is, or reading it could end this process.
	seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0)
	var st unix.Stat_t
	if err != nil || seals&unix.F_SEAL_SHRINK == 0 || unix.Fstat(fd, &st) != nil || st.Size < int64(size) {
		return surface{}, badSurface(h)
	}
	b, err := unix.Mmap(fd, 0, size, unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return surface{}, os.NewSyscallError("mmap", err)
	}
	return surface{bgra: b, stride: h.stride}, nil
}

func (s surface) release() {
	if s.bgra == nil {
		_ = unix.Close(int(s.handle))
		return
	}
	_ = unix.Munmap(s.bgra)
}

func (s surface) d3dTexture() uintptr { return 0 }

func (s surface) dmaBuf() (DMABuf, bool) {
	return DMABuf{FD: int(s.handle), Stride: s.stride}, s.bgra == nil
}
