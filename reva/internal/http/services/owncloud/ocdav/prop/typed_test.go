package prop_test

import (
	"encoding/xml"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/internal/http/services/owncloud/ocdav/prop"
)

var _ = Describe("typed properties", func() {
	const ns = `xmlns:x="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:oc="http://owncloud.org/ns"`
	parse := func(property string) prop.PropertyXML {
		body := []byte(`<d:propertyupdate xmlns:d="DAV:" ` + ns + `><d:set><d:prop>` + property + `</d:prop></d:set></d:propertyupdate>`)
		var p struct {
			Set struct {
				Prop struct {
					Props []prop.PropertyXML `xml:",any"`
				} `xml:"DAV: prop"`
			} `xml:"DAV: set"`
		}
		Expect(xml.Unmarshal(body, &p)).To(Succeed())
		Expect(p.Set.Prop.Props).To(HaveLen(1))
		namespaces, err := prop.Namespaces(body)
		Expect(err).ToNot(HaveOccurred())
		Expect(namespaces).To(HaveLen(1))
		p.Set.Prop.Props[0].Namespaces = namespaces[0]
		return p.Set.Prop.Props[0]
	}

	DescribeTable("reads a value and its type",
		func(property, value, name string) {
			v, t, err := prop.MetadataValue(parse(property))
			Expect(err).ToNot(HaveOccurred())
			Expect(v).To(Equal(value))
			Expect(t).To(Equal(name))
		},
		Entry("none", `<x:p>5</x:p>`, "5", ""),
		Entry("string", `<x:p xsi:type="xs:string"> 5 </x:p>`, " 5 ", ""),
		Entry("double", `<x:p xsi:type="xs:double">5</x:p>`, "5", "double"),
		Entry("boolean", `<x:p xsi:type="xs:boolean">true</x:p>`, "true", "boolean"),
		Entry("no type with entities", `<x:p>a &lt;foo&gt; &amp; b</x:p>`, "a &lt;foo&gt; &amp; b", ""),
		Entry("a number with a sign", `<x:p xsi:type="xs:double">+5</x:p>`, "5", "double"),
		Entry("boolean as a digit", `<x:p xsi:type="xs:boolean">1</x:p>`, "true", "boolean"),
		Entry("another prefix for the namespace", `<x:p xmlns:s="http://www.w3.org/2001/XMLSchema" xsi:type="s:double">5</x:p>`, "5", "double"),
		Entry("list of strings", `<x:p xsi:type="oc:list"><oc:item>rot &amp; blau</oc:item><oc:item> gelb </oc:item></x:p>`, `["rot & blau"," gelb "]`, "string[]"),
		Entry("list of numbers", `<x:p xsi:type="oc:list">
			<oc:item xsi:type="xs:double">1</oc:item>
			<oc:item xsi:type="xs:double">2</oc:item>
		</x:p>`, `[1,2]`, "double[]"),
		Entry("empty list", `<x:p xsi:type="oc:list"></x:p>`, `[]`, "string[]"),
	)

	DescribeTable("refuses",
		func(property string) {
			_, _, err := prop.MetadataValue(parse(property))
			Expect(err).To(HaveOccurred())
		},
		Entry("a value that does not fit", `<x:p xsi:type="xs:double">high</x:p>`),
		Entry("a type only XML Schema has", `<x:p xsi:type="xs:dateTime">2026-12-28T10:00:00Z</x:p>`),
		Entry("a number JSON does not have", `<x:p xsi:type="xs:double">INF</x:p>`),
		Entry("a type that needs an XML document", `<x:p xsi:type="xs:QName">x:p</x:p>`),
		Entry("a type XML Schema does not have", `<x:p xsi:type="xs:number">5</x:p>`),
		Entry("a scalar with an element", `<x:p xsi:type="xs:double"><x:q>5</x:q></x:p>`),
		Entry("a type of another namespace", `<x:p xmlns:v="https://example.org/types" xsi:type="v:vector">[1,2]</x:p>`),
		Entry("a no-break space next to a number", "<x:p xsi:type=\"xs:double\">\u00a05</x:p>"),
		Entry("a known name in another namespace", `<x:p xsi:type="x:double">5</x:p>`),
		Entry("a type of the oc namespace it does not know", `<x:p xsi:type="oc:vector">[1,2]</x:p>`),
		Entry("a type without a namespace", `<x:p xsi:type="vector">[1,2]</x:p>`),
		Entry("a prefix that is not declared", `<x:p xsi:type="foo:integer">5</x:p>`),
		Entry("a list with items of two types", `<x:p xsi:type="oc:list"><oc:item xsi:type="xs:double">1</oc:item><oc:item>zwei</oc:item></x:p>`),
		Entry("a list with an item that does not fit", `<x:p xsi:type="oc:list"><oc:item xsi:type="xs:double">eins</oc:item></x:p>`),
		Entry("a list with something that is no item", `<x:p xsi:type="oc:list"><x:item>1</x:item></x:p>`),
		Entry("a list of lists", `<x:p xsi:type="oc:list"><oc:item><oc:item>1</oc:item></oc:item></x:p>`),
	)

	DescribeTable("renders a value with its type",
		func(value, name, expected string) {
			out, err := xml.Marshal(prop.TypedNS("http://example.org/ns", "p", value, name))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(out)).To(Equal(expected))
		},
		Entry("string", "5", "", `<p xmlns="http://example.org/ns">5</p>`),
		Entry("double", "5", "double", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:double">5</p>`),
		Entry("stale type", "high", "double", `<p xmlns="http://example.org/ns">high</p>`),
		Entry("unknown type", "[1,2]", "vector", `<p xmlns="http://example.org/ns">[1,2]</p>`),
		Entry("list of strings", `["rot & blau"]`, "string[]", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item>rot &amp; blau</oc:item></p>`),
		Entry("list of numbers", `[1,2]`, "double[]", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item xsi:type="xs:double">1</oc:item><oc:item xsi:type="xs:double">2</oc:item></p>`),
	)
})
