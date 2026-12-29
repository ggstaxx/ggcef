package ggcef

import (
	"encoding/binary"
	"image"
	"sync"
)

// Frame is a painted view or popup, in memory shared with the helper or, with
// ViewOptions.Textures, on the GPU. Its picture is BGRA with premultiplied alpha.
type Frame struct {
	Element       Element
	Width, Height int // in physical pixels
	X, Y          int // where a popup is, in the view's logical pixels

	surface surface
	id      uint32
	view    *View
	once    sync.Once
}

// IOSurface is the picture as an IOSurfaceRef on macOS, which the GPU can draw as
// it is, and 0 elsewhere. It is valid, and its picture does not change, until
// Release.
func (f *Frame) IOSurface() uintptr { return f.surface.ioSurface() }

// D3DTexture is the picture as the NT handle of a shared Direct3D texture, and 0
// if it is not one. The GPU has finished writing it. It is valid, and its picture
// does not change, until Release, which closes the handle.
func (f *Frame) D3DTexture() uintptr { return f.surface.d3dTexture() }

// DMABuf is a picture in one linear plane, from the buffer's beginning.
type DMABuf struct {
	FD     int
	Stride int
}

// DMABuf is the picture as a DMA-BUF of Linux, if it is one. The GPU has finished
// writing it. It is valid, and its picture does not change, until Release, which
// closes the descriptor.
func (f *Frame) DMABuf() (DMABuf, bool) { return f.surface.dmaBuf() }

// ReadPixels copies the picture to dst as BGRA rows without padding. dst must
// hold Width*Height*4 bytes. A Direct3D texture or a DMA-BUF can not be read:
// that is errors.ErrUnsupported.
func (f *Frame) ReadPixels(dst []byte) error {
	row := f.Width * 4
	dst = dst[:row*f.Height]
	return f.surface.read(func(bgra []byte, stride int) {
		if stride == row {
			copy(dst, bgra)
			return
		}
		for y := range f.Height {
			copy(dst[y*row:][:row], bgra[y*stride:])
		}
	})
}

// RGBA is a copy of the picture. See ReadPixels.
func (f *Frame) RGBA() (*image.RGBA, error) {
	img := image.NewRGBA(image.Rect(0, 0, f.Width, f.Height))
	err := f.surface.read(func(bgra []byte, stride int) {
		for y := range f.Height {
			from, to := bgra[y*stride:][:f.Width*4], img.Pix[y*img.Stride:][:f.Width*4]
			for len(from) >= 4 && len(to) >= 4 {
				p := binary.LittleEndian.Uint32(from)
				binary.LittleEndian.PutUint32(to, p&0xff00ff00|p>>16&0xff|p&0xff<<16)
				from, to = from[4:], to[4:]
			}
		}
	})
	if err != nil {
		return nil, err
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
