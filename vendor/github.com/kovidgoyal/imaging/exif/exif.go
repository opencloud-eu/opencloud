// Package exif reads a small set of EXIF fields: the orientation of the image
// basic details about how a photograph was taken and where it was taken.
//
// It is derived from github.com/rwcarlsen/goexif, Copyright (c) 2012, Robert
// Carlsen & Contributors, see the LICENSE file in this directory.
//
// The input is untrusted, so at most three directories are read: the first one
// (IFD0) and the Exif and GPS sub-directories it points to. No other offsets to
// directories are followed, which means that directories pointing at each other
// cannot cause a loop. Values longer than a few KB are ignored.
//
// Strings are returned as found in the file and can contain control characters,
// so they must be sanitized before being displayed, for example in a terminal.
package exif

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// FieldName is the name of an EXIF field.
type FieldName string

// The supported fields. The type of value that each normally has is noted.
const (
	Orientation        FieldName = "Orientation"        // integer
	Make               FieldName = "Make"               // string
	Model              FieldName = "Model"              // string
	DateTime           FieldName = "DateTime"           // string, when the file was last changed
	DateTimeOriginal   FieldName = "DateTimeOriginal"   // string, when the photo was taken
	OffsetTime         FieldName = "OffsetTime"         // string, time zone of DateTime
	OffsetTimeOriginal FieldName = "OffsetTimeOriginal" // string, time zone of DateTimeOriginal
	LensModel          FieldName = "LensModel"          // string
	ExposureTime       FieldName = "ExposureTime"       // rational, in seconds
	FNumber            FieldName = "FNumber"            // rational
	ISOSpeedRatings    FieldName = "ISOSpeedRatings"    // integer
	FocalLength        FieldName = "FocalLength"        // rational, in millimeters

	GPSLatitudeRef  FieldName = "GPSLatitudeRef"  // string, N or S
	GPSLatitude     FieldName = "GPSLatitude"     // rationals: degrees, minutes, seconds
	GPSLongitudeRef FieldName = "GPSLongitudeRef" // string, E or W
	GPSLongitude    FieldName = "GPSLongitude"    // rationals: degrees, minutes, seconds
	GPSAltitudeRef  FieldName = "GPSAltitudeRef"  // integer, 1 if below sea level
	GPSAltitude     FieldName = "GPSAltitude"     // rational, in meters
	GPSTimeStamp    FieldName = "GPSTimeStamp"    // rationals: hours, minutes, seconds in UTC
	GPSDateStamp    FieldName = "GPSDateStamp"    // string, date in UTC
)

// The fields that are loaded from each directory, all others are ignored
var ifd0_fields = map[uint16]FieldName{
	0x010f: Make, 0x0110: Model, 0x0112: Orientation, 0x0132: DateTime,
}

// Some cameras store Make and Model only in the sub-directory
var exif_fields = map[uint16]FieldName{
	0x010f: Make, 0x0110: Model,
	0x829a: ExposureTime, 0x829d: FNumber, 0x8827: ISOSpeedRatings,
	0x9003: DateTimeOriginal, 0x9010: OffsetTime, 0x9011: OffsetTimeOriginal,
	0x920a: FocalLength, 0xa434: LensModel,
}

var gps_fields = map[uint16]FieldName{
	0x01: GPSLatitudeRef, 0x02: GPSLatitude, 0x03: GPSLongitudeRef, 0x04: GPSLongitude,
	0x05: GPSAltitudeRef, 0x06: GPSAltitude, 0x07: GPSTimeStamp, 0x1d: GPSDateStamp,
}

// The tags in IFD0 that point to the sub-directories
const (
	exif_pointer = 0x8769
	gps_pointer  = 0x8825
)

// Larger values are ignored
const max_value_size = 4096

type dataType uint16

const (
	dtByte     dataType = 1
	dtASCII    dataType = 2
	dtShort    dataType = 3
	dtLong     dataType = 4
	dtRational dataType = 5
	dtSByte    dataType = 6
	dtSShort   dataType = 8
	dtSLong    dataType = 9
	dtIFD      dataType = 13
)

// Size in bytes of the supported types
var typeSize = map[dataType]uint64{
	dtByte: 1, dtASCII: 1, dtShort: 2, dtLong: 4, dtRational: 8, dtSByte: 1,
	dtSShort: 2, dtSLong: 4, dtIFD: 4,
}

// TagNotPresentError is returned when the requested field is not present.
type TagNotPresentError FieldName

func (t TagNotPresentError) Error() string {
	return fmt.Sprintf("exif: tag %q is not present", string(t))
}

// Tag is an EXIF tag.
type Tag struct {
	typ   dataType
	order binary.ByteOrder
	val   []byte
}

func (t *Tag) check_index(i int) error {
	if i < 0 || i >= len(t.val)/int(typeSize[t.typ]) {
		return fmt.Errorf("exif: tag value index %d out of range", i)
	}
	return nil
}

// Int returns the i'th value of an integer tag.
func (t *Tag) Int(i int) (int, error) {
	switch t.typ {
	case dtByte, dtShort, dtLong, dtSByte, dtSShort, dtSLong:
	default:
		return 0, errors.New("exif: tag is not an integer")
	}
	if err := t.check_index(i); err != nil {
		return 0, err
	}
	v := t.val[i*int(typeSize[t.typ]):]
	switch t.typ {
	case dtByte:
		return int(v[0]), nil
	case dtSByte:
		return int(int8(v[0])), nil
	case dtShort:
		return int(t.order.Uint16(v)), nil
	case dtSShort:
		return int(int16(t.order.Uint16(v))), nil
	case dtLong:
		return int(t.order.Uint32(v)), nil
	default:
		return int(int32(t.order.Uint32(v))), nil
	}
}

// Rat2 returns the i'th value of a rational tag as a numerator and
// denominator. Note that the denominator can be zero.
func (t *Tag) Rat2(i int) (num, den int64, err error) {
	if t.typ != dtRational {
		return 0, 0, errors.New("exif: tag is not a rational")
	}
	if err = t.check_index(i); err != nil {
		return 0, 0, err
	}
	v := t.val[i*8:]
	return int64(t.order.Uint32(v)), int64(t.order.Uint32(v[4:])), nil
}

// StringVal returns the value of a string tag, without trailing padding.
// Invalid UTF-8 is replaced.
func (t *Tag) StringVal() (string, error) {
	if t.typ != dtASCII {
		return "", errors.New("exif: tag is not a string")
	}
	val, _, _ := bytes.Cut(t.val, []byte{0})
	return strings.TrimRight(strings.ToValidUTF8(string(val), "\ufffd"), " "), nil
}

// Exif is decoded EXIF data.
type Exif struct {
	tags map[FieldName]*Tag
}

// Get returns the tag for the named field. A TagNotPresentError is returned if
// there is no such tag.
func (x *Exif) Get(name FieldName) (*Tag, error) {
	if t, ok := x.tags[name]; ok {
		return t, nil
	}
	return nil, TagNotPresentError(name)
}

func (x *Exif) string_field(name FieldName) (string, error) {
	t, err := x.Get(name)
	if err != nil {
		return "", err
	}
	return t.StringVal()
}

// DateTime returns the time the photo was taken, from DateTimeOriginal, falling
// back to DateTime. If the EXIF data does not specify a time zone, the returned
// time is in time.Local.
func (x *Exif) DateTime() (time.Time, error) {
	offset_field := OffsetTimeOriginal
	val, err := x.string_field(DateTimeOriginal)
	if err != nil {
		offset_field = OffsetTime
		if val, err = x.string_field(DateTime); err != nil {
			return time.Time{}, err
		}
	}
	const layout = "2006:01:02 15:04:05"
	if offset, err := x.string_field(offset_field); err == nil {
		if ans, err := time.Parse(layout+"-07:00", val+offset); err == nil {
			return ans, nil
		}
	}
	return time.ParseInLocation(layout, val, time.Local)
}

// parse_degrees parses coordinates stored as a string, as some phones do:
// "52,50,34.01180" or, with a comma as the decimal mark, "52,00,50,00,34,01".
func parse_degrees(s string) (float64, error) {
	parts := strings.FieldsFunc(s, func(c rune) bool { return c == ',' || c == ';' })
	if len(parts) == 6 {
		parts = []string{parts[0] + "." + parts[1], parts[2] + "." + parts[3], parts[4] + "." + parts[5]}
	}
	if len(parts) != 3 {
		return 0, fmt.Errorf("exif: unknown coordinate format: %q", s)
	}
	ans, scale := 0.0, 1.0
	for _, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return 0, fmt.Errorf("exif: unknown coordinate format: %q", s)
		}
		// the sign is specified by the reference field
		ans += math.Abs(v) / scale
		scale *= 60
	}
	return ans, nil
}

func (t *Tag) float(i int) (float64, error) {
	num, den, err := t.Rat2(i)
	if err != nil {
		return 0, err
	}
	if den == 0 {
		return 0, errors.New("exif: rational with zero denominator")
	}
	return float64(num) / float64(den), nil
}

func (t *Tag) degrees() (ans float64, err error) {
	if t.typ == dtASCII {
		s, err := t.StringVal()
		if err != nil {
			return 0, err
		}
		return parse_degrees(s)
	}
	// degrees, optionally followed by minutes and seconds
	scale := 1.0
	for i := range max(1, min(len(t.val)/8, 3)) {
		v, err := t.float(i)
		if err != nil {
			return 0, err
		}
		ans += v / scale
		scale *= 60
	}
	return ans, nil
}

func (x *Exif) coordinate(name, ref_name FieldName, positive, negative string, limit float64) (float64, error) {
	t, err := x.Get(name)
	if err != nil {
		return 0, err
	}
	ref, err := x.string_field(ref_name)
	if err != nil {
		return 0, err
	}
	ans, err := t.degrees()
	if err != nil {
		return 0, err
	}
	// written this way so that NaN is rejected
	if !(ans >= 0 && ans <= limit) {
		return 0, fmt.Errorf("exif: %s is out of range", name)
	}
	switch ref {
	case positive:
		return ans, nil
	case negative:
		return -ans, nil
	}
	return 0, fmt.Errorf("exif: invalid %s: %q", ref_name, ref)
}

// LatLong returns the position at which the photo was taken, in degrees.
// Positive values are north of the equator and east of the prime meridian.
func (x *Exif) LatLong() (lat, long float64, err error) {
	if lat, err = x.coordinate(GPSLatitude, GPSLatitudeRef, "N", "S", 90); err != nil {
		return 0, 0, err
	}
	if long, err = x.coordinate(GPSLongitude, GPSLongitudeRef, "E", "W", 180); err != nil {
		return 0, 0, err
	}
	return lat, long, nil
}

// Altitude returns the altitude at which the photo was taken, in meters.
// Negative values are below sea level.
func (x *Exif) Altitude() (float64, error) {
	t, err := x.Get(GPSAltitude)
	if err != nil {
		return 0, err
	}
	ans, err := t.float(0)
	if err != nil {
		return 0, err
	}
	// the reference is optional, the default is above sea level
	if ref, err := x.Get(GPSAltitudeRef); err == nil {
		if v, err := ref.Int(0); err == nil && v == 1 {
			ans = -ans
		}
	}
	return ans, nil
}

// Decode parses EXIF data, which must be in the TIFF format, optionally
// preceded by the "Exif\0\0" marker used in JPEG files. A complete TIFF file
// can also be used. The returned object does not reference data. An error is
// returned only if the first directory cannot be read.
func Decode(data []byte) (*Exif, error) {
	data = bytes.TrimPrefix(data, []byte("Exif\x00\x00"))
	if len(data) < 8 {
		return nil, errors.New("exif: data is too short")
	}
	var order binary.ByteOrder
	switch string(data[:4]) {
	case "II*\x00":
		order = binary.LittleEndian
	case "MM\x00*":
		order = binary.BigEndian
	default:
		return nil, errors.New("exif: not a TIFF header")
	}
	d := decoder{data: data, order: order, tags: map[FieldName]*Tag{}}
	sub, err := d.read_directory(uint64(order.Uint32(data[4:])), ifd0_fields)
	if err != nil {
		return nil, err
	}
	// A broken sub-directory must not prevent use of the other fields, so
	// errors are ignored, as are any pointers in the sub-directories.
	if sub.exif > 0 {
		camera_make, model := d.tags[Make], d.tags[Model]
		_, _ = d.read_directory(sub.exif, exif_fields)
		// values from IFD0 take precedence, unless empty
		d.restore(Make, camera_make)
		d.restore(Model, model)
	}
	if sub.gps > 0 {
		_, _ = d.read_directory(sub.gps, gps_fields)
	}
	// copy only after all entries are read, so that repeated entries do not
	// cause repeated copies
	for _, t := range d.tags {
		t.val = bytes.Clone(t.val)
	}
	return &Exif{tags: d.tags}, nil
}

type decoder struct {
	data  []byte
	order binary.ByteOrder
	tags  map[FieldName]*Tag
}

// restore puts back a previously read string tag, if it has a value.
func (d *decoder) restore(name FieldName, t *Tag) {
	if t != nil {
		if val, err := t.StringVal(); err == nil && val != "" {
			d.tags[name] = t
		}
	}
}

// Offsets of the sub-directories, zero if not present
type sub_directories struct{ exif, gps uint64 }

// read_directory loads the specified fields from the directory at offset,
// returning the offsets of the sub-directories it points to.
func (d *decoder) read_directory(offset uint64, fields map[uint16]FieldName) (sub sub_directories, err error) {
	size := uint64(len(d.data))
	if offset < 8 || offset+2 > size {
		return sub, fmt.Errorf("exif: invalid offset to directory: %d", offset)
	}
	num := uint64(d.order.Uint16(d.data[offset:]))
	offset += 2
	const entry_size = 12
	if offset+num*entry_size > size {
		return sub, errors.New("exif: directory is truncated")
	}
	for i := range num {
		entry := d.data[offset+i*entry_size:][:entry_size]
		id := d.order.Uint16(entry)
		name, found := fields[id]
		is_pointer := id == exif_pointer || id == gps_pointer
		if !found && !is_pointer {
			continue
		}
		typ := dataType(d.order.Uint16(entry[2:]))
		n := typeSize[typ] * uint64(d.order.Uint32(entry[4:]))
		if n == 0 || n > max_value_size {
			continue
		}
		// values that fit in four bytes are stored in the entry itself
		val := entry[8:]
		if n > 4 {
			start := uint64(d.order.Uint32(val))
			if start+n > size {
				continue
			}
			val = d.data[start:]
		}
		if is_pointer {
			if (typ == dtLong || typ == dtIFD) && n == 4 {
				if id == exif_pointer {
					sub.exif = uint64(d.order.Uint32(val))
				} else {
					sub.gps = uint64(d.order.Uint32(val))
				}
			}
			continue
		}
		d.tags[name] = &Tag{typ: typ, order: d.order, val: val[:n]}
	}
	return sub, nil
}
