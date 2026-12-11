// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package schemaextensions

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// TargetDriveItem is the only resource type a definition can target.
const TargetDriveItem = "driveItem"

const (
	StatusAvailable  = "Available"
	StatusDeprecated = "Deprecated"
)

// maxInteger is the largest whole number the search index compares exactly
const maxInteger = 1 << 53

var (
	// ErrSchema is returned for a definition outside the rules
	ErrSchema = errors.New("invalid schema extension")
	// ErrUndefined is returned for an extension or a property that no
	// definition holds
	ErrUndefined = errors.New("undefined")
)

type scalarType struct {
	kind    Kind
	integer bool
}

var scalarTypes = map[string]scalarType{
	"String":         {kind: String},
	"Integer":        {kind: Number, integer: true},
	"Double":         {kind: Number},
	"Boolean":        {kind: Boolean},
	"DateTime":       {kind: DateTime},
	"GeoCoordinates": {kind: Geo},
}

// Property is one typed property of a schema extension.
type Property struct {
	Name string `json:"name" yaml:"name"`
	// Type is String, Integer, Double, Boolean, DateTime or GeoCoordinates. A
	// list is a Collection of one of the first five, as in Collection(String).
	Type string `json:"type" yaml:"type"`
	// FullText puts a string, or the strings of a list, among the values that
	// a search without a property finds.
	FullText bool `json:"fullText,omitempty" yaml:"fullText"`
	// Deprecated marks a property that should no longer be used. Its name and
	// its type stay taken.
	Deprecated bool `json:"deprecated,omitempty" yaml:"deprecated"`
}

func (p Property) resolve() (t scalarType, list, ok bool) {
	name := p.Type
	if inner, found := strings.CutPrefix(name, "Collection("); found {
		name, list = strings.TrimSuffix(inner, ")"), true
		if name+")" != inner {
			return scalarType{}, false, false
		}
	}
	t, ok = scalarTypes[name]
	if list && t.kind == Geo {
		return scalarType{}, false, false
	}
	return t, list, ok
}

// Kind is the kind of the value, or of the values of a list.
func (p Property) Kind() Kind {
	t, _, _ := p.resolve()
	return t.kind
}

// IsList reports whether the property holds a list.
func (p Property) IsList() bool {
	_, list, _ := p.resolve()
	return list
}

// Check reports with ErrValue why a value does not have the type of the property.
func (p Property) Check(v Value) error {
	t, list, ok := p.resolve()
	if !ok {
		return fmt.Errorf("%w: property %q has the unknown type %q", ErrSchema, p.Name, p.Type)
	}
	if v.Kind != t.kind || v.IsList != list {
		return fmt.Errorf("%w: property %q takes a value of type %s", ErrValue, p.Name, p.Type)
	}
	if !t.integer {
		return nil
	}
	numbers := []Value{v}
	if list {
		numbers = v.List
	}
	for _, number := range numbers {
		n, err := strconv.ParseInt(number.Number.String(), 10, 64)
		if err != nil || n > maxInteger || n < -maxInteger {
			return fmt.Errorf("%w: property %q takes a whole number between -2^53 and 2^53, not %s", ErrValue, p.Name, number.Number)
		}
	}
	return nil
}

// Definition is a schema extension: typed properties under one id.
type Definition struct {
	ID          string     `json:"id" yaml:"id"`
	Description string     `json:"description,omitempty" yaml:"description"`
	TargetTypes []string   `json:"targetTypes" yaml:"targetTypes"`
	Status      string     `json:"status" yaml:"status"`
	Properties  []Property `json:"properties" yaml:"properties"`
}

// Property finds a property by its name.
func (d Definition) Property(name string) (Property, bool) {
	for _, p := range d.Properties {
		if p.Name == name {
			return p, true
		}
	}
	return Property{}, false
}

// Schema holds the definitions of an instance. A nil schema defines nothing.
type Schema struct {
	definitions []Definition
	byID        map[string]int
}

// NewSchema checks the definitions. Ids, and the property names of one
// definition, have to differ in more than their case: a search key matches
// in any case.
func NewSchema(definitions []Definition) (*Schema, error) {
	s := &Schema{byID: make(map[string]int, len(definitions))}
	ids := map[string]struct{}{}
	for _, d := range definitions {
		if !ValidExtensionName(d.ID) {
			return nil, fmt.Errorf("%w: id %q needs letters and digits in at least two parts separated by an underscore, like contoso_project", ErrSchema, d.ID)
		}
		if _, taken := ids[strings.ToLower(d.ID)]; taken {
			return nil, fmt.Errorf("%w: %s is defined more than once", ErrSchema, d.ID)
		}
		ids[strings.ToLower(d.ID)] = struct{}{}

		if len(d.TargetTypes) == 0 {
			return nil, fmt.Errorf("%w: %s needs the target type %s", ErrSchema, d.ID, TargetDriveItem)
		}
		for _, target := range d.TargetTypes {
			if target != TargetDriveItem {
				return nil, fmt.Errorf("%w: %s targets %q, only %s is supported", ErrSchema, d.ID, target, TargetDriveItem)
			}
		}

		switch d.Status {
		case "":
			d.Status = StatusAvailable
		case StatusAvailable, StatusDeprecated:
		default:
			return nil, fmt.Errorf("%w: %s has the status %q, it is %s or %s", ErrSchema, d.ID, d.Status, StatusAvailable, StatusDeprecated)
		}

		if len(d.Properties) == 0 {
			return nil, fmt.Errorf("%w: %s has no properties", ErrSchema, d.ID)
		}
		names := map[string]struct{}{}
		for _, p := range d.Properties {
			if !ValidPropertyName(p.Name) {
				return nil, fmt.Errorf("%w: %s: property name %q needs a letter followed by letters and digits", ErrSchema, d.ID, p.Name)
			}
			if _, taken := names[strings.ToLower(p.Name)]; taken {
				return nil, fmt.Errorf("%w: %s defines the property %s more than once", ErrSchema, d.ID, p.Name)
			}
			names[strings.ToLower(p.Name)] = struct{}{}

			t, _, ok := p.resolve()
			if !ok {
				return nil, fmt.Errorf("%w: %s.%s has the unknown type %q", ErrSchema, d.ID, p.Name, p.Type)
			}
			if p.FullText && t.kind != String {
				return nil, fmt.Errorf("%w: %s.%s is no string, only strings take part in the full text search", ErrSchema, d.ID, p.Name)
			}
		}

		s.byID[d.ID] = len(s.definitions)
		s.definitions = append(s.definitions, d)
	}
	return s, nil
}

// Definitions lists the definitions in the order they were given.
func (s *Schema) Definitions() []Definition {
	if s == nil {
		return nil
	}
	return s.definitions
}

// Definition finds a definition by its id.
func (s *Schema) Definition(id string) (Definition, bool) {
	if s == nil {
		return Definition{}, false
	}
	i, ok := s.byID[id]
	if !ok {
		return Definition{}, false
	}
	return s.definitions[i], true
}

// Property finds a property of an extension, ErrUndefined without one.
func (s *Schema) Property(id, name string) (Property, error) {
	d, ok := s.Definition(id)
	if !ok {
		return Property{}, fmt.Errorf("%w: there is no schema extension %q", ErrUndefined, id)
	}
	p, ok := d.Property(name)
	if !ok {
		return Property{}, fmt.Errorf("%w: the schema extension %s has no property %q", ErrUndefined, id, name)
	}
	return p, nil
}

// Read decodes a stored value. ok is false for a property that is not
// defined and for a value of another type than the definition gives, as an
// earlier definition may have left it.
func (s *Schema) Read(id, name, stored string) (Value, bool) {
	p, err := s.Property(id, name)
	if err != nil {
		return Value{}, false
	}
	v, err := Decode(stored)
	if err != nil || p.Check(v) != nil {
		return Value{}, false
	}
	return v, true
}
