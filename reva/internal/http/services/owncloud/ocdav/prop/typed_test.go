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
		Entry("int64", `<x:p xsi:type="xs:long"> 5 </x:p>`, "5", "int64"),
		Entry("double", `<x:p xsi:type="xs:double">5</x:p>`, "5", "double"),
		Entry("boolean", `<x:p xsi:type="xs:boolean">true</x:p>`, "true", "boolean"),
		Entry("dateTime", `<x:p xsi:type="xs:dateTime">2026-12-28T10:00:00Z</x:p>`, "2026-12-28T10:00:00Z", "dateTime"),
		Entry("no type with entities", `<x:p>a &lt;foo&gt; &amp; b</x:p>`, "a &lt;foo&gt; &amp; b", ""),
		Entry("a number with a sign", `<x:p xsi:type="xs:long">+5</x:p>`, "5", "int64"),
		Entry("int", `<x:p xsi:type="xs:int">5</x:p>`, "5", "int32"),
		Entry("boolean as a digit", `<x:p xsi:type="xs:boolean">1</x:p>`, "true", "boolean"),
		Entry("bytes", `<x:p xsi:type="xs:base64Binary">+/8=</x:p>`, "-_8", "binary"),
		Entry("decimal", `<x:p xsi:type="xs:decimal">1.50</x:p>`, "1.50", "decimal"),
		Entry("infinity", `<x:p xsi:type="xs:double">INF</x:p>`, "INF", "double"),
		Entry("date", `<x:p xsi:type="xs:date">2026-12-28</x:p>`, "2026-12-28", "date"),
		Entry("another prefix for the namespace", `<x:p xmlns:s="http://www.w3.org/2001/XMLSchema" xsi:type="s:long">5</x:p>`, "5", "int64"),
		Entry("list of strings", `<x:p xsi:type="oc:list"><oc:item>rot &amp; blau</oc:item><oc:item> gelb </oc:item></x:p>`, `["rot & blau"," gelb "]`, "string[]"),
		Entry("list of integers", `<x:p xsi:type="oc:list">
			<oc:item xsi:type="xs:long">1</oc:item>
			<oc:item xsi:type="xs:long">2</oc:item>
		</x:p>`, `[1,2]`, "int64[]"),
		Entry("list of dates", `<x:p xsi:type="oc:list"><oc:item xsi:type="xs:dateTime">2026-12-28T10:00:00Z</oc:item></x:p>`, `["2026-12-28T10:00:00Z"]`, "dateTime[]"),
		Entry("empty list", `<x:p xsi:type="oc:list"></x:p>`, `[]`, "string[]"),
		Entry("position", `<x:p xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude></x:p>`, `{"latitude":52.5,"longitude":13.4}`, "geoCoordinates"),
		Entry("position with an altitude", `<x:p xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:altitude>34</oc:altitude></x:p>`, `{"latitude":52.5,"longitude":13.4,"altitude":34}`, "geoCoordinates"),
	)

	DescribeTable("refuses",
		func(property string) {
			_, _, err := prop.MetadataValue(parse(property))
			Expect(err).To(HaveOccurred())
		},
		Entry("a value that does not fit", `<x:p xsi:type="xs:long">high</x:p>`),
		Entry("a fraction as an integer", `<x:p xsi:type="xs:long">1.5</x:p>`),
		Entry("a type only XML Schema has", `<x:p xsi:type="xs:integer">5</x:p>`),
		Entry("a date with a time zone", `<x:p xsi:type="xs:date">2026-12-28Z</x:p>`),
		Entry("a type that needs an XML document", `<x:p xsi:type="xs:QName">x:p</x:p>`),
		Entry("a type XML Schema does not have", `<x:p xsi:type="xs:number">5</x:p>`),
		Entry("a value out of the range of its type", `<x:p xsi:type="xs:byte">128</x:p>`),
		Entry("a scalar with an element", `<x:p xsi:type="xs:long"><x:q>5</x:q></x:p>`),
		Entry("a type of another namespace", `<x:p xmlns:v="https://example.org/types" xsi:type="v:vector">[1,2]</x:p>`),
		Entry("a no-break space next to a number", "<x:p xsi:type=\"xs:long\">\u00a05</x:p>"),
		Entry("a known name in another namespace", `<x:p xsi:type="x:long">5</x:p>`),
		Entry("a type of the oc namespace it does not know", `<x:p xsi:type="oc:vector">[1,2]</x:p>`),
		Entry("a type without a namespace", `<x:p xsi:type="vector">[1,2]</x:p>`),
		Entry("a prefix that is not declared", `<x:p xsi:type="foo:integer">5</x:p>`),
		Entry("a list with items of two types", `<x:p xsi:type="oc:list"><oc:item xsi:type="xs:long">1</oc:item><oc:item>zwei</oc:item></x:p>`),
		Entry("a list with an item that does not fit", `<x:p xsi:type="oc:list"><oc:item xsi:type="xs:long">eins</oc:item></x:p>`),
		Entry("a list with something that is no item", `<x:p xsi:type="oc:list"><x:item>1</x:item></x:p>`),
		Entry("a list of lists", `<x:p xsi:type="oc:list"><oc:item><oc:item>1</oc:item></oc:item></x:p>`),
		Entry("a position without a longitude", `<x:p xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude></x:p>`),
		Entry("a position out of range", `<x:p xsi:type="oc:geoCoordinates"><oc:latitude>91</oc:latitude><oc:longitude>0</oc:longitude></x:p>`),
	)

	DescribeTable("renders a value with its type",
		func(value, name, expected string) {
			out, err := xml.Marshal(prop.TypedNS("http://example.org/ns", "p", value, name))
			Expect(err).ToNot(HaveOccurred())
			Expect(string(out)).To(Equal(expected))
		},
		Entry("string", "5", "", `<p xmlns="http://example.org/ns">5</p>`),
		Entry("int64", "5", "int64", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:long">5</p>`),
		Entry("stale type", "high", "int64", `<p xmlns="http://example.org/ns">high</p>`),
		Entry("a type it does not know", "[1,2]", "{https://example.org/types}vector", `<p xmlns="http://example.org/ns">[1,2]</p>`),
		Entry("unknown type", "[1,2]", "vector", `<p xmlns="http://example.org/ns">[1,2]</p>`),
		Entry("list of strings", `["rot & blau"]`, "string[]", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item>rot &amp; blau</oc:item></p>`),
		Entry("bytes", "-_8", "binary", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:base64Binary">+/8=</p>`),
		Entry("no bytes", "", "binary", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xsi:type="xs:base64Binary"></p>`),
		Entry("list of integers", `[1,2]`, "int64[]", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:list"><oc:item xsi:type="xs:long">1</oc:item><oc:item xsi:type="xs:long">2</oc:item></p>`),
		Entry("position", `{"latitude":52.5,"longitude":13.4,"altitude":34}`, "geoCoordinates", `<p xmlns="http://example.org/ns" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:oc="http://owncloud.org/ns" xsi:type="oc:geoCoordinates"><oc:latitude>52.5</oc:latitude><oc:longitude>13.4</oc:longitude><oc:altitude>34</oc:altitude></p>`),
	)
})
