// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package ocdav

import (
	"context"
	"encoding/xml"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/reva/v3/internal/http/services/owncloud/ocdav/prop"
	"github.com/opencloud-eu/reva/v3/pkg/openextensions"
)

func TestExtensionProperties(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Extension Properties Suite")
}

const proppatchHead = `<?xml version="1.0" encoding="utf-8"?>
<d:propertyupdate xmlns:d="DAV:"
	xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"
	xmlns:xs="http://www.w3.org/2001/XMLSchema"
	xmlns:oc="http://owncloud.org/ns"
	xmlns:p="http://opencloud.eu/ns/extensions/com.example.project"
	xmlns:o="http://example.org/ns/other">`

func patchesOf(body string) []Proppatch {
	GinkgoHelper()
	patches, _, err := readProppatch(strings.NewReader(proppatchHead + body + `</d:propertyupdate>`))
	Expect(err).NotTo(HaveOccurred())
	return patches
}

func set(props string) string    { return `<d:set><d:prop>` + props + `</d:prop></d:set>` }
func remove(props string) string { return `<d:remove><d:prop>` + props + `</d:prop></d:remove>` }

var _ = Describe("a PROPPATCH in the namespace of an open extension", func() {
	const project = "http://opencloud.eu/ns/extensions/com.example.project"

	stored := func(patches []Proppatch) map[string]string {
		out := map[string]string{}
		for _, patch := range patches {
			for _, p := range patch.Props {
				out[p.XMLName.Local] = string(p.InnerXML)
			}
		}
		return out
	}

	It("stores every value with its type", func() {
		patches := patchesOf(set(`
			<p:status>reviewed</p:status>
			<p:subject oc:searchable="true">Akte &amp; Vorgang</p:subject>
			<p:priority xsi:type="xs:integer">3</p:priority>
			<p:ratio xsi:type="xs:decimal">3.0</p:ratio>
			<p:done xsi:type="xs:boolean">1</p:done>
			<p:due xsi:type="xs:dateTime">2026-10-01T02:00:00+02:00</p:due>
			<p:plain>2026-10-01T00:00:00Z</p:plain>
			<p:empty/>
			<p:labels xsi:type="oc:list" oc:searchable="true"><oc:item>urgent</oc:item><oc:item>a &lt; b</oc:item></p:labels>
			<p:sizes xsi:type="oc:list">
				<oc:item xsi:type="xs:integer">1</oc:item>
				<oc:item xsi:type="xs:decimal">2.50</oc:item>
			</p:sizes>
			<p:none xsi:type="oc:list"/>
			<p:site xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>
			<p:summit xsi:type="oc:geoCoordinates">
				<oc:latitude>46.5</oc:latitude><oc:longitude>8</oc:longitude><oc:altitude>4478.5</oc:altitude>
			</p:summit>
		`))

		Expect(checkExtensionProps(patches)).To(BeEmpty())
		Expect(stored(patches)).To(Equal(map[string]string{
			"status":   "s:reviewed",
			"subject":  "s+:Akte & Vorgang",
			"priority": "n:3",
			"ratio":    "n:3.0",
			"done":     "b:true",
			"due":      "d:2026-10-01T00:00:00Z",
			"plain":    "s:2026-10-01T00:00:00Z",
			"empty":    "s:",
			"labels":   `S+:["urgent","a < b"]`,
			"sizes":    `N:[1,2.50]`,
			"none":     `S:[]`,
			"site":     "g:52.5,13.4",
			"summit":   "g:46.5,8,4478.5",
		}))
	})

	It("leaves a property of another namespace as it is", func() {
		patches := patchesOf(set(`<o:note xsi:type="xs:integer">not a number</o:note>`))
		Expect(checkExtensionProps(patches)).To(BeEmpty())
		Expect(stored(patches)).To(Equal(map[string]string{"note": "not a number"}))
	})

	DescribeTable("rejects",
		func(body string, rejected ...string) {
			var names []string
			for _, name := range checkExtensionProps(patchesOf(body)) {
				names = append(names, name.Local)
			}
			Expect(names).To(ConsistOf(rejected))
		},
		Entry("a value that is no integer", set(`<p:priority xsi:type="xs:integer">high</p:priority>`), "priority"),
		Entry("a decimal as an integer", set(`<p:priority xsi:type="xs:integer">3.5</p:priority>`), "priority"),
		Entry("a value that is no boolean", set(`<p:done xsi:type="xs:boolean">yes</p:done>`), "done"),
		Entry("a value that is no date-time", set(`<p:due xsi:type="xs:dateTime">next week</p:due>`), "due"),
		Entry("a type nobody knows", set(`<p:due xsi:type="xs:duration">P1D</p:due>`), "due"),
		Entry("an element as a value", set(`<p:assignee><p:name>alice</p:name></p:assignee>`), "assignee"),
		Entry("the searchable mark on a number", set(`<p:priority xsi:type="xs:integer" oc:searchable="true">3</p:priority>`), "priority"),
		Entry("a property name with a dot", set(`<p:due.date>x</p:due.date>`), "due.date"),
		Entry("a property name with a hyphen", set(`<p:due-date>x</p:due-date>`), "due-date"),
		Entry("the removal of an invalid name", remove(`<p:due.date/>`), "due.date"),
		Entry("a list of mixed types", set(`<p:sizes xsi:type="oc:list"><oc:item xsi:type="xs:integer">1</oc:item><oc:item>two</oc:item></p:sizes>`), "sizes"),
		Entry("a list with text between its items", set(`<p:sizes xsi:type="oc:list">1, 2</p:sizes>`), "sizes"),
		Entry("a list with another element", set(`<p:sizes xsi:type="oc:list"><oc:entry>1</oc:entry></p:sizes>`), "sizes"),
		Entry("a searchable list of numbers", set(`<p:sizes xsi:type="oc:list" oc:searchable="true"><oc:item xsi:type="xs:integer">1</oc:item></p:sizes>`), "sizes"),
		Entry("a position without a longitude", set(`<p:site xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude></p:site>`), "site"),
		Entry("a position out of range", set(`<p:site xsi:type="oc:geoCoordinates"><oc:latitude>95</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>`), "site"),
		Entry("a position with another member", set(`<p:site xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:name>x</oc:name></p:site>`), "site"),
		Entry("only the invalid one of two", set(`<p:status>ok</p:status><p:priority xsi:type="xs:integer">high</p:priority>`), "priority"),
	)

	It("rejects a property in a namespace that names no extension", func() {
		body := `<d:set><d:prop><x:status xmlns:x="http://opencloud.eu/ns/extensions/project">x</x:status></d:prop></d:set>`
		Expect(checkExtensionProps(patchesOf(body))).To(HaveLen(1))
	})

	It("answers 422 for the invalid property and 424 for the others", func() {
		patches := patchesOf(set(`<p:status>ok</p:status><p:priority xsi:type="xs:integer">high</p:priority>`) + remove(`<o:note/>`))
		rejected := checkExtensionProps(patches)

		body, err := (&svc{}).formatProppatchResponse(context.Background(), nil, nil, patches, rejected, "/dav/spaces/x/a.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).To(MatchRegexp(`<d:propstat><d:prop><priority xmlns="` + project + `"></priority></d:prop><d:status>HTTP/1.1 422 Unprocessable Entity</d:status></d:propstat>`))
		Expect(string(body)).To(MatchRegexp(`<d:propstat><d:prop><status xmlns="` + project + `"></status><note xmlns="http://example.org/ns/other"></note></d:prop><d:status>HTTP/1.1 424 Failed Dependency</d:status></d:propstat>`))
		Expect(string(body)).NotTo(ContainSubstring("200 OK"))
	})

	It("echoes the type of an accepted property", func() {
		patches := patchesOf(set(`<p:status>ok</p:status><p:priority xsi:type="xs:integer">3</p:priority>`))
		Expect(checkExtensionProps(patches)).To(BeEmpty())
		accepted := []xml.Name{{Space: project, Local: "status"}, {Space: project, Local: "priority"}}

		body, err := (&svc{}).formatProppatchResponse(context.Background(), accepted, nil, patches, nil, "/dav/spaces/x/a.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).To(ContainSubstring(`<status xmlns="` + project + `"></status>`))
		Expect(string(body)).To(ContainSubstring(`<priority xmlns="` + project + `" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:integer"></priority>`))
		Expect(string(body)).To(ContainSubstring("200 OK"))
	})
})

var _ = Describe("a stored extension property in a PROPFIND", func() {
	const project = "http://opencloud.eu/ns/extensions/com.example.project"

	render := func(local, stored string) string {
		GinkgoHelper()
		value, err := openextensions.Decode(stored)
		Expect(err).NotTo(HaveOccurred())
		out, err := xml.Marshal(prop.ExtensionProperty(project, local, value))
		Expect(err).NotTo(HaveOccurred())
		return string(out)
	}
	const types = ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema"`

	DescribeTable("carries its type",
		func(stored, want string) {
			Expect(render("v", stored)).To(Equal(want))
		},
		Entry("a string has none", "s:a < b", `<v xmlns="`+project+`">a &lt; b</v>`),
		Entry("a searchable string has its mark", "s+:Akte", `<v xmlns="`+project+`" xmlns:oc="http://owncloud.org/ns" oc:searchable="true">Akte</v>`),
		Entry("an integer", "n:3", `<v xmlns="`+project+`"`+types+` xsi:type="xs:integer">3</v>`),
		Entry("a decimal", "n:3.0", `<v xmlns="`+project+`"`+types+` xsi:type="xs:decimal">3.0</v>`),
		Entry("a number with an exponent", "n:1.5e3", `<v xmlns="`+project+`"`+types+` xsi:type="xs:double">1.5e3</v>`),
		Entry("a boolean", "b:false", `<v xmlns="`+project+`"`+types+` xsi:type="xs:boolean">false</v>`),
		Entry("a date-time", "d:2026-10-01T00:00:00Z", `<v xmlns="`+project+`"`+types+` xsi:type="xs:dateTime">2026-10-01T00:00:00Z</v>`),
		Entry("a list of strings", `S+:["urgent","a < b"]`,
			`<v xmlns="`+project+`"`+types+` xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list" oc:searchable="true"><oc:item>urgent</oc:item><oc:item>a &lt; b</oc:item></v>`),
		Entry("a position", "g:52.5,13.4,58",
			`<v xmlns="`+project+`" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:altitude>58</oc:altitude></v>`),
		Entry("a list of numbers", `N:[1,2.50]`,
			`<v xmlns="`+project+`"`+types+` xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item xsi:type="xs:integer">1</oc:item><oc:item xsi:type="xs:decimal">2.50</oc:item></v>`),
	)

	It("reads back what it rendered", func() {
		for _, stored := range []string{"s:reviewed", "s+:Akte", "n:3", "n:3.0", "b:true", "d:2026-10-01T00:00:00Z", `S+:["urgent","customer"]`, `N:[1,2.50]`, `B:[true,false]`, `D:["2026-10-01T00:00:00Z"]`, `S:[]`, "g:52.5,13.4", "g:46.5,8,4478.5"} {
			var p prop.PropertyXML
			Expect(xml.Unmarshal([]byte(render("v", stored)), &p)).To(Succeed())
			value, err := prop.ExtensionValue(p)
			Expect(err).NotTo(HaveOccurred(), stored)
			again, err := openextensions.Encode(value)
			Expect(err).NotTo(HaveOccurred())
			Expect(again).To(Equal(stored))
		}
	})
})
