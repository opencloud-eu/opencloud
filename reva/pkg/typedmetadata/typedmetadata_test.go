package typedmetadata_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/reva/pkg/typedmetadata"
)

var _ = Describe("typedmetadata", func() {
	DescribeTable("Canonical",
		func(name string, fits map[string]string, misfits []string) {
			for raw, stored := range fits {
				value, ok := typedmetadata.Canonical(name, raw)
				Expect(ok).To(BeTrue(), "%s %q", name, raw)
				Expect(value).To(Equal(stored), "%s %q", name, raw)
				Expect(typedmetadata.Valid(name, stored)).To(BeTrue(), "%s %q", name, stored)
			}
			for _, raw := range misfits {
				Expect(typedmetadata.Valid(name, raw)).To(BeFalse(), "%s %q", name, raw)
			}
		},
		Entry("string", "string", map[string]string{"": "", " 5 ": " 5 "}, nil),
		Entry("boolean", "boolean", map[string]string{"true": "true", "false": "false", "1": "true", "0": "false"}, []string{"TRUE", "yes", ""}),
		Entry("int64", "int64", map[string]string{"5": "5", "+5": "5", "-07": "-7", "9223372036854775807": "9223372036854775807"}, []string{"9223372036854775808", "1.5", "1e3", "", "high", " 5"}),
		Entry("int32", "int32", map[string]string{"-2147483648": "-2147483648"}, []string{"2147483648"}),
		Entry("int16", "int16", map[string]string{"32767": "32767"}, []string{"32768"}),
		Entry("int8", "int8", map[string]string{"-128": "-128"}, []string{"128"}),
		Entry("uint8", "uint8", map[string]string{"255": "255", "+0": "0"}, []string{"256", "-1"}),
		Entry("double", "double", map[string]string{"5": "5", "1.50": "1.5", ".5": "0.5", "-1E-5": "-0.00001", "1E6": "1000000", "1e-7": "1e-07", "1e21": "1e+21", "INF": "INF", "+INF": "INF", "-INF": "-INF", "NaN": "NaN"}, []string{"inf", "0x10", "1_0", "", "1e999"}),
		Entry("float", "float", map[string]string{"0.1": "0.1", "1.5E3": "1500"}, []string{"1e39", "nan"}),
		Entry("decimal", "decimal", map[string]string{"5": "5", "+1.50": "1.50", ".5": "0.5", "5.": "5", "-007.10": "-7.10", "-0": "0", "123456789012345678901234567890.1": "123456789012345678901234567890.1"}, []string{"1e5", "INF", "", ".", "+"}),
		Entry("dateTime", "dateTime", map[string]string{"2026-12-28T10:00:00Z": "2026-12-28T10:00:00Z", "2026-12-28T10:00:00.5+01:00": "2026-12-28T10:00:00.5+01:00"}, []string{"2026-12-28T10:00:00", "2026-12-28", "2026-13-01T00:00:00Z", "2026-12-28T10:00:00,5Z", "2026-12-28T1:00:00Z", "2026-12-28T10:00:00+24:00"}),
		Entry("date", "date", map[string]string{"2026-12-28": "2026-12-28", "2024-02-29": "2024-02-29"}, []string{"2026-02-29", "2026-12-28Z", "28.12.2026", "2026-12-28T10:00:00Z"}),
		Entry("time", "time", map[string]string{"10:00:00": "10:00:00", "10:00:00.25": "10:00:00.25"}, []string{"25:00:00", "10:00", "10:00:00Z", "10:00:00,5", "1:00:00"}),
		Entry("duration", "duration", map[string]string{"P1D": "P1D", "PT1.5S": "PT1.5S", "-P3DT4H5M6S": "-P3DT4H5M6S"}, []string{"P", "PT", "1D", "P1S", "P1Y", "P1M"}),
		Entry("binary", "binary", map[string]string{"aGVsbG8=": "aGVsbG8", "aGVs bG8": "aGVsbG8", "+/8=": "-_8", "-_8": "-_8", "": ""}, []string{"*", "a", "QQ=", "QR==", "+_8="}),
		Entry("a type it does not know", "vector", nil, []string{"[1,2]", ""}),
		Entry("a type of another namespace", "{https://example.org/types}vector", nil, []string{"[1,2]"}),
		Entry("a type only XML Schema has", "unsignedInt", nil, []string{"5"}),
		Entry("list of strings", "string[]", map[string]string{`["rot","blau"]`: `["rot","blau"]`, `[]`: `[]`, `["a \"b\""]`: `["a \"b\""]`, `["rot & <blau>","a\nb"]`: `["rot & <blau>","a\nb"]`}, []string{`rot`, `[1]`, `[true]`, `null`, `[] []`}),
		Entry("list of int64", "int64[]", map[string]string{`[1,2]`: `[1,2]`, `["1","+2"]`: `[1,2]`, `[9223372036854775807]`: `[9223372036854775807]`}, []string{`[1.5]`, `[true]`, `["1","zwei"]`, `[9223372036854775808]`, `[null]`, `[[1]]`, `[1]]`, `[1]}`}),
		Entry("list of doubles", "double[]", map[string]string{`[1.50,"INF","NaN"]`: `[1.5,"INF","NaN"]`}, []string{`["high"]`}),
		Entry("list of decimals", "decimal[]", map[string]string{`[1.50,0.5]`: `[1.50,0.5]`}, []string{`[1e5]`}),
		Entry("list of booleans", "boolean[]", map[string]string{`[true,false]`: `[true,false]`}, []string{`["true"]`, `[1]`}),
		Entry("list of date-times", "dateTime[]", map[string]string{`["2026-12-28T10:00:00Z"]`: `["2026-12-28T10:00:00Z"]`}, []string{`["2026-12-28"]`, `[5]`}),
		Entry("list of a type it does not know", "vector[]", nil, []string{`[]`}),
		Entry("list of lists", "string[][]", nil, []string{`[]`}),
		Entry("position", "geoCoordinates", map[string]string{`{"latitude":52.5,"longitude":13.4}`: `{"latitude":52.5,"longitude":13.4}`, `{"longitude":13.4, "latitude":52.5, "altitude":34}`: `{"latitude":52.5,"longitude":13.4,"altitude":34}`}, []string{`{"latitude":52.5}`, `{"latitude":91,"longitude":0}`, `{"latitude":0,"longitude":181}`, `{"latitude":0,"longitude":0,"speed":1}`, `52.5,13.4`}),
	)

	DescribeTable("KindOf",
		func(name string, kind typedmetadata.Kind) {
			Expect(typedmetadata.KindOf(name)).To(Equal(kind))
		},
		Entry("string", "string", typedmetadata.KindString),
		Entry("dateTime", "dateTime", typedmetadata.KindString),
		Entry("decimal", "decimal", typedmetadata.KindNumber),
		Entry("uint8", "uint8", typedmetadata.KindNumber),
		Entry("double", "double", typedmetadata.KindNumber),
		Entry("boolean", "boolean", typedmetadata.KindBoolean),
		Entry("list of int64", "int64[]", typedmetadata.KindNumber),
		Entry("unknown", "vector", typedmetadata.KindString),
	)

	It("reads a binary value", func() {
		b, ok := typedmetadata.Bytes("aGVsbG8")
		Expect(ok).To(BeTrue())
		Expect(string(b)).To(Equal("hello"))
	})

	It("stores the items of a list", func() {
		raw, name, ok := typedmetadata.EncodeList("int64", []string{"1", "+2"})
		Expect(ok).To(BeTrue())
		Expect(raw).To(Equal(`[1,2]`))
		Expect(name).To(Equal("int64[]"))
		items, ok := typedmetadata.Items(name, raw)
		Expect(ok).To(BeTrue())
		Expect(items).To(Equal([]string{"1", "2"}))

		raw, name, ok = typedmetadata.EncodeList("string", nil)
		Expect(ok).To(BeTrue())
		Expect(raw).To(Equal(`[]`))
		Expect(name).To(Equal("string[]"))

		_, _, ok = typedmetadata.EncodeList("int64", []string{"1", "zwei"})
		Expect(ok).To(BeFalse())
		_, _, ok = typedmetadata.EncodeList("vector", []string{"1"})
		Expect(ok).To(BeFalse())
	})

	It("stores a position", func() {
		raw, name, ok := typedmetadata.EncodeGeo(typedmetadata.Geo{Latitude: 52.5, Longitude: 13.4, Altitude: new(34.0)})
		Expect(ok).To(BeTrue())
		Expect(raw).To(Equal(`{"latitude":52.5,"longitude":13.4,"altitude":34}`))
		Expect(name).To(Equal("geoCoordinates"))
		geo, ok := typedmetadata.ParseGeo(raw)
		Expect(ok).To(BeTrue())
		Expect(*geo.Altitude).To(Equal(34.0))

		_, _, ok = typedmetadata.EncodeGeo(typedmetadata.Geo{Latitude: 91})
		Expect(ok).To(BeFalse())
	})

	It("writes no type for a string", func() {
		Expect(typedmetadata.Normalize("string")).To(BeEmpty())
		Expect(typedmetadata.Normalize("int64")).To(Equal("int64"))
	})
})
