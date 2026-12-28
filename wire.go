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
	frameHeaderLen  = 20
	maxBody         = 256 << 20
	protocolVersion = 1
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

// Frame is a painted view or popup.
type Frame struct {
	Element       Element
	Width, Height int // in physical pixels
	X, Y          int // where a popup is, in the view's logical pixels
	BGRA          []byte
}

func parseFrame(b []byte) (Frame, error) {
	if len(b) < frameHeaderLen {
		return Frame{}, errMalformed
	}
	u := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i*4:]) }
	f := Frame{
		Element: Element(u(0)),
		Width:   int(u(1)),
		Height:  int(u(2)),
		X:       int(int32(u(3))),
		Y:       int(int32(u(4))),
		BGRA:    b[frameHeaderLen:],
	}
	if f.Element > ElementPopup || uint64(u(1))*uint64(u(2)) != uint64(len(f.BGRA))/4 || len(f.BGRA)%4 != 0 {
		return Frame{}, fmt.Errorf("%w: %dx%d frame of %d bytes", errMalformed, f.Width, f.Height, len(f.BGRA))
	}
	return f, nil
}
