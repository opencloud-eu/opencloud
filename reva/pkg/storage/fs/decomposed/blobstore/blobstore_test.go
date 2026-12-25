// Copyright 2018-2021 CERN
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// In applying this license, CERN does not waive the privileges and immunities
// granted to it by virtue of its status as an Intergovernmental Organization
// or submit itself to any jurisdiction.

package blobstore_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"sync"

	"github.com/opencloud-eu/opencloud/reva/pkg/storage/fs/decomposed/blobstore"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"
	"github.com/opencloud-eu/opencloud/reva/tests/helpers"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Blobstore", func() {
	var (
		tmpRoot     string
		blobNode    *node.Node
		blobPath    string
		blobSrcFile string
		data        []byte

		bs *blobstore.Blobstore
	)

	BeforeEach(func() {
		var err error
		tmpRoot, err = helpers.TempDir("reva-unit-tests-*-root")
		Expect(err).ToNot(HaveOccurred())

		data = []byte("1234567890")
		blobNode = &node.Node{
			BaseNode: node.BaseNode{
				SpaceID: "wonderfullspace",
			},
			BlobID: "huuuuugeblob",
		}
		blobPath = path.Join(tmpRoot, "spaces", "wo", "nderfullspace", "blobs", "hu", "uu", "uu", "ge", "blob")

		blobSrcFile = path.Join(tmpRoot, "blobsrc")

		bs, err = blobstore.New(path.Join(tmpRoot))
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if tmpRoot != "" {
			os.RemoveAll(tmpRoot)
		}
	})

	It("creates the root directory if it doesn't exist", func() {
		_, err := os.Stat(path.Join(tmpRoot))
		Expect(err).ToNot(HaveOccurred())
	})

	Context("Blob upload", func() {
		Describe("Upload", func() {
			BeforeEach(func() {
				Expect(os.WriteFile(blobSrcFile, data, 0700)).To(Succeed())
			})
			It("writes the blob", func() {
				err := bs.Upload(blobNode, blobSrcFile, "")
				Expect(err).ToNot(HaveOccurred())

				writtenBytes, err := os.ReadFile(blobPath)
				Expect(err).ToNot(HaveOccurred())
				Expect(writtenBytes).To(Equal(data))
			})
		})
	})

	Context("with an existing blob", func() {
		BeforeEach(func() {
			Expect(os.MkdirAll(path.Dir(blobPath), 0700)).To(Succeed())
			Expect(os.WriteFile(blobPath, data, 0700)).To(Succeed())
		})

		Describe("Download", func() {
			It("cleans the key", func() {
				reader, err := bs.Download(blobNode)
				Expect(err).ToNot(HaveOccurred())

				readData, err := io.ReadAll(reader)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(data))
			})

			It("returns a reader to the blob", func() {
				reader, err := bs.Download(blobNode)
				Expect(err).ToNot(HaveOccurred())

				readData, err := io.ReadAll(reader)
				Expect(err).ToNot(HaveOccurred())
				Expect(readData).To(Equal(data))
			})
		})

		Describe("Delete", func() {
			It("deletes the blob", func() {
				_, err := os.Stat(blobPath)
				Expect(err).ToNot(HaveOccurred())

				err = bs.Delete(blobNode)
				Expect(err).ToNot(HaveOccurred())

				_, err = os.Stat(blobPath)
				Expect(err).To(HaveOccurred())
			})

			It("removes the empty folders of the blob but keeps the blobs folder of the space", func() {
				Expect(bs.Delete(blobNode)).To(Succeed())

				blobsDir := path.Join(tmpRoot, "spaces", "wo", "nderfullspace", "blobs")
				_, err := os.Stat(path.Join(blobsDir, "hu"))
				Expect(os.IsNotExist(err)).To(BeTrue())
				_, err = os.Stat(blobsDir)
				Expect(err).ToNot(HaveOccurred())
			})
		})
	})

	Context("when blobs in the same folder are deleted at the same time", func() {
		It("uploads every blob", func() {
			const rounds = 2000
			blobNodeFor := func(id string) *node.Node {
				return &node.Node{BaseNode: node.BaseNode{SpaceID: "wonderfullspace"}, BlobID: "racedblob" + id}
			}
			hammer := func(id string, upload func(n *node.Node, round int) error) error {
				n := blobNodeFor(id)
				for round := range rounds {
					if err := upload(n, round); err != nil {
						return fmt.Errorf("round %d: %w", round, err)
					}
					if err := bs.Delete(n); err != nil {
						return fmt.Errorf("round %d: %w", round, err)
					}
				}
				return nil
			}

			errs := make(chan error, 3)
			var wg sync.WaitGroup
			wg.Go(func() {
				errs <- hammer("a", func(n *node.Node, round int) error {
					src := path.Join(tmpRoot, fmt.Sprintf("src-a-%d", round))
					if err := os.WriteFile(src, data, 0600); err != nil {
						return err
					}
					return bs.Upload(n, src, "")
				})
			})
			wg.Go(func() {
				errs <- hammer("b", func(n *node.Node, _ int) error {
					return bs.UploadFromReader(n, bytes.NewReader(data), int64(len(data)))
				})
			})
			wg.Go(func() {
				errs <- hammer("c", func(n *node.Node, _ int) error {
					return bs.UploadFromReader(n, bytes.NewReader(data), int64(len(data)))
				})
			})
			wg.Wait()
			close(errs)
			for err := range errs {
				Expect(err).ToNot(HaveOccurred())
			}
		})
	})

})
