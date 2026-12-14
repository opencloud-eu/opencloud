// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package openextensions holds what the WebDAV and the graph side of open
// extensions have to agree on: under which arbitrary metadata key a property
// is stored, and how its value carries its type.
package openextensions

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Namespace prefixes the arbitrary metadata key of every extension property:
// Namespace + extension name + "/" + property name. It is the WebDAV namespace
// of the extension as well, the property name is the local name.
const Namespace = "http://opencloud.eu/ns/extensions/"

// Kind is the type of a property value.
type Kind byte

const (
	String   Kind = 's'
	Number   Kind = 'n'
	Boolean  Kind = 'b'
	DateTime Kind = 'd'
	// Geo is a position: latitude, longitude and an optional altitude
	Geo Kind = 'g'
)

// searchable follows the kind of a string that a search without a property finds
const searchable = '+'

var (
	extensionName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*(\.[A-Za-z][A-Za-z0-9-]*)+$`)
	propertyName  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

	// ErrName is returned for an extension or property name outside the rules
	ErrName = errors.New("invalid name")
	// ErrValue is returned for a stored value that carries no known type, and
	// for a value that does not match the type it is given
	ErrValue = errors.New("invalid value")
)

// Value is a typed property value. A scalar has exactly the field of its Kind
// set, a list holds its values in List.
type Value struct {
	Kind Kind
	Text string
	// Number keeps the literal the client wrote, 3 and 3.0 stay apart
	Number json.Number
	Bool   bool
	Time   time.Time
	// Lat, Lon and Alt are the position of a Geo value, Alt is nil without an altitude
	Lat, Lon float64
	Alt      *float64
	// IsList marks a list of values of Kind, it may be empty
	IsList bool
	List   []Value
	// Searchable marks a string or a list of strings that a search without a
	// property finds
	Searchable bool
}

// ValidExtensionName reports whether a name follows the rules of an extension
// name: at least two segments separated by dots, each starting with a letter
// and holding letters, digits and hyphens.
func ValidExtensionName(name string) bool { return extensionName.MatchString(name) }

// ValidPropertyName reports whether a name follows the rules of a property
// name: a letter, then letters and digits.
func ValidPropertyName(name string) bool { return propertyName.MatchString(name) }

// Key is the arbitrary metadata key of a property.
func Key(extension, property string) (string, error) {
	if !extensionName.MatchString(extension) {
		return "", fmt.Errorf("%w: extension %q", ErrName, extension)
	}
	if !propertyName.MatchString(property) {
		return "", fmt.Errorf("%w: property %q", ErrName, property)
	}
	return Namespace + extension + "/" + property, nil
}

// Prefix is what the keys of all properties of an extension start with.
func Prefix(extension string) (string, error) {
	if !extensionName.MatchString(extension) {
		return "", fmt.Errorf("%w: extension %q", ErrName, extension)
	}
	return Namespace + extension + "/", nil
}

// ParseKey splits an arbitrary metadata key into extension and property name,
// ok is false for a key that is no extension property.
func ParseKey(key string) (extension, property string, ok bool) {
	rest, found := strings.CutPrefix(key, Namespace)
	if !found {
		return "", "", false
	}
	extension, property, found = strings.Cut(rest, "/")
	if !found || !extensionName.MatchString(extension) || !propertyName.MatchString(property) {
		return "", "", false
	}
	return extension, property, true
}

// Encode renders a value the way it is stored: the kind, a plus sign for a
// searchable string, a colon, the value. A list has the kind in upper case and
// its values as a JSON array.
func Encode(v Value) (string, error) {
	if v.IsList {
		return encodeList(v)
	}
	prefix := string(rune(v.Kind))
	switch v.Kind {
	case String:
		if v.Searchable {
			prefix += string(rune(searchable))
		}
		return prefix + ":" + v.Text, nil
	case Number:
		if _, err := v.Number.Float64(); err != nil {
			return "", fmt.Errorf("%w: %q is no number", ErrValue, v.Number)
		}
		return prefix + ":" + v.Number.String(), nil
	case Boolean:
		return prefix + ":" + strconv.FormatBool(v.Bool), nil
	case DateTime:
		return prefix + ":" + v.Time.UTC().Format(time.RFC3339Nano), nil
	case Geo:
		if _, err := NewGeo(v.Lat, v.Lon, v.Alt); err != nil {
			return "", err
		}
		out := prefix + ":" + formatFloat(v.Lat) + "," + formatFloat(v.Lon)
		if v.Alt != nil {
			out += "," + formatFloat(*v.Alt)
		}
		return out, nil
	}
	return "", fmt.Errorf("%w: unknown kind %q", ErrValue, v.Kind)
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// NewGeo is a position on earth, an error outside of its ranges.
func NewGeo(lat, lon float64, alt *float64) (Value, error) {
	if !(lat >= -90 && lat <= 90) || !(lon >= -180 && lon <= 180) {
		return Value{}, fmt.Errorf("%w: %v,%v is no position", ErrValue, lat, lon)
	}
	return Value{Kind: Geo, Lat: lat, Lon: lon, Alt: alt}, nil
}

// ParseGeo reads the stored form of a position: latitude,longitude[,altitude].
func ParseGeo(raw string) (Value, error) {
	parts := strings.Split(raw, ",")
	if len(parts) < 2 || len(parts) > 3 {
		return Value{}, fmt.Errorf("%w: %q is no position", ErrValue, raw)
	}
	numbers := make([]float64, len(parts))
	for i, part := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return Value{}, fmt.Errorf("%w: %q is no position", ErrValue, raw)
		}
		numbers[i] = f
	}
	var alt *float64
	if len(numbers) == 3 {
		alt = &numbers[2]
	}
	return NewGeo(numbers[0], numbers[1], alt)
}

// Decode reads a stored value. It is strict: a value without a known kind is
// an error and the caller skips the property. Nothing was stored under the
// namespace before the kinds, and a lenient reader could not tell a string
// like "x:1" from a kind that is added later.
func Decode(stored string) (Value, error) {
	prefix, raw, found := strings.Cut(stored, ":")
	if !found || prefix == "" {
		return Value{}, fmt.Errorf("%w: no kind", ErrValue)
	}
	kind, flags := Kind(prefix[0]), prefix[1:]
	if kind >= 'A' && kind <= 'Z' {
		return decodeList(kind+('a'-'A'), flags, raw)
	}
	if kind == String && flags == string(rune(searchable)) {
		return Value{Kind: String, Text: raw, Searchable: true}, nil
	}
	if flags != "" {
		return Value{}, fmt.Errorf("%w: unknown kind %q", ErrValue, prefix)
	}

	switch kind {
	case String:
		return Value{Kind: String, Text: raw}, nil
	case Number:
		return ParseNumber(raw)
	case Boolean:
		return ParseBoolean(raw)
	case DateTime:
		return ParseDateTime(raw)
	case Geo:
		return ParseGeo(raw)
	}
	return Value{}, fmt.Errorf("%w: unknown kind %q", ErrValue, prefix)
}

func encodeList(v Value) (string, error) {
	items := make([]json.RawMessage, 0, len(v.List))
	for _, item := range v.List {
		if item.Kind != v.Kind || item.IsList {
			return "", fmt.Errorf("%w: a list holds values of one kind", ErrValue)
		}
		var raw []byte
		var err error
		switch v.Kind {
		case String:
			raw, err = plainJSON(item.Text)
		case Number:
			if _, ferr := item.Number.Float64(); ferr != nil {
				return "", fmt.Errorf("%w: %q is no number", ErrValue, item.Number)
			}
			raw = []byte(item.Number.String())
		case Boolean:
			raw = []byte(strconv.FormatBool(item.Bool))
		case DateTime:
			raw, err = plainJSON(item.Time.UTC().Format(time.RFC3339Nano))
		default:
			return "", fmt.Errorf("%w: unknown kind %q", ErrValue, v.Kind)
		}
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrValue, err)
		}
		items = append(items, raw)
	}
	array := []byte("[")
	for i, item := range items {
		if i > 0 {
			array = append(array, ',')
		}
		array = append(array, item...)
	}
	array = append(array, ']')

	prefix := string(rune(v.Kind - ('a' - 'A')))
	if v.Searchable {
		if v.Kind != String {
			return "", fmt.Errorf("%w: only strings can be searchable", ErrValue)
		}
		prefix += string(rune(searchable))
	}
	return prefix + ":" + string(array), nil
}

// plainJSON is a JSON string that keeps <, > and & as they are: the value is
// stored, not sent to a browser
func plainJSON(text string) ([]byte, error) {
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(text); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(buf.String(), "\n")), nil
}

func decodeList(kind Kind, flags, raw string) (Value, error) {
	list := Value{Kind: kind, IsList: true, List: []Value{}}
	if kind != String && kind != Number && kind != Boolean && kind != DateTime {
		return Value{}, fmt.Errorf("%w: unknown kind", ErrValue)
	}
	switch {
	case kind == String && flags == string(rune(searchable)):
		list.Searchable = true
	case flags != "":
		return Value{}, fmt.Errorf("%w: unknown kind", ErrValue)
	}

	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var items []any
	if err := dec.Decode(&items); err != nil || dec.More() {
		return Value{}, fmt.Errorf("%w: no list", ErrValue)
	}
	for _, item := range items {
		var value Value
		var err error
		switch v := item.(type) {
		case string:
			switch kind {
			case String:
				value = Value{Kind: String, Text: v}
			case DateTime:
				value, err = ParseDateTime(v)
			default:
				err = fmt.Errorf("%w: a list holds values of one kind", ErrValue)
			}
		case json.Number:
			if kind != Number {
				err = fmt.Errorf("%w: a list holds values of one kind", ErrValue)
				break
			}
			value, err = ParseNumber(v.String())
		case bool:
			if kind != Boolean {
				err = fmt.Errorf("%w: a list holds values of one kind", ErrValue)
				break
			}
			value = Value{Kind: Boolean, Bool: v}
		default:
			err = fmt.Errorf("%w: a list holds strings, numbers or booleans", ErrValue)
		}
		if err != nil {
			return Value{}, err
		}
		list.List = append(list.List, value)
	}
	return list, nil
}

// ParseNumber reads the JSON or XML spelling of a number.
func ParseNumber(raw string) (Value, error) {
	n := json.Number(strings.TrimSpace(raw))
	if _, err := n.Float64(); err != nil || !json.Valid([]byte(n)) {
		return Value{}, fmt.Errorf("%w: %q is no number", ErrValue, raw)
	}
	return Value{Kind: Number, Number: n}, nil
}

// ParseBoolean reads true or false.
func ParseBoolean(raw string) (Value, error) {
	switch strings.TrimSpace(raw) {
	case "true":
		return Value{Kind: Boolean, Bool: true}, nil
	case "false":
		return Value{Kind: Boolean, Bool: false}, nil
	}
	return Value{}, fmt.Errorf("%w: %q is no boolean", ErrValue, raw)
}

// ParseDateTime reads an RFC 3339 date-time.
func ParseDateTime(raw string) (Value, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return Value{}, fmt.Errorf("%w: %q is no RFC 3339 date-time", ErrValue, raw)
	}
	return Value{Kind: DateTime, Time: t.UTC()}, nil
}
