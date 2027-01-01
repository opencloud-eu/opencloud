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
		Entry("double", "double", map[string]string{"5": "5", "+5": "5", "-07": "-7", "1.50": "1.5", ".5": "0.5", "-1E-5": "-0.00001", "1E6": "1000000", "1e-7": "1e-07", "1e21": "1e+21"}, []string{"inf", "INF", "NaN", "0x10", "1_0", "", "1e999", "high", " 5"}),
		Entry("a type it does not know", "vector", nil, []string{"[1,2]", ""}),
		Entry("a type only XML Schema has", "dateTime", nil, []string{"2026-12-28T10:00:00Z"}),
		Entry("list of strings", "string[]", map[string]string{`["rot","blau"]`: `["rot","blau"]`, `[]`: `[]`, `["a \"b\""]`: `["a \"b\""]`, `["rot & <blau>","a\nb"]`: `["rot & <blau>","a\nb"]`}, []string{`rot`, `[1]`, `[true]`, `null`, `[] []`}),
		Entry("list of doubles", "double[]", map[string]string{`[1,2]`: `[1,2]`, `[1.50,1E3]`: `[1.5,1000]`}, []string{`["1"]`, `[true]`, `[null]`, `[[1]]`, `[1]]`, `[1]}`}),
		Entry("list of booleans", "boolean[]", map[string]string{`[true,false]`: `[true,false]`}, []string{`["true"]`, `[1]`}),
		Entry("list of a type it does not know", "vector[]", nil, []string{`[]`}),
		Entry("list of lists", "string[][]", nil, []string{`[]`}),
	)

	It("stores the items of a list", func() {
		raw, name, ok := typedmetadata.EncodeList("double", []string{"1", "+2"})
		Expect(ok).To(BeTrue())
		Expect(raw).To(Equal(`[1,2]`))
		Expect(name).To(Equal("double[]"))
		items, ok := typedmetadata.Items(name, raw)
		Expect(ok).To(BeTrue())
		Expect(items).To(Equal([]string{"1", "2"}))

		raw, name, ok = typedmetadata.EncodeList("string", nil)
		Expect(ok).To(BeTrue())
		Expect(raw).To(Equal(`[]`))
		Expect(name).To(Equal("string[]"))

		_, _, ok = typedmetadata.EncodeList("double", []string{"1", "zwei"})
		Expect(ok).To(BeFalse())
		_, _, ok = typedmetadata.EncodeList("vector", []string{"1"})
		Expect(ok).To(BeFalse())
	})

	It("writes no type for a string", func() {
		Expect(typedmetadata.Normalize("string")).To(BeEmpty())
		Expect(typedmetadata.Normalize("double")).To(Equal("double"))
	})
})
