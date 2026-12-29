package ggcef

import (
	"image"
	"sync"
)

// Frame is a painted view or popup, in memory the GPU and the helper share.
type Frame struct {
	Element       Element
	Width, Height int // in physical pixels
	X, Y          int // where a popup is, in the view's logical pixels

	surface surface
	id      uint32
	view    *View
	once    sync.Once
}

// Surface is the picture as an IOSurfaceRef: BGRA with premultiplied alpha. It is
// valid, and its picture does not change, until Release.
func (f *Frame) Surface() uintptr { return uintptr(f.surface) }

// ReadPixels copies the picture to dst as BGRA rows without padding. dst must
// hold Width*Height*4 bytes.
func (f *Frame) ReadPixels(dst []byte) error {
	return f.surface.read(dst[:f.Width*f.Height*4], f.Width, f.Height)
}

// RGBA is a copy of the picture.
func (f *Frame) RGBA() (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, f.Width, f.Height))
	if err := f.ReadPixels(img.Pix); err != nil {
		return nil, err
	}
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
	}
	return img, nil
}

// Release lets the view paint in the surface again. Call it when the GPU has
// finished reading too. It may be called on any goroutine, and again.
func (f *Frame) Release() {
	f.once.Do(func() {
		f.surface.release()
		if f.view != nil {
			_ = f.view.post("release_surface", map[string]any{"surface": f.id})
		}
	})
}
