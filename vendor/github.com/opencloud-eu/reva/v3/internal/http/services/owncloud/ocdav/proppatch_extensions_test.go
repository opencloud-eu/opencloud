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
	"github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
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
	xmlns:p="http://opencloud.eu/ns/extensions/contoso_project"
	xmlns:o="http://example.org/ns/other">`

func patchesOf(body string) []Proppatch {
	GinkgoHelper()
	patches, _, err := readProppatch(strings.NewReader(proppatchHead + body + `</d:propertyupdate>`))
	Expect(err).NotTo(HaveOccurred())
	return patches
}

func set(props string) string    { return `<d:set><d:prop>` + props + `</d:prop></d:set>` }
func remove(props string) string { return `<d:remove><d:prop>` + props + `</d:prop></d:remove>` }

const project = "http://opencloud.eu/ns/extensions/contoso_project"

var _ = BeforeEach(func() {
	schema, err := schemaextensions.NewSchema([]schemaextensions.Definition{{
		ID:          "contoso_project",
		TargetTypes: []string{schemaextensions.TargetDriveItem},
		Properties: []schemaextensions.Property{
			{Name: "status", Type: "String"},
			{Name: "subject", Type: "String", FullText: true},
			{Name: "priority", Type: "Integer"},
			{Name: "ratio", Type: "Double"},
			{Name: "done", Type: "Boolean"},
			{Name: "due", Type: "DateTime"},
			{Name: "labels", Type: "Collection(String)"},
			{Name: "sizes", Type: "Collection(Double)"},
			{Name: "site", Type: "GeoCoordinates"},
		},
	}})
	Expect(err).NotTo(HaveOccurred())
	prop.SetSchemaExtensions(schema)
	DeferCleanup(func() { prop.SetSchemaExtensions(nil) })
})

var _ = Describe("a PROPPATCH in the namespace of a schema extension", func() {
	stored := func(patches []Proppatch) map[string]string {
		out := map[string]string{}
		for _, patch := range patches {
			for _, p := range patch.Props {
				out[p.XMLName.Local] = string(p.InnerXML)
			}
		}
		return out
	}

	It("stores every value with the type of its definition", func() {
		patches := patchesOf(set(`
			<p:status>reviewed</p:status>
			<p:subject>Akte &amp; Vorgang</p:subject>
			<p:priority>3</p:priority>
			<p:ratio>3.0</p:ratio>
			<p:done>1</p:done>
			<p:due>2026-10-01T02:00:00+02:00</p:due>
			<p:labels><oc:item>urgent</oc:item><oc:item>a &lt; b</oc:item></p:labels>
			<p:sizes>
				<oc:item>1</oc:item>
				<oc:item>2.50</oc:item>
			</p:sizes>
			<p:site><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:altitude>58</oc:altitude></p:site>
		`))

		Expect(checkExtensionProps(patches)).To(BeEmpty())
		Expect(stored(patches)).To(Equal(map[string]string{
			"status":   "s:reviewed",
			"subject":  "s:Akte & Vorgang",
			"priority": "n:3",
			"ratio":    "n:3.0",
			"done":     "b:true",
			"due":      "d:2026-10-01T00:00:00Z",
			"labels":   `S:["urgent","a < b"]`,
			"sizes":    `N:[1,2.50]`,
			"site":     "g:52.5,13.4,58",
		}))
	})

	It("takes a declared type that repeats the definition, the way a PROPFIND answers it", func() {
		patches := patchesOf(set(`
			<p:priority xsi:type="xs:integer">3</p:priority>
			<p:labels xsi:type="oc:list"/>
			<p:site xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>
		`))

		Expect(checkExtensionProps(patches)).To(BeEmpty())
		Expect(stored(patches)).To(Equal(map[string]string{"priority": "n:3", "labels": `S:[]`, "site": "g:52.5,13.4"}))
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
		Entry("a property that is not defined", set(`<p:owner>alice</p:owner>`), "owner"),
		Entry("the removal of a property that is not defined", remove(`<p:owner/>`), "owner"),
		Entry("a property name that differs in its case", set(`<p:Status>ok</p:Status>`), "Status"),
		Entry("a value that is no whole number", set(`<p:priority>high</p:priority>`), "priority"),
		Entry("a decimal for a whole number", set(`<p:priority>3.5</p:priority>`), "priority"),
		Entry("a declared type that contradicts the definition", set(`<p:status xsi:type="xs:integer">3</p:status>`), "status"),
		Entry("a value that is no boolean", set(`<p:done>yes</p:done>`), "done"),
		Entry("a value that is no date-time", set(`<p:due>next week</p:due>`), "due"),
		Entry("an element as a string", set(`<p:status><p:name>alice</p:name></p:status>`), "status"),
		Entry("a list with text between its items", set(`<p:sizes>1, 2</p:sizes>`), "sizes"),
		Entry("a list with another element", set(`<p:sizes><oc:entry>1</oc:entry></p:sizes>`), "sizes"),
		Entry("a list with a value of another type", set(`<p:sizes><oc:item>1</oc:item><oc:item>two</oc:item></p:sizes>`), "sizes"),
		Entry("a position without a longitude", set(`<p:site><oc:latitude>52.5</oc:latitude></p:site>`), "site"),
		Entry("a position out of range", set(`<p:site><oc:latitude>95</oc:latitude><oc:longitude>13.4</oc:longitude></p:site>`), "site"),
		Entry("only the invalid one of two", set(`<p:status>ok</p:status><p:priority>high</p:priority>`), "priority"),
	)

	It("rejects a property of an extension that is not defined", func() {
		body := `<d:set><d:prop><x:status xmlns:x="http://opencloud.eu/ns/extensions/contoso_other">x</x:status></d:prop></d:set>`
		Expect(checkExtensionProps(patchesOf(body))).To(HaveLen(1))
	})

	It("rejects every extension property when nothing is defined", func() {
		prop.SetSchemaExtensions(nil)
		Expect(checkExtensionProps(patchesOf(set(`<p:status>ok</p:status>`)))).To(HaveLen(1))
	})

	It("answers 422 for the rejected property and 424 for the others", func() {
		patches := patchesOf(set(`<p:status>ok</p:status><p:priority>high</p:priority>`) + remove(`<o:note/>`))
		rejected := checkExtensionProps(patches)

		body, err := (&svc{}).formatProppatchResponse(context.Background(), nil, nil, patches, rejected, "/dav/spaces/x/a.txt")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).To(MatchRegexp(`<d:propstat><d:prop><priority xmlns="` + project + `"></priority></d:prop><d:status>HTTP/1.1 422 Unprocessable Entity</d:status></d:propstat>`))
		Expect(string(body)).To(MatchRegexp(`<d:propstat><d:prop><status xmlns="` + project + `"></status><note xmlns="http://example.org/ns/other"></note></d:prop><d:status>HTTP/1.1 424 Failed Dependency</d:status></d:propstat>`))
		Expect(string(body)).NotTo(ContainSubstring("200 OK"))
	})

	It("echoes the type of an accepted property", func() {
		patches := patchesOf(set(`<p:status>ok</p:status><p:priority>3</p:priority>`))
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
	render := func(local, stored string) (string, bool) {
		GinkgoHelper()
		property, ok := prop.StoredExtension(project, local, stored)
		if !ok {
			return "", false
		}
		out, err := xml.Marshal(property)
		Expect(err).NotTo(HaveOccurred())
		return string(out), true
	}
	const types = ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema"`

	DescribeTable("carries its type",
		func(local, stored, want string) {
			got, ok := render(local, stored)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		},
		Entry("a string has none", "status", "s:a < b", `<status xmlns="`+project+`">a &lt; b</status>`),
		Entry("a whole number", "priority", "n:3", `<priority xmlns="`+project+`"`+types+` xsi:type="xs:integer">3</priority>`),
		Entry("a decimal", "ratio", "n:3.0", `<ratio xmlns="`+project+`"`+types+` xsi:type="xs:decimal">3.0</ratio>`),
		Entry("a boolean", "done", "b:false", `<done xmlns="`+project+`"`+types+` xsi:type="xs:boolean">false</done>`),
		Entry("a date-time", "due", "d:2026-10-01T00:00:00Z", `<due xmlns="`+project+`"`+types+` xsi:type="xs:dateTime">2026-10-01T00:00:00Z</due>`),
		Entry("a list of strings", "labels", `S:["urgent","a < b"]`,
			`<labels xmlns="`+project+`"`+types+` xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item>urgent</oc:item><oc:item>a &lt; b</oc:item></labels>`),
		Entry("a position", "site", "g:52.5,13.4,58",
			`<site xmlns="`+project+`" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:altitude>58</oc:altitude></site>`),
	)

	DescribeTable("is not readable",
		func(local, stored string) {
			_, ok := render(local, stored)
			Expect(ok).To(BeFalse())
		},
		Entry("under a property that is not defined", "owner", "s:alice"),
		Entry("with another type than the definition gives", "priority", "s:high"),
		Entry("without a type", "status", "reviewed"),
	)

	It("reads back what it rendered", func() {
		for local, stored := range map[string]string{
			"status": "s:reviewed", "priority": "n:3", "ratio": "n:3.0", "done": "b:true", "due": "d:2026-10-01T00:00:00Z",
			"labels": `S:["urgent","customer"]`, "sizes": `N:[1,2.50]`, "site": "g:46.5,8,4478.5",
		} {
			rendered, ok := render(local, stored)
			Expect(ok).To(BeTrue(), stored)
			var p prop.PropertyXML
			Expect(xml.Unmarshal([]byte(rendered), &p)).To(Succeed())
			value, err := prop.ExtensionValue(p)
			Expect(err).NotTo(HaveOccurred(), stored)
			again, err := schemaextensions.Encode(value)
			Expect(err).NotTo(HaveOccurred())
			Expect(again).To(Equal(stored))
		}
	})
})
