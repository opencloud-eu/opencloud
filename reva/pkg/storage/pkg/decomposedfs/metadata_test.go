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

package decomposedfs_test

import (
	"fmt"
	"sync"
	"time"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/metadata/prefixes"
	helpers "github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/testhelpers"
	"github.com/opencloud-eu/opencloud/reva/pkg/typedmetadata"
	"github.com/stretchr/testify/mock"
)

var _ = Describe("SetArbitraryMetadata", func() {
	var (
		env *helpers.DecomposedTestEnv
		ref *provider.Reference
	)

	JustBeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())

		ref = &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1/file1",
		}
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	Context("with sufficient permissions", func() {
		It("sets arbitrary metadata attributes", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar", "baz": "qux"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())

			foo, err := n.XattrString(env.Ctx, prefixes.MetadataPrefix+"foo")
			Expect(err).ToNot(HaveOccurred())
			Expect(foo).To(Equal("bar"))

			baz, err := n.XattrString(env.Ctx, prefixes.MetadataPrefix+"baz")
			Expect(err).ToNot(HaveOccurred())
			Expect(baz).To(Equal("qux"))
		})

		It("sets the mtime", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"mtime": "1600000000.0"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())

			mtime, err := n.XattrString(env.Ctx, prefixes.MTimeAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(mtime).To(Equal(time.Unix(1600000000, 0).UTC().Format(time.RFC3339Nano)))

			// mtime must not be persisted as a plain metadata attribute
			_, err = n.XattrString(env.Ctx, prefixes.MetadataPrefix+"mtime")
			Expect(err).To(HaveOccurred())
		})

		It("sets the etag", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"etag": "abcdef"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())

			etag, err := n.XattrString(env.Ctx, prefixes.TmpEtagAttr)
			Expect(err).ToNot(HaveOccurred())
			Expect(etag).To(Equal("\"abcdef\""))

			// etag must not be persisted as a plain metadata attribute
			_, err = n.XattrString(env.Ctx, prefixes.MetadataPrefix+"etag")
			Expect(err).To(HaveOccurred())
		})

		It("only propagates when the metadata actually changes", func() {
			parentRef := &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/dir1",
			}
			// tmtimeOf reads the tree mtime the propagator bumps whenever it runs.
			tmtimeOf := func() time.Time {
				p, err := env.Lookup.NodeFromResource(env.Ctx, parentRef)
				Expect(err).ToNot(HaveOccurred())
				t, err := p.GetTMTime(env.Ctx)
				Expect(err).ToNot(HaveOccurred())
				return t
			}

			// initial write changes the metadata and therefore propagates
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			afterChange := tmtimeOf()

			// writing the same value must not propagate -> tmtime stays byte-identical,
			// independent of the clock, because propagation is skipped entirely
			_, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(tmtimeOf()).To(BeTemporally("==", afterChange))

			// sanity check: an actual change does propagate. Each iteration writes a
			// distinct value to force a change, so the tmtime advances as soon as the
			// clock has moved past afterChange - no fixed sleep required.
			i := 0
			Eventually(func() time.Time {
				i++
				_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
					Metadata: map[string]string{"foo": fmt.Sprintf("baz%d", i)},
				}, nil)
				Expect(err).ToNot(HaveOccurred())
				return tmtimeOf()
			}).Should(BeTemporally(">", afterChange))
		})
	})

	Context("reporting the written keys", func() {
		It("reports only the keys that were actually written", func() {
			result, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar", "baz": "qux"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result).ToNot(BeNil())
			Expect(result.SpaceOwner.GetOpaqueId()).To(Equal(env.Owner.GetId().GetOpaqueId()))
			Expect(result.ChangedKeys).To(ConsistOf("foo", "baz"))
			Expect(result.RemovedKeys).To(BeEmpty())

			result, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar", "baz": "changed"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(ConsistOf("baz"))
		})

		It("reports nothing when the values did not change", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			result, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result).ToNot(BeNil())
			Expect(result.ChangedKeys).To(BeEmpty())
		})

		It("counts mtime and etag as changed keys", func() {
			result, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"mtime": "1700000000", "etag": "abc"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(ConsistOf("mtime", "etag"))
		})
	})

	Context("with a type", func() {
		stat := func() (map[string]string, map[string]string) {
			ri, err := env.Fs.GetMD(env.Ctx, ref, []string{"*"}, []string{"*"})
			Expect(err).ToNot(HaveOccurred())
			return ri.GetArbitraryMetadata().GetMetadata(), typedmetadata.TypesFromOpaque(ri.GetOpaque())
		}
		typeAttr := func(key string) (string, error) {
			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			return n.XattrString(env.Ctx, prefixes.MetadataTypePrefix+key)
		}

		It("stores the type next to the unchanged value", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5", "note": "5"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())

			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())
			raw, err := n.XattrString(env.Ctx, prefixes.MetadataPrefix+"priority")
			Expect(err).ToNot(HaveOccurred())
			Expect(raw).To(Equal("5"))
			Expect(typeAttr("priority")).To(Equal("double"))
			_, err = typeAttr("note")
			Expect(err).To(HaveOccurred())

			md, types := stat()
			Expect(md).To(HaveKeyWithValue("priority", "5"))
			Expect(md).To(HaveKeyWithValue("note", "5"))
			Expect(types).To(Equal(map[string]string{"priority": "double"}))
		})

		It("keeps a value and its type together when two writers race", func() {
			writers := map[string]string{"5": "double", "high": ""}
			for round := 0; round < 20; round++ {
				wg := sync.WaitGroup{}
				for value, typeName := range writers {
					wg.Add(1)
					go func() {
						defer GinkgoRecover()
						defer wg.Done()
						_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
							Metadata: map[string]string{"priority": value},
						}, map[string]string{"priority": typeName})
						Expect(err).ToNot(HaveOccurred())
					}()
				}
				wg.Wait()

				md, types := stat()
				Expect(types["priority"]).To(Equal(writers[md["priority"]]))
			}
		})

		It("reads a value written without a type as a string", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"legacy": "n:5"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			md, types := stat()
			Expect(md).To(HaveKeyWithValue("legacy", "n:5"))
			Expect(types).To(BeEmpty())
		})

		It("stores no type for a string", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"note": "hello"},
			}, map[string]string{"note": "string"})
			Expect(err).ToNot(HaveOccurred())

			_, err = typeAttr("note")
			Expect(err).To(HaveOccurred())
			_, types := stat()
			Expect(types).To(BeEmpty())
		})

		It("stores the name of a type it does not know", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"embedding": "[0.1,0.2]"},
			}, map[string]string{"embedding": "com.example.vector"})
			Expect(err).ToNot(HaveOccurred())

			_, types := stat()
			Expect(types).To(Equal(map[string]string{"embedding": "com.example.vector"}))
		})

		It("drops the type when the value is written again without one", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())

			result, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "high"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(ConsistOf("priority"))

			_, err = typeAttr("priority")
			Expect(err).To(HaveOccurred())
			md, types := stat()
			Expect(md).To(HaveKeyWithValue("priority", "high"))
			Expect(types).To(BeEmpty())
		})

		It("reports a key as changed when only its type changes", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())

			result, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(ConsistOf("priority"))
			_, types := stat()
			Expect(types).To(Equal(map[string]string{"priority": "double"}))

			result, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(BeEmpty())

			result, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, nil)
			Expect(err).ToNot(HaveOccurred())
			Expect(result.ChangedKeys).To(ConsistOf("priority"))
			_, types = stat()
			Expect(types).To(BeEmpty())
		})

		It("removes the type with the value", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"priority": "5"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())

			result, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"priority"})
			Expect(err).ToNot(HaveOccurred())
			Expect(result.RemovedKeys).To(ConsistOf("priority"))

			_, err = typeAttr("priority")
			Expect(err).To(HaveOccurred())
			md, types := stat()
			Expect(md).ToNot(HaveKey("priority"))
			Expect(types).To(BeEmpty())
		})

		It("ignores a type without a value", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"note": "hello"},
			}, map[string]string{"priority": "double"})
			Expect(err).ToNot(HaveOccurred())

			_, err = typeAttr("priority")
			Expect(err).To(HaveOccurred())
			_, types := stat()
			Expect(types).To(BeEmpty())
		})
	})

	Context("with insufficient permissions", func() {
		It("denies setting metadata but reveals the resource when the user may stat", func() {
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{
				Stat: true,
			}, nil)

			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).To(MatchError(ContainSubstring("permission denied")))
		})

		It("hides the resource when the user may not even stat", func() {
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Unset()
			env.Permissions.On("AssemblePermissions", mock.Anything, mock.Anything).Return(&provider.ResourcePermissions{}, nil)

			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).To(MatchError(ContainSubstring("not found")))
		})
	})

	Context("with a non existing resource", func() {
		It("returns not found", func() {
			_, err := env.Fs.SetArbitraryMetadata(env.Ctx, &provider.Reference{
				ResourceId: env.SpaceRootRes,
				Path:       "/does-not-exist",
			}, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).To(MatchError(ContainSubstring("not found")))
		})
	})

	Context("with a locked resource", func() {
		It("refuses to set metadata without the matching lock", func() {
			n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
			Expect(err).ToNot(HaveOccurred())

			err = n.SetLock(env.Ctx, &provider.Lock{
				Type:   provider.LockType_LOCK_TYPE_EXCL,
				User:   env.Owner.Id,
				LockId: uuid.New().String(),
			})
			Expect(err).ToNot(HaveOccurred())

			_, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
				Metadata: map[string]string{"foo": "bar"},
			}, nil)
			Expect(err).To(HaveOccurred())
		})
	})
})

var _ = Describe("UnsetArbitraryMetadata", func() {
	var (
		env *helpers.DecomposedTestEnv
		ref *provider.Reference
	)

	JustBeforeEach(func() {
		var err error
		env, err = helpers.NewTestEnv(nil)
		Expect(err).ToNot(HaveOccurred())

		ref = &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1/file1",
		}

		_, err = env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{
			Metadata: map[string]string{"foo": "bar"},
		}, nil)
		Expect(err).ToNot(HaveOccurred())
	})

	AfterEach(func() {
		if env != nil {
			env.Cleanup()
		}
	})

	It("removes the attribute", func() {
		_, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"foo"})
		Expect(err).ToNot(HaveOccurred())

		n, err := env.Lookup.NodeFromResource(env.Ctx, ref)
		Expect(err).ToNot(HaveOccurred())
		_, err = n.XattrString(env.Ctx, prefixes.MetadataPrefix+"foo")
		Expect(err).To(HaveOccurred())
	})

	It("reports only the keys that were actually removed", func() {
		result, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"foo", "never-set"})
		Expect(err).ToNot(HaveOccurred())
		Expect(result).ToNot(BeNil())
		Expect(result.SpaceOwner.GetOpaqueId()).To(Equal(env.Owner.GetId().GetOpaqueId()))
		Expect(result.RemovedKeys).To(ConsistOf("foo"))
		Expect(result.ChangedKeys).To(BeEmpty())
	})

	It("reports nothing when the key is already gone", func() {
		_, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"foo"})
		Expect(err).ToNot(HaveOccurred())

		result, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"foo"})
		Expect(err).ToNot(HaveOccurred())
		Expect(result).ToNot(BeNil())
		Expect(result.RemovedKeys).To(BeEmpty())
	})

	It("only propagates when a key is actually removed", func() {
		parentRef := &provider.Reference{
			ResourceId: env.SpaceRootRes,
			Path:       "/dir1",
		}
		tmtimeOf := func() time.Time {
			p, err := env.Lookup.NodeFromResource(env.Ctx, parentRef)
			Expect(err).ToNot(HaveOccurred())
			t, err := p.GetTMTime(env.Ctx)
			Expect(err).ToNot(HaveOccurred())
			return t
		}

		keys := map[string]string{}
		for i := range 200 {
			keys[fmt.Sprintf("key%d", i)] = "value"
		}
		_, err := env.Fs.SetArbitraryMetadata(env.Ctx, ref, &provider.ArbitraryMetadata{Metadata: keys}, nil)
		Expect(err).ToNot(HaveOccurred())
		afterSet := tmtimeOf()

		_, err = env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{"never-set"})
		Expect(err).ToNot(HaveOccurred())
		Expect(tmtimeOf()).To(BeTemporally("==", afterSet))

		// each iteration removes another key, so the tmtime advances as soon as
		// the clock has moved past afterSet
		i := 0
		Eventually(func() time.Time {
			_, err := env.Fs.UnsetArbitraryMetadata(env.Ctx, ref, []string{fmt.Sprintf("key%d", i)})
			Expect(err).ToNot(HaveOccurred())
			i++
			return tmtimeOf()
		}).Should(BeTemporally(">", afterSet))
	})
})
