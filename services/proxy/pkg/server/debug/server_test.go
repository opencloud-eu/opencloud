package debug

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/opencloud-eu/opencloud/services/proxy/pkg/config"
)

// secretFieldName matches the names of the config fields that hold secrets.
// Fields like TLSKey or GRPCServiceTLS.Key hold file paths and don't match.
var secretFieldName = regexp.MustCompile(`(?i)(secret|password|apikey|token)$`)

// TestConfigDumpMasksSecrets sets every string field of the proxy config to a
// value of its own and checks that the values of the secret fields don't show
// up in the config dump. A new secret field without a mask tag (or with a parent
// struct field without mask:"struct") makes this test fail.
//
// Limits: fill only reaches string fields through structs and pointers to
// structs, not through slices (e.g. Policies), maps (e.g. the AdditionalHeaders
// of a route) or interfaces, so a secret added there goes unnoticed. go-masker
// can't mask map values anyway. Secret fields are recognized by their name
// only (secretFieldName): a secret field with another name, e.g. SigningKey,
// counts as a non-secret one and makes the test fail because it is missing
// from the dump once it is masked, so extend the expression when adding one.
// Without its mask tag, such a field passes unnoticed: the test finds its
// value in the dump, as it expects for a non-secret field.
func TestConfigDumpMasksSecrets(t *testing.T) {
	cfg := &config.Config{}
	values := map[string]string{}
	fill(reflect.ValueOf(cfg).Elem(), "", values)

	rec := httptest.NewRecorder()
	configDump(cfg)(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("config dump returned status %d", rec.Code)
	}
	body := rec.Body.String()

	secrets := 0
	for path, value := range values {
		name := path[strings.LastIndex(path, ".")+1:]
		inDump := strings.Contains(body, `"`+value+`"`)
		switch {
		case secretFieldName.MatchString(name):
			secrets++
			if inDump {
				t.Errorf("secret field %s is not masked in the config dump", path)
			}
		case !inDump:
			// make sure that fill reached the field and the check above isn't vacuous
			t.Errorf("non-secret field %s is missing from the config dump", path)
		}
	}
	if secrets == 0 {
		t.Fatal("found no secret fields in the proxy config")
	}
}

// fill sets every string field reachable from v to a unique value derived from
// its path, allocating nil struct pointers on the way, and records the values
// by path.
func fill(v reflect.Value, path string, values map[string]string) {
	switch v.Kind() {
	case reflect.Ptr:
		if v.Type().Elem().Kind() != reflect.Struct {
			return
		}
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		fill(v.Elem(), path, values)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if !field.IsExported() || field.Tag.Get("json") == "-" {
				continue
			}
			fill(v.Field(i), strings.TrimPrefix(path+"."+field.Name, "."), values)
		}
	case reflect.String:
		value := "value-of-" + path
		v.SetString(value)
		values[path] = value
	}
}
