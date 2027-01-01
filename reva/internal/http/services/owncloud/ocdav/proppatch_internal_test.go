package ocdav

import (
	"context"
	"encoding/xml"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/prop"
)

var _ = Describe("the PROPPATCH response for typed properties", func() {
	const xsi = "http://www.w3.org/2001/XMLSchema-instance"
	typed := func(local, xsiType, value string) prop.PropertyXML {
		p := prop.PropertyXML{XMLName: xml.Name{Space: "http://example.org/ns", Local: local}, InnerXML: []byte(value)}
		p.Namespaces = map[string]string{"xs": "http://www.w3.org/2001/XMLSchema"}
		if xsiType != "" {
			p.Attrs = []xml.Attr{{Name: xml.Name{Space: xsi, Local: "type"}, Value: xsiType}}
		}
		return p
	}
	names := func(props ...prop.PropertyXML) []xml.Name {
		out := make([]xml.Name, 0, len(props))
		for _, p := range props {
			out = append(out, p.XMLName)
		}
		return out
	}

	It("echoes the type it understood", func() {
		priority, note := typed("priority", "xs:double", "5"), typed("note", "", "5")
		patches := []Proppatch{{Props: []prop.PropertyXML{priority, note}}}
		Expect(invalidTypedProps(patches)).To(BeEmpty())

		body, err := (&svc{}).formatProppatchResponse(context.Background(), names(priority, note), nil, patches, nil, "/f")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(body)).To(ContainSubstring(`<priority xmlns="http://example.org/ns" xmlns:xsi="` + xsi + `" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:double"></priority>`))
		Expect(string(body)).To(ContainSubstring(`<note xmlns="http://example.org/ns"></note>`))
		Expect(string(body)).To(ContainSubstring("HTTP/1.1 200 OK"))
	})

	It("fails the whole request when a value does not fit its type", func() {
		priority, note := typed("priority", "xs:double", "high"), typed("note", "", "5")
		patches := []Proppatch{{Props: []prop.PropertyXML{priority, note}}}
		invalid := invalidTypedProps(patches)
		Expect(invalid).To(Equal(names(priority)))

		body, err := (&svc{}).formatProppatchResponse(context.Background(), nil, nil, patches, invalid, "/f")
		Expect(err).ToNot(HaveOccurred())
		Expect(string(body)).To(ContainSubstring(`<d:prop><priority xmlns="http://example.org/ns"></priority></d:prop><d:status>HTTP/1.1 422 Unprocessable Entity</d:status>`))
		Expect(string(body)).To(ContainSubstring(`<d:prop><note xmlns="http://example.org/ns"></note></d:prop><d:status>HTTP/1.1 424 Failed Dependency</d:status>`))
		Expect(string(body)).ToNot(ContainSubstring("200 OK"))
	})

	It("resolves the prefix of a type with the declarations in scope of the property", func() {
		patches, _, err := readProppatch(strings.NewReader(`<d:propertyupdate xmlns:d="DAV:" xmlns:x="http://example.org/ns" xmlns:xsi="` + xsi + `" xmlns:t="http://www.w3.org/2001/XMLSchema">
			<d:set><d:prop>
				<x:a xsi:type="t:double">1</x:a>
				<x:b xmlns:t="http://example.org/other" xsi:type="t:integer">2</x:b>
			</d:prop></d:set>
			<d:remove><d:prop><x:c/></d:prop></d:remove>
			<d:set><d:prop><x:d xsi:type="t:boolean">true</x:d></d:prop></d:set>
		</d:propertyupdate>`))
		Expect(err).ToNot(HaveOccurred())
		Expect(patches).To(HaveLen(3))

		_, name, err := prop.MetadataValue(patches[0].Props[0])
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal("double"))
		_, _, err = prop.MetadataValue(patches[0].Props[1])
		Expect(err).To(HaveOccurred())
		_, name, err = prop.MetadataValue(patches[2].Props[0])
		Expect(err).ToNot(HaveOccurred())
		Expect(name).To(Equal("boolean"))
		Expect(invalidTypedProps(patches)).To(Equal(names(patches[0].Props[1])))
	})

	It("does not check the value of a property it removes", func() {
		Expect(invalidTypedProps([]Proppatch{{Remove: true, Props: []prop.PropertyXML{typed("priority", "xs:double", "")}}})).To(BeEmpty())
	})
})
