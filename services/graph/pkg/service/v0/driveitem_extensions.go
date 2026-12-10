package svc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/reva/v3/pkg/openextensions"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

const (
	extensionNameMember = "extensionName"
	// annotations of a property, written as "<property>@<annotation>"
	typeAnnotation       = "odata.type"
	searchableAnnotation = "libre.graph.searchable"

	typeDateTime = "#DateTimeOffset"
	typeString   = "#String"
	typeInt64    = "#Int64"
	typeDouble   = "#Double"
	typeBoolean  = "#Boolean"
	typeGeo      = "#microsoft.graph.geoCoordinates"

	typeOpenExtension = "microsoft.graph.openTypeExtension"
)

// a list is annotated as a collection of the type of its values
func collectionOf(itemType string) string {
	return "#Collection(" + strings.TrimPrefix(itemType, "#") + ")"
}

// ListDriveItemExtensions lists the open extensions of a driveItem.
func (g Graph) ListDriveItemExtensions(w http.ResponseWriter, r *http.Request) {
	_, info, ok := g.statForExtensions(w, r)
	if !ok {
		return
	}

	extensions := extensionsOf(info)
	value := make([]map[string]any, 0, len(extensions))
	for _, name := range slices.Sorted(mapKeys(extensions)) {
		value = append(value, extensionJSON(name, extensions[name]))
	}

	render.Status(r, http.StatusOK)
	render.JSON(w, r, map[string]any{"value": value})
}

// GetDriveItemExtension returns one open extension of a driveItem.
func (g Graph) GetDriveItemExtension(w http.ResponseWriter, r *http.Request) {
	name, ok := extensionNameParam(w, r)
	if !ok {
		return
	}
	_, info, ok := g.statForExtensions(w, r)
	if !ok {
		return
	}

	properties, found := extensionsOf(info)[name]
	if !found {
		errorcode.ItemNotFound.Render(w, r, http.StatusNotFound, "the item has no extension "+name)
		return
	}

	render.Status(r, http.StatusOK)
	render.JSON(w, r, extensionJSON(name, properties))
}

type extensionWrite int

const (
	extensionUpsert extensionWrite = iota
	extensionCreate
	extensionUpdate
)

// UpsertDriveItemExtension creates an open extension or merges properties into
// it: a property in the body is written, null removes it, any other stays.
func (g Graph) UpsertDriveItemExtension(w http.ResponseWriter, r *http.Request) {
	g.writeDriveItemExtension(w, r, extensionUpsert)
}

// CreateDriveItemExtension creates the open extension the body names.
func (g Graph) CreateDriveItemExtension(w http.ResponseWriter, r *http.Request) {
	g.writeDriveItemExtension(w, r, extensionCreate)
}

// UpdateDriveItemExtension merges properties into an open extension of the item.
func (g Graph) UpdateDriveItemExtension(w http.ResponseWriter, r *http.Request) {
	g.writeDriveItemExtension(w, r, extensionUpdate)
}

func (g Graph) writeDriveItemExtension(w http.ResponseWriter, r *http.Request, mode extensionWrite) {
	dec := json.NewDecoder(r.Body)
	// a number stays the literal the client wrote
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid body schema definition")
		return
	}
	name, err := extensionNameOf(r, body, mode)
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	set, remove, err := extensionUpdateOf(body)
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}

	client, info, ok := g.statForExtensions(w, r)
	if !ok {
		return
	}
	if !mayWriteExtensions(info) {
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "no permission to write the extensions of the item")
		return
	}

	before, existed := extensionsOf(info)[name]
	switch {
	case mode == extensionCreate && existed:
		errorcode.NameAlreadyExists.Render(w, r, http.StatusConflict, "the item already has the extension "+name)
		return
	case mode == extensionUpdate && !existed:
		errorcode.ItemNotFound.Render(w, r, http.StatusNotFound, "the item has no extension "+name)
		return
	case !existed && len(set) == 0:
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "the body sets no property")
		return
	}

	ref := &provider.Reference{ResourceId: info.GetId()}
	if len(set) > 0 {
		metadata := make(map[string]string, len(set))
		for property, value := range set {
			key, err := openextensions.Key(name, property)
			if err != nil {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
				return
			}
			stored, err := openextensions.Encode(value)
			if err != nil {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
				return
			}
			metadata[key] = stored
		}
		resp, err := client.SetArbitraryMetadata(r.Context(), &provider.SetArbitraryMetadataRequest{
			Ref:               ref,
			ArbitraryMetadata: &provider.ArbitraryMetadata{Metadata: metadata},
		})
		if !g.extensionWriteOK(w, r, resp.GetStatus(), err) {
			return
		}
	}

	var stale []string
	for _, property := range remove {
		if _, stored := before[property]; !stored {
			continue
		}
		key, err := openextensions.Key(name, property)
		if err != nil {
			errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
			return
		}
		stale = append(stale, key)
	}
	if len(stale) > 0 {
		resp, err := client.UnsetArbitraryMetadata(r.Context(), &provider.UnsetArbitraryMetadataRequest{
			Ref:                   ref,
			ArbitraryMetadataKeys: stale,
		})
		if !g.extensionWriteOK(w, r, resp.GetStatus(), err) {
			return
		}
	}

	after := map[string]openextensions.Value{}
	for property, value := range before {
		after[property] = value
	}
	for property, value := range set {
		after[property] = value
	}
	for _, property := range remove {
		delete(after, property)
	}

	status := http.StatusOK
	if !existed {
		status = http.StatusCreated
	}
	render.Status(r, status)
	render.JSON(w, r, extensionJSON(name, after))
}

// DeleteDriveItemExtension removes an open extension with all its properties.
func (g Graph) DeleteDriveItemExtension(w http.ResponseWriter, r *http.Request) {
	name, ok := extensionNameParam(w, r)
	if !ok {
		return
	}
	client, info, ok := g.statForExtensions(w, r)
	if !ok {
		return
	}
	if !mayWriteExtensions(info) {
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "no permission to write the extensions of the item")
		return
	}

	prefix, err := openextensions.Prefix(name)
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}
	// every key below the extension goes, the ones no reader understands too
	var keys []string
	for key := range info.GetArbitraryMetadata().GetMetadata() {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		errorcode.ItemNotFound.Render(w, r, http.StatusNotFound, "the item has no extension "+name)
		return
	}

	resp, err := client.UnsetArbitraryMetadata(r.Context(), &provider.UnsetArbitraryMetadataRequest{
		Ref:                   &provider.Reference{ResourceId: info.GetId()},
		ArbitraryMetadataKeys: keys,
	})
	if !g.extensionWriteOK(w, r, resp.GetStatus(), err) {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// extensionNameOf takes the members of the body that describe the extension
// itself out of it and returns the name the request writes to.
func extensionNameOf(r *http.Request, body map[string]any, mode extensionWrite) (string, error) {
	if declared, typed := body["@"+typeAnnotation]; typed {
		t, _ := declared.(string)
		if strings.TrimPrefix(t, "#") != typeOpenExtension {
			return "", fmt.Errorf("the type of an extension is %s", typeOpenExtension)
		}
		delete(body, "@"+typeAnnotation)
	}
	inBody, named := body[extensionNameMember]
	delete(body, extensionNameMember)

	name := chi.URLParam(r, "extensionName")
	if mode == extensionCreate {
		name, _ = inBody.(string)
	} else if named && inBody != name {
		return "", errors.New("the extension name of the body is not the one of the path")
	}
	if !openextensions.ValidExtensionName(name) {
		return "", errors.New("invalid extension name")
	}
	return name, nil
}

func extensionNameParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := chi.URLParam(r, "extensionName")
	if !openextensions.ValidExtensionName(name) {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid extension name")
		return "", false
	}
	return name, true
}

// statForExtensions stats the item of the request, the answer holds all its
// arbitrary metadata. It renders the error itself.
func (g Graph) statForExtensions(w http.ResponseWriter, r *http.Request) (gateway.GatewayAPIClient, *provider.ResourceInfo, bool) {
	logger := g.logger.SubloggerWithRequestID(r.Context())

	_, itemID, err := GetDriveAndItemIDParam(r, &logger)
	if err != nil {
		errorcode.RenderError(w, r, err)
		return nil, nil, false
	}
	client, ok := g.GetGatewayClient(w, r)
	if !ok {
		return nil, nil, false
	}

	res, err := client.Stat(r.Context(), &provider.StatRequest{Ref: &provider.Reference{ResourceId: itemID}})
	switch {
	case err != nil:
		logger.Error().Err(err).Msg("error stating the item")
		errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not stat the item")
		return nil, nil, false
	case res.GetStatus().GetCode() == rpc.Code_CODE_NOT_FOUND, res.GetStatus().GetCode() == rpc.Code_CODE_PERMISSION_DENIED:
		errorcode.ItemNotFound.Render(w, r, http.StatusNotFound, "item not found")
		return nil, nil, false
	case res.GetStatus().GetCode() != rpc.Code_CODE_OK:
		logger.Error().Interface("status", res.GetStatus()).Msg("error stating the item")
		errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not stat the item")
		return nil, nil, false
	}
	return client, res.GetInfo(), true
}

// the same permission a tag needs
func mayWriteExtensions(info *provider.ResourceInfo) bool {
	pm := info.GetPermissionSet()
	return pm.GetInitiateFileUpload() || pm.GetCreateContainer()
}

func (g Graph) extensionWriteOK(w http.ResponseWriter, r *http.Request, status *rpc.Status, err error) bool {
	switch {
	case err != nil:
		g.logger.Error().Err(err).Msg("error writing the extension")
		errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not write the extension")
		return false
	case status.GetCode() == rpc.Code_CODE_OK:
		return true
	case status.GetCode() == rpc.Code_CODE_LOCKED:
		errorcode.ItemIsLocked.Render(w, r, http.StatusLocked, "the item is locked")
		return false
	case status.GetCode() == rpc.Code_CODE_PERMISSION_DENIED:
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "no permission to write the extensions of the item")
		return false
	}
	g.logger.Error().Interface("status", status).Msg("error writing the extension")
	errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not write the extension")
	return false
}

// extensionsOf reads the extensions from the arbitrary metadata of an item,
// by extension and property name. A value without a known type is skipped.
func extensionsOf(info *provider.ResourceInfo) map[string]map[string]openextensions.Value {
	out := map[string]map[string]openextensions.Value{}
	for key, stored := range info.GetArbitraryMetadata().GetMetadata() {
		extension, property, ok := openextensions.ParseKey(key)
		if !ok {
			continue
		}
		value, err := openextensions.Decode(stored)
		if err != nil {
			continue
		}
		if out[extension] == nil {
			out[extension] = map[string]openextensions.Value{}
		}
		out[extension][property] = value
	}
	return out
}

// setDriveItemExtensions fills the extensions relation of a driveItem, an empty
// list for an item without extensions
func setDriveItemExtensions(item *libregraph.DriveItem, info *provider.ResourceInfo) {
	extensions := extensionsOf(info)
	item.Extensions = make([]map[string]any, 0, len(extensions))
	for _, name := range slices.Sorted(mapKeys(extensions)) {
		item.Extensions = append(item.Extensions, extensionJSON(name, extensions[name]))
	}
}

// storedExtensionsJSON renders the extensions of a search hit, which carries
// them as "<extensionName>.<property>" to the stored value
func storedExtensionsJSON(stored map[string]string) []map[string]any {
	extensions := map[string]map[string]openextensions.Value{}
	for key, raw := range stored {
		at := strings.LastIndex(key, ".")
		if at < 0 {
			continue
		}
		value, err := openextensions.Decode(raw)
		if err != nil {
			continue
		}
		if extensions[key[:at]] == nil {
			extensions[key[:at]] = map[string]openextensions.Value{}
		}
		extensions[key[:at]][key[at+1:]] = value
	}

	out := make([]map[string]any, 0, len(extensions))
	for _, name := range slices.Sorted(mapKeys(extensions)) {
		out = append(out, extensionJSON(name, extensions[name]))
	}
	return out
}

// extensionJSON renders an extension: its name, the properties in their JSON
// type, and the annotations a client cannot infer from that type.
func extensionJSON(name string, properties map[string]openextensions.Value) map[string]any {
	out := map[string]any{extensionNameMember: name}
	for property, value := range properties {
		if value.IsList {
			items := make([]any, 0, len(value.List))
			for _, item := range value.List {
				switch value.Kind {
				case openextensions.String:
					items = append(items, item.Text)
				case openextensions.Number:
					items = append(items, item.Number)
				case openextensions.Boolean:
					items = append(items, item.Bool)
				case openextensions.DateTime:
					items = append(items, item.Time.Format("2006-01-02T15:04:05.999999999Z07:00"))
				}
			}
			out[property] = items
			if value.Kind == openextensions.DateTime {
				out[property+"@"+typeAnnotation] = collectionOf(typeDateTime)
			}
			if value.Searchable {
				out[property+"@"+searchableAnnotation] = true
			}
			continue
		}
		switch value.Kind {
		case openextensions.String:
			out[property] = value.Text
			if value.Searchable {
				out[property+"@"+searchableAnnotation] = true
			}
		case openextensions.Number:
			out[property] = value.Number
		case openextensions.Boolean:
			out[property] = value.Bool
		case openextensions.DateTime:
			out[property] = value.Time.Format("2006-01-02T15:04:05.999999999Z07:00")
			out[property+"@"+typeAnnotation] = typeDateTime
		case openextensions.Geo:
			position := map[string]any{"latitude": value.Lat, "longitude": value.Lon}
			if value.Alt != nil {
				position["altitude"] = *value.Alt
			}
			out[property] = position
			out[property+"@"+typeAnnotation] = typeGeo
		}
	}
	return out
}

// extensionUpdateOf reads the body of an upsert: the properties to write with
// their type, and the ones to remove.
func extensionUpdateOf(body map[string]any) (set map[string]openextensions.Value, remove []string, err error) {
	set = map[string]openextensions.Value{}
	annotations := map[string]map[string]any{}
	for member, raw := range body {
		property, annotation, annotated := strings.Cut(member, "@")
		if !annotated {
			continue
		}
		if annotation != typeAnnotation && annotation != searchableAnnotation {
			return nil, nil, fmt.Errorf("unknown annotation %q", member)
		}
		if _, written := body[property]; !written {
			return nil, nil, fmt.Errorf("%q annotates a property the body does not write", member)
		}
		if annotations[property] == nil {
			annotations[property] = map[string]any{}
		}
		annotations[property][annotation] = raw
	}

	for member, raw := range body {
		if strings.Contains(member, "@") {
			continue
		}
		if !openextensions.ValidPropertyName(member) {
			return nil, nil, fmt.Errorf("invalid property name %q", member)
		}
		if raw == nil {
			remove = append(remove, member)
			continue
		}
		value, err := extensionValueOf(member, raw, annotations[member])
		if err != nil {
			return nil, nil, err
		}
		set[member] = value
	}
	return set, remove, nil
}

func extensionValueOf(property string, raw any, annotations map[string]any) (openextensions.Value, error) {
	declared := ""
	if t, ok := annotations[typeAnnotation]; ok {
		s, isString := t.(string)
		if !isString {
			return openextensions.Value{}, fmt.Errorf("the type of %q is no string", property)
		}
		declared = s
	}
	searchable := false
	if s, ok := annotations[searchableAnnotation]; ok {
		b, isBool := s.(bool)
		if !isBool {
			return openextensions.Value{}, fmt.Errorf("the searchable mark of %q is no boolean", property)
		}
		searchable = b
	}
	mismatch := func() (openextensions.Value, error) {
		return openextensions.Value{}, fmt.Errorf("the value of %q does not match its type %s", property, declared)
	}

	if items, isList := raw.([]any); isList {
		list, err := extensionListOf(property, items, declared)
		if err != nil {
			return openextensions.Value{}, err
		}
		if searchable && list.Kind != openextensions.String {
			return openextensions.Value{}, fmt.Errorf("only strings can be searchable, %q holds none", property)
		}
		list.Searchable = searchable
		return list, nil
	}

	if position, isObject := raw.(map[string]any); isObject {
		if declared != typeGeo {
			return openextensions.Value{}, fmt.Errorf("the object %q is no position annotated as %s", property, typeGeo)
		}
		if searchable {
			return openextensions.Value{}, fmt.Errorf("only a string can be searchable, %q is none", property)
		}
		return extensionGeoOf(property, position)
	}

	var value openextensions.Value
	switch v := raw.(type) {
	case string:
		switch declared {
		case "", typeString:
			value = openextensions.Value{Kind: openextensions.String, Text: v, Searchable: searchable}
		case typeDateTime:
			parsed, err := openextensions.ParseDateTime(v)
			if err != nil {
				return mismatch()
			}
			value = parsed
		default:
			return mismatch()
		}
	case json.Number:
		switch declared {
		case "", typeDouble:
		case typeInt64:
			if _, err := v.Int64(); err != nil {
				return mismatch()
			}
		default:
			return mismatch()
		}
		parsed, err := openextensions.ParseNumber(v.String())
		if err != nil {
			return mismatch()
		}
		value = parsed
	case bool:
		if declared != "" && declared != typeBoolean {
			return mismatch()
		}
		value = openextensions.Value{Kind: openextensions.Boolean, Bool: v}
	default:
		return openextensions.Value{}, fmt.Errorf("the value of %q is neither a string, a number, a boolean nor a list of one of them", property)
	}

	if searchable && value.Kind != openextensions.String {
		return openextensions.Value{}, fmt.Errorf("only a string can be searchable, %q is none", property)
	}
	return value, nil
}

// extensionGeoOf reads a geoCoordinates object: latitude and longitude, and an
// altitude if there is one.
func extensionGeoOf(property string, position map[string]any) (openextensions.Value, error) {
	read := func(member string) (float64, bool, error) {
		raw, ok := position[member]
		if !ok {
			return 0, false, nil
		}
		n, isNumber := raw.(json.Number)
		if !isNumber {
			return 0, false, fmt.Errorf("the %s of %q is no number", member, property)
		}
		f, err := n.Float64()
		if err != nil {
			return 0, false, fmt.Errorf("the %s of %q is no number", member, property)
		}
		return f, true, nil
	}
	for member := range position {
		if member != "latitude" && member != "longitude" && member != "altitude" {
			return openextensions.Value{}, fmt.Errorf("a position has no %s, see %q", member, property)
		}
	}

	lat, hasLat, err := read("latitude")
	if err != nil {
		return openextensions.Value{}, err
	}
	lon, hasLon, err := read("longitude")
	if err != nil {
		return openextensions.Value{}, err
	}
	if !hasLat || !hasLon {
		return openextensions.Value{}, fmt.Errorf("the position %q needs a latitude and a longitude", property)
	}
	var altitude *float64
	alt, hasAlt, err := read("altitude")
	if err != nil {
		return openextensions.Value{}, err
	}
	if hasAlt {
		altitude = &alt
	}

	value, err := openextensions.NewGeo(lat, lon, altitude)
	if err != nil {
		return openextensions.Value{}, fmt.Errorf("the position %q is out of range", property)
	}
	return value, nil
}

// extensionListOf reads a JSON array as a list of one kind. Without an
// annotation the values say which, an empty list is one of strings.
func extensionListOf(property string, items []any, declared string) (openextensions.Value, error) {
	itemType := ""
	if declared != "" {
		inner, ok := strings.CutPrefix(declared, "#Collection(")
		inner, closed := strings.CutSuffix(inner, ")")
		if !ok || !closed {
			return openextensions.Value{}, fmt.Errorf("the value of %q does not match its type %s", property, declared)
		}
		itemType = "#" + inner
	}

	list := openextensions.Value{IsList: true, List: []openextensions.Value{}}
	for i, raw := range items {
		if _, nested := raw.([]any); nested || raw == nil {
			return openextensions.Value{}, fmt.Errorf("the list %q holds something that is neither a string, a number nor a boolean", property)
		}
		item, err := extensionValueOf(property, raw, map[string]any{typeAnnotation: itemType})
		if itemType == "" {
			item, err = extensionValueOf(property, raw, nil)
		}
		if err != nil {
			return openextensions.Value{}, err
		}
		if i > 0 && item.Kind != list.Kind {
			return openextensions.Value{}, fmt.Errorf("the list %q holds values of more than one type", property)
		}
		list.Kind = item.Kind
		list.List = append(list.List, item)
	}
	if len(items) == 0 {
		list.Kind = openextensions.String
		switch itemType {
		case "", typeString:
		case typeInt64, typeDouble:
			list.Kind = openextensions.Number
		case typeBoolean:
			list.Kind = openextensions.Boolean
		case typeDateTime:
			list.Kind = openextensions.DateTime
		default:
			return openextensions.Value{}, fmt.Errorf("the value of %q does not match its type %s", property, declared)
		}
	}
	return list, nil
}

func mapKeys[V any](m map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
