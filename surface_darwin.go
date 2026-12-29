package ggcef

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

var mach struct {
	msg        func(m unsafe.Pointer, option int32, send, receive, from, timeout, notify uint32) int32
	msgDestroy func(m unsafe.Pointer)
	checkIn    func(bootstrap uint32, name string, port *uint32) int32
	modRefs    func(task, name, right uint32, delta int32) int32
	deallocate func(task, name uint32) int32

	self, bootstrap uint32
}

var iosurface struct {
	fromPort      func(port uint32) uintptr
	width, height func(s uintptr) uint64
	bytesPerRow   func(s uintptr) uint64
	base          func(s uintptr) unsafe.Pointer
	lock, unlock  func(s uintptr, options uint32, seed *uint32) int32
	cfRelease     func(s uintptr)
}

var loadSystem = sync.OnceValue(func() error {
	const flags = purego.RTLD_LAZY | purego.RTLD_GLOBAL
	system, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", flags)
	if err != nil {
		return err
	}
	surfaces, err := purego.Dlopen("/System/Library/Frameworks/IOSurface.framework/IOSurface", flags)
	if err != nil {
		return err
	}
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", flags)
	if err != nil {
		return err
	}
	for name, v := range map[string]*uint32{"mach_task_self_": &mach.self, "bootstrap_port": &mach.bootstrap} {
		p, err := purego.Dlsym(system, name)
		if err != nil {
			return err
		}
		*v = **(**uint32)(unsafe.Pointer(&p))
	}
	purego.RegisterLibFunc(&mach.msg, system, "mach_msg")
	purego.RegisterLibFunc(&mach.msgDestroy, system, "mach_msg_destroy")
	purego.RegisterLibFunc(&mach.checkIn, system, "bootstrap_check_in")
	purego.RegisterLibFunc(&mach.modRefs, system, "mach_port_mod_refs")
	purego.RegisterLibFunc(&mach.deallocate, system, "mach_port_deallocate")
	purego.RegisterLibFunc(&iosurface.fromPort, surfaces, "IOSurfaceLookupFromMachPort")
	purego.RegisterLibFunc(&iosurface.width, surfaces, "IOSurfaceGetWidth")
	purego.RegisterLibFunc(&iosurface.height, surfaces, "IOSurfaceGetHeight")
	purego.RegisterLibFunc(&iosurface.bytesPerRow, surfaces, "IOSurfaceGetBytesPerRow")
	purego.RegisterLibFunc(&iosurface.base, surfaces, "IOSurfaceGetBaseAddress")
	purego.RegisterLibFunc(&iosurface.lock, surfaces, "IOSurfaceLock")
	purego.RegisterLibFunc(&iosurface.unlock, surfaces, "IOSurfaceUnlock")
	purego.RegisterLibFunc(&iosurface.cfRelease, cf, "CFRelease")
	return nil
})

// surfacePort is where the helper sends the surfaces of its frames. A socket
// can not carry Mach ports, and a child can not inherit them from Go, so the
// helper looks this one up by a name only it is told.
type surfacePort struct {
	name string
	port uint32
}

func newSurfacePort() (*surfacePort, error) {
	if err := loadSystem(); err != nil {
		return nil, err
	}
	p := &surfacePort{name: "dev.ggstaxx.ggcef." + rand.Text()}
	if r := mach.checkIn(mach.bootstrap, p.name, &p.port); r != 0 {
		return nil, fmt.Errorf("ggcef: register the surface port: error %d", r)
	}
	return p, nil
}

func (p *surfacePort) close() {
	const receiveRight = 1
	mach.modRefs(mach.self, p.port, receiveRight, -1)
}

// The layout of a message with one port and its audit trailer.
const (
	machSize      = 4
	machPortCount = 24
	machPort      = 28
	machPortKind  = 36 // two bytes of padding, the disposition and the type
	machLen       = 40
	machSenderPID = machLen + 20 + 5*4 // the sixth word of the audit token
)

// receive takes the next surface that process pid has sent. The helper sends
// it before the message it goes with, so there is one.
func (p *surfacePort) receive(pid int) (surface, error) {
	const (
		receiveWithTimeout = 0x2 | 0x100
		auditTrailer       = 3 << 24
		complexMessage     = 1 << 31
		moveSend           = 17
		timeoutMS          = 1000
	)
	for {
		var words [64]uint32 // aligned as a message must be
		m := unsafe.Pointer(&words)
		if r := mach.msg(m, receiveWithTimeout|auditTrailer, 0, uint32(unsafe.Sizeof(words)), p.port, timeoutMS, 0); r != 0 {
			return 0, fmt.Errorf("%w: a frame came without its surface: error %#x", errMalformed, uint32(r))
		}
		b := unsafe.Slice((*byte)(m), unsafe.Sizeof(words))
		u := func(at int) uint32 { return binary.NativeEndian.Uint32(b[at:]) }
		if u(0)&complexMessage == 0 || u(machSize) != machLen || u(machPortCount) != 1 ||
			u(machPortKind)>>16 != moveSend || u(machSenderPID) != uint32(pid) {
			mach.msgDestroy(m) // not from the helper
			continue
		}
		s := iosurface.fromPort(u(machPort))
		mach.deallocate(mach.self, u(machPort))
		if s == 0 {
			return 0, fmt.Errorf("%w: what came with a frame is not a surface", errMalformed)
		}
		return surface(s), nil
	}
}

// surface is an IOSurfaceRef we hold a reference to.
type surface uintptr

func (s surface) size() (width, height int) {
	return int(iosurface.width(uintptr(s))), int(iosurface.height(uintptr(s)))
}

func (s surface) ioSurface() uintptr { return uintptr(s) }

func (s surface) d3dTexture() uintptr { return 0 }

func (s surface) dmaBuf() (DMABuf, bool) { return DMABuf{}, false }

// read gives f the pixels, which are there until it returns.
func (s surface) read(f func(bgra []byte, stride int)) error {
	const readOnly = 1
	if r := iosurface.lock(uintptr(s), readOnly, nil); r != 0 {
		return fmt.Errorf("ggcef: lock surface: error %#x", uint32(r))
	}
	defer iosurface.unlock(uintptr(s), readOnly, nil)
	_, height := s.size()
	stride := int(iosurface.bytesPerRow(uintptr(s)))
	f(unsafe.Slice((*byte)(iosurface.base(uintptr(s))), stride*height), stride)
	return nil
}

func (s surface) release() { iosurface.cfRelease(uintptr(s)) }
