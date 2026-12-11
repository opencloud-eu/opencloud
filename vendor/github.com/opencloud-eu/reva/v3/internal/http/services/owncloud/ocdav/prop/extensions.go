// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"encoding/xml"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
)

var schemaExtensions atomic.Pointer[schemaextensions.Schema]

// SetSchemaExtensions gives the handlers the schema extension definitions of
// the instance. The service sets them once when it starts, the functions that
// build a response have no configuration to read them from.
func SetSchemaExtensions(schema *schemaextensions.Schema) {
	schemaExtensions.Store(schema)
}

// IsExtension reports whether a property lives in the namespace of the schema
// extensions, where the definition gives a value its type.
func IsExtension(space string) bool {
	return strings.HasPrefix(space, schemaextensions.Namespace)
}

// ExtensionOf finds the definition of a property in the namespace of the
// schema extensions.
func ExtensionOf(name xml.Name) (schemaextensions.Property, error) {
	id, local, ok := schemaextensions.ParseKey(name.Space + "/" + name.Local)
	if !ok {
		return schemaextensions.Property{}, fmt.Errorf("%w: %s %s", schemaextensions.ErrName, name.Space, name.Local)
	}
	return schemaExtensions.Load().Property(id, local)
}

// ExtensionValue reads the value of an extension property from a PROPPATCH,
// see schemaextensions.FromXML.
func ExtensionValue(p PropertyXML) (schemaextensions.Value, error) {
	property, err := ExtensionOf(p.XMLName)
	if err != nil {
		return schemaextensions.Value{}, err
	}
	return schemaextensions.FromXML(property, p.InnerXML, p.Attrs)
}

// ExtensionProperty renders an extension property for a response, see
// schemaextensions.ToXML.
func ExtensionProperty(space, local string, v schemaextensions.Value) PropertyXML {
	inner, attrs := schemaextensions.ToXML(v)
	return PropertyXML{XMLName: xml.Name{Space: space, Local: local}, InnerXML: inner, Attrs: attrs}
}

// StoredExtension renders a stored extension property for a response. ok is
// false for a property that is not defined and for a value of another type
// than its definition gives.
func StoredExtension(space, local, stored string) (PropertyXML, bool) {
	id, name, ok := schemaextensions.ParseKey(space + "/" + local)
	if !ok {
		return PropertyXML{}, false
	}
	value, ok := schemaExtensions.Load().Read(id, name, stored)
	if !ok {
		return PropertyXML{}, false
	}
	return ExtensionProperty(space, local, value), true
}
