package ggcef

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// link is the connection to a helper: a pipe each way.
type link struct {
	in, out *os.File
	theirs  [2]*os.File // what it reads and writes
}

func newLink() (*link, error) {
	in, theirOut, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	theirIn, out, err := os.Pipe()
	if err != nil {
		_ = in.Close()
		_ = theirOut.Close()
		return nil, err
	}
	return &link{in: in, out: out, theirs: [2]*os.File{theirIn, theirOut}}, nil
}

func (l *link) Read(b []byte) (int, error)  { return l.in.Read(b) }
func (l *link) Write(b []byte) (int, error) { return l.out.Write(b) }

// attach gives cmd, not started yet, the helper's ends.
func (l *link) attach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	var fds [2]uintptr
	for i, f := range l.theirs {
		fds[i] = f.Fd()
		// Inherited by cmd alone: Go names to each child what it is to have.
		_ = windows.SetHandleInformation(windows.Handle(fds[i]), windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT)
		cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(fds[i]))
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("GGCEF_PIPES=%d,%d", fds[0], fds[1]))
}

// attached is called when cmd was started or has failed to.
func (l *link) attached() {
	for _, f := range l.theirs {
		_ = f.Close()
	}
}

// Close hangs up. A read that goes on ends when the helper has, too.
func (l *link) Close() error { return errors.Join(l.out.Close(), l.in.Close()) }

func (l *link) close() { _ = l.Close() }

// surface takes what came with the frame message h, which was just read: a handle
// in the helper, which is closed there.
func (l *link) surface(helper *os.Process, h frameHeader) (surface, error) {
	size, ok := h.memorySize()
	if !ok && h.kind != surfaceD3D || h.handle == 0 {
		return surface{}, badSurface(h)
	}
	var mine windows.Handle
	var err error
	if e := helper.WithHandle(func(process uintptr) {
		err = windows.DuplicateHandle(windows.Handle(process), windows.Handle(h.handle), windows.CurrentProcess(), &mine,
			0, false, windows.DUPLICATE_SAME_ACCESS|windows.DUPLICATE_CLOSE_SOURCE)
	}); e != nil {
		return surface{}, e
	}
	if err != nil {
		return surface{}, os.NewSyscallError("DuplicateHandle", err)
	}
	if h.kind == surfaceD3D {
		return surface{handle: uintptr(mine)}, nil
	}
	defer windows.CloseHandle(mine) // the view stays
	// It fails for a section smaller than this.
	at, err := windows.MapViewOfFile(mine, windows.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		return surface{}, os.NewSyscallError("MapViewOfFile", err)
	}
	return surface{bgra: unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&at))), size), stride: h.stride}, nil
}

func (s surface) release() {
	if s.bgra == nil {
		_ = windows.CloseHandle(windows.Handle(s.handle))
		return
	}
	_ = windows.UnmapViewOfFile(uintptr(unsafe.Pointer(unsafe.SliceData(s.bgra))))
}

func (s surface) d3dTexture() uintptr { return s.handle }

func (s surface) dmaBuf() (DMABuf, bool) { return DMABuf{}, false }
