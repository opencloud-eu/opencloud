package svc

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	gateway "github.com/cs3org/go-cs3apis/cs3/gateway/v1beta1"
	rpc "github.com/cs3org/go-cs3apis/cs3/rpc/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	libregraph "github.com/opencloud-eu/libre-graph-api-go"
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"

	"github.com/opencloud-eu/opencloud/services/graph/pkg/errorcode"
)

// ListSchemaExtensions lists the schema extensions of the configuration.
func (g Graph) ListSchemaExtensions(w http.ResponseWriter, r *http.Request) {
	definitions := g.schemaExtensions.Definitions()
	value := make([]libregraph.SchemaExtension, 0, len(definitions))
	for _, definition := range definitions {
		value = append(value, schemaExtensionJSON(definition))
	}

	render.Status(r, http.StatusOK)
	render.JSON(w, r, &ListResponse{Value: value})
}

// GetSchemaExtension returns one schema extension of the configuration.
func (g Graph) GetSchemaExtension(w http.ResponseWriter, r *http.Request) {
	id, err := url.PathUnescape(chi.URLParam(r, "schemaExtensionID"))
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid schema extension id")
		return
	}
	definition, ok := g.schemaExtensions.Definition(id)
	if !ok {
		errorcode.ItemNotFound.Render(w, r, http.StatusNotFound, "no schema extension "+id)
		return
	}

	render.Status(r, http.StatusOK)
	render.JSON(w, r, schemaExtensionJSON(definition))
}

func schemaExtensionJSON(definition schemaextensions.Definition) libregraph.SchemaExtension {
	out := libregraph.SchemaExtension{
		Id:          libregraph.PtrString(definition.ID),
		TargetTypes: definition.TargetTypes,
		Status:      libregraph.PtrString(definition.Status),
		Properties:  make([]libregraph.ExtensionSchemaProperty, 0, len(definition.Properties)),
	}
	if definition.Description != "" {
		out.Description = libregraph.PtrString(definition.Description)
	}
	for _, p := range definition.Properties {
		property := libregraph.ExtensionSchemaProperty{
			Name: libregraph.PtrString(p.Name),
			Type: libregraph.PtrString(p.Type),
		}
		if p.FullText {
			property.LibreGraphFullText = libregraph.PtrBool(true)
		}
		if p.Deprecated {
			property.LibreGraphDeprecated = libregraph.PtrBool(true)
		}
		out.Properties = append(out.Properties, property)
	}
	return out
}

// UpdateDriveItem writes the schema extension data of a driveItem. The items of
// the share jail have none, their update goes to shareJail.
func (g Graph) UpdateDriveItem(shareJail http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		logger := g.logger.SubloggerWithRequestID(r.Context())
		driveID, _, err := GetDriveAndItemIDParam(r, &logger)
		if err == nil && IsShareJail(driveID) {
			shareJail(w, r)
			return
		}
		g.updateDriveItemExtensions(w, r)
	}
}

func (g Graph) updateDriveItemExtensions(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	// a number stays the literal the client wrote
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil || dec.More() {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, "invalid body schema definition")
		return
	}
	update, err := extensionUpdateOf(g.schemaExtensions, body)
	if err != nil {
		errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
		return
	}

	client, info, ok := g.statForExtensions(w, r)
	if !ok {
		return
	}
	if !mayWriteExtensions(info) {
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "no permission to write the schema extensions of the item")
		return
	}

	stored := info.GetArbitraryMetadata().GetMetadata()
	set := map[string]string{}
	var unset []string
	for id, properties := range update {
		if properties == nil {
			// every key below the extension goes, the ones no definition reads too
			prefix, err := schemaextensions.Prefix(id)
			if err != nil {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
				return
			}
			for key := range stored {
				if strings.HasPrefix(key, prefix) {
					unset = append(unset, key)
				}
			}
			continue
		}
		for name, value := range properties {
			key, err := schemaextensions.Key(id, name)
			if err != nil {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
				return
			}
			if value == nil {
				if _, exists := stored[key]; exists {
					unset = append(unset, key)
				}
				continue
			}
			encoded, err := schemaextensions.Encode(*value)
			if err != nil {
				errorcode.InvalidRequest.Render(w, r, http.StatusBadRequest, err.Error())
				return
			}
			set[key] = encoded
		}
	}

	ref := &provider.Reference{ResourceId: info.GetId()}
	if len(set) > 0 {
		resp, err := client.SetArbitraryMetadata(r.Context(), &provider.SetArbitraryMetadataRequest{
			Ref:               ref,
			ArbitraryMetadata: &provider.ArbitraryMetadata{Metadata: set},
		})
		if !g.extensionWriteOK(w, r, resp.GetStatus(), err) {
			return
		}
	}
	if len(unset) > 0 {
		slices.Sort(unset)
		resp, err := client.UnsetArbitraryMetadata(r.Context(), &provider.UnsetArbitraryMetadataRequest{
			Ref:                   ref,
			ArbitraryMetadataKeys: unset,
		})
		if !g.extensionWriteOK(w, r, resp.GetStatus(), err) {
			return
		}
	}

	after := maps.Clone(stored)
	if after == nil {
		after = map[string]string{}
	}
	maps.Copy(after, set)
	for _, key := range unset {
		delete(after, key)
	}

	item, err := cs3ResourceToDriveItem(g.logger, g.publicBaseURL, info)
	if err != nil {
		errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not render the item")
		return
	}
	item.AdditionalProperties = g.extensionsJSON(after, slices.Collect(maps.Keys(update)))

	render.Status(r, http.StatusOK)
	render.JSON(w, r, item)
}

// extensionUpdateOf reads the body of an update: by schema extension the
// properties to write, nil for the ones to remove. A schema extension to
// remove as a whole has no properties.
func extensionUpdateOf(schema *schemaextensions.Schema, body map[string]any) (map[string]map[string]*schemaextensions.Value, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("the body names no schema extension")
	}
	update := map[string]map[string]*schemaextensions.Value{}
	for id, raw := range body {
		definition, defined := schema.Definition(id)
		if !defined {
			return nil, fmt.Errorf("%q is no schema extension, and no other property of the item can be updated", id)
		}
		if raw == nil {
			update[id] = nil
			continue
		}
		members, isObject := raw.(map[string]any)
		if !isObject {
			return nil, fmt.Errorf("the schema extension %q is neither an object nor null", id)
		}
		if len(members) == 0 {
			return nil, fmt.Errorf("the schema extension %q names no property", id)
		}
		update[id] = map[string]*schemaextensions.Value{}
		for name, member := range members {
			p, defined := definition.Property(name)
			if !defined {
				return nil, fmt.Errorf("the schema extension %q has no property %q", id, name)
			}
			if member == nil {
				update[id][name] = nil
				continue
			}
			value, err := extensionValueOf(p, member)
			if err != nil {
				return nil, fmt.Errorf("%s.%s: %w", id, name, err)
			}
			if err := p.Check(value); err != nil {
				return nil, fmt.Errorf("%s.%s: the value is no %s", id, name, p.Type)
			}
			update[id][name] = &value
		}
	}
	return update, nil
}

// extensionValueOf reads a JSON value as the type of its property.
func extensionValueOf(p schemaextensions.Property, raw any) (schemaextensions.Value, error) {
	mismatch := fmt.Errorf("the value is no %s", p.Type)
	if !p.IsList() {
		return extensionScalarOf(p.Kind(), raw, mismatch)
	}

	items, isList := raw.([]any)
	if !isList {
		return schemaextensions.Value{}, mismatch
	}
	list := schemaextensions.Value{Kind: p.Kind(), IsList: true, List: make([]schemaextensions.Value, 0, len(items))}
	for _, item := range items {
		value, err := extensionScalarOf(p.Kind(), item, mismatch)
		if err != nil {
			return schemaextensions.Value{}, err
		}
		list.List = append(list.List, value)
	}
	return list, nil
}

func extensionScalarOf(kind schemaextensions.Kind, raw any, mismatch error) (schemaextensions.Value, error) {
	var (
		value schemaextensions.Value
		err   = mismatch
	)
	switch v := raw.(type) {
	case string:
		switch kind {
		case schemaextensions.String:
			return schemaextensions.Value{Kind: schemaextensions.String, Text: v}, nil
		case schemaextensions.DateTime:
			value, err = schemaextensions.ParseDateTime(v)
		}
	case json.Number:
		if kind == schemaextensions.Number {
			value, err = schemaextensions.ParseNumber(v.String())
		}
	case bool:
		if kind == schemaextensions.Boolean {
			return schemaextensions.Value{Kind: schemaextensions.Boolean, Bool: v}, nil
		}
	case map[string]any:
		if kind == schemaextensions.Geo {
			value, err = extensionGeoOf(v)
		}
	}
	if err != nil {
		return schemaextensions.Value{}, mismatch
	}
	return value, nil
}

// extensionGeoOf reads a geoCoordinates object: latitude and longitude, and an
// altitude if there is one.
func extensionGeoOf(position map[string]any) (schemaextensions.Value, error) {
	read := func(member string) (*float64, error) {
		raw, ok := position[member]
		if !ok {
			return nil, nil
		}
		n, isNumber := raw.(json.Number)
		if !isNumber {
			return nil, schemaextensions.ErrValue
		}
		f, err := n.Float64()
		if err != nil {
			return nil, schemaextensions.ErrValue
		}
		return &f, nil
	}
	for member := range position {
		if member != "latitude" && member != "longitude" && member != "altitude" {
			return schemaextensions.Value{}, schemaextensions.ErrValue
		}
	}

	lat, err := read("latitude")
	if err != nil {
		return schemaextensions.Value{}, err
	}
	lon, err := read("longitude")
	if err != nil {
		return schemaextensions.Value{}, err
	}
	alt, err := read("altitude")
	if err != nil {
		return schemaextensions.Value{}, err
	}
	if lat == nil || lon == nil {
		return schemaextensions.Value{}, schemaextensions.ErrValue
	}
	return schemaextensions.NewGeo(*lat, *lon, alt)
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
		g.logger.Error().Err(err).Msg("error writing the schema extension")
		errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not write the schema extension")
		return false
	case status.GetCode() == rpc.Code_CODE_OK:
		return true
	case status.GetCode() == rpc.Code_CODE_LOCKED:
		errorcode.ItemIsLocked.Render(w, r, http.StatusLocked, "the item is locked")
		return false
	case status.GetCode() == rpc.Code_CODE_PERMISSION_DENIED:
		errorcode.AccessDenied.Render(w, r, http.StatusForbidden, "no permission to write the schema extensions of the item")
		return false
	}
	g.logger.Error().Interface("status", status).Msg("error writing the schema extension")
	errorcode.GeneralException.Render(w, r, http.StatusInternalServerError, "could not write the schema extension")
	return false
}

// selectedExtensions are the schema extensions a request asks for via $select
func (g Graph) selectedExtensions(r *http.Request) []string {
	var names []string
	for _, values := range r.URL.Query()["$select"] {
		names = append(names, strings.Split(values, ",")...)
	}
	return g.definedExtensions(names)
}

// definedExtensions keeps the names that are the id of a schema extension
func (g Graph) definedExtensions(names []string) []string {
	var ids []string
	for _, id := range names {
		if _, defined := g.schemaExtensions.Definition(id); defined && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// setDriveItemExtensions adds the data of the selected schema extensions to a
// driveItem, read from the arbitrary metadata of the item
func (g Graph) setDriveItemExtensions(item *libregraph.DriveItem, info *provider.ResourceInfo, ids []string) {
	if len(ids) == 0 {
		return
	}
	item.AdditionalProperties = g.extensionsJSON(info.GetArbitraryMetadata().GetMetadata(), ids)
}

// extensionsJSON renders the stored values of the given schema extensions,
// each as an object of its properties. A schema extension without a value on
// the item is left out, and so is a value its definition does not read.
func (g Graph) extensionsJSON(stored map[string]string, ids []string) map[string]any {
	out := map[string]any{}
	for key, raw := range stored {
		id, name, ok := schemaextensions.ParseKey(key)
		if !ok || !slices.Contains(ids, id) {
			continue
		}
		g.addExtensionJSON(out, id, name, raw)
	}
	return out
}

// hitExtensionsJSON renders the schema extensions of a search hit, which
// carries them as "<id>.<property>" to the stored value
func (g Graph) hitExtensionsJSON(stored map[string]string, ids []string) map[string]any {
	out := map[string]any{}
	for key, raw := range stored {
		id, name, ok := strings.Cut(key, ".")
		if !ok || !slices.Contains(ids, id) {
			continue
		}
		g.addExtensionJSON(out, id, name, raw)
	}
	return out
}

func (g Graph) addExtensionJSON(out map[string]any, id, name, stored string) {
	value, ok := g.schemaExtensions.Read(id, name, stored)
	if !ok {
		return
	}
	properties, _ := out[id].(map[string]any)
	if properties == nil {
		properties = map[string]any{}
		out[id] = properties
	}
	properties[name] = extensionValueJSON(value)
}

// extensionValueJSON renders a value in the JSON form of its type
func extensionValueJSON(value schemaextensions.Value) any {
	if value.IsList {
		items := make([]any, 0, len(value.List))
		for _, item := range value.List {
			item.Kind = value.Kind
			items = append(items, extensionValueJSON(item))
		}
		return items
	}
	switch value.Kind {
	case schemaextensions.Number:
		return value.Number
	case schemaextensions.Boolean:
		return value.Bool
	case schemaextensions.DateTime:
		return value.Time.Format("2006-01-02T15:04:05.999999999Z07:00")
	case schemaextensions.Geo:
		position := map[string]any{"latitude": value.Lat, "longitude": value.Lon}
		if value.Alt != nil {
			position["altitude"] = *value.Alt
		}
		return position
	}
	return value.Text
}
