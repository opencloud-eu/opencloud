// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package schemaextensions_test

import (
	"encoding/json"
	"encoding/xml"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
)

func project(properties ...schemaextensions.Property) schemaextensions.Definition {
	return schemaextensions.Definition{
		ID:          "contoso_project",
		TargetTypes: []string{schemaextensions.TargetDriveItem},
		Properties:  properties,
	}
}

func number(literal string) schemaextensions.Value {
	return schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number(literal)}
}

var _ = Describe("the schema", func() {
	status := schemaextensions.Property{Name: "status", Type: "String", FullText: true}
	priority := schemaextensions.Property{Name: "priority", Type: "Integer"}

	It("answers its definitions and their properties", func() {
		schema, err := schemaextensions.NewSchema([]schemaextensions.Definition{project(status, priority)})
		Expect(err).NotTo(HaveOccurred())

		Expect(schema.Definitions()).To(HaveLen(1))
		definition, ok := schema.Definition("contoso_project")
		Expect(ok).To(BeTrue())
		Expect(definition.Status).To(Equal(schemaextensions.StatusAvailable))

		p, err := schema.Property("contoso_project", "priority")
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Kind()).To(Equal(schemaextensions.Number))
		Expect(p.IsList()).To(BeFalse())

		_, err = schema.Property("contoso_project", "owner")
		Expect(err).To(MatchError(schemaextensions.ErrUndefined))
		_, err = schema.Property("contoso_other", "priority")
		Expect(err).To(MatchError(schemaextensions.ErrUndefined))
	})

	It("defines nothing when it is nil", func() {
		var schema *schemaextensions.Schema
		Expect(schema.Definitions()).To(BeEmpty())
		_, err := schema.Property("contoso_project", "priority")
		Expect(err).To(MatchError(schemaextensions.ErrUndefined))
	})

	DescribeTable("refuses a definition outside the rules",
		func(definitions ...schemaextensions.Definition) {
			_, err := schemaextensions.NewSchema(definitions)
			Expect(err).To(MatchError(schemaextensions.ErrSchema))
		},
		Entry("an id without an underscore", schemaextensions.Definition{ID: "project", TargetTypes: []string{"driveItem"}, Properties: []schemaextensions.Property{status}}),
		Entry("an id with dots", schemaextensions.Definition{ID: "com.example.project", TargetTypes: []string{"driveItem"}, Properties: []schemaextensions.Property{status}}),
		Entry("the same id twice", project(status), project(priority)),
		Entry("ids that differ in their case only", project(status), schemaextensions.Definition{ID: "Contoso_Project", TargetTypes: []string{"driveItem"}, Properties: []schemaextensions.Property{status}}),
		Entry("no target type", schemaextensions.Definition{ID: "contoso_project", Properties: []schemaextensions.Property{status}}),
		Entry("another target type", schemaextensions.Definition{ID: "contoso_project", TargetTypes: []string{"user"}, Properties: []schemaextensions.Property{status}}),
		Entry("an unknown status", schemaextensions.Definition{ID: "contoso_project", TargetTypes: []string{"driveItem"}, Status: "InDevelopment", Properties: []schemaextensions.Property{status}}),
		Entry("no properties", project()),
		Entry("a property name with an underscore", project(schemaextensions.Property{Name: "due_date", Type: "DateTime"})),
		Entry("the same property twice", project(status, status)),
		Entry("properties that differ in their case only", project(status, schemaextensions.Property{Name: "Status", Type: "String"})),
		Entry("an unknown type", project(schemaextensions.Property{Name: "cover", Type: "Binary"})),
		Entry("a type in lower case", project(schemaextensions.Property{Name: "status", Type: "string"})),
		Entry("a list of positions", project(schemaextensions.Property{Name: "route", Type: "Collection(GeoCoordinates)"})),
		Entry("a list that is not closed", project(schemaextensions.Property{Name: "labels", Type: "Collection(String"})),
		Entry("a number in the full text search", project(schemaextensions.Property{Name: "priority", Type: "Integer", FullText: true})),
	)

	DescribeTable("checks a value against the type of its property",
		func(propertyType string, v schemaextensions.Value, fits bool) {
			err := schemaextensions.Property{Name: "p", Type: propertyType}.Check(v)
			if fits {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(schemaextensions.ErrValue))
			}
		},
		Entry("a string", "String", schemaextensions.Value{Kind: schemaextensions.String, Text: "x"}, true),
		Entry("a number for a string", "String", number("3"), false),
		Entry("a whole number", "Integer", number("3"), true),
		Entry("a negative whole number", "Integer", number("-3"), true),
		Entry("a decimal for a whole number", "Integer", number("3.5"), false),
		Entry("a whole number spelled as a decimal", "Integer", number("3.0"), false),
		Entry("a whole number the index cannot hold", "Integer", number("9007199254740993"), false),
		Entry("a decimal", "Double", number("3.5"), true),
		Entry("a whole number for a decimal", "Double", number("3"), true),
		Entry("a string for a boolean", "Boolean", schemaextensions.Value{Kind: schemaextensions.String, Text: "true"}, false),
		Entry("a list of strings", "Collection(String)", schemaextensions.Value{Kind: schemaextensions.String, IsList: true}, true),
		Entry("a string for a list of strings", "Collection(String)", schemaextensions.Value{Kind: schemaextensions.String, Text: "x"}, false),
		Entry("a list for a string", "String", schemaextensions.Value{Kind: schemaextensions.String, IsList: true}, false),
		Entry("a list with a decimal for whole numbers", "Collection(Integer)", schemaextensions.Value{Kind: schemaextensions.Number, IsList: true, List: []schemaextensions.Value{number("1"), number("1.5")}}, false),
	)

	It("reads a stored value of the defined type only", func() {
		schema, err := schemaextensions.NewSchema([]schemaextensions.Definition{project(status, priority)})
		Expect(err).NotTo(HaveOccurred())

		v, ok := schema.Read("contoso_project", "priority", "n:3")
		Expect(ok).To(BeTrue())
		Expect(v.Number.String()).To(Equal("3"))

		_, ok = schema.Read("contoso_project", "priority", "s:high")
		Expect(ok).To(BeFalse(), "a value an earlier definition left behind")
		_, ok = schema.Read("contoso_project", "owner", "s:alice")
		Expect(ok).To(BeFalse(), "a property that is not defined")
	})
})

var _ = Describe("the WebDAV form", func() {
	xsi := func(declared string) []xml.Attr {
		return []xml.Attr{{Name: xml.Name{Space: "http://www.w3.org/2001/XMLSchema-instance", Local: "type"}, Value: declared}}
	}

	DescribeTable("reads a value by the type of its property",
		func(propertyType, inner string, attrs []xml.Attr, stored string) {
			v, err := schemaextensions.FromXML(schemaextensions.Property{Name: "p", Type: propertyType}, []byte(inner), attrs)
			Expect(err).NotTo(HaveOccurred())
			Expect(schemaextensions.Encode(v)).To(Equal(stored))
		},
		Entry("a string", "String", "reviewed", nil, "s:reviewed"),
		Entry("a whole number without a declared type", "Integer", "3", nil, "n:3"),
		Entry("a whole number with its declared type", "Integer", "3", xsi("xs:integer"), "n:3"),
		Entry("a decimal", "Double", "2.5", nil, "n:2.5"),
		Entry("a boolean", "Boolean", "true", nil, "b:true"),
		Entry("a boolean spelled as a digit", "Boolean", "1", nil, "b:true"),
		Entry("a date-time", "DateTime", "2026-10-01T00:00:00Z", nil, "d:2026-10-01T00:00:00Z"),
		Entry("a position", "GeoCoordinates", "<oc:latitude xmlns:oc='http://owncloud.org/ns'>52.5</oc:latitude><oc:longitude xmlns:oc='http://owncloud.org/ns'>13.4</oc:longitude>", nil, "g:52.5,13.4"),
		Entry("a list of strings", "Collection(String)", "<oc:item xmlns:oc='http://owncloud.org/ns'>a</oc:item><oc:item xmlns:oc='http://owncloud.org/ns'>b</oc:item>", nil, `S:["a","b"]`),
		Entry("a list of whole numbers without declared types", "Collection(Integer)", "<oc:item xmlns:oc='http://owncloud.org/ns'>1</oc:item><oc:item xmlns:oc='http://owncloud.org/ns'>2</oc:item>", nil, `N:[1,2]`),
		Entry("an empty list keeps the type of its property", "Collection(Integer)", "", nil, `N:[]`),
	)

	DescribeTable("refuses a value of another type",
		func(propertyType, inner string, attrs []xml.Attr) {
			_, err := schemaextensions.FromXML(schemaextensions.Property{Name: "p", Type: propertyType}, []byte(inner), attrs)
			Expect(err).To(MatchError(schemaextensions.ErrValue))
		},
		Entry("text for a whole number", "Integer", "high", nil),
		Entry("a decimal for a whole number", "Integer", "3.5", nil),
		Entry("a declared type that contradicts the property", "String", "3", xsi("xs:integer")),
		Entry("a declared list for a string", "String", "x", xsi("oc:list")),
		Entry("text for a list", "Collection(String)", "a, b", nil),
		Entry("text for a position", "GeoCoordinates", "52.5,13.4", nil),
		Entry("an element for a string", "String", "<b>x</b>", nil),
	)

	DescribeTable("reads back what it writes",
		func(propertyType, stored string) {
			v, err := schemaextensions.Decode(stored)
			Expect(err).NotTo(HaveOccurred())

			inner, _ := schemaextensions.ToXML(v)
			again, err := schemaextensions.FromXML(schemaextensions.Property{Name: "p", Type: propertyType}, inner, nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(schemaextensions.Encode(again)).To(Equal(stored))
		},
		Entry("a string", "String", "s:a < b & c"),
		Entry("a whole number", "Integer", "n:3"),
		Entry("a decimal", "Double", "n:2.5"),
		Entry("a whole number in a decimal property", "Double", "n:3"),
		Entry("a boolean", "Boolean", "b:false"),
		Entry("a date-time", "DateTime", "d:2026-10-01T00:00:00Z"),
		Entry("a position with an altitude", "GeoCoordinates", "g:52.5,13.4,58"),
		Entry("a list of strings", "Collection(String)", `S:["a","b"]`),
		Entry("a list of whole numbers", "Collection(Integer)", `N:[1,2]`),
		Entry("a list of date-times", "Collection(DateTime)", `D:["2026-10-01T00:00:00Z"]`),
		Entry("an empty list", "Collection(Boolean)", `B:[]`),
	)
})
