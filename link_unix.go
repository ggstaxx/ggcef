//go:build darwin || linux

package ggcef

import (
	"os"
	"os/exec"
	"syscall"
)

// socketPair is a connected pair, ours nonblocking so that closing it interrupts
// a read.
func socketPair() (ours, theirs *os.File, err error) {
	syscall.ForkLock.RLock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, os.NewSyscallError("socketpair", err)
	}
	if err := syscall.SetNonblock(fds[0], true); err != nil {
		_ = syscall.Close(fds[0])
		_ = syscall.Close(fds[1])
		return nil, nil, os.NewSyscallError("setnonblock", err)
	}
	return os.NewFile(uintptr(fds[0]), "ggcef"), os.NewFile(uintptr(fds[1]), "ggcef-helper"), nil
}

// inherit gives cmd the socket.
func inherit(cmd *exec.Cmd, socket *os.File) {
	cmd.ExtraFiles = []*os.File{socket} // which begin at 3
	cmd.Env = append(cmd.Env, "GGCEF_FD=3")
}
