package httpsign

import (
	"fmt"
	"strings"
)

// StructuredFieldKind is the RFC 8941 type used when canonicalizing a ;sf component
// (RFC 9421 §2.1.1). The kind is application knowledge and is not sent on the wire.
type StructuredFieldKind uint8

const (
	// SFDictionary is an RFC 8941 Dictionary.
	SFDictionary StructuredFieldKind = iota + 1
	// SFList is an RFC 8941 List.
	SFList
	// SFItem is an RFC 8941 Item.
	SFItem
)

type sfKey struct {
	name string
	req  bool
	tr   bool
}

// StructuredFieldTypes maps covered ;sf components to Dictionary, List, or Item.
// Coverage (which components appear in Signature-Input / are required) stays on Fields;
// this map only supplies the out-of-band type for canonicalization. Use the same map
// on signer and verifier. Lookups key on (header name, req, tr) and fail closed if missing;
// use AddDictionaryExt / AddListExt / AddItemExt when the component has ;req or ;tr.
type StructuredFieldTypes struct {
	m map[sfKey]StructuredFieldKind
}

// NewStructuredFieldTypes returns an empty type map.
func NewStructuredFieldTypes() *StructuredFieldTypes {
	return &StructuredFieldTypes{m: make(map[sfKey]StructuredFieldKind)}
}

// AddDictionary records hdr as a Dictionary (;sf). hdr is lowercased.
func (t *StructuredFieldTypes) AddDictionary(hdr string) *StructuredFieldTypes {
	return t.AddDictionaryExt(hdr, false, false)
}

// AddDictionaryExt is like AddDictionary with associated-request and trailer flags.
func (t *StructuredFieldTypes) AddDictionaryExt(hdr string, associatedRequest, trailer bool) *StructuredFieldTypes {
	return t.set(hdr, associatedRequest, trailer, SFDictionary)
}

// AddList records hdr as a List (;sf). hdr is lowercased.
func (t *StructuredFieldTypes) AddList(hdr string) *StructuredFieldTypes {
	return t.AddListExt(hdr, false, false)
}

// AddListExt is like AddList with associated-request and trailer flags.
func (t *StructuredFieldTypes) AddListExt(hdr string, associatedRequest, trailer bool) *StructuredFieldTypes {
	return t.set(hdr, associatedRequest, trailer, SFList)
}

// AddItem records hdr as an Item (;sf). hdr is lowercased.
func (t *StructuredFieldTypes) AddItem(hdr string) *StructuredFieldTypes {
	return t.AddItemExt(hdr, false, false)
}

// AddItemExt is like AddItem with associated-request and trailer flags.
func (t *StructuredFieldTypes) AddItemExt(hdr string, associatedRequest, trailer bool) *StructuredFieldTypes {
	return t.set(hdr, associatedRequest, trailer, SFItem)
}

func (t *StructuredFieldTypes) set(hdr string, associatedRequest, trailer bool, kind StructuredFieldKind) *StructuredFieldTypes {
	if t.m == nil {
		t.m = make(map[sfKey]StructuredFieldKind)
	}
	t.m[sfKey{name: strings.ToLower(hdr), req: associatedRequest, tr: trailer}] = kind
	return t
}

func (t *StructuredFieldTypes) kindFor(f field) (StructuredFieldKind, error) {
	if t == nil || t.m == nil {
		return 0, fmt.Errorf("missing structured field type for component %s: call SetStructuredFieldTypes", f.String())
	}
	ok, name := f.headerName()
	if !ok {
		return 0, fmt.Errorf("structured field type lookup requires a header component, got %s", f.String())
	}
	req, err := f.associatedRequest()
	if err != nil {
		return 0, err
	}
	tr, err := f.trailer()
	if err != nil {
		return 0, err
	}
	kind, found := t.m[sfKey{name: name, req: req, tr: tr}]
	if !found {
		return 0, fmt.Errorf("missing structured field type for component %s", f.String())
	}
	return kind, nil
}
