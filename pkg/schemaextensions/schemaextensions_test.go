package schemaextensions_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/schemaextensions"
	revaschema "github.com/opencloud-eu/reva/v3/pkg/schemaextensions"
)

func TestSchemaExtensions(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Schema Extensions Suite")
}

var _ = Describe("Load", func() {
	It("collects the definitions of all files a pattern matches", func() {
		schema, err := schemaextensions.Load([]string{"testdata/apps/*/extensions.yaml"})
		Expect(err).NotTo(HaveOccurred())

		ids := []string{}
		for _, d := range schema.Definitions() {
			ids = append(ids, d.ID)
		}
		Expect(ids).To(Equal([]string{"contoso_project", "acme_review"}))

		status, err := schema.Property("contoso_project", "status")
		Expect(err).NotTo(HaveOccurred())
		Expect(status.FullText).To(BeTrue())

		review, _ := schema.Definition("acme_review")
		Expect(review.Status).To(Equal(revaschema.StatusDeprecated))
		site, err := schema.Property("acme_review", "site")
		Expect(err).NotTo(HaveOccurred())
		Expect(site.Deprecated).To(BeTrue())
	})

	It("is empty without a location", func() {
		schema, err := schemaextensions.Load(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(schema.Definitions()).To(BeEmpty())
	})

	It("ignores a pattern without matches", func() {
		schema, err := schemaextensions.Load([]string{"testdata/none/*/extensions.yaml", " "})
		Expect(err).NotTo(HaveOccurred())
		Expect(schema.Definitions()).To(BeEmpty())
	})

	It("fails for a path to a missing file", func() {
		_, err := schemaextensions.Load([]string{"testdata/apps/missing.yaml"})
		Expect(err).To(HaveOccurred())
	})

	It("names the file of an unknown key", func() {
		_, err := schemaextensions.Load([]string{"testdata/broken/typo.yaml"})
		Expect(err).To(MatchError(ContainSubstring("testdata/broken/typo.yaml")))
		Expect(err).To(MatchError(ContainSubstring("fulltext")))
	})

	It("fails when two files define the same id", func() {
		_, err := schemaextensions.Load([]string{"testdata/apps/project/extensions.yaml", "testdata/broken/duplicate.yaml"})
		Expect(err).To(MatchError(revaschema.ErrSchema))
	})
})
