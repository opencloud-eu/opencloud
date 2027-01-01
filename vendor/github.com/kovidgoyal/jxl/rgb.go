package jxl

import (
	"image"
	"image/color"
)

// RGB is an in-memory image of opaque 8-bit RGB samples, three bytes per
// pixel. Decode returns it for opaque 8-bit color images when
// Options.PackedRGB is set.
type RGB struct {
	// Pix holds the samples in R, G, B order. The pixel at (x, y) starts at
	// Pix[(y-Rect.Min.Y)*Stride + (x-Rect.Min.X)*3].
	Pix []uint8
	// Stride is the Pix stride in bytes between vertically adjacent pixels.
	Stride int
	// Rect is the image's bounds.
	Rect image.Rectangle
}

// RGBModel converts colors to opaque color.RGBA. Translucent colors are
// composited over black.
var RGBModel color.Model = color.ModelFunc(rgbModel)

func rgbModel(c color.Color) color.Color {
	if c, ok := c.(color.RGBA); ok && c.A == 0xff {
		return c
	}

	r, g, b, _ := c.RGBA()

	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}
}

// NewRGB returns a new RGB image with the given bounds.
func NewRGB(r image.Rectangle) *RGB {
	w, h := r.Dx(), r.Dy()

	return &RGB{Pix: make([]uint8, 3*w*h), Stride: 3 * w, Rect: r}
}

// ColorModel returns RGBModel.
func (p *RGB) ColorModel() color.Model { return RGBModel }

// Bounds returns the image's bounds.
func (p *RGB) Bounds() image.Rectangle { return p.Rect }

// At returns the color of the pixel at (x, y).
func (p *RGB) At(x, y int) color.Color { return p.RGBAt(x, y) }

// RGBAt returns the color of the pixel at (x, y) as opaque color.RGBA.
func (p *RGB) RGBAt(x, y int) color.RGBA {
	if !(image.Point{x, y}.In(p.Rect)) {
		return color.RGBA{}
	}

	i := p.PixOffset(x, y)
	s := p.Pix[i : i+3 : i+3]

	return color.RGBA{s[0], s[1], s[2], 0xff}
}

// RGBA64At returns the color of the pixel at (x, y) as opaque color.RGBA64.
func (p *RGB) RGBA64At(x, y int) color.RGBA64 {
	if !(image.Point{x, y}.In(p.Rect)) {
		return color.RGBA64{}
	}

	c := p.RGBAt(x, y)

	return color.RGBA64{uint16(c.R) * 0x101, uint16(c.G) * 0x101, uint16(c.B) * 0x101, 0xffff}
}

// PixOffset returns the index of the first element of Pix that corresponds to
// the pixel at (x, y).
func (p *RGB) PixOffset(x, y int) int {
	return (y-p.Rect.Min.Y)*p.Stride + (x-p.Rect.Min.X)*3
}

// Set sets the pixel at (x, y), dropping any alpha as RGBModel does.
func (p *RGB) Set(x, y int, c color.Color) {
	p.SetRGB(x, y, rgbModel(c).(color.RGBA))
}

// SetRGB sets the pixel at (x, y), ignoring c.A.
func (p *RGB) SetRGB(x, y int, c color.RGBA) {
	if !(image.Point{x, y}.In(p.Rect)) {
		return
	}

	i := p.PixOffset(x, y)
	s := p.Pix[i : i+3 : i+3]
	s[0], s[1], s[2] = c.R, c.G, c.B
}

// SetRGBA64 sets the pixel at (x, y), compositing a translucent c over black
// as RGBModel does.
func (p *RGB) SetRGBA64(x, y int, c color.RGBA64) {
	p.SetRGB(x, y, color.RGBA{uint8(c.R >> 8), uint8(c.G >> 8), uint8(c.B >> 8), 0xff})
}

// SubImage returns an image representing the portion of p visible through r.
// The returned value shares pixels with p.
func (p *RGB) SubImage(r image.Rectangle) image.Image {
	r = r.Intersect(p.Rect)
	if r.Empty() {
		return &RGB{}
	}

	i := p.PixOffset(r.Min.X, r.Min.Y)

	return &RGB{Pix: p.Pix[i:], Stride: p.Stride, Rect: r}
}

// Opaque reports true: every pixel of an RGB image is opaque.
func (p *RGB) Opaque() bool { return true }

func rgb8Row(p []uint8, r, g, b []float32) {
	x := 0

	if n := len(r) &^ 7; rgb8Asm != nil && n > 0 {
		rgb8Asm(&r[0], &g[0], &b[0], &p[0], n)
		x = n
	}

	for ; x < len(r); x++ {
		q := p[x*3:][:3]
		q[0] = to8(r[x])
		q[1] = to8(g[x])
		q[2] = to8(b[x])
	}
}
