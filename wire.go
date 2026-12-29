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
	frameLen        = 24
	maxBody         = 256 << 20
	protocolVersion = 3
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

// frameHeader is the body of a frame message. A Mach port goes with it.
type frameHeader struct {
	surface       uint32
	element       Element
	width, height int
	x, y          int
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
	}
	if f.element > ElementPopup {
		return frameHeader{}, fmt.Errorf("%w: frame of element %d", errMalformed, f.element)
	}
	return f, nil
}
