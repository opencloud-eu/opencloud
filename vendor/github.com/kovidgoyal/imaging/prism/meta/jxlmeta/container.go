package jxlmeta

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/kovidgoyal/imaging/streams"
	"github.com/kovidgoyal/jxl"
)

var codestreamSignature = []byte{0xff, 0x0a}
var containerSignature = []byte{0, 0, 0, 0xc, 'J', 'X', 'L', ' ', 0xd, 0xa, 0x87, 0xa}

// Largest (decompressed) Exif data we accept.
const maxExifSize = 64 * 1024 * 1024

var errInvalid = errors.New("invalid JPEG XL container")

// The Exif box starts with the offset to the TIFF header
func exifPayload(b []byte) []byte {
	if len(b) >= 4 {
		offset := uint64(binary.BigEndian.Uint32(b))
		if offset < uint64(len(b)-4) {
			return b[4+offset:]
		}
	}
	return nil
}

func readUpTo(r io.Reader, n int) ([]byte, error) {
	buf := make([]byte, n)
	c, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return buf[:c], err
}

// readContainerExif walks the ISOBMFF boxes of the container, after the
// signature, reading the Exif box, if any.
func readContainerExif(r io.Reader) (exif []byte, err error) {
	var hdr [16]byte
	seen_ftyp, codestream_complete := false, false
	_, seekable := r.(io.Seeker)
	for {
		if _, err = io.ReadFull(r, hdr[:8]); err != nil {
			if err == io.EOF && seen_ftyp {
				err = nil
			}
			return
		}
		size := uint64(binary.BigEndian.Uint32(hdr[:4]))
		box_type := string(hdr[4:8])
		header_size := uint64(8)
		if size == 1 {
			if _, err = io.ReadFull(r, hdr[8:16]); err != nil {
				return
			}
			size = binary.BigEndian.Uint64(hdr[8:16])
			header_size = 16
		}
		to_end := size == 0
		if !to_end && size < header_size {
			return nil, errInvalid
		}
		body_size := size - header_size
		if !seen_ftyp && box_type != "ftyp" {
			return nil, errInvalid
		}
		// read reads up to n bytes of the box body
		read := func(n uint64) ([]byte, error) {
			if !to_end {
				n = min(n, body_size)
			}
			b, err := readUpTo(r, int(n))
			if err == nil && !to_end && uint64(len(b)) < n {
				err = io.ErrUnexpectedEOF
			}
			return b, err
		}
		var consumed uint64
		switch box_type {
		case "ftyp":
			seen_ftyp = true
		case "jxlc":
			codestream_complete = true
		case "jxlp":
			if codestream_complete {
				break
			}
			var idx []byte
			if idx, err = read(4); err != nil {
				return
			}
			consumed = uint64(len(idx))
			if len(idx) < 4 {
				return nil, errInvalid
			}
			codestream_complete = idx[0]&0x80 != 0
		case "Exif":
			if exif == nil && (to_end || body_size <= maxExifSize) {
				var b []byte
				if b, err = read(maxExifSize); err != nil {
					return
				}
				consumed = uint64(len(b))
				exif = exifPayload(b)
			}
		case "brob":
			// A brotli compressed box, the first four bytes are the type of
			// the compressed box
			if exif != nil || (!to_end && body_size < 4) {
				break
			}
			var typ []byte
			if typ, err = read(4); err != nil {
				return
			}
			consumed = uint64(len(typ))
			if string(typ) != "Exif" {
				break
			}
			n := uint64(maxExifSize)
			if !to_end {
				if n = body_size - consumed; n > maxExifSize {
					break
				}
			}
			var b []byte
			if b, err = read(n); err != nil {
				return
			}
			consumed += uint64(len(b))
			// Ignore corrupt compressed Exif data, like a missing Exif box
			if d, derr := jxl.BrotliDecode(b, maxExifSize); derr == nil {
				exif = exifPayload(d)
			}
		}
		if to_end {
			return
		}
		// For non-seekable streams, which are buffered in memory by the
		// caller, stop once there is nothing more of interest, as reading
		// the rest of the file would buffer all of it. Exif boxes after the
		// end of the codestream are missed in this case.
		if !seekable && (exif != nil || codestream_complete) {
			return
		}
		if consumed < body_size {
			if err = streams.Skip(r, int64(body_size-consumed)); err != nil {
				return
			}
		}
	}
}

// readFile reads the codestream header and Exif data (if any) from a JPEG
// XL file. Returns is_jxl == false and no error if r is not a JPEG XL file.
func readFile(r io.Reader) (h *jxl.Header, exif []byte, is_jxl bool, err error) {
	var sig [12]byte
	n, err := io.ReadFull(r, sig[:2])
	if err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			err = nil
		}
		return
	}
	decode_header := func(r io.Reader) (*jxl.Header, error) {
		hdr, err := jxl.DecodeHeader(r)
		if err != nil {
			return nil, err
		}
		return &hdr, nil
	}
	if bytes.Equal(sig[:n], codestreamSignature) {
		h, err = decode_header(io.MultiReader(bytes.NewReader(sig[:2]), r))
		return h, nil, true, err
	}
	if _, err = io.ReadFull(r, sig[2:]); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			err = nil
		}
		return
	}
	if !bytes.Equal(sig[:], containerSignature) {
		return
	}
	is_jxl = true
	// Read the header with the decoder, then walk the boxes again from the
	// start for the Exif data, seeking back for seekable streams and
	// replaying what the decoder read otherwise.
	if s, ok := r.(io.ReadSeeker); ok {
		var pos int64
		if pos, err = s.Seek(0, io.SeekCurrent); err != nil {
			return
		}
		if h, err = decode_header(io.MultiReader(bytes.NewReader(sig[:]), s)); err != nil {
			return
		}
		if _, err = s.Seek(pos, io.SeekStart); err != nil {
			return
		}
		exif, err = readContainerExif(s)
	} else {
		var consumed bytes.Buffer
		if h, err = decode_header(io.MultiReader(bytes.NewReader(sig[:]), io.TeeReader(r, &consumed))); err != nil {
			return
		}
		exif, err = readContainerExif(io.MultiReader(&consumed, r))
	}
	if err != nil {
		h = nil
	}
	return
}
