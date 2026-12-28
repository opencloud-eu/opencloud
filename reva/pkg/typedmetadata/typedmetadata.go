package typedmetadata

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	types "github.com/cs3org/go-cs3apis/cs3/types/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/utils"
)

const OpaqueKey = "arbitrary-metadata-types"

func TypesFromOpaque(o *types.Opaque) map[string]string {
	t := map[string]string{}
	if err := utils.ReadJSONFromOpaque(o, OpaqueKey, &t); err != nil {
		return nil
	}
	return t
}

func AppendTypesToOpaque(o *types.Opaque, t map[string]string) *types.Opaque {
	if len(t) == 0 {
		return o
	}
	return utils.AppendJSONToOpaque(o, OpaqueKey, t)
}

const (
	String         = "string"
	Boolean        = "boolean"
	Int64          = "int64"
	Int32          = "int32"
	Int16          = "int16"
	Int8           = "int8"
	Uint8          = "uint8"
	Double         = "double"
	Float          = "float"
	Decimal        = "decimal"
	DateTime       = "dateTime"
	Date           = "date"
	Time           = "time"
	Duration       = "duration"
	Binary         = "binary"
	GeoCoordinates = "geoCoordinates"

	listSuffix = "[]"
)

type Kind int

const (
	KindString Kind = iota
	KindNumber
	KindBoolean
)

type scalar struct {
	kind      Kind
	canonical func(string) (string, bool)
}

// The scalar types are the ones that XML Schema and OData both have, so that a value keeps its type
// whichever API reads or writes it.
var scalars = map[string]scalar{
	String:   {KindString, func(s string) (string, bool) { return s, true }},
	Boolean:  {KindBoolean, boolean},
	Int64:    {KindNumber, whole(64, true)},
	Int32:    {KindNumber, whole(32, true)},
	Int16:    {KindNumber, whole(16, true)},
	Int8:     {KindNumber, whole(8, true)},
	Uint8:    {KindNumber, whole(8, false)},
	Double:   {KindNumber, floating(64)},
	Float:    {KindNumber, floating(32)},
	Decimal:  {KindNumber, decimal},
	DateTime: {KindString, as(moment(dateTimePattern, time.RFC3339Nano))},
	Date:     {KindString, as(moment(datePattern, time.DateOnly))},
	Time:     {KindString, as(moment(timePattern, time.TimeOnly))},
	Duration: {KindString, as(duration)},
	Binary:   {KindString, binary},
}

func as(valid func(string) bool) func(string) (string, bool) {
	return func(s string) (string, bool) { return s, valid(s) }
}

var (
	dateTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-](0\d|1[0-3]):[0-5]\d|[+-]14:00)$`)
	datePattern     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	timePattern     = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}(\.\d+)?$`)
)

// time.Parse alone takes more than XML Schema and OData do, a comma before the fraction for one.
func moment(pattern *regexp.Regexp, layout string) func(string) bool {
	return func(s string) bool {
		if !pattern.MatchString(s) {
			return false
		}
		_, err := time.Parse(layout, s)
		return err == nil
	}
}

func boolean(s string) (string, bool) {
	switch s {
	case "true", "1":
		return "true", true
	case "false", "0":
		return "false", true
	}
	return "", false
}

var wholePattern = regexp.MustCompile(`^[+-]?\d+$`)

func whole(bits int, signed bool) func(string) (string, bool) {
	return func(s string) (string, bool) {
		if !wholePattern.MatchString(s) {
			return "", false
		}
		if !signed {
			u, err := strconv.ParseUint(strings.TrimPrefix(s, "+"), 10, bits)
			return strconv.FormatUint(u, 10), err == nil
		}
		i, err := strconv.ParseInt(s, 10, bits)
		return strconv.FormatInt(i, 10), err == nil
	}
}

var floatingPattern = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

func floating(bits int) func(string) (string, bool) {
	return func(s string) (string, bool) {
		switch s {
		case "INF", "-INF", "NaN":
			return s, true
		case "+INF":
			return "INF", true
		}
		if !floatingPattern.MatchString(s) {
			return "", false
		}
		f, err := strconv.ParseFloat(s, bits)
		return formatFloat(f, bits), err == nil
	}
}

var decimalPattern = regexp.MustCompile(`^([+-]?)(\d*)(?:\.(\d*))?$`)

func decimal(s string) (string, bool) {
	m := decimalPattern.FindStringSubmatch(s)
	if m == nil || m[2]+m[3] == "" {
		return "", false
	}
	out := strings.TrimLeft(m[2], "0")
	if out == "" {
		out = "0"
	}
	if m[3] != "" {
		out += "." + m[3]
	}
	if m[1] == "-" && strings.Trim(out, "0.") != "" {
		out = "-" + out
	}
	return out, true
}

var durationPattern = regexp.MustCompile(`^-?P(\d+D)?(T(\d+H)?(\d+M)?(\d+(\.\d+)?S)?)?$`)

func duration(s string) bool {
	return durationPattern.MatchString(s) && !strings.HasSuffix(s, "P") && !strings.HasSuffix(s, "T")
}

func binary(s string) (string, bool) {
	b, ok := Bytes(s)
	return base64.RawURLEncoding.EncodeToString(b), ok
}

// Bytes reads a binary value in either alphabet of base64, with or without padding.
func Bytes(s string) ([]byte, bool) {
	s = strings.Join(strings.Fields(s), "")
	encoding := base64.RawURLEncoding
	if strings.ContainsAny(s, "+/") {
		encoding = base64.RawStdEncoding
	}
	if strings.HasSuffix(s, "=") {
		if len(s)%4 != 0 {
			return nil, false
		}
		s = strings.TrimRight(s, "=")
	}
	b, err := encoding.Strict().DecodeString(s)
	return b, err == nil
}

type Geo struct {
	Latitude  float64  `json:"latitude"`
	Longitude float64  `json:"longitude"`
	Altitude  *float64 `json:"altitude,omitempty"`
}

func Normalize(name string) string {
	if name == String {
		return ""
	}
	return name
}

func IsScalar(name string) bool {
	_, ok := scalars[name]
	return ok
}

func ListOf(item string) string {
	return item + listSuffix
}

func ItemType(name string) (string, bool) {
	item, ok := strings.CutSuffix(name, listSuffix)
	return item, ok && IsScalar(item)
}

// KindOf says what a value of a scalar type or the items of a list become in JSON.
func KindOf(name string) Kind {
	if item, ok := ItemType(name); ok {
		name = item
	}
	return scalars[name].kind
}

// Canonical is the form a value of a type is stored in, and whether the value fits the type.
func Canonical(name, raw string) (string, bool) {
	if item, ok := ItemType(name); ok {
		items, ok := listItems(item, raw)
		if !ok {
			return "", false
		}
		value, _, ok := EncodeList(item, items)
		return value, ok
	}
	if name == GeoCoordinates {
		geo, ok := ParseGeo(raw)
		if !ok {
			return "", false
		}
		value, _, ok := EncodeGeo(geo)
		return value, ok
	}
	s, ok := scalars[name]
	if !ok {
		return "", false
	}
	return s.canonical(raw)
}

// Valid reports whether a stored value fits its type. A value that does not is to be read as the string it is,
// a storage that does not know types can leave a stale type behind.
func Valid(name, raw string) bool {
	_, ok := Canonical(name, raw)
	return ok
}

// Items are the values of a stored list, each in the form it is stored in as a single value.
func Items(name, raw string) ([]string, bool) {
	item, ok := ItemType(name)
	if !ok {
		return nil, false
	}
	items, ok := listItems(item, raw)
	if !ok {
		return nil, false
	}
	for i := range items {
		if items[i], ok = scalars[item].canonical(items[i]); !ok {
			return nil, false
		}
	}
	return items, true
}

func listItems(item, raw string) ([]string, bool) {
	var values []any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&values); err != nil || values == nil {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	kind := scalars[item].kind
	items := make([]string, 0, len(values))
	for _, value := range values {
		switch v := value.(type) {
		case string:
			if kind == KindBoolean {
				return nil, false
			}
			items = append(items, v)
		case json.Number:
			if kind != KindNumber {
				return nil, false
			}
			items = append(items, v.String())
		case bool:
			if kind != KindBoolean {
				return nil, false
			}
			items = append(items, strconv.FormatBool(v))
		default:
			return nil, false
		}
	}
	return items, true
}

// EncodeList stores a list as a JSON array: numbers and booleans as they are in JSON, any other value
// as a string, and so the numbers JSON cannot hold (INF, -INF, NaN).
func EncodeList(item string, items []string) (raw string, name string, ok bool) {
	s, ok := scalars[item]
	if !ok {
		return "", "", false
	}
	out := strings.Builder{}
	quote := json.NewEncoder(&out)
	quote.SetEscapeHTML(false)
	out.WriteByte('[')
	for i, value := range items {
		c, ok := s.canonical(value)
		if !ok {
			return "", "", false
		}
		if i > 0 {
			out.WriteByte(',')
		}
		if s.kind == KindBoolean || s.kind == KindNumber && json.Valid([]byte(c)) {
			out.WriteString(c)
			continue
		}
		if err := quote.Encode(c); err != nil {
			return "", "", false
		}
	}
	out.WriteByte(']')
	// the encoder ends every value with a line break
	return strings.ReplaceAll(out.String(), "\n", ""), ListOf(item), true
}

func ParseGeo(raw string) (Geo, bool) {
	var position struct {
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
		Altitude  *float64 `json:"altitude"`
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&position); err != nil || d.More() || position.Latitude == nil || position.Longitude == nil {
		return Geo{}, false
	}
	geo := Geo{Latitude: *position.Latitude, Longitude: *position.Longitude, Altitude: position.Altitude}
	return geo, geo.valid()
}

func (g Geo) valid() bool {
	finite := func(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }
	return finite(g.Latitude) && finite(g.Longitude) && (g.Altitude == nil || finite(*g.Altitude)) &&
		g.Latitude >= -90 && g.Latitude <= 90 && g.Longitude >= -180 && g.Longitude <= 180
}

func EncodeGeo(g Geo) (raw string, name string, ok bool) {
	if !g.valid() {
		return "", "", false
	}
	b, err := json.Marshal(g)
	return string(b), GeoCoordinates, err == nil
}

func FormatFloat(f float64) string {
	return formatFloat(f, 64)
}

func formatFloat(f float64, bits int) string {
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		return strconv.FormatFloat(f, 'e', -1, bits)
	}
	return strconv.FormatFloat(f, 'f', -1, bits)
}
