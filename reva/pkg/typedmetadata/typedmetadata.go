package typedmetadata

import (
	"encoding/json"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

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

// The types are the ones JSON has. Anything else is a string, and its form is up to whoever writes it.
const (
	String  = "string"
	Boolean = "boolean"
	Double  = "double"

	listSuffix = "[]"
)

var scalars = map[string]func(string) (string, bool){
	String:  func(s string) (string, bool) { return s, true },
	Boolean: boolean,
	Double:  double,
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

var doublePattern = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

func double(s string) (string, bool) {
	if !doublePattern.MatchString(s) {
		return "", false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return "", false
	}
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		return strconv.FormatFloat(f, 'e', -1, 64), true
	}
	return strconv.FormatFloat(f, 'f', -1, 64), true
}

func Normalize(name string) string {
	if name == String {
		return ""
	}
	return name
}

func ListOf(item string) string {
	return item + listSuffix
}

func ItemType(name string) (string, bool) {
	item, ok := strings.CutSuffix(name, listSuffix)
	_, known := scalars[item]
	return item, ok && known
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
	canonical, ok := scalars[name]
	if !ok {
		return "", false
	}
	return canonical(raw)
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
		if items[i], ok = scalars[item](items[i]); !ok {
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
	items := make([]string, 0, len(values))
	for _, value := range values {
		switch v := value.(type) {
		case string:
			if item != String {
				return nil, false
			}
			items = append(items, v)
		case json.Number:
			if item != Double {
				return nil, false
			}
			items = append(items, v.String())
		case bool:
			if item != Boolean {
				return nil, false
			}
			items = append(items, strconv.FormatBool(v))
		default:
			return nil, false
		}
	}
	return items, true
}

// EncodeList stores a list as a JSON array.
func EncodeList(item string, items []string) (raw string, name string, ok bool) {
	canonical, ok := scalars[item]
	if !ok {
		return "", "", false
	}
	out := strings.Builder{}
	quote := json.NewEncoder(&out)
	quote.SetEscapeHTML(false)
	out.WriteByte('[')
	for i, value := range items {
		c, ok := canonical(value)
		if !ok {
			return "", "", false
		}
		if i > 0 {
			out.WriteByte(',')
		}
		if item != String {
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
