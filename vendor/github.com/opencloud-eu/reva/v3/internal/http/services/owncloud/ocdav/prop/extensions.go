// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package prop

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/opencloud-eu/reva/v3/pkg/openextensions"
)

// IsExtension reports whether a property lives in the namespace of the open
// extensions, where a value carries a type.
func IsExtension(space string) bool {
	return strings.HasPrefix(space, openextensions.Namespace)
}

// ExtensionValue reads the value of an extension property from a PROPPATCH,
// see openextensions.FromXML.
func ExtensionValue(p PropertyXML) (openextensions.Value, error) {
	if _, _, ok := openextensions.ParseKey(p.XMLName.Space + "/" + p.XMLName.Local); !ok {
		return openextensions.Value{}, fmt.Errorf("%w: %s %s", openextensions.ErrName, p.XMLName.Space, p.XMLName.Local)
	}
	return openextensions.FromXML(p.InnerXML, p.Attrs)
}

// ExtensionProperty renders an extension property for a response, see
// openextensions.ToXML.
func ExtensionProperty(space, local string, v openextensions.Value) PropertyXML {
	inner, attrs := openextensions.ToXML(v)
	return PropertyXML{XMLName: xml.Name{Space: space, Local: local}, InnerXML: inner, Attrs: attrs}
}
