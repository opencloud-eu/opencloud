package opensearch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	opensearchgo "github.com/opensearch-project/opensearch-go/v4"
	opensearchgoAPI "github.com/opensearch-project/opensearch-go/v4/opensearchapi"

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

// failingUpdateByQuery fails every update by query with 503
type failingUpdateByQuery struct{}

func (failingUpdateByQuery) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/_update_by_query") {
		return &http.Response{
			StatusCode: http.StatusServiceUnavailable,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":"unavailable","status":503}`)),
			Request:    req,
		}, nil
	}
	return http.DefaultTransport.RoundTrip(req)
}

// requestRecorder records the paths and bodies of the requests
type requestRecorder struct {
	paths  []string
	bodies []string
}

func (r *requestRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	r.paths = append(r.paths, req.URL.Path)
	var body []byte
	if req.Body != nil {
		var err error
		if body, err = io.ReadAll(req.Body); err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
	}
	r.bodies = append(r.bodies, string(body))
	return http.DefaultTransport.RoundTrip(req)
}

var _ = Describe("Batch", func() {
	Describe("trash of a resource that isn't indexed yet", func() {
		const indexName = "opencloud-test-batch-trashed-stub"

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
			Expect(backend.Delete(document.ID)).To(MatchError(search.ErrResourceNotFound), "the index didn't have it")
		})

		It("makes a space walk that read the resource before fail to create it", func() {
			err := backend.Upsert(document.ID, document, search.DocVersion{})
			Expect(changedMeanwhile(err)).To(ConsistOf(document.ID))

			r, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
			Expect(r.RootID).To(Equal(document.RootID))
			Expect(r.Path).To(BeEmpty())
		})

		It("reports a failed record of the trash as a failure, not as a resource the index doesn't have", func() {
			_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
				Indices: []string{physical},
				Body:    strings.NewReader(`{"index":{"blocks":{"write":true}}}`),
			})
			Expect(err).ToNot(HaveOccurred())
			DeferCleanup(func() {
				_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
					Indices: []string{physical},
					Body:    strings.NewReader(`{"index":{"blocks":{"write":false}}}`),
				})
				Expect(err).ToNot(HaveOccurred())
			})

			err = backend.Delete("1$2!other")
			Expect(err).To(HaveOccurred())
			Expect(err).ToNot(MatchError(search.ErrResourceNotFound))
		})

		It("leaves the record of the trash alone when it is trashed again", func() {
			Expect(backend.Delete(document.ID)).To(Succeed())

			r, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
		})

		It("is marked deleted when a space walk wrote it, before a search sees it", func() {
			Expect(backend.Purge(document.ID, false)).To(Succeed())
			// the walk's write is only searchable after the next refresh
			_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
				Indices: []string{physical},
				Body:    strings.NewReader(`{"index":{"refresh_interval":"30s"}}`),
			})
			Expect(err).ToNot(HaveOccurred())
			body, err := json.Marshal(document)
			Expect(err).ToNot(HaveOccurred())
			_, err = tc.Client().Index(context.Background(), opensearchgoAPI.IndexReq{
				Index:      physical,
				DocumentID: document.ID,
				Body:       bytes.NewReader(body),
			})
			Expect(err).ToNot(HaveOccurred())

			Expect(backend.Delete(document.ID)).To(Succeed())

			r, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
			Expect(r.Path).To(Equal(document.Path))
		})

		DescribeTable("forgets the record so that the next space walk indexes the resource",
			func(forget func() error) {
				Expect(forget()).To(Succeed())

				_, _, err := backend.Get(context.Background(), document.ID)
				Expect(err).To(MatchError(search.ErrResourceNotFound))
			},
			Entry("when it is restored", func() error { return backend.Restore(document.ID) }),
			Entry("when it is moved", func() error { return backend.Move(document.ID, document.ParentID, "./moved.jpg") }),
			Entry("when it is purged", func() error { return backend.Purge(document.ID, false) }),
		)

		It("is purged with the trash of its space, the space stays", func() {
			root := search.Resource{ID: document.RootID, RootID: document.RootID, Path: ".", Type: 2}
			Expect(backend.Upsert(root.ID, root, search.AnyDocVersion)).To(Succeed())

			Expect(backend.Purge(root.ID, true)).To(Succeed())

			_, _, err := backend.Get(context.Background(), document.ID)
			Expect(err).To(MatchError(search.ErrResourceNotFound))
			_, _, err = backend.Get(context.Background(), root.ID)
			Expect(err).ToNot(HaveOccurred())
		})
	})

	Describe("a child a space walk creates in a folder trashed meanwhile", func() {
		const indexName = "opencloud-test-batch-trashed-parent"

		var (
			backend *opensearch.Backend
			folder  = search.Resource{ID: "1$2!folder", RootID: "1$2!2", ParentID: "1$2!2", Path: "./folder", Type: 2}
			child   = search.Resource{ID: "1$2!child", RootID: "1$2!2", ParentID: folder.ID, Path: "./folder/child.txt", Type: 1}
			walk    search.BatchOperator
		)

		BeforeEach(func() {
			physical := opensearch.VersionedIndexName(indexName)
			tc := opensearchtest.NewDefaultTestClient(GinkgoTB(), defaultConfig.Engine.OpenSearch.Client)
			tc.Require.IndicesReset([]string{physical})
			deleteIndexOnCleanup(tc, physical)

			var err error
			backend, err = opensearch.NewBackend(context.Background(), indexName, tc.Client(), log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
			walk, err = backend.NewBatch(10)
			Expect(err).ToNot(HaveOccurred())
		})

		It("is marked deleted when the folder was indexed", func() {
			Expect(backend.Upsert(folder.ID, folder, search.AnyDocVersion)).To(Succeed())
			Expect(walk.Upsert(child.ID, child, search.DocVersion{})).To(Succeed())

			Expect(backend.Delete(folder.ID)).To(Succeed())
			Expect(walk.Push()).To(Succeed())

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
		})

		It("is marked deleted when the folder is new too", func() {
			Expect(walk.Upsert(folder.ID, folder, search.DocVersion{})).To(Succeed())
			Expect(walk.Upsert(child.ID, child, search.DocVersion{})).To(Succeed())

			Expect(backend.Delete(folder.ID)).To(MatchError(search.ErrResourceNotFound))
			Expect(changedMeanwhile(walk.Push())).To(ConsistOf(folder.ID))

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
		})

		It("is marked deleted with its own children in one request", func() {
			sub := search.Resource{ID: "1$2!sub", RootID: "1$2!2", ParentID: folder.ID, Path: "./folder/sub", Type: 2}
			grandchild := search.Resource{ID: "1$2!grandchild", RootID: "1$2!2", ParentID: sub.ID, Path: "./folder/sub/grandchild.txt", Type: 1}
			requests := &requestRecorder{}
			cfg := defaultConfig.Engine.OpenSearch.Client
			client, err := opensearchgoAPI.NewClient(opensearchgoAPI.Config{Client: opensearchgo.Config{
				Addresses: cfg.Addresses, Username: cfg.Username, Password: cfg.Password, Transport: requests,
			}})
			Expect(err).ToNot(HaveOccurred())
			walk, err := opensearch.NewBatch(client, opensearch.VersionedIndexName(indexName), 10)
			Expect(err).ToNot(HaveOccurred())

			Expect(backend.Upsert(folder.ID, folder, search.AnyDocVersion)).To(Succeed())
			for _, r := range []search.Resource{child, sub, grandchild} {
				Expect(walk.Upsert(r.ID, r, search.DocVersion{})).To(Succeed())
			}

			Expect(backend.Delete(folder.ID)).To(Succeed())
			Expect(walk.Push()).To(Succeed())

			for _, r := range []search.Resource{child, sub, grandchild} {
				got, _, err := backend.Get(context.Background(), r.ID)
				Expect(err).ToNot(HaveOccurred())
				Expect(got.Deleted).To(BeTrue(), r.ID)
			}
			Expect(requests.paths).To(HaveExactElements(HaveSuffix("/_bulk"), HaveSuffix("/_mget"), HaveSuffix("/_bulk")))
			Expect(strings.Count(requests.bodies[1], folder.ID)).To(Equal(1), "each parent is looked up once")
		})

		It("stays live in a live folder", func() {
			Expect(walk.Upsert(folder.ID, folder, search.DocVersion{})).To(Succeed())
			Expect(walk.Upsert(child.ID, child, search.DocVersion{})).To(Succeed())
			Expect(walk.Push()).To(Succeed())

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeFalse())
		})
	})

	Describe("trash of a folder", func() {
		const indexName = "opencloud-test-batch-trash-folder"

		var (
			tc       *opensearchtest.TestClient
			backend  *opensearch.Backend
			physical = opensearch.VersionedIndexName(indexName)
			folder   = search.Resource{ID: "1$2!folder", RootID: "1$2!2", ParentID: "1$2!2", Path: "./folder", Type: 2}
			child    = search.Resource{ID: "1$2!child", RootID: "1$2!2", ParentID: folder.ID, Path: "./folder/child.txt", Type: 1}
		)

		BeforeEach(func() {
			tc = opensearchtest.NewDefaultTestClient(GinkgoTB(), defaultConfig.Engine.OpenSearch.Client)
			tc.Require.IndicesReset([]string{physical})
			deleteIndexOnCleanup(tc, physical)

			var err error
			backend, err = opensearch.NewBackend(context.Background(), indexName, tc.Client(), log.NopLogger())
			Expect(err).ToNot(HaveOccurred())
			Expect(backend.Upsert(folder.ID, folder, search.AnyDocVersion)).To(Succeed())
			Expect(backend.Upsert(child.ID, child, search.AnyDocVersion)).To(Succeed())
		})

		It("marks a descendant deleted that was written while the trash ran", func() {
			// the child's write isn't refreshed when the trash starts, the trash
			// keeps it (a version conflict is covered by the restore below)
			_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
				Indices: []string{physical},
				Body:    strings.NewReader(`{"index":{"refresh_interval":"-1"}}`),
			})
			Expect(err).ToNot(HaveOccurred())
			_, err = tc.Client().Update(context.Background(), opensearchgoAPI.UpdateReq{
				Index:      physical,
				DocumentID: child.ID,
				Body:       strings.NewReader(`{"doc":{"Tags":["alpha"]}}`),
			})
			Expect(err).ToNot(HaveOccurred())

			Expect(backend.Delete(folder.ID)).To(Succeed())

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
			Expect(r.Tags).To(ConsistOf("alpha"))
		})

		It("marks a file deleted without an update by query", func() {
			cfg := defaultConfig.Engine.OpenSearch.Client
			client, err := opensearchgoAPI.NewClient(opensearchgoAPI.Config{Client: opensearchgo.Config{
				Addresses: cfg.Addresses, Username: cfg.Username, Password: cfg.Password, Transport: failingUpdateByQuery{},
			}})
			Expect(err).ToNot(HaveOccurred())
			trash, err := opensearch.NewBatch(client, physical, 10)
			Expect(err).ToNot(HaveOccurred())
			Expect(trash.Delete(child.ID)).To(Succeed())
			Expect(trash.Push()).To(Succeed())

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
		})

		It("restores a descendant that was written while the restore ran", func() {
			Expect(backend.Delete(folder.ID)).To(Succeed())

			// the restore reads the documents through a search, which sees the
			// child only as it was at the last refresh: its write fails with a
			// version conflict, as one of a space walk during the restore does
			_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
				Indices: []string{physical},
				Body:    strings.NewReader(`{"index":{"refresh_interval":"-1"}}`),
			})
			Expect(err).ToNot(HaveOccurred())
			_, err = tc.Client().Update(context.Background(), opensearchgoAPI.UpdateReq{
				Index:      physical,
				DocumentID: child.ID,
				Body:       strings.NewReader(`{"doc":{"Tags":["alpha"]}}`),
			})
			Expect(err).ToNot(HaveOccurred())

			Expect(backend.Restore(folder.ID)).To(Succeed())

			r, _, err := backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeFalse())
			Expect(r.Tags).To(ConsistOf("alpha"))
		})

		It("restores a folder and a descendant that were both written while the restore ran", func() {
			Expect(backend.Delete(folder.ID)).To(Succeed())

			// every document the restore matches is a version conflict, so a run
			// writes nothing and OpenSearch doesn't refresh the index on its own
			_, err := tc.Client().Indices.Settings.Put(context.Background(), opensearchgoAPI.SettingsPutReq{
				Indices: []string{physical},
				Body:    strings.NewReader(`{"index":{"refresh_interval":"-1"}}`),
			})
			Expect(err).ToNot(HaveOccurred())
			for _, id := range []string{folder.ID, child.ID} {
				_, err = tc.Client().Update(context.Background(), opensearchgoAPI.UpdateReq{
					Index:      physical,
					DocumentID: id,
					Body:       strings.NewReader(`{"doc":{"Tags":["alpha"]}}`),
				})
				Expect(err).ToNot(HaveOccurred())
			}

			Expect(backend.Restore(folder.ID)).To(Succeed())

			for _, id := range []string{folder.ID, child.ID} {
				r, _, err := backend.Get(context.Background(), id)
				Expect(err).ToNot(HaveOccurred())
				Expect(r.Deleted).To(BeFalse(), id)
				Expect(r.Tags).To(ConsistOf("alpha"), id)
			}
		})

		It("marks the folder deleted before its descendants", func() {
			// a space walk looks up the parents of the documents it created and
			// sees the trash of the folder at once, even if the update of the
			// descendants is still running, or fails as here
			cfg := defaultConfig.Engine.OpenSearch.Client
			client, err := opensearchgoAPI.NewClient(opensearchgoAPI.Config{Client: opensearchgo.Config{
				Addresses: cfg.Addresses, Username: cfg.Username, Password: cfg.Password, Transport: failingUpdateByQuery{},
			}})
			Expect(err).ToNot(HaveOccurred())
			trash, err := opensearch.NewBatch(client, physical, 10)
			Expect(err).ToNot(HaveOccurred())
			Expect(trash.Delete(folder.ID)).To(Succeed())

			Expect(trash.Push()).ToNot(Succeed())

			r, _, err := backend.Get(context.Background(), folder.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeTrue())
			r, _, err = backend.Get(context.Background(), child.ID)
			Expect(err).ToNot(HaveOccurred())
			Expect(r.Deleted).To(BeFalse())
		})
	})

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
