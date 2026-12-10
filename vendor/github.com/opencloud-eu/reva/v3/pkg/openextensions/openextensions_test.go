// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package openextensions_test

import (
	"encoding/json"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/reva/v3/pkg/openextensions"
)

func TestOpenExtensions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Open Extensions Suite")
}

var _ = Describe("the stored value", func() {
	due := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	altitude := 58.0

	DescribeTable("carries its type both ways",
		func(v openextensions.Value, stored string) {
			encoded, err := openextensions.Encode(v)
			Expect(err).NotTo(HaveOccurred())
			Expect(encoded).To(Equal(stored))

			decoded, err := openextensions.Decode(stored)
			Expect(err).NotTo(HaveOccurred())
			Expect(decoded).To(Equal(v))
		},
		Entry("a string", openextensions.Value{Kind: openextensions.String, Text: "reviewed"}, "s:reviewed"),
		Entry("a searchable string", openextensions.Value{Kind: openextensions.String, Text: "Akte", Searchable: true}, "s+:Akte"),
		Entry("an empty string", openextensions.Value{Kind: openextensions.String}, "s:"),
		Entry("a string with a colon", openextensions.Value{Kind: openextensions.String, Text: "n:3"}, "s:n:3"),
		Entry("a string that reads like a number", openextensions.Value{Kind: openextensions.String, Text: "3"}, "s:3"),
		Entry("an integer", openextensions.Value{Kind: openextensions.Number, Number: json.Number("3")}, "n:3"),
		Entry("a decimal keeps its spelling", openextensions.Value{Kind: openextensions.Number, Number: json.Number("3.0")}, "n:3.0"),
		Entry("a negative number", openextensions.Value{Kind: openextensions.Number, Number: json.Number("-1.5e3")}, "n:-1.5e3"),
		Entry("true", openextensions.Value{Kind: openextensions.Boolean, Bool: true}, "b:true"),
		Entry("false", openextensions.Value{Kind: openextensions.Boolean}, "b:false"),
		Entry("a date-time", openextensions.Value{Kind: openextensions.DateTime, Time: due}, "d:2026-10-01T00:00:00Z"),
		Entry("a position", openextensions.Value{Kind: openextensions.Geo, Lat: 52.5, Lon: 13.4}, "g:52.5,13.4"),
		Entry("a position with an altitude", openextensions.Value{Kind: openextensions.Geo, Lat: -33.9, Lon: 151.2, Alt: &altitude}, "g:-33.9,151.2,58"),
		Entry("a list of strings", openextensions.Value{Kind: openextensions.String, IsList: true, List: []openextensions.Value{
			{Kind: openextensions.String, Text: "urgent"}, {Kind: openextensions.String, Text: `a "b", c < d & e`},
		}}, `S:["urgent","a \"b\", c < d & e"]`),
		Entry("a searchable list of strings", openextensions.Value{Kind: openextensions.String, IsList: true, Searchable: true, List: []openextensions.Value{
			{Kind: openextensions.String, Text: "urgent"},
		}}, `S+:["urgent"]`),
		Entry("a list of numbers keeps their spelling", openextensions.Value{Kind: openextensions.Number, IsList: true, List: []openextensions.Value{
			{Kind: openextensions.Number, Number: json.Number("1")}, {Kind: openextensions.Number, Number: json.Number("2.50")},
		}}, `N:[1,2.50]`),
		Entry("a list of booleans", openextensions.Value{Kind: openextensions.Boolean, IsList: true, List: []openextensions.Value{
			{Kind: openextensions.Boolean, Bool: true}, {Kind: openextensions.Boolean},
		}}, `B:[true,false]`),
		Entry("a list of date-times", openextensions.Value{Kind: openextensions.DateTime, IsList: true, List: []openextensions.Value{
			{Kind: openextensions.DateTime, Time: due},
		}}, `D:["2026-10-01T00:00:00Z"]`),
		Entry("an empty list", openextensions.Value{Kind: openextensions.String, IsList: true, List: []openextensions.Value{}}, `S:[]`),
	)

	It("stores a date-time in UTC", func() {
		berlin := time.FixedZone("CEST", 2*60*60)
		encoded, err := openextensions.Encode(openextensions.Value{Kind: openextensions.DateTime, Time: time.Date(2026, time.October, 1, 2, 0, 0, 0, berlin)})
		Expect(err).NotTo(HaveOccurred())
		Expect(encoded).To(Equal("d:2026-10-01T00:00:00Z"))
	})

	DescribeTable("is unreadable without a known type",
		func(stored string) {
			_, err := openextensions.Decode(stored)
			Expect(err).To(MatchError(openextensions.ErrValue))
		},
		Entry("no type at all", "reviewed"),
		Entry("an empty value", ""),
		Entry("only a colon", ":x"),
		Entry("an unknown type", "x:1"),
		Entry("the mark on a number", "n+:3"),
		Entry("an unknown mark", "s!:x"),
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
		Entry("the mark on a list of numbers", `N+:[1]`),
		Entry("a list with something behind it", `S:["a"] x`),
	)

	It("refuses to encode what is no number", func() {
		_, err := openextensions.Encode(openextensions.Value{Kind: openextensions.Number, Number: json.Number("three")})
		Expect(err).To(MatchError(openextensions.ErrValue))
	})
})

var _ = Describe("the metadata key", func() {
	It("is the namespace of the extension and the name of the property", func() {
		key, err := openextensions.Key("com.example.project", "status")
		Expect(err).NotTo(HaveOccurred())
		Expect(key).To(Equal("http://opencloud.eu/ns/extensions/com.example.project/status"))

		extension, property, ok := openextensions.ParseKey(key)
		Expect(ok).To(BeTrue())
		Expect(extension).To(Equal("com.example.project"))
		Expect(property).To(Equal("status"))
	})

	DescribeTable("takes the names the rules allow",
		func(extension, property string, valid bool) {
			_, err := openextensions.Key(extension, property)
			if valid {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(openextensions.ErrName))
			}
		},
		Entry("letters", "com.example.project", "status", true),
		Entry("upper case, it is kept", "com.Example.Project", "dueDate", true),
		Entry("digits and a hyphen in the extension", "org.other-app.x2", "field2", true),
		Entry("one segment only", "project", "status", false),
		Entry("a segment that starts with a digit", "com.2example", "status", false),
		Entry("an empty segment", "com..example", "status", false),
		Entry("a slash in the extension", "com.example/x", "status", false),
		Entry("a dot in the property", "com.example.project", "due.date", false),
		Entry("a hyphen in the property", "com.example.project", "due-date", false),
		Entry("an underscore in the property", "com.example.project", "due_date", false),
		Entry("a property that starts with a digit", "com.example.project", "2nd", false),
		Entry("an empty property", "com.example.project", "", false),
	)

	DescribeTable("is no extension property",
		func(key string) {
			_, _, ok := openextensions.ParseKey(key)
			Expect(ok).To(BeFalse())
		},
		Entry("another namespace", "http://owncloud.org/ns/tags"),
		Entry("a plain key", "tags"),
		Entry("no property", "http://opencloud.eu/ns/extensions/com.example.project"),
		Entry("an empty property", "http://opencloud.eu/ns/extensions/com.example.project/"),
		Entry("an invalid extension name", "http://opencloud.eu/ns/extensions/project/status"),
		Entry("a nested path", "http://opencloud.eu/ns/extensions/com.example.project/a/b"),
	)
})
