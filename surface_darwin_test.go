package ggcef

import (
	"os"
	"strings"
	"testing"
	"unsafe"
)

func TestASurfaceIsTakenFromTheHelperOnly(t *testing.T) {
	t.Parallel()
	p, err := newSurfacePort()
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	// This process sends itself a port that is not a surface's.
	send := func() {
		t.Helper()
		const makeSend, copySend = 20, 19
		m := [10]uint32{1<<31 | makeSend, machLen, p.port, 0, 0, 0, 1, mach.self, 0, copySend << 16}
		if r := mach.msg(unsafe.Pointer(&m), 1, machLen, 0, 0, 0, 0); r != 0 {
			t.Fatalf("send: %#x", uint32(r))
		}
	}
	send()
	if s, err := p.receive(os.Getpid() + 1); err == nil || !strings.Contains(err.Error(), "without its surface") {
		t.Errorf("a port of another process gave %v, %v", s, err)
	}
	send()
	if s, err := p.receive(os.Getpid()); err == nil || !strings.Contains(err.Error(), "not a surface") {
		t.Errorf("a port that is no surface gave %v, %v", s, err)
	}
}
