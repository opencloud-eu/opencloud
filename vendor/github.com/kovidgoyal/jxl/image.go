package jxl

import (
	"image"
	"image/color"
)

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}

	return v
}

func (m *imageMetadata) deepOutput() bool {
	deep := m.depth.bitsPerSample > 8 || m.depth.floatSample

	if a := m.alphaIndex(); a >= 0 {
		ec := &m.extraChannels[a]
		deep = deep || ec.depth.bitsPerSample > 8 || ec.depth.floatSample
	}

	return deep
}

func (m *imageMetadata) colorModel() color.Model {
	gray := m.color.space == csGray && m.alphaIndex() < 0
	deep := m.deepOutput()

	switch {
	case gray && !deep:
		return color.GrayModel
	case gray:
		return color.Gray16Model
	case !deep:
		return color.NRGBAModel
	}

	return color.NRGBA64Model
}

func (d *decoder) rowLayout(y, w, h, ow int) (int, int) {
	o := d.orientation()
	if o == orIdentity {
		return y * w, 1
	}

	x0, y0 := o.displayPixel(0, y, w, h)
	x1, y1 := o.displayPixel(1, y, w, h)

	return y0*ow + x0, (y1*ow + x1) - (y0*ow + x0)
}

func (d *decoder) toImage(planes [][]float32) image.Image {
	m := &d.hdr.meta
	gray := m.color.space == csGray
	alpha := m.alphaIndex()
	color := m.colorChannels()
	deep := m.deepOutput() || d.opts.Force16Bit
	premul := alpha >= 0 && m.extraChannels[alpha].alphaAssociated

	w, h := int(d.hdr.size.xsize), int(d.hdr.size.ysize)
	ow, oh, _ := d.outputSize()
	rect := image.Rect(0, 0, ow, oh)

	var spots []int

	for i, e := range m.extraChannels {
		if e.ecType == ecSpotColor {
			spots = append(spots, i)
		}
	}

	var ap []float32
	if alpha >= 0 {
		ap = planes[color+alpha]
	}

	rows := func(y int, buf [][]float32) ([3][]float32, []float32) {
		lo, hi := y*w, (y+1)*w

		var c [3][]float32
		for i := range color {
			c[i] = planes[i][lo:hi]
		}

		if len(spots) > 0 {
			for i := range color {
				copy(buf[i], c[i])
				c[i] = buf[i]
			}

			for _, i := range spots {
				e := &m.extraChannels[i]
				scale := e.spotColor[3]
				sp := planes[color+i][lo:hi]

				for x := range w {
					mix := scale * sp[x]

					for k := range min(color, 3) {
						c[k][x] = mix*e.spotColor[k] + (1-mix)*c[k][x]
					}
				}
			}
		}

		if gray {
			c[1], c[2] = c[0], c[0]
		}

		var a []float32
		if ap != nil {
			a = ap[lo:hi]
		}

		return c, a
	}

	scratch := func() [][]float32 {
		if len(spots) == 0 {
			return nil
		}

		buf := make([][]float32, color)
		for i := range buf {
			buf[i] = make([]float32, w)
		}

		return buf
	}

	switch {
	case gray && alpha < 0 && !deep:
		img := image.NewGray(rect)

		overRows(d.threads, h, func(y0, y1 int) {
			buf := scratch()

			for y := y0; y < y1; y++ {
				c, _ := rows(y, buf)
				o, step := d.rowLayout(y, w, h, ow)

				for x, v := range c[0] {
					img.Pix[o+x*step] = to8(v)
				}
			}
		})

		return img

	case gray && alpha < 0:
		img := image.NewGray16(rect)

		overRows(d.threads, h, func(y0, y1 int) {
			buf := scratch()

			for y := y0; y < y1; y++ {
				c, _ := rows(y, buf)
				o, step := d.rowLayout(y, w, h, ow)

				for x, v := range c[0] {
					u := to16(v)
					i := (o + x*step) * 2
					img.Pix[i] = uint8(u >> 8)
					img.Pix[i+1] = uint8(u)
				}
			}
		})

		return img

	case !deep && alpha < 0 && d.opts.PackedRGB:
		img := NewRGB(rect)

		overRows(d.threads, h, func(y0, y1 int) {
			buf := scratch()

			for y := y0; y < y1; y++ {
				c, _ := rows(y, buf)
				o, step := d.rowLayout(y, w, h, ow)

				if step == 1 {
					rgb8Row(img.Pix[o*3:][:3*w], c[0], c[1], c[2])

					continue
				}

				for x := range w {
					q := img.Pix[(o+x*step)*3:][:3]
					q[0] = to8(c[0][x])
					q[1] = to8(c[1][x])
					q[2] = to8(c[2][x])
				}
			}
		})

		return img

	case !deep:
		img := image.NewNRGBA(rect)

		overRows(d.threads, h, func(y0, y1 int) {
			buf := scratch()

			for y := y0; y < y1; y++ {
				c, a := rows(y, buf)
				o, step := d.rowLayout(y, w, h, ow)

				if a == nil && step == 1 {
					nrgba8Row(img.Pix[o*4:][:4*w], c[0], c[1], c[2])

					continue
				}

				for x := range w {
					q := img.Pix[(o+x*step)*4:][:4]

					k := float32(1)
					if premul {
						k = unpremul(a[x])
					}

					q[0] = to8(c[0][x] * k)
					q[1] = to8(c[1][x] * k)
					q[2] = to8(c[2][x] * k)

					q[3] = 255
					if a != nil {
						q[3] = to8(a[x])
					}
				}
			}
		})

		return img
	}

	img := image.NewNRGBA64(rect)

	overRows(d.threads, h, func(y0, y1 int) {
		buf := scratch()

		for y := y0; y < y1; y++ {
			c, a := rows(y, buf)
			o, step := d.rowLayout(y, w, h, ow)

			for x := range w {
				q := img.Pix[(o+x*step)*8:][:8]

				k := float32(1)
				if premul {
					k = unpremul(a[x])
				}

				for i := range 3 {
					v := to16(c[i][x] * k)
					q[i*2] = uint8(v >> 8)
					q[i*2+1] = uint8(v)
				}

				v := uint16(65535)
				if a != nil {
					v = to16(a[x])
				}

				q[6] = uint8(v >> 8)
				q[7] = uint8(v)
			}
		}
	})

	return img
}

func nrgba8Row(p []uint8, r, g, b []float32) {
	x := 0

	if n := len(r) &^ 7; nrgba8Asm != nil && n > 0 {
		nrgba8Asm(&r[0], &g[0], &b[0], &p[0], n)
		x = n
	}

	for ; x < len(r); x++ {
		q := p[x*4:][:4]
		q[0] = to8(r[x])
		q[1] = to8(g[x])
		q[2] = to8(b[x])
		q[3] = 255
	}
}

func unpremul(a float32) float32 {
	return 1 / max(1.0/(1<<26), a)
}

func to8(v float32) uint8 {
	return uint8(float64(clamp01(v))*255 + 0.5)
}

func to16(v float32) uint16 {
	return uint16(float64(clamp01(v))*65535 + 0.5)
}
