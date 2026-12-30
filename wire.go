package ggcef

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The framing of docs/protocol.md; helper/src/wire.zig is its other end.

const (
	headerLen       = 12
	frameLen        = 40
	maxBody         = 256 << 20
	protocolVersion = 10
)

type kind uint8

const (
	kindControl kind = 1
	kindFrame   kind = 2
	kindCDP     kind = 3
)

type message struct {
	kind kind
	view uint32
	body []byte
}

var errMalformed = errors.New("ggcef: malformed message")

func appendMessage(b []byte, m message) []byte {
	b = binary.LittleEndian.AppendUint32(b, uint32(len(m.body)))
	b = append(b, byte(m.kind), 0, 0, 0)
	b = binary.LittleEndian.AppendUint32(b, m.view)
	return append(b, m.body...)
}

func readMessage(r io.Reader) (message, error) {
	var h [headerLen]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return message{}, err
	}
	n := binary.LittleEndian.Uint32(h[:])
	m := message{kind: kind(h[4]), view: binary.LittleEndian.Uint32(h[8:])}
	if n > maxBody || m.kind < kindControl || m.kind > kindCDP || h[5]|h[6]|h[7] != 0 {
		return message{}, errMalformed
	}
	m.body = make([]byte, n)
	if _, err := io.ReadFull(r, m.body); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return message{}, err
	}
	return m, nil
}

// Element says what a Frame is a picture of.
type Element uint32

const (
	ElementView  Element = 0
	ElementPopup Element = 1 // an open <select>, drawn over the view
)

type surfaceKind uint32

const (
	surfaceIOSurface surfaceKind = 1
	surfaceMemory    surfaceKind = 2
	surfaceD3D       surfaceKind = 3
	surfaceDMABuf    surfaceKind = 4
)

// frameHeader is the body of a frame message. A handle of the surface goes with it.
type frameHeader struct {
	surface       uint32
	element       Element
	width, height int
	x, y          int
	kind          surfaceKind
	stride        int    // of memory and of a dmabuf
	handle        uint64 // on Windows
}

func parseFrame(b []byte) (frameHeader, error) {
	if len(b) != frameLen {
		return frameHeader{}, errMalformed
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i*4:]) }
	f := frameHeader{
		surface: u(0), element: Element(u(1)),
		width: int(u(2)), height: int(u(3)),
		x: int(int32(u(4))), y: int(int32(u(5))),
		kind: surfaceKind(u(6)), stride: int(u(7)),
		handle: binary.LittleEndian.Uint64(b[32:]),
	}
	const most = 1 << 17 // 16384 logical pixels at a scale of 8
	if f.element > ElementPopup || f.width < 1 || f.height < 1 || f.width > most || f.height > most {
		return frameHeader{}, fmt.Errorf("%w: a %dx%d frame of element %d", errMalformed, f.width, f.height, f.element)
	}
	return f, nil
}

// memorySize is how much memory the surface has to be, if it is memory.
func (h frameHeader) memorySize() (int, bool) {
	return h.stride * h.height, h.kind == surfaceMemory && h.stride >= h.width*4 && h.stride <= 1<<20
}

func badSurface(h frameHeader) error {
	return fmt.Errorf("%w: a %dx%d frame has another surface", errMalformed, h.width, h.height)
}
