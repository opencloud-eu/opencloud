// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package schemaextensions_test

import (
	"encoding/json"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
)

func TestSchemaExtensions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Schema Extensions Suite")
}

var _ = Describe("the stored value", func() {
	due := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	altitude := 58.0

	DescribeTable("carries its type both ways",
		func(v schemaextensions.Value, stored string) {
			encoded, err := schemaextensions.Encode(v)
			Expect(err).NotTo(HaveOccurred())
			Expect(encoded).To(Equal(stored))

			decoded, err := schemaextensions.Decode(stored)
			Expect(err).NotTo(HaveOccurred())
			Expect(decoded).To(Equal(v))
		},
		Entry("a string", schemaextensions.Value{Kind: schemaextensions.String, Text: "reviewed"}, "s:reviewed"),
		Entry("an empty string", schemaextensions.Value{Kind: schemaextensions.String}, "s:"),
		Entry("a string with a colon", schemaextensions.Value{Kind: schemaextensions.String, Text: "n:3"}, "s:n:3"),
		Entry("a string that reads like a number", schemaextensions.Value{Kind: schemaextensions.String, Text: "3"}, "s:3"),
		Entry("an integer", schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number("3")}, "n:3"),
		Entry("a decimal keeps its spelling", schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number("3.0")}, "n:3.0"),
		Entry("a negative number", schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number("-1.5e3")}, "n:-1.5e3"),
		Entry("true", schemaextensions.Value{Kind: schemaextensions.Boolean, Bool: true}, "b:true"),
		Entry("false", schemaextensions.Value{Kind: schemaextensions.Boolean}, "b:false"),
		Entry("a date-time", schemaextensions.Value{Kind: schemaextensions.DateTime, Time: due}, "d:2026-10-01T00:00:00Z"),
		Entry("a position", schemaextensions.Value{Kind: schemaextensions.Geo, Lat: 52.5, Lon: 13.4}, "g:52.5,13.4"),
		Entry("a position with an altitude", schemaextensions.Value{Kind: schemaextensions.Geo, Lat: -33.9, Lon: 151.2, Alt: &altitude}, "g:-33.9,151.2,58"),
		Entry("a list of strings", schemaextensions.Value{Kind: schemaextensions.String, IsList: true, List: []schemaextensions.Value{
			{Kind: schemaextensions.String, Text: "urgent"}, {Kind: schemaextensions.String, Text: `a "b", c < d & e`},
		}}, `S:["urgent","a \"b\", c < d & e"]`),
		Entry("a list of numbers keeps their spelling", schemaextensions.Value{Kind: schemaextensions.Number, IsList: true, List: []schemaextensions.Value{
			{Kind: schemaextensions.Number, Number: json.Number("1")}, {Kind: schemaextensions.Number, Number: json.Number("2.50")},
		}}, `N:[1,2.50]`),
		Entry("a list of booleans", schemaextensions.Value{Kind: schemaextensions.Boolean, IsList: true, List: []schemaextensions.Value{
			{Kind: schemaextensions.Boolean, Bool: true}, {Kind: schemaextensions.Boolean},
		}}, `B:[true,false]`),
		Entry("a list of date-times", schemaextensions.Value{Kind: schemaextensions.DateTime, IsList: true, List: []schemaextensions.Value{
			{Kind: schemaextensions.DateTime, Time: due},
		}}, `D:["2026-10-01T00:00:00Z"]`),
		Entry("an empty list", schemaextensions.Value{Kind: schemaextensions.String, IsList: true, List: []schemaextensions.Value{}}, `S:[]`),
	)

	It("stores a date-time in UTC", func() {
		berlin := time.FixedZone("CEST", 2*60*60)
		encoded, err := schemaextensions.Encode(schemaextensions.Value{Kind: schemaextensions.DateTime, Time: time.Date(2026, time.October, 1, 2, 0, 0, 0, berlin)})
		Expect(err).NotTo(HaveOccurred())
		Expect(encoded).To(Equal("d:2026-10-01T00:00:00Z"))
	})

	DescribeTable("is unreadable without a known type",
		func(stored string) {
			_, err := schemaextensions.Decode(stored)
			Expect(err).To(MatchError(schemaextensions.ErrValue))
		},
		Entry("no type at all", "reviewed"),
		Entry("an empty value", ""),
		Entry("only a colon", ":x"),
		Entry("an unknown type", "x:1"),
		Entry("a mark behind the type", "s+:x"),
		Entry("no number", "n:three"),
		Entry("a number JSON does not know", "n:0x10"),
		Entry("no boolean", "b:yes"),
		Entry("no date-time", "d:next week"),
		Entry("a date without a time", "d:2026-10-01"),
		Entry("a position with one number", "g:52.5"),
		Entry("a position with four numbers", "g:52.5,13.4,58,1"),
		Entry("a position that is no number", "g:north,east"),
		Entry("a latitude out of range", "g:95,13.4"),
		Entry("a longitude out of range", "g:52.5,181"),
		Entry("a list of positions", `G:["52.5,13.4"]`),
		Entry("a list that is no array", `S:urgent`),
		Entry("a list of mixed kinds", `S:["a",1]`),
		Entry("a number in a list of strings", `N:["1"]`),
		Entry("a nested list", `S:[["a"]]`),
		Entry("a list of an unknown kind", `X:[1]`),
		Entry("an empty list of an unknown kind", `X:[]`),
		Entry("a mark behind the type of a list", `S+:["a"]`),
		Entry("a list with something behind it", `S:["a"] x`),
	)

	It("refuses to encode what is no number", func() {
		_, err := schemaextensions.Encode(schemaextensions.Value{Kind: schemaextensions.Number, Number: json.Number("three")})
		Expect(err).To(MatchError(schemaextensions.ErrValue))
	})
})

var _ = Describe("the metadata key", func() {
	It("is the namespace of the extension and the name of the property", func() {
		key, err := schemaextensions.Key("contoso_project", "status")
		Expect(err).NotTo(HaveOccurred())
		Expect(key).To(Equal("http://opencloud.eu/ns/extensions/contoso_project/status"))

		extension, property, ok := schemaextensions.ParseKey(key)
		Expect(ok).To(BeTrue())
		Expect(extension).To(Equal("contoso_project"))
		Expect(property).To(Equal("status"))
	})

	DescribeTable("takes the names the rules allow",
		func(extension, property string, valid bool) {
			_, err := schemaextensions.Key(extension, property)
			if valid {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(schemaextensions.ErrName))
			}
		},
		Entry("letters", "contoso_project", "status", true),
		Entry("upper case, it is kept", "Contoso_Project", "dueDate", true),
		Entry("digits and more than one underscore", "ext8a2b_other_app2", "field2", true),
		Entry("a part that starts with a digit", "contoso_2nd", "status", true),
		Entry("one part only", "project", "status", false),
		Entry("an id that starts with a digit", "2contoso_project", "status", false),
		Entry("an empty part", "contoso__project", "status", false),
		Entry("a dot in the extension", "com.example.project", "status", false),
		Entry("a hyphen in the extension", "contoso_my-project", "status", false),
		Entry("a slash in the extension", "contoso_project/x", "status", false),
		Entry("a dot in the property", "contoso_project", "due.date", false),
		Entry("a hyphen in the property", "contoso_project", "due-date", false),
		Entry("an underscore in the property", "contoso_project", "due_date", false),
		Entry("a property that starts with a digit", "contoso_project", "2nd", false),
		Entry("an empty property", "contoso_project", "", false),
	)

	DescribeTable("is no extension property",
		func(key string) {
			_, _, ok := schemaextensions.ParseKey(key)
			Expect(ok).To(BeFalse())
		},
		Entry("another namespace", "http://owncloud.org/ns/tags"),
		Entry("a plain key", "tags"),
		Entry("no property", "http://opencloud.eu/ns/extensions/contoso_project"),
		Entry("an empty property", "http://opencloud.eu/ns/extensions/contoso_project/"),
		Entry("an invalid extension name", "http://opencloud.eu/ns/extensions/project/status"),
		Entry("a nested path", "http://opencloud.eu/ns/extensions/contoso_project/a/b"),
	)
})
