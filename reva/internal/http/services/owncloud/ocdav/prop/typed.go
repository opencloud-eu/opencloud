package prop

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"strings"

	"github.com/opencloud-eu/opencloud/reva/pkg/typedmetadata"
)

const (
	nsXSI = "http://www.w3.org/2001/XMLSchema-instance"
	nsXS  = "http://www.w3.org/2001/XMLSchema"
	nsOC  = "http://owncloud.org/ns"

	listType = "list"
)

// Namespaces collects the namespace declarations in scope of every property of a PROPPATCH body,
// in document order. The decoder resolves the prefix of a name but not the one in the value of xsi:type.
func Namespaces(body []byte) ([]map[string]string, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	scopes := []map[string]string{{}}
	path := []xml.Name{}
	var properties []map[string]string
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return properties, nil
		}
		if err != nil {
			return nil, err
		}
		switch e := t.(type) {
		case xml.StartElement:
			scope, copied := scopes[len(scopes)-1], false
			for _, attr := range e.Attr {
				prefix, declares := "", attr.Name.Space == "" && attr.Name.Local == "xmlns"
				if attr.Name.Space == "xmlns" {
					prefix, declares = attr.Name.Local, true
				}
				if !declares {
					continue
				}
				if !copied {
					scope, copied = maps.Clone(scope), true
				}
				scope[prefix] = attr.Value
			}
			scopes = append(scopes, scope)
			if len(path) == 3 && path[2] == (xml.Name{Space: "DAV:", Local: "prop"}) {
				properties = append(properties, scope)
			}
			path = append(path, e.Name)
		case xml.EndElement:
			scopes = scopes[:len(scopes)-1]
			path = path[:len(path)-1]
		}
	}
}

func resolve(qname string, namespaces map[string]string) xml.Name {
	prefix, local, ok := strings.Cut(strings.TrimSpace(qname), ":")
	if !ok {
		prefix, local = "", prefix
	}
	return xml.Name{Space: namespaces[prefix], Local: local}
}

func declaredType(attrs []xml.Attr, namespaces map[string]string) (xml.Name, bool) {
	for _, attr := range attrs {
		if attr.Name.Space == nsXSI && attr.Name.Local == "type" {
			return resolve(attr.Value, namespaces), true
		}
	}
	return xml.Name{}, false
}

// The types of XML Schema that OData has as well, and the names they are stored under.
var xsTypes = map[string]string{
	"string":       typedmetadata.String,
	"boolean":      typedmetadata.Boolean,
	"long":         typedmetadata.Int64,
	"int":          typedmetadata.Int32,
	"short":        typedmetadata.Int16,
	"byte":         typedmetadata.Int8,
	"unsignedByte": typedmetadata.Uint8,
	"double":       typedmetadata.Double,
	"float":        typedmetadata.Float,
	"decimal":      typedmetadata.Decimal,
	"dateTime":     typedmetadata.DateTime,
	"date":         typedmetadata.Date,
	"time":         typedmetadata.Time,
	"duration":     typedmetadata.Duration,
	"base64Binary": typedmetadata.Binary,
}

var xsNames = func() map[string]string {
	names := map[string]string{}
	for xs, name := range xsTypes {
		names[name] = xs
	}
	return names
}()

func scalarType(name xml.Name) (string, error) {
	if t, ok := xsTypes[name.Local]; ok && name.Space == nsXS {
		return t, nil
	}
	return "", fmt.Errorf("unknown type {%s}%s", name.Space, name.Local)
}

// MetadataValue reads the value of a PROPPATCH property and its type as in RFC 4316, in the form the storage keeps.
// Without a type the value is the inner XML as it is.
func MetadataValue(p PropertyXML) (value string, name string, err error) {
	declared, ok := declaredType(p.Attrs, p.Namespaces)
	if !ok {
		return string(p.InnerXML), "", nil
	}
	if declared.Space == nsOC {
		switch declared.Local {
		case listType:
			return listValue(p)
		case typedmetadata.GeoCoordinates:
			return geoValue(p)
		}
	}
	name, err = scalarType(declared)
	if err != nil {
		return "", "", err
	}
	if name == typedmetadata.String {
		return string(p.InnerXML), "", nil
	}
	value, err = text(p.InnerXML)
	if err != nil {
		return "", "", err
	}
	value = strings.Trim(value, " \t\r\n")
	stored, ok := typedmetadata.Canonical(name, value)
	if !ok {
		return "", "", fmt.Errorf("%q is no %s", value, declared.Local)
	}
	return stored, name, nil
}

type member struct {
	name  xml.Name
	attrs []xml.Attr
	text  string
	scope map[string]string
}

func members(p PropertyXML) ([]member, error) {
	d := xml.NewDecoder(io.MultiReader(strings.NewReader("<v>"), bytes.NewReader(p.InnerXML), strings.NewReader("</v>")))
	d.Entity = xml.HTMLEntity
	var out []member
	depth := 0
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch e := t.(type) {
		case xml.StartElement:
			depth++
			switch depth {
			case 1:
			case 2:
				scope := maps.Clone(p.Namespaces)
				if scope == nil {
					scope = map[string]string{}
				}
				var attrs []xml.Attr
				for _, attr := range e.Attr {
					switch {
					case attr.Name.Space == "" && attr.Name.Local == "xmlns":
						scope[""] = attr.Value
					case attr.Name.Space == "xmlns":
						scope[attr.Name.Local] = attr.Value
					default:
						attrs = append(attrs, attr)
					}
				}
				for i := range attrs {
					if attrs[i].Name.Space != "" {
						attrs[i].Name.Space = scope[attrs[i].Name.Space]
					}
				}
				out = append(out, member{name: xml.Name{Space: scope[e.Name.Space], Local: e.Name.Local}, attrs: attrs, scope: scope})
			default:
				return nil, fmt.Errorf("unexpected element %s", e.Name.Local)
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			switch {
			case depth == 2:
				out[len(out)-1].text += string(e)
			case strings.TrimSpace(string(e)) != "":
				return nil, fmt.Errorf("unexpected text %q", strings.TrimSpace(string(e)))
			}
		}
	}
}

func listValue(p PropertyXML) (string, string, error) {
	items, err := members(p)
	if err != nil {
		return "", "", err
	}
	itemType := typedmetadata.String
	texts := make([]string, 0, len(items))
	for i, item := range items {
		if item.name != (xml.Name{Space: nsOC, Local: "item"}) {
			return "", "", fmt.Errorf("a list holds items, no %s", item.name.Local)
		}
		t := typedmetadata.String
		if declared, ok := declaredType(item.attrs, item.scope); ok {
			if t, err = scalarType(declared); err != nil {
				return "", "", err
			}
		}
		if i > 0 && t != itemType {
			return "", "", fmt.Errorf("a list holds items of one type, not %s and %s", itemType, t)
		}
		itemType = t
		if t != typedmetadata.String {
			item.text = strings.TrimSpace(item.text)
		}
		texts = append(texts, item.text)
	}
	value, name, ok := typedmetadata.EncodeList(itemType, texts)
	if !ok {
		return "", "", fmt.Errorf("an item is no %s", itemType)
	}
	return value, name, nil
}

func geoValue(p PropertyXML) (string, string, error) {
	parts, err := members(p)
	if err != nil {
		return "", "", err
	}
	numbers := map[string]float64{}
	for _, part := range parts {
		if part.name.Space != nsOC || (part.name.Local != "latitude" && part.name.Local != "longitude" && part.name.Local != "altitude") {
			return "", "", fmt.Errorf("a position has no %s", part.name.Local)
		}
		if _, ok := numbers[part.name.Local]; ok {
			return "", "", fmt.Errorf("a position has one %s", part.name.Local)
		}
		if numbers[part.name.Local], err = strconv.ParseFloat(strings.TrimSpace(part.text), 64); err != nil {
			return "", "", fmt.Errorf("%q is no number", part.text)
		}
	}
	lat, hasLat := numbers["latitude"]
	lon, hasLon := numbers["longitude"]
	if !hasLat || !hasLon {
		return "", "", errors.New("a position needs a latitude and a longitude")
	}
	geo := typedmetadata.Geo{Latitude: lat, Longitude: lon}
	if alt, ok := numbers["altitude"]; ok {
		geo.Altitude = &alt
	}
	value, name, ok := typedmetadata.EncodeGeo(geo)
	if !ok {
		return "", "", errors.New("a position has a latitude between -90 and 90 and a longitude between -180 and 180")
	}
	return value, name, nil
}

func declare(xsiType string, prefixes ...string) []xml.Attr {
	namespaces := map[string]string{"xsi": nsXSI, "xs": nsXS, "oc": nsOC}
	attrs := make([]xml.Attr, 0, len(prefixes)+2)
	for _, prefix := range append([]string{"xsi"}, prefixes...) {
		attrs = append(attrs, xml.Attr{Name: xml.Name{Local: "xmlns:" + prefix}, Value: namespaces[prefix]})
	}
	return append(attrs, xml.Attr{Name: xml.Name{Local: "xsi:type"}, Value: xsiType})
}

// TypeAttrs are the attributes that name the type of a value in a response, none for a string.
func TypeAttrs(name string) []xml.Attr {
	if _, ok := typedmetadata.ItemType(name); ok {
		return declare("oc:"+listType, "xs", "oc")
	}
	switch {
	case name == typedmetadata.GeoCoordinates:
		return declare("oc:"+name, "oc")
	case name != typedmetadata.String && xsNames[name] != "":
		return declare("xs:"+xsNames[name], "xs")
	}
	return nil
}

// text is the character data of a value that has no elements
func text(inner []byte) (string, error) {
	d := xml.NewDecoder(bytes.NewReader(inner))
	out := strings.Builder{}
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return out.String(), nil
		}
		if err != nil {
			return "", err
		}
		switch e := t.(type) {
		case xml.CharData:
			out.Write(e)
		case xml.StartElement:
			return "", fmt.Errorf("unexpected element %s", e.Name.Local)
		}
	}
}

// written is a stored value in the form XML Schema writes it in
func written(name, value string) string {
	if name == typedmetadata.Binary {
		if b, ok := typedmetadata.Bytes(value); ok {
			return base64.StdEncoding.EncodeToString(b)
		}
	}
	return value
}

// TypedNS renders a stored value with its type. A value that does not fit its type is rendered as the string it is.
func TypedNS(namespace, local, val, name string) PropertyXML {
	if !typedmetadata.Valid(name, val) {
		return EscapedNS(namespace, local, val)
	}
	p := EscapedNS(namespace, local, written(name, val))
	p.Attrs = TypeAttrs(name)
	if items, ok := typedmetadata.Items(name, val); ok {
		item, _ := typedmetadata.ItemType(name)
		inner := bytes.Buffer{}
		for _, i := range items {
			inner.WriteString("<oc:item")
			if item != typedmetadata.String {
				inner.WriteString(` xsi:type="xs:` + xsNames[item] + `"`)
			}
			inner.WriteString(">")
			_ = xml.EscapeText(&inner, []byte(written(item, i)))
			inner.WriteString("</oc:item>")
		}
		p.InnerXML = inner.Bytes()
	}
	if geo, ok := typedmetadata.ParseGeo(val); ok && name == typedmetadata.GeoCoordinates {
		inner := "<oc:latitude>" + typedmetadata.FormatFloat(geo.Latitude) + "</oc:latitude><oc:longitude>" + typedmetadata.FormatFloat(geo.Longitude) + "</oc:longitude>"
		if geo.Altitude != nil {
			inner += "<oc:altitude>" + typedmetadata.FormatFloat(*geo.Altitude) + "</oc:altitude>"
		}
		p.InnerXML = []byte(inner)
	}
	return p
}
