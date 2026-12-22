package imaging

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"time"

	"github.com/gen2brain/jxl"
	"github.com/kovidgoyal/go-parallel"
	"github.com/kovidgoyal/imaging/nrgb"
	"github.com/kovidgoyal/imaging/prism/meta"
	"github.com/kovidgoyal/imaging/prism/meta/jxlmeta"
)

var _ = fmt.Print

// Level 5 (the decoder default) is meant for web delivery and rejects things
// like level 10 high bit depth files written by cjxl. Accept the full spec,
// allocations are still bounded by FrameSizeLimit. There is no limit on the
// number of frames, the same as for other animated formats.
var jxl_options = jxl.Options{Level: 10, MaxFrames: -1}

// The jxl decoder always outputs NRGBA for 8-bit color images, convert
// opaque ones to the more compact NRGB in place.
func jxl_compact(img image.Image, h *jxlmeta.Header) image.Image {
	if n, ok := img.(*image.NRGBA); ok && (!h.HasAlpha() || IsOpaque(n)) {
		return nrgb.NewNRGBFromOpaqueNRGBA(n)
	}
	return img
}

// When the color space of a JPEG XL image is an ICC profile embedded in the
// codestream, it is only available after decoding.
func jxl_set_icc(md *meta.Data, ci jxl.ColorInfo) {
	if _, err := md.ICCProfileData(); errors.Is(err, jxlmeta.ErrICCNotExtracted) {
		if len(ci.ICCP) > 0 {
			md.SetICCProfileData(ci.ICCP)
		} else {
			md.SetICCProfileError(fmt.Errorf("JPEG XL decoder did not return the ICC profile embedded in the image"))
		}
	}
}

// Read the file into memory and parse its header. The decoder buffers the
// entire file for the container format anyway.
func jxl_read(r io.Reader) (data []byte, h *jxlmeta.Header, err error) {
	if data, err = io.ReadAll(r); err != nil {
		return
	}
	if h, _, err = jxlmeta.ExtractHeaderAndMetadata(bytes.NewReader(data)); err == nil && h == nil {
		err = fmt.Errorf("not a JPEG XL image")
	}
	return
}

// The decoder outputs 8-bit data for images whose samples are 8-bit, even
// when it converts them to linear light, which is the case for XYB encoded
// images with an embedded ICC profile. Quantizing linear light to 8 bits
// causes severe banding in the shadows, so decode those at higher precision.
func jxl_needs_float(h *jxlmeta.Header) bool {
	oc := h.OutputColorEncoding()
	if oc == nil || oc.HaveGamma || oc.Transfer != jxlmeta.TransferLinear || h.HaveAnimation {
		return false
	}
	if h.BitDepth.FloatSamples || h.BitDepth.BitsPerSample > 8 {
		return false // the decoder already produces 16-bit output
	}
	for _, ec := range h.ExtraChannels {
		switch ec.Type {
		case jxlmeta.ExtraChannelSpotColor:
			return false // DecodeFloat does not render spot colors
		case jxlmeta.ExtraChannelAlpha:
			if ec.BitDepth.FloatSamples || ec.BitDepth.BitsPerSample > 8 {
				return false
			}
		}
	}
	return true
}

func f32to16(x float32) uint16 { return uint16(max(0, min(x, 1))*65535 + 0.5) }

func jxl_decode_float(data []byte, h *jxlmeta.Header) (image.Image, error) {
	f, err := jxl.DecodeFloat(bytes.NewReader(data), jxl_options)
	if err != nil {
		return nil, err
	}
	if len(f.Frames) == 0 {
		return nil, fmt.Errorf("JPEG XL image has no frames")
	}
	color_channels := 3
	if h.IsGray() {
		color_channels = 1
	}
	alpha, premultiplied := -1, false
	for i, ec := range h.ExtraChannels {
		if ec.Type == jxlmeta.ExtraChannelAlpha {
			alpha, premultiplied = color_channels+i, ec.AlphaAssociated
			break
		}
	}
	w, ht, nc := f.Width, f.Height, f.Channels
	px := f.Frames[0]
	if nc < color_channels || len(px) < w*ht*nc {
		return nil, fmt.Errorf("unexpected JPEG XL float output with %d channels", nc)
	}
	rect := image.Rect(0, 0, w, ht)
	if color_channels == 1 && alpha < 0 {
		img := image.NewGray16(rect)
		err = parallel.Run_in_parallel_over_range(0, func(start, limit int) {
			for i := start; i < limit; i++ {
				v := f32to16(px[i*nc])
				img.Pix[2*i], img.Pix[2*i+1] = uint8(v>>8), uint8(v)
			}
		}, 0, w*ht)
		return img, err
	}
	img := image.NewNRGBA64(rect)
	err = parallel.Run_in_parallel_over_range(0, func(start, limit int) {
		for i := start; i < limit; i++ {
			s := px[i*nc : (i+1)*nc]
			var c [4]float32
			if color_channels == 1 {
				c[0], c[1], c[2] = s[0], s[0], s[0]
			} else {
				c[0], c[1], c[2] = s[0], s[1], s[2]
			}
			c[3] = 1
			if alpha >= 0 {
				c[3] = s[alpha]
				if premultiplied {
					k := 1 / max(1.0/(1<<26), c[3])
					c[0], c[1], c[2] = c[0]*k, c[1]*k, c[2]*k
				}
			}
			d := img.Pix[8*i : 8*i+8 : 8*i+8]
			for j, v := range c {
				u := f32to16(v)
				d[2*j], d[2*j+1] = uint8(u>>8), uint8(u)
			}
		}
	}, 0, w*ht)
	return img, err
}

// The decoder always applies the orientation from the codestream header.
// When auto-orientation is disabled undo it, so that the pixel data is as
// stored, as for other formats.
func (self *Image) jxl_undo_orientation(o jxlmeta.Orientation) {
	switch o {
	case 2:
		self.FlipH()
	case 3:
		self.Rotate180()
	case 4:
		self.FlipV()
	case 5:
		self.Transpose()
	case 6:
		self.Rotate90()
	case 7:
		self.Transverse()
	case 8:
		self.Rotate270()
	}
}

// populate_from_jxl decodes still and animated JPEG XL images. Note that the
// JPEG XL spec mandates that EXIF orientation be ignored in favor of the
// orientation in the codestream.
func (self *Image) populate_from_jxl(r io.Reader, cfg *decodeConfig) error {
	data, h, err := jxl_read(r)
	if err != nil {
		return err
	}
	if !h.HaveAnimation {
		var img image.Image
		if jxl_needs_float(h) {
			img, err = jxl_decode_float(data, h)
		} else {
			var ci jxl.ColorInfo
			if img, ci, err = jxl.DecodeColor(bytes.NewReader(data), jxl_options); err == nil {
				jxl_set_icc(self.Metadata, ci)
				img = jxl_compact(img, h)
			}
		}
		if err != nil {
			return err
		}
		self.Frames = append(self.Frames, &Frame{Number: 1, Image: img})
	} else {
		a, err := jxl.DecodeAll(bytes.NewReader(data), jxl_options)
		if err != nil {
			return err
		}
		jxl_set_icc(self.Metadata, a.Color)
		self.LoopCount = uint(max(0, a.Loops))
		for i, img := range a.Image {
			// The decoder returns fully composited frames
			self.Frames = append(self.Frames, &Frame{
				Number: uint(i + 1), Image: jxl_compact(img, h), Replace: true,
				Delay: time.Duration(a.Delay[i] * float64(time.Second)),
			})
		}
	}
	if !cfg.autoOrientation {
		self.jxl_undo_orientation(h.Orientation)
	}
	return nil
}
