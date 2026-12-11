// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package openextensions

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

const (
	nsXSI = "http://www.w3.org/2001/XMLSchema-instance"
	nsXS  = "http://www.w3.org/2001/XMLSchema"
	nsOC  = "http://owncloud.org/ns"
)

// FromXML reads a value from a WebDAV property element: its inner XML and its
// attributes. xsi:type types the text as in RFC 4316, without it the value is
// a string. oc:list holds one oc:item per value, oc:geoCoordinates a latitude,
// a longitude and an optional altitude. oc:searchable marks a string or a list
// of strings for the search without a property.
func FromXML(inner []byte, attrs []xml.Attr) (Value, error) {
	declared, searchable := "", false
	for _, attr := range attrs {
		switch attr.Name {
		case xml.Name{Space: nsXSI, Local: "type"}:
			declared = localOf(attr.Value)
		case xml.Name{Space: nsOC, Local: "searchable"}:
			b, err := ParseBoolean(wordOf(attr.Value))
			if err != nil {
				return Value{}, fmt.Errorf("%w: the searchable mark is no boolean", ErrValue)
			}
			searchable = b.Bool
		}
	}

	if declared == "geoCoordinates" {
		if searchable {
			return Value{}, fmt.Errorf("%w: only a string can be searchable", ErrValue)
		}
		return geoOf(inner)
	}

	if declared == "list" {
		list, err := listOf(inner)
		if err != nil {
			return Value{}, err
		}
		if searchable && list.Kind != String {
			return Value{}, fmt.Errorf("%w: only strings can be searchable", ErrValue)
		}
		list.Searchable = searchable
		return list, nil
	}

	text, err := textOf(inner)
	if err != nil {
		return Value{}, err
	}
	value, err := scalarOf(declared, text)
	if err != nil {
		return Value{}, err
	}
	if searchable && value.Kind != String {
		return Value{}, fmt.Errorf("%w: only a string can be searchable", ErrValue)
	}
	value.Searchable = searchable
	return value, nil
}

// ToXML renders a value as a WebDAV property element: its inner XML and its
// attributes. A value that is no string carries its type as xsi:type, a
// searchable one its mark. The namespaces the attributes and the inner XML use
// are declared by the attributes themselves.
func ToXML(v Value) (inner []byte, attrs []xml.Attr) {
	declare := func(prefixes ...string) []xml.Attr {
		spaces := map[string]string{"xsi": nsXSI, "xs": nsXS, "oc": nsOC}
		out := make([]xml.Attr, 0, len(prefixes)+2)
		for _, prefix := range prefixes {
			out = append(out, xml.Attr{Name: xml.Name{Local: "xmlns:" + prefix}, Value: spaces[prefix]})
		}
		return out
	}

	if v.IsList {
		var items bytes.Buffer
		for _, item := range v.List {
			text, xsType := lexicalOf(item)
			items.WriteString("<oc:item")
			if xsType != "" {
				items.WriteString(` xsi:type="xs:` + xsType + `"`)
			}
			items.WriteString(">")
			_ = xml.EscapeText(&items, []byte(text))
			items.WriteString("</oc:item>")
		}
		attrs = append(declare("xsi", "xs", "oc"), xml.Attr{Name: xml.Name{Local: "xsi:type"}, Value: "oc:list"})
		if v.Searchable {
			attrs = append(attrs, xml.Attr{Name: xml.Name{Local: "oc:searchable"}, Value: "true"})
		}
		return items.Bytes(), attrs
	}

	if v.Kind == Geo {
		position := "<oc:latitude>" + formatFloat(v.Lat) + "</oc:latitude><oc:longitude>" + formatFloat(v.Lon) + "</oc:longitude>"
		if v.Alt != nil {
			position += "<oc:altitude>" + formatFloat(*v.Alt) + "</oc:altitude>"
		}
		return []byte(position), append(declare("xsi", "oc"), xml.Attr{Name: xml.Name{Local: "xsi:type"}, Value: "oc:geoCoordinates"})
	}

	var text bytes.Buffer
	lexical, xsType := lexicalOf(v)
	_ = xml.EscapeText(&text, []byte(lexical))
	switch {
	case xsType != "":
		attrs = append(declare("xsi", "xs"), xml.Attr{Name: xml.Name{Local: "xsi:type"}, Value: "xs:" + xsType})
	case v.Searchable:
		attrs = append(declare("oc"), xml.Attr{Name: xml.Name{Local: "oc:searchable"}, Value: "true"})
	}
	return text.Bytes(), attrs
}

// the prefix of a type is not resolved, its local name decides
func localOf(qname string) string {
	if _, local, prefixed := strings.Cut(qname, ":"); prefixed {
		return local
	}
	return qname
}

// scalarOf reads text as the XML Schema type that was declared for it, as a
// string without one.
func scalarOf(declared, text string) (Value, error) {
	var value Value
	var err error
	switch declared {
	case "", "string":
		value = Value{Kind: String, Text: text}
	case "integer", "int", "long", "short", "byte", "nonNegativeInteger", "positiveInteger":
		if strings.ContainsAny(text, ".eE") {
			return Value{}, fmt.Errorf("%w: %q is no integer", ErrValue, text)
		}
		value, err = ParseNumber(text)
	case "decimal", "double", "float":
		value, err = ParseNumber(text)
	case "boolean":
		value, err = ParseBoolean(wordOf(text))
	case "dateTime":
		value, err = ParseDateTime(text)
	default:
		return Value{}, fmt.Errorf("%w: unknown type %q", ErrValue, declared)
	}
	return value, err
}

// geoOf reads a position: one element each for the latitude, the longitude
// and, if there is one, the altitude.
func geoOf(inner []byte) (Value, error) {
	var position struct {
		Members []struct {
			XMLName xml.Name
			Text    string `xml:",chardata"`
		} `xml:",any"`
	}
	if err := xml.Unmarshal(append(append([]byte("<v>"), inner...), "</v>"...), &position); err != nil {
		return Value{}, fmt.Errorf("%w: %v", ErrValue, err)
	}

	numbers := map[string]float64{}
	for _, member := range position.Members {
		name := member.XMLName.Local
		if name != "latitude" && name != "longitude" && name != "altitude" {
			return Value{}, fmt.Errorf("%w: a position has no %s", ErrValue, name)
		}
		n, err := ParseNumber(member.Text)
		if err != nil {
			return Value{}, err
		}
		f, err := n.Number.Float64()
		if err != nil {
			return Value{}, fmt.Errorf("%w: %v", ErrValue, err)
		}
		numbers[name] = f
	}
	lat, hasLat := numbers["latitude"]
	lon, hasLon := numbers["longitude"]
	if !hasLat || !hasLon {
		return Value{}, fmt.Errorf("%w: a position needs a latitude and a longitude", ErrValue)
	}
	var altitude *float64
	if alt, ok := numbers["altitude"]; ok {
		altitude = &alt
	}
	return NewGeo(lat, lon, altitude)
}

// listOf reads the items of a list: one element per value, typed like a
// property by xsi:type. All of them have the same type.
func listOf(inner []byte) (Value, error) {
	list := Value{Kind: String, IsList: true, List: []Value{}}
	d := xml.NewDecoder(io.MultiReader(strings.NewReader("<v>"), bytes.NewReader(inner), strings.NewReader("</v>")))
	if _, err := d.Token(); err != nil {
		return Value{}, fmt.Errorf("%w: %v", ErrValue, err)
	}
	for {
		t, err := d.Token()
		if err != nil {
			return Value{}, fmt.Errorf("%w: %v", ErrValue, err)
		}
		switch tok := t.(type) {
		case xml.EndElement:
			return list, nil
		case xml.CharData:
			if strings.TrimSpace(string(tok)) != "" {
				return Value{}, fmt.Errorf("%w: text between the items of a list", ErrValue)
			}
		case xml.StartElement:
			if tok.Name.Local != "item" {
				return Value{}, fmt.Errorf("%w: a list holds items", ErrValue)
			}
			declared := ""
			for _, attr := range tok.Attr {
				if attr.Name.Local == "type" {
					declared = localOf(attr.Value)
				}
			}
			var item struct {
				Inner []byte `xml:",innerxml"`
			}
			if err := d.DecodeElement(&item, &tok); err != nil {
				return Value{}, fmt.Errorf("%w: %v", ErrValue, err)
			}
			text, err := textOf(item.Inner)
			if err != nil {
				return Value{}, err
			}
			value, err := scalarOf(declared, text)
			if err != nil {
				return Value{}, err
			}
			if len(list.List) > 0 && value.Kind != list.Kind {
				return Value{}, fmt.Errorf("%w: a list holds values of one type", ErrValue)
			}
			list.Kind = value.Kind
			list.List = append(list.List, value)
		}
	}
}

// lexicalOf is the text of a scalar and its XML Schema type, none for a string
func lexicalOf(v Value) (text, xsType string) {
	switch v.Kind {
	case Number:
		literal := v.Number.String()
		switch {
		case strings.ContainsAny(literal, "eE"):
			return literal, "double"
		case strings.Contains(literal, "."):
			return literal, "decimal"
		}
		return literal, "integer"
	case Boolean:
		if v.Bool {
			return "true", "boolean"
		}
		return "false", "boolean"
	case DateTime:
		return v.Time.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), "dateTime"
	}
	return v.Text, ""
}

// xs:boolean spells true and false as 1 and 0 as well
func wordOf(boolean string) string {
	switch strings.TrimSpace(boolean) {
	case "1":
		return "true"
	case "0":
		return "false"
	}
	return boolean
}

// textOf returns the character data of a property value, an element in it is
// an error: an extension property holds one scalar.
func textOf(inner []byte) (string, error) {
	var text strings.Builder
	d := xml.NewDecoder(io.MultiReader(strings.NewReader("<v>"), bytes.NewReader(inner), strings.NewReader("</v>")))
	depth := 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			return text.String(), nil
		}
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrValue, err)
		}
		switch tok := t.(type) {
		case xml.StartElement:
			depth++
			if depth > 1 {
				return "", fmt.Errorf("%w: the value is no text", ErrValue)
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			text.Write(tok)
		}
	}
}
