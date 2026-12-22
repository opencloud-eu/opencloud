package jxlmeta

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/gen2brain/jxl"
	"github.com/kovidgoyal/imaging/streams"
)

var codestreamSignature = []byte{0xff, 0x0a}
var containerSignature = []byte{0, 0, 0, 0xc, 'J', 'X', 'L', ' ', 0xd, 0xa, 0x87, 0xa}

// How much of the codestream to read for parsing the header. The header is
// normally a few tens of bytes, but can in theory be larger with many named
// extra channels.
const maxHeaderSize = 1 << 20
const initialHeaderSize = 4096

// Largest (decompressed) Exif data we accept.
const maxExifSize = 64 * 1024 * 1024

// decompressExif decompresses the payload of a brob box containing Exif
// data. gen2brain/jxl contains a brotli decoder but does not export it, so
// wrap the payload in a minimal container for jxl.RawExif. This avoids a
// dependency on a separate brotli package.
func decompressExif(compressed []byte) ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(len(containerSignature) + 20 + 12 + len(compressed) + 8)
	buf.Write(containerSignature)
	buf.Write([]byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'j', 'x', 'l', ' ', 0, 0, 0, 0, 'j', 'x', 'l', ' '})
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(12+len(compressed)))
	buf.Write(sz[:])
	buf.WriteString("brobExif")
	buf.Write(compressed)
	// an empty codestream box as the container must have one
	buf.Write([]byte{0, 0, 0, 8, 'j', 'x', 'l', 'c'})
	return jxl.RawExif(&buf)
}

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

type fileData struct {
	header []byte  // the first bytes of the codestream
	parsed *Header // the parsed codestream header
	exif   []byte
}

func readUpTo(r io.Reader, n int) ([]byte, error) {
	buf := make([]byte, n)
	c, err := io.ReadFull(r, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	return buf[:c], err
}

// readBareCodestream reads the start of a bare codestream, growing the amount
// read till the header can be parsed.
func readBareCodestream(r io.Reader) (h *Header, err error) {
	var data []byte
	for size := initialHeaderSize; size <= maxHeaderSize; size *= 4 {
		more, err := readUpTo(r, size-len(data))
		if err != nil {
			return nil, err
		}
		data = append(data, more...)
		h, err = ParseHeader(data)
		if err == nil || !errors.Is(err, io.ErrUnexpectedEOF) || len(data) < size {
			return h, err
		}
	}
	return nil, errInvalid
}

// readContainer walks the ISOBMFF boxes of the container reading the start
// of the codestream and the Exif box, if any.
func readContainer(r io.Reader) (ans fileData, err error) {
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
			return ans, errInvalid
		}
		body_size := size - header_size
		if !seen_ftyp && box_type != "ftyp" {
			return ans, errInvalid
		}
		// read reads up to n bytes of the box body, returning the number of
		// bytes consumed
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
		case "jxlc", "jxlp":
			if codestream_complete {
				break
			}
			if box_type == "jxlp" {
				var idx []byte
				if idx, err = read(4); err != nil {
					return
				}
				consumed += uint64(len(idx))
				if len(idx) < 4 {
					return ans, errInvalid
				}
				codestream_complete = idx[0]&0x80 != 0
			} else {
				codestream_complete = true
			}
			if ans.parsed != nil {
				break
			}
			// Read the codestream in increasing chunks till the header can
			// be parsed
			for chunk := initialHeaderSize; len(ans.header) < maxHeaderSize; chunk *= 4 {
				want := uint64(min(chunk, maxHeaderSize-len(ans.header)))
				if !to_end {
					want = min(want, body_size-consumed)
				}
				if want == 0 {
					break
				}
				var b []byte
				if b, err = readUpTo(r, int(want)); err != nil {
					return
				}
				consumed += uint64(len(b))
				ans.header = append(ans.header, b...)
				h, perr := ParseHeader(ans.header)
				if perr == nil {
					ans.parsed = h
					break
				}
				if !errors.Is(perr, io.ErrUnexpectedEOF) {
					return ans, perr
				}
				if uint64(len(b)) < want {
					break // EOF
				}
			}
		case "Exif":
			if ans.exif == nil && (to_end || body_size <= maxExifSize) {
				var b []byte
				if b, err = read(maxExifSize); err != nil {
					return
				}
				consumed = uint64(len(b))
				ans.exif = exifPayload(b)
			}
		case "brob":
			// A brotli compressed box, the first four bytes are the type of
			// the compressed box
			if ans.exif != nil || (!to_end && body_size < 4) {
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
			ans.exif, _ = decompressExif(b)
		}
		if to_end {
			return
		}
		// For non-seekable streams, which are buffered in memory by the
		// caller, stop once there is nothing more of interest, as reading
		// the rest of the file would buffer all of it. Exif boxes after the
		// end of the codestream are missed in this case.
		if !seekable && ans.parsed != nil && (ans.exif != nil || codestream_complete) {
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
func readFile(r io.Reader) (h *Header, exif []byte, is_jxl bool, err error) {
	var sig [12]byte
	n, err := io.ReadFull(r, sig[:2])
	if err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			err = nil
		}
		return
	}
	if bytes.Equal(sig[:n], codestreamSignature) {
		h, err = readBareCodestream(io.MultiReader(bytes.NewReader(sig[:2]), r))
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
	fd, err := readContainer(r)
	if err != nil {
		return
	}
	if fd.parsed == nil {
		if len(fd.header) == 0 {
			return nil, nil, true, fmt.Errorf("JPEG XL container has no codestream")
		}
		_, err = ParseHeader(fd.header)
		return nil, nil, true, err
	}
	return fd.parsed, fd.exif, true, nil
}
