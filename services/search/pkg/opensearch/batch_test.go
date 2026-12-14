package opensearch_test

import (
	"context"
	"errors"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/opencloud-eu/opencloud/pkg/log"
	"github.com/opencloud-eu/opencloud/services/search/internal/opensearchtest"
	"github.com/opencloud-eu/opencloud/services/search/pkg/opensearch"
	"github.com/opencloud-eu/opencloud/services/search/pkg/search"
)

// changedMeanwhile returns the ids of the *ChangedMeanwhileError in err
func changedMeanwhile(err error) []string {
	if changed, ok := errors.AsType[*search.ChangedMeanwhileError](err); ok {
		return changed.IDs
	}
	return nil
}

var _ = Describe("Batch", func() {
	Describe("Upsert with the version seen", func() {
		const indexName = "opencloud-test-batch-upsert-version"

		var (
			tc       *opensearchtest.TestClient
			backend  *opensearch.Backend
			physical = opensearch.VersionedIndexName(indexName)
			document = opensearchtest.Testdata.Resources.File
		)

		BeforeEach(func() {
			tc = opensearchtest.NewDefaultTestClient(GinkgoTB(), defaultConfig.Engine.OpenSearch.Client)
			tc.Require.IndicesReset([]string{physical})
			deleteIndexOnCleanup(tc, physical)

			var err error
			backend, err = opensearch.NewBackend(context.Background(), indexName, tc.Client(), log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
		})

		It("creates the document when none was seen", func() {
			Expect(backend.Upsert(document.ID, document, search.DocVersion{})).To(Succeed())

			_, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
		})

		It("refuses to create the document when one was written meanwhile", func() {
			Expect(backend.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())

			err := backend.Upsert(document.ID, document, search.DocVersion{})
			Expect(changedMeanwhile(err)).To(ConsistOf(document.ID))
			Expect(err).To(BeAssignableToTypeOf(&search.ChangedMeanwhileError{}), "nothing else failed")
		})

		It("writes the document while it is at the version seen", func() {
			Expect(backend.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())
			_, seen, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())

			renamed := document
			renamed.Name = "renamed.pdf"
			Expect(backend.Upsert(renamed.ID, renamed, seen)).To(Succeed())

			r, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Name).To(Equal("renamed.pdf"))
		})

		It("refuses the document that changed after the version seen and keeps the change", func() {
			Expect(backend.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())
			_, seen, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(backend.Update(context.Background(), document.ID, search.MetadataUpdate{Tags: []string{"alpha"}})).To(Succeed())

			err = backend.Upsert(document.ID, document, seen)
			Expect(changedMeanwhile(err)).To(ConsistOf(document.ID))

			r, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Tags).To(ConsistOf("alpha"))
		})

		It("reports the refusals of the pushes a full batch makes on its own", func() {
			Expect(backend.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())

			batch, err := opensearch.NewBatch(tc.Client(), physical, 1)
			Expect(err).ToNot(HaveOccurred())
			Expect(batch.Upsert(document.ID, document, search.DocVersion{})).To(Succeed(), "the push of the full batch keeps the refusal")

			Expect(changedMeanwhile(batch.Push())).To(ConsistOf(document.ID))
			Expect(batch.Push()).To(Succeed(), "a push reports each refusal once")
		})
	})

	Describe("Push", func() {
		var tc *opensearchtest.TestClient

		BeforeEach(func() {
			tc = opensearchtest.NewDefaultTestClient(GinkgoTB(), defaultConfig.Engine.OpenSearch.Client)
		})

		It("reports the documents the bulk API rejected", func() {
			const indexName = "opencloud-test-batch-push-rejected"
			tc.Require.IndicesReset([]string{indexName})
			deleteIndexOnCleanup(tc, indexName)

			// Name is a string, mapping it as a long makes every document fail to parse.
			tc.Require.IndicesCreate(indexName, strings.NewReader(`{"mappings":{"properties":{"Name":{"type":"long"}}}}`))

			batch, err := opensearch.NewBatch(tc.Client(), indexName, 10)
			Expect(err).ToNot(HaveOccurred())

			document := opensearchtest.Testdata.Resources.File
			Expect(batch.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())

			err = batch.Push()
			Expect(err).To(MatchError(ContainSubstring(document.ID)))
			Expect(err).To(MatchError(ContainSubstring("mapper_parsing_exception")))
			tc.Require.IndicesCount([]string{indexName}, nil, 0)
		})

		It("keeps executing the operations queued after a rejected bulk", func() {
			const indexName = "opencloud-test-batch-push-continue"
			tc.Require.IndicesReset([]string{indexName})
			deleteIndexOnCleanup(tc, indexName)

			tc.Require.IndicesCreate(indexName, strings.NewReader(opensearch.IndexManagerLatest.String()))

			seed, err := opensearch.NewBatch(tc.Client(), indexName, 10)
			Expect(err).ToNot(HaveOccurred())
			document := opensearchtest.Testdata.Resources.File
			Expect(seed.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())
			Expect(seed.Push()).To(Succeed())

			batch, err := opensearch.NewBatch(tc.Client(), indexName, 10)
			Expect(err).ToNot(HaveOccurred())

			// OpenSearch rejects ids longer than 512 bytes per item, the bulk itself goes through.
			rejectedID := strings.Repeat("x", 513)
			Expect(batch.Upsert(rejectedID, document, search.AnyDocVersion)).To(Succeed())
			Expect(batch.Delete(document.ID)).To(Succeed())
			sibling := document
			sibling.ID = "1$1!4"
			Expect(batch.Upsert(sibling.ID, sibling, search.AnyDocVersion)).To(Succeed())

			err = batch.Push()
			Expect(err).To(MatchError(ContainSubstring(rejectedID)))
			Expect(err).ToNot(MatchError(ContainSubstring(sibling.ID)))
			tc.Require.IndicesCount([]string{indexName}, nil, 2)
			tc.Require.IndicesCount([]string{indexName}, strings.NewReader(`{"query":{"term":{"Deleted":true}}}`), 1)
		})

		It("pushes the documents the bulk API accepted", func() {
			const indexName = "opencloud-test-batch-push-accepted"
			tc.Require.IndicesReset([]string{indexName})
			deleteIndexOnCleanup(tc, indexName)

			tc.Require.IndicesCreate(indexName, strings.NewReader(opensearch.IndexManagerLatest.String()))

			batch, err := opensearch.NewBatch(tc.Client(), indexName, 10)
			Expect(err).ToNot(HaveOccurred())

			document := opensearchtest.Testdata.Resources.File
			Expect(batch.Upsert(document.ID, document, search.AnyDocVersion)).To(Succeed())
			Expect(batch.Push()).To(Succeed())

			tc.Require.IndicesCount([]string{indexName}, nil, 1)
		})
	})
})
