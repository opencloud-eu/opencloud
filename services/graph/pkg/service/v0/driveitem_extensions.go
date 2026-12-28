package svc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/opencloud/reva/pkg/typedmetadata"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

const (
	extensionNameMember = "extensionName"
	typeAnnotation      = "odata.type"

	// the arbitrary metadata key of a property is this namespace + extension name + "/" + property name,
	// which makes the namespace + extension name its WebDAV namespace
	extensionNamespace = "http://opencloud.eu/ns/extensions/"

	typeOpenExtension = "microsoft.graph.openTypeExtension"
)

var (
	extensionNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*(\.[A-Za-z][A-Za-z0-9-]*)+$`)
	propertyNamePattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)
)

// extensionValue is a property as the storage keeps it
type extensionValue struct {
	raw      string
	typeName string
}

func extensionKey(extension, property string) string {
	return extensionNamespace + extension + "/" + property
}

func parseExtensionKey(key string) (extension, property string, ok bool) {
	rest, found := strings.CutPrefix(key, extensionNamespace)
	if !found {
		return "", "", false
	}
	extension, property, found = strings.Cut(rest, "/")
	return extension, property, found && extensionNamePattern.MatchString(extension) && propertyNamePattern.MatchString(property)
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
		types := map[string]string{}
		for property, value := range set {
			key := extensionKey(name, property)
			metadata[key] = value.raw
			if value.typeName != "" {
				types[key] = value.typeName
			}
		}
		resp, err := client.SetArbitraryMetadata(r.Context(), &provider.SetArbitraryMetadataRequest{
			Opaque:            typedmetadata.AppendTypesToOpaque(nil, types),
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
		stale = append(stale, extensionKey(name, property))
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

	after := map[string]extensionValue{}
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

	prefix := extensionKey(name, "")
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
	if !extensionNamePattern.MatchString(name) {
		return "", errors.New("invalid extension name")
	}
	return name, nil
}

func extensionNameParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := chi.URLParam(r, "extensionName")
	if !extensionNamePattern.MatchString(name) {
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

// extensionsOf reads the extensions from the arbitrary metadata of an item, by extension and property name
func extensionsOf(info *provider.ResourceInfo) map[string]map[string]extensionValue {
	types := typedmetadata.TypesFromOpaque(info.GetOpaque())
	out := map[string]map[string]extensionValue{}
	for key, stored := range info.GetArbitraryMetadata().GetMetadata() {
		extension, property, ok := parseExtensionKey(key)
		if !ok {
			continue
		}
		if out[extension] == nil {
			out[extension] = map[string]extensionValue{}
		}
		out[extension][property] = extensionValue{raw: stored, typeName: types[key]}
	}
	return out
}

// setDriveItemExtensions fills the extensions relation of a driveItem, an empty list for an item without extensions
func setDriveItemExtensions(item *libregraph.DriveItem, info *provider.ResourceInfo) {
	extensions := extensionsOf(info)
	item.Extensions = make([]map[string]any, 0, len(extensions))
	for _, name := range slices.Sorted(mapKeys(extensions)) {
		item.Extensions = append(item.Extensions, extensionJSON(name, extensions[name]))
	}
}

// extensionJSON renders an extension: its name and the properties in their JSON type
func extensionJSON(name string, properties map[string]extensionValue) map[string]any {
	out := map[string]any{extensionNameMember: name}
	for property, value := range properties {
		out[property] = value.json()
	}
	return out
}

// json is the value in its JSON type. A value that does not fit its type is the string it is stored as.
func (v extensionValue) json() any {
	if !typedmetadata.Valid(v.typeName, v.raw) {
		return v.raw
	}
	if _, isList := typedmetadata.ItemType(v.typeName); isList {
		return json.RawMessage(v.raw)
	}
	switch v.typeName {
	case typedmetadata.Boolean:
		return v.raw == "true"
	case typedmetadata.Double:
		return json.Number(v.raw)
	}
	return v.raw
}

// extensionUpdateOf reads the body of a write: the properties to store with their type, and the ones to remove.
func extensionUpdateOf(body map[string]any) (set map[string]extensionValue, remove []string, err error) {
	set = map[string]extensionValue{}
	for member, raw := range body {
		if !propertyNamePattern.MatchString(member) {
			return nil, nil, fmt.Errorf("invalid property name %q", member)
		}
		if raw == nil {
			remove = append(remove, member)
			continue
		}
		value, err := extensionValueOf(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("%q: %w", member, err)
		}
		set[member] = value
	}
	return set, remove, nil
}

// extensionValueOf reads a JSON value as the type its JSON type stands for: a string, a boolean,
// a number, or a list of one of them. An empty list is one of strings.
func extensionValueOf(raw any) (extensionValue, error) {
	items, isList := raw.([]any)
	if !isList {
		name, text, err := scalarOf(raw)
		return extensionValue{raw: text, typeName: typedmetadata.Normalize(name)}, err
	}
	itemType := typedmetadata.String
	texts := make([]string, 0, len(items))
	for i, item := range items {
		name, text, err := scalarOf(item)
		if err != nil {
			return extensionValue{}, err
		}
		if i > 0 && name != itemType {
			return extensionValue{}, errors.New("a list holds values of one type")
		}
		itemType = name
		texts = append(texts, text)
	}
	stored, name, ok := typedmetadata.EncodeList(itemType, texts)
	if !ok {
		return extensionValue{}, errors.New("the list holds a value that is no " + itemType)
	}
	return extensionValue{raw: stored, typeName: name}, nil
}

func scalarOf(raw any) (name, text string, err error) {
	switch v := raw.(type) {
	case string:
		return typedmetadata.String, v, nil
	case bool:
		return typedmetadata.Boolean, strconv.FormatBool(v), nil
	case json.Number:
		stored, ok := typedmetadata.Canonical(typedmetadata.Double, v.String())
		if !ok {
			return "", "", fmt.Errorf("%s is no number that can be stored", v)
		}
		return typedmetadata.Double, stored, nil
	}
	return "", "", errors.New("the value is neither a string, a number, a boolean nor a list of them")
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
