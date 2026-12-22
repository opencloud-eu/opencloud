// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"path"
	"strings"
	"sync"
	"time"

	userpb "github.com/cs3org/go-cs3apis/cs3/identity/user/v1beta1"
	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	ctxpkg "github.com/opencloud-eu/opencloud/reva/pkg/ctx"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/movetx"
	"github.com/opencloud-eu/opencloud/reva/pkg/storage/pkg/decomposedfs/node"

	. "github.com/onsi/ginkgo/v2" //nolint:staticcheck
	. "github.com/onsi/gomega"    //nolint:staticcheck
)

// the most steps a move may have, so that a matrix stops if the hook is called forever
const maxSteps = 500

var errInjected = errors.New("injected failure")

var shareeID = &userpb.UserId{Idp: "idp", OpaqueId: "sharee", Type: userpb.UserType_USER_TYPE_PRIMARY}

func (s *suite) nodeID(root *provider.ResourceId, p string) string {
	info, err := s.env.FS().GetMD(s.env.Ctx(), ref(root, p), nil, nil)
	Expect(err).ToNot(HaveOccurred())
	return info.GetId().GetOpaqueId()
}

func ownerID(s *suite) *userpb.UserId {
	return ctxpkg.ContextMustGetUser(s.env.Ctx()).GetId()
}

type suite struct {
	env       Env
	personal  *provider.ResourceId
	projectA  *provider.ResourceId
	projectB  *provider.ResourceId
	spaces    []*provider.ResourceId
	overwrite bool
	lockID    string
	uploads   []storage.OpenUpload
	resultMu  sync.Mutex
	result    *storage.MoveResult
}

func newSuite(env Env) *suite {
	s := &suite{env: env}
	s.personal = env.CreateSpace("personal", 0)
	s.projectA = env.CreateSpace("project", 0)
	s.projectB = env.CreateSpace("project", 0)
	s.spaces = []*provider.ResourceId{s.personal, s.projectA, s.projectB}
	return s
}

func (s *suite) addSpace(quota uint64) *provider.ResourceId {
	root := s.env.CreateSpace("project", quota)
	s.spaces = append(s.spaces, root)
	return root
}

func ref(root *provider.ResourceId, p string) *provider.Reference {
	return &provider.Reference{ResourceId: root, Path: "./" + path.Clean(p)}
}

func content(seed int64, size int) []byte {
	b := make([]byte, size)
	_, _ = rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func (s *suite) mkdir(root *provider.ResourceId, p string) {
	_, err := s.env.FS().CreateDir(s.env.Ctx(), ref(root, p))
	Expect(err).ToNot(HaveOccurred(), "creating %s", p)
}

func (s *suite) upload(root *provider.ResourceId, p string, b []byte) {
	Expect(s.env.Upload(ref(root, p), b)).To(Succeed(), "uploading %s", p)
}

func (s *suite) setMetadata(root *provider.ResourceId, p string, md map[string]string) {
	_, err := s.env.FS().SetArbitraryMetadata(s.env.Ctx(), ref(root, p), &provider.ArbitraryMetadata{Metadata: md})
	Expect(err).ToNot(HaveOccurred(), "setting metadata on %s", p)
}

func (s *suite) share(root *provider.ResourceId, p string) {
	err := s.env.FS().AddGrant(s.env.Ctx(), ref(root, p), &provider.Grant{
		Grantee: &provider.Grantee{
			Type: provider.GranteeType_GRANTEE_TYPE_USER,
			Id:   &provider.Grantee_UserId{UserId: shareeID},
		},
		Permissions: &provider.ResourcePermissions{Stat: true, ListContainer: true, InitiateFileDownload: true},
	})
	Expect(err).ToNot(HaveOccurred(), "sharing %s", p)
}

// the longest a move in the suite may take, so that a move that hangs fails its test only
const moveTimeout = time.Minute

func (s *suite) move(srcRoot *provider.ResourceId, srcPath string, dstRoot *provider.ResourceId, dstPath string) error {
	type outcome struct {
		result *storage.MoveResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		ctx := s.env.Ctx()
		if s.overwrite {
			ctx = ctxpkg.ContextSetMoveOverwrite(ctx)
		}
		if s.lockID != "" {
			ctx = ctxpkg.ContextSetLockID(ctx, s.lockID)
		}
		if s.uploads != nil {
			ctx = storage.ContextSetOpenUploads(ctx, func(context.Context) ([]storage.OpenUpload, error) {
				return s.uploads, nil
			})
		}
		result, err := s.env.FS().Move(ctx, ref(srcRoot, srcPath), ref(dstRoot, dstPath))
		done <- outcome{result, err}
	}()
	select {
	case o := <-done:
		s.resultMu.Lock()
		s.result = o.result
		s.resultMu.Unlock()
		return o.err
	case <-time.After(moveTimeout):
		Fail(fmt.Sprintf("moving %s to %s did not end within %s", srcPath, dstPath, moveTimeout))
		return nil
	}
}

// a fixture builds what is moved below root and returns its path
type fixture struct {
	name  string
	build func(s *suite, root *provider.ResourceId) string
}

var (
	fileFixture = fixture{"a file with revisions, metadata and a share", func(s *suite, root *provider.ResourceId) string {
		s.upload(root, "src.txt", content(1, 4096))
		s.upload(root, "src.txt", content(2, 5000))
		s.setMetadata(root, "src.txt", map[string]string{
			"http://owncloud.org/ns/favorite": "1",
			"custom:tags":                     "red,green",
		})
		s.share(root, "src.txt")
		return "src.txt"
	}}
	emptyFolderFixture = fixture{"an empty folder", func(s *suite, root *provider.ResourceId) string {
		s.mkdir(root, "src")
		return "src"
	}}
	treeFixture = fixture{"a tree of folders and files", func(s *suite, root *provider.ResourceId) string {
		s.mkdir(root, "src")
		s.upload(root, "src/a.txt", content(3, 1024))
		s.upload(root, "src/a.txt", content(4, 2048))
		s.setMetadata(root, "src/a.txt", map[string]string{"http://owncloud.org/ns/favorite": "1"})
		s.mkdir(root, "src/sub")
		s.upload(root, "src/sub/b.bin", content(5, 64*1024))
		s.setMetadata(root, "src/sub/b.bin", map[string]string{"custom:tags": "blue"})
		s.share(root, "src/sub")
		s.mkdir(root, "src/sub/deeper")
		s.upload(root, "src/sub/deeper/c.txt", content(6, 10))
		s.mkdir(root, "src/empty")
		s.upload(root, "src/ünïcødé 名前 #%.txt", content(7, 100))
		return "src"
	}}
	largeFileFixture = fixture{"a large file", func(s *suite, root *provider.ResourceId) string {
		s.upload(root, "src.bin", content(8, 8*1024*1024))
		return "src.bin"
	}}
	unicodeFixture = fixture{"a folder with a unicode name", func(s *suite, root *provider.ResourceId) string {
		s.mkdir(root, "ünïcødé 名前 #%")
		s.upload(root, "ünïcødé 名前 #%/ü.txt", content(9, 10))
		return "ünïcødé 名前 #%"
	}}
)

// a pair names the source and the destination of a move
type pair struct {
	name string
	// dst returns the space and the path to move to; it may create folders
	src       func(s *suite) *provider.ResourceId
	dst       func(s *suite) (*provider.ResourceId, string)
	overwrite bool
}

var (
	personalToProject = pair{name: "from the personal space into a project space",
		src: func(s *suite) *provider.ResourceId { return s.personal },
		dst: func(s *suite) (*provider.ResourceId, string) { return s.projectA, "moved" }}
	projectToPersonal = pair{name: "from a project space into the personal space",
		src: func(s *suite) *provider.ResourceId { return s.projectA },
		dst: func(s *suite) (*provider.ResourceId, string) { return s.personal, "moved" }}
	projectToProject = pair{name: "from a project space into a folder of another project space",
		src: func(s *suite) *provider.ResourceId { return s.projectA },
		dst: func(s *suite) (*provider.ResourceId, string) {
			s.mkdir(s.projectB, "target")
			return s.projectB, "target/moved"
		}}
	sameSpaceFolder = pair{name: "into a folder of the same space",
		src: func(s *suite) *provider.ResourceId { return s.projectA },
		dst: func(s *suite) (*provider.ResourceId, string) {
			s.mkdir(s.projectA, "target")
			return s.projectA, "target/moved"
		}}
	sameSpaceRename = pair{name: "to another name in the same folder",
		src: func(s *suite) *provider.ResourceId { return s.projectA },
		dst: func(s *suite) (*provider.ResourceId, string) { return s.projectA, "renamed" }}
)

func overwriting(pr pair) pair {
	return pair{
		name: pr.name + ", replacing a file there",
		src:  pr.src,
		dst: func(s *suite) (*provider.ResourceId, string) {
			dst, dstPath := pr.dst(s)
			s.upload(dst, dstPath, content(11, 3000))
			s.upload(dst, dstPath, content(12, 2000))
			s.share(dst, dstPath)
			return dst, dstPath
		},
		overwrite: true,
	}
}

func overwritingFolder(pr pair) pair {
	return pair{
		name: pr.name + ", replacing a folder there",
		src:  pr.src,
		dst: func(s *suite) (*provider.ResourceId, string) {
			dst, dstPath := pr.dst(s)
			s.mkdir(dst, dstPath)
			s.upload(dst, dstPath+"/old.txt", content(13, 700))
			s.share(dst, dstPath+"/old.txt")
			return dst, dstPath
		},
		overwrite: true,
	}
}

// prepare builds the fixture and the destination of the pair
func (s *suite) prepare(fx fixture, pr pair) (src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string) {
	src = pr.src(s)
	srcPath = fx.build(s, src)
	dst, dstPath = pr.dst(s)
	s.overwrite = pr.overwrite
	return
}

func (s *suite) expectReplacedTrashed(before Snapshot, dst *provider.ResourceId, dstPath string) {
	replaced, ok := before[dst.GetSpaceId()][dstPath]
	if !ok {
		return
	}
	items, err := s.env.FS().ListRecycle(s.env.Ctx(), ref(dst, "."), "", "")
	Expect(err).ToNot(HaveOccurred())
	var key string
	for _, it := range items {
		if path.Clean(strings.TrimPrefix(it.GetRef().GetPath(), "/")) == dstPath {
			key = it.GetKey()
		}
	}
	Expect(key).ToNot(BeEmpty(), "the replaced %s is not in the trash", dstPath)
	_, err = s.env.FS().RestoreRecycleItem(s.env.Ctx(), ref(dst, "."), key, "", ref(dst, "restored-replaced"))
	Expect(err).ToNot(HaveOccurred())
	restoredSpace := s.snapshotSpace(dst)
	restored := restoredSpace["restored-replaced"]
	Expect(restored.OpaqueID).To(Equal(replaced.OpaqueID))
	Expect(restored.Content).To(Equal(replaced.Content))
	Expect(restored.Revisions).To(HaveLen(len(replaced.Revisions)))
	for p, n := range restoredSpace {
		if !isBelow(p, "restored-replaced") {
			continue
		}
		orig := before[dst.GetSpaceId()][dstPath+strings.TrimPrefix(p, "restored-replaced")]
		Expect(n.Grants).To(Equal(orig.Grants), "the replaced %s lost its grants", p)
	}
}

func (s *suite) expectUnshared(before Snapshot, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string) {
	s.resultMu.Lock()
	defer s.resultMu.Unlock()
	Expect(s.result).ToNot(BeNil())
	want := []string{}
	if src.GetSpaceId() != dst.GetSpaceId() {
		for _, id := range s.movedIDs(before, src, srcPath) {
			want = append(want, src.GetSpaceId()+"!"+id)
		}
	}
	got := make([]string, 0, len(s.result.UnsharedIDs))
	for _, id := range s.result.UnsharedIDs {
		Expect(id.GetStorageId()).To(Equal(dst.GetStorageId()))
		got = append(got, id.GetSpaceId()+"!"+id.GetOpaqueId())
	}
	Expect(got).To(ConsistOf(want))
}

func (s *suite) movedIDs(snap Snapshot, space *provider.ResourceId, p string) []string {
	var ids []string
	for q, e := range snap[space.GetSpaceId()] {
		if isBelow(q, p) {
			ids = append(ids, e.OpaqueID)
		}
	}
	return ids
}

// expectMovedCompletely checks the state after a successful move, also after a restart
func (s *suite) expectMovedCompletely(before Snapshot, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string) {
	after := s.snapshot()
	expectMoved(before, after, src.GetSpaceId(), path.Clean(srcPath), dst.GetSpaceId(), path.Clean(dstPath))
	Expect(s.env.PendingMoves()).To(BeEmpty())

	for _, id := range s.movedIDs(before, src, srcPath) {
		_, err := s.env.FS().GetMD(s.env.Ctx(), &provider.Reference{ResourceId: &provider.ResourceId{
			StorageId: dst.GetStorageId(), SpaceId: dst.GetSpaceId(), OpaqueId: id,
		}}, nil, nil)
		Expect(err).ToNot(HaveOccurred(), "the moved node %s is not found by its id in the destination space", id)
		Expect(s.env.NodeFiles(dst.GetSpaceId(), id)).ToNot(BeEmpty(), "node %s has no files in the destination space", id)
		if src.GetSpaceId() != dst.GetSpaceId() {
			_, err := s.env.FS().GetMD(s.env.Ctx(), &provider.Reference{ResourceId: &provider.ResourceId{
				StorageId: src.GetStorageId(), SpaceId: src.GetSpaceId(), OpaqueId: id,
			}}, nil, nil)
			Expect(err).To(HaveOccurred(), "the moved node %s is still found by its id in the source space", id)
			Expect(s.env.NodeFiles(src.GetSpaceId(), id)).To(BeEmpty(), "node %s left files in the source space", id)
		}
	}

	s.env.Restart()
	expectUnchanged(after, s.snapshot())
	s.expectReplacedTrashed(before, dst, path.Clean(dstPath))
}

// DescribeMoves registers the conformance suite for moves, with a new Env for each test.
func DescribeMoves(name string, newEnv func() Env) bool {
	return Describe(name, func() {
		var s *suite

		setup := func() *suite {
			env := newEnv()
			DeferCleanup(env.Cleanup)
			return newSuite(env)
		}

		fixtures := []fixture{fileFixture, emptyFolderFixture, treeFixture, largeFileFixture, unicodeFixture}
		pairs := []pair{personalToProject, projectToPersonal, projectToProject, sameSpaceFolder, sameSpaceRename,
			overwriting(personalToProject), overwriting(projectToProject), overwriting(sameSpaceFolder), overwriting(sameSpaceRename),
			overwritingFolder(projectToPersonal), overwritingFolder(sameSpaceFolder)}

		Context("when a move succeeds", func() {
			for _, fx := range fixtures {
				for _, pr := range pairs {
					It(fmt.Sprintf("moves %s %s with all its content and metadata", fx.name, pr.name), func() {
						s = setup()
						src, srcPath, dst, dstPath := s.prepare(fx, pr)
						before := s.snapshot()
						Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
						s.expectUnshared(before, src, path.Clean(srcPath), dst, path.Clean(dstPath))
						s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
					})
				}
			}

			It("moves a node back and forth across all spaces without losing anything", Label("stress"), func() {
				s = setup()
				rng := rand.New(rand.NewSource(42))
				s.mkdir(s.personal, "item")
				dirs := []string{"item"}
				for i := 0; i < 15; i++ {
					parent := dirs[rng.Intn(len(dirs))]
					if rng.Intn(3) == 0 {
						d := fmt.Sprintf("%s/d%d", parent, i)
						s.mkdir(s.personal, d)
						dirs = append(dirs, d)
						continue
					}
					f := fmt.Sprintf("%s/f%d", parent, i)
					s.upload(s.personal, f, content(int64(100+i), rng.Intn(10000)))
					if rng.Intn(2) == 0 {
						s.upload(s.personal, f, content(int64(200+i), rng.Intn(10000)))
					}
				}
				route := []*provider.ResourceId{s.projectA, s.personal, s.projectB, s.projectA, s.projectB, s.personal}
				at, atPath := s.personal, "item"
				for round := 0; round < 100; round++ {
					to := route[round%len(route)]
					toPath := fmt.Sprintf("item%d", round)
					before := s.snapshot()
					Expect(s.move(at, atPath, to, toPath)).To(Succeed(), "round %d", round)
					expectMoved(before, s.snapshot(), at.GetSpaceId(), atPath, to.GetSpaceId(), toPath)
					Expect(s.env.PendingMoves()).To(BeEmpty(), "round %d", round)
					at, atPath = to, toPath
				}
			})

			It("moves a source the user may not delete within its space", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				id := s.snapshot()[s.projectA.GetSpaceId()][srcPath].OpaqueID
				s.env.SetPermissions(func(_, nodeID, _ string) *provider.ResourcePermissions {
					if nodeID == id {
						p := node.OwnerPermissions()
						p.Delete = false
						return p
					}
					return nil
				})
				before := s.snapshot()
				Expect(s.move(s.projectA, srcPath, s.projectA, "moved")).To(Succeed())
				s.expectMovedCompletely(before, s.projectA, srcPath, s.projectA, "moved")
			})

			It("replaces a destination in a space that has enough quota only without it", func() {
				s = setup()
				s.upload(s.personal, "src.bin", content(20, 3000))
				small := s.addSpace(5000)
				s.upload(small, "moved", content(21, 3000))
				s.overwrite = true
				before := s.snapshot()
				Expect(s.move(s.personal, "src.bin", small, "moved")).To(Succeed())
				s.expectMovedCompletely(before, s.personal, "src.bin", small, "moved")
			})

			for _, pr := range []pair{overwriting(sameSpaceRename), overwriting(projectToProject), overwritingFolder(projectToPersonal)} {
				It(fmt.Sprintf("never lists anything but the destination while moving %s", pr.name), func() {
					s = setup()
					src, srcPath, dst, dstPath := s.prepare(fileFixture, pr)
					parent, dstName := path.Dir(dstPath), path.Base(dstPath)
					stat := func(root *provider.ResourceId, p string) string {
						info, err := s.env.FS().GetMD(s.env.Ctx(), ref(root, p), nil, nil)
						Expect(err).ToNot(HaveOccurred())
						return info.GetId().GetOpaqueId()
					}
					movedID, replacedID := stat(src, srcPath), stat(dst, dstPath)
					sameFolder := src.GetSpaceId() == dst.GetSpaceId() && path.Dir(srcPath) == parent
					listing := func() map[string]string {
						infos, err := s.env.FS().ListFolder(s.env.Ctx(), ref(dst, parent), nil, nil)
						Expect(err).ToNot(HaveOccurred())
						ids := map[string]string{}
						for _, info := range infos {
							name := path.Base(info.GetPath())
							Expect(ids).ToNot(HaveKey(name), "%s is listed twice", name)
							ids[name] = info.GetId().GetOpaqueId()
						}
						return ids
					}
					allowed := listing()
					check := func(step string, committed bool) {
						ids := listing()
						for name := range ids {
							Expect(allowed).To(HaveKey(name), "%s is listed at step %s", name, step)
						}
						if sameFolder {
							return
						}
						if _, ok := ids[dstName]; !ok && strings.HasPrefix(step, "commit: ") {
							return
						}
						want := replacedID
						if committed {
							want = movedID
						}
						Expect(ids).To(HaveKeyWithValue(dstName, want), "at step %s", step)
					}
					steps, failures := 0, []string{}
					s.env.SetMoveHook(func(_ int, step string) error {
						steps++
						failures = append(failures, InterceptGomegaFailures(func() {
							check(step, strings.HasPrefix(step, movetx.FinishPrefix))
						})...)
						return nil
					})
					DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
					before := s.snapshot()
					Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
					Expect(steps).To(BeNumerically(">", 0))
					Expect(failures).To(BeEmpty())
					check("after the move", true)
					s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
				})
			}

			for _, pr := range []pair{projectToProject, sameSpaceFolder} {
				It(fmt.Sprintf("keeps the lock of the user on a file moved %s", pr.name), func() {
					s = setup()
					src := pr.src(s)
					s.upload(src, "locked.txt", content(30, 100))
					dst, dstPath := pr.dst(s)
					_, err := s.env.FS().SetLock(s.env.Ctx(), ref(src, "locked.txt"), &provider.Lock{
						LockId: "the-lock", Type: provider.LockType_LOCK_TYPE_EXCL, User: ownerID(s),
					})
					Expect(err).ToNot(HaveOccurred())
					s.lockID = "the-lock"
					Expect(s.move(src, "locked.txt", dst, dstPath)).To(Succeed())
					lock, err := s.env.FS().GetLock(s.env.Ctx(), ref(dst, dstPath))
					Expect(err).ToNot(HaveOccurred())
					Expect(lock.GetLockId()).To(Equal("the-lock"))
					s.env.Restart()
					lock, err = s.env.FS().GetLock(s.env.Ctx(), ref(dst, dstPath))
					Expect(err).ToNot(HaveOccurred())
					Expect(lock.GetLockId()).To(Equal("the-lock"))
				})

				It(fmt.Sprintf("moves a folder with a file below locked by the user %s", pr.name), func() {
					s = setup()
					src := pr.src(s)
					srcPath := treeFixture.build(s, src)
					dst, dstPath := pr.dst(s)
					_, err := s.env.FS().SetLock(s.env.Ctx(), ref(src, srcPath+"/sub/b.bin"), &provider.Lock{
						LockId: "the-lock", Type: provider.LockType_LOCK_TYPE_EXCL, User: ownerID(s),
					})
					Expect(err).ToNot(HaveOccurred())
					s.lockID = "the-lock"
					Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
					lock, err := s.env.FS().GetLock(s.env.Ctx(), ref(dst, dstPath+"/sub/b.bin"))
					Expect(err).ToNot(HaveOccurred())
					Expect(lock.GetLockId()).To(Equal("the-lock"))
				})
			}

			for _, pr := range []pair{projectToProject, sameSpaceFolder} {
				It(fmt.Sprintf("moves a folder %s while uploads into other folders receive bytes", pr.name), func() {
					s = setup()
					src := pr.src(s)
					srcPath := treeFixture.build(s, src)
					s.mkdir(src, "other")
					dst, dstPath := pr.dst(s)
					s.uploads = []storage.OpenUpload{
						{SpaceID: src.GetSpaceId(), NodeID: "new-node", ParentID: src.GetOpaqueId()},
						{SpaceID: src.GetSpaceId(), NodeID: "other-node", ParentID: s.nodeID(src, "other")},
						{SpaceID: dst.GetSpaceId(), NodeID: "dst-node", ParentID: dst.GetOpaqueId()},
					}
					Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
				})
			}

			It("moves a folder within its space while an upload below it receives bytes", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				dst, dstPath := sameSpaceFolder.dst(s)
				s.uploads = []storage.OpenUpload{{SpaceID: s.projectA.GetSpaceId(), NodeID: "new-node", ParentID: s.nodeID(s.projectA, "src/sub/deeper")}}
				Expect(s.move(s.projectA, srcPath, dst, dstPath)).To(Succeed())
			})

			It("keeps trashed children of a moved folder restorable", func() {
				s = setup()
				src, srcPath := s.projectA, treeFixture.build(s, s.projectA)
				before := s.snapshot()
				deleted := before[src.GetSpaceId()]["src/sub/b.bin"]
				_, err := s.env.FS().Delete(s.env.Ctx(), ref(src, "src/sub/b.bin"))
				Expect(err).ToNot(HaveOccurred())

				Expect(s.move(src, srcPath, s.projectB, "moved")).To(Succeed())

				items, err := s.env.FS().ListRecycle(s.env.Ctx(), ref(src, "."), "", "")
				Expect(err).ToNot(HaveOccurred())
				Expect(items).To(HaveLen(1))
				_, err = s.env.FS().RestoreRecycleItem(s.env.Ctx(), ref(src, "."), items[0].GetKey(), "", ref(src, "restored.bin"))
				Expect(err).ToNot(HaveOccurred())
				restored := s.snapshot()[src.GetSpaceId()]["restored.bin"]
				Expect(restored.Content).To(Equal(deleted.Content))
			})
		})

		Context("when a move into another space copies the blobs", func() {
			It("lets the source space change in the meantime", func() {
				s = setup()
				src, srcPath, dst, dstPath := s.prepare(treeFixture, projectToProject)
				s.upload(src, "other.txt", content(40, 10))
				id := s.snapshot()[src.GetSpaceId()][srcPath].OpaqueID
				staged := false
				var changed error
				s.env.SetMoveHook(func(_ int, step string) error {
					if !staged && strings.HasSuffix(step, ": copy-blob") {
						staged = true
						_, changed = s.env.FS().SetArbitraryMetadata(s.env.Ctx(), ref(src, "other.txt"), &provider.ArbitraryMetadata{
							Metadata: map[string]string{"custom:changed": "while moving"},
						})
					}
					return nil
				})
				DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
				Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
				if !staged {
					Skip("the storage copies nothing before it locks the spaces")
				}
				Expect(changed).ToNot(HaveOccurred())
				after := s.snapshot()
				Expect(after[src.GetSpaceId()]["other.txt"].Metadata).To(HaveKeyWithValue("custom:changed", "while moving"))
				Expect(after[src.GetSpaceId()]).ToNot(HaveKey(srcPath))
				Expect(after[dst.GetSpaceId()][dstPath].OpaqueID).To(Equal(id))
				Expect(s.env.PendingMoves()).To(BeEmpty())
			})

			It("copies a blob added after it started", func() {
				s = setup()
				src, srcPath, dst, dstPath := s.prepare(treeFixture, projectToProject)
				staged := false
				s.env.SetMoveHook(func(_ int, step string) error {
					if !staged && strings.HasPrefix(step, "stage: ") {
						staged = true
						s.upload(src, srcPath+"/sub/b.bin", content(41, 4000))
					}
					return nil
				})
				DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
				Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
				if !staged {
					Skip("the storage copies nothing before it locks the spaces")
				}
				after := s.snapshot()
				moved := after[dst.GetSpaceId()][dstPath+"/sub/b.bin"]
				Expect(moved.Content).To(Equal(hash(bytes.NewReader(content(41, 4000)))))
				Expect(moved.Revisions).To(HaveLen(1))
				Expect(s.env.PendingMoves()).To(BeEmpty())
				s.env.Restart()
				expectUnchanged(after, s.snapshot())
			})

			It("loses nothing when it is retried while it copies the blobs", func() {
				s = setup()
				src, srcPath, dst, dstPath := s.prepare(treeFixture, projectToProject)
				before := s.snapshot()
				staged := false
				var retried error
				s.env.SetMoveHook(func(_ int, step string) error {
					if !staged && strings.HasPrefix(step, "stage: ") {
						staged = true
						retried = s.move(src, srcPath, dst, dstPath)
					}
					return nil
				})
				DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
				first := s.move(src, srcPath, dst, dstPath)
				if !staged {
					Skip("the storage copies nothing before it locks the spaces")
				}
				Expect(first == nil && retried == nil).To(BeFalse(), "both moves succeeded")
				Expect(first == nil || retried == nil).To(BeTrue(), "no move succeeded")
				expectMoved(before, s.snapshot(), src.GetSpaceId(), srcPath, dst.GetSpaceId(), dstPath)
				Expect(s.env.PendingMoves()).To(BeEmpty())
				after := s.snapshot()
				s.env.Restart()
				expectUnchanged(after, s.snapshot())
			})

			It("keeps its blobs when a move of a file in the folder stops in the middle", func() {
				s = setup()
				src, srcPath, dst, dstPath := s.prepare(treeFixture, projectToProject)
				before := s.snapshot()
				staged, nested := false, false
				s.env.SetMoveHook(func(_ int, step string) error {
					switch {
					case nested:
						return movetx.ErrSimulatedCrash
					case !staged && strings.HasPrefix(step, "stage: "):
						staged, nested = true, true
						Expect(s.move(src, srcPath+"/sub/b.bin", dst, "b.bin")).ToNot(Succeed())
						nested = false
					}
					return nil
				})
				DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
				Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
				if !staged {
					Skip("the storage copies nothing before it locks the spaces")
				}
				s.env.SetMoveHook(nil)
				s.env.Restart()
				expectMoved(before, s.snapshot(), src.GetSpaceId(), srcPath, dst.GetSpaceId(), dstPath)
				Expect(s.env.PendingMoves()).To(BeEmpty())
			})
		})

		Context("when a move into another space commits", func() {
			It("never lets a grant of the source space reach into the destination", func() {
				s = setup()
				src, srcPath, dst, dstPath := s.prepare(treeFixture, projectToProject)
				shared := path.Join(dstPath, "sub")
				steps, leaks := 0, []string{}
				s.env.SetMoveHook(func(_ int, step string) error {
					if !strings.HasPrefix(step, movetx.FinishPrefix) {
						return nil
					}
					steps++
					grants, err := s.env.FS().ListGrants(s.env.Ctx(), ref(dst, shared))
					if err == nil && len(grants) > 0 {
						leaks = append(leaks, step)
					}
					return nil
				})
				DeferCleanup(s.env.SetMoveHook, movetx.Hook(nil))
				Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
				Expect(steps).To(BeNumerically(">", 0))
				Expect(leaks).To(BeEmpty(), "grants of the source space are readable in the destination")
			})
		})

		Context("when a node is moved on disk, past the storage", func() {
			for _, fx := range []fixture{fileFixture, emptyFolderFixture, treeFixture, unicodeFixture} {
				for _, pr := range []pair{personalToProject, projectToPersonal, projectToProject, sameSpaceFolder, sameSpaceRename} {
					It(fmt.Sprintf("picks up %s moved %s with all its content and metadata", fx.name, pr.name), func() {
						s = setup()
						dm, ok := s.env.(DiskMover)
						if !ok {
							Skip("the storage does not pick up changes on disk")
						}
						src, srcPath, dst, dstPath := s.prepare(fx, pr)
						before := s.snapshot()
						dm.MoveOnDisk(src, srcPath, dst, dstPath)
						if ur, ok := s.env.(UnshareRecorder); ok {
							want := []string{}
							if src.GetSpaceId() != dst.GetSpaceId() {
								for _, id := range s.movedIDs(before, src, path.Clean(srcPath)) {
									want = append(want, src.GetSpaceId()+"!"+id)
								}
							}
							unshared := ur.Unshared()
							got := make([]string, 0, len(unshared))
							for _, id := range unshared {
								got = append(got, id.GetSpaceId()+"!"+id.GetOpaqueId())
							}
							Expect(got).To(ConsistOf(want))
						}
						s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
					})
				}
			}

			It("picks up a tree moved into another space and back", func() {
				s = setup()
				dm, ok := s.env.(DiskMover)
				if !ok {
					Skip("the storage does not pick up changes on disk")
				}
				srcPath := treeFixture.build(s, s.projectA)
				before := s.snapshot()
				dm.MoveOnDisk(s.projectA, srcPath, s.projectB, "moved")
				dm.MoveOnDisk(s.projectB, "moved", s.projectA, "back")
				s.touchedRoot(before, s.projectB)
				dropGrants(before, s.projectA, srcPath)
				s.expectMovedCompletely(before, s.projectA, srcPath, s.projectA, "back")
			})

			It("picks up a tree moved across two spaces in a row", func() {
				s = setup()
				dm, ok := s.env.(DiskMover)
				if !ok {
					Skip("the storage does not pick up changes on disk")
				}
				srcPath := treeFixture.build(s, s.projectA)
				before := s.snapshot()
				dm.MoveOnDisk(s.projectA, srcPath, s.personal, "moved")
				dm.MoveOnDisk(s.personal, "moved", s.projectB, "moved again")
				s.touchedRoot(before, s.personal)
				s.expectMovedCompletely(before, s.projectA, srcPath, s.projectB, "moved again")
			})
		})

		// matrix runs the move once for each of its steps, with the hook failing at that step,
		// each time in a new storage, until the move has no more steps
		matrix := func(fx fixture, pr pair, failure error, check func(s *suite, step string, before Snapshot, rawBefore map[string]string, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string, err error)) {
			for n := 0; ; n++ {
				Expect(n).To(BeNumerically("<", maxSteps), "the move does not end")
				done := func() bool {
					env := newEnv()
					defer env.Cleanup()
					s := newSuite(env)
					src, srcPath, dst, dstPath := s.prepare(fx, pr)
					before := s.snapshot()
					rawBefore := env.Raw()

					hit, stepName := false, ""
					env.SetMoveHook(func(step int, name string) error {
						if step == n {
							hit, stepName = true, name
							return failure
						}
						return nil
					})
					err := s.move(src, srcPath, dst, dstPath)
					env.SetMoveHook(nil)

					if !hit {
						Expect(n).To(BeNumerically(">", 0), "the move ran no steps through the hook")
						Expect(err).ToNot(HaveOccurred())
						s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
						return true
					}
					By(fmt.Sprintf("step %d: %s", n, stepName))
					check(s, stepName, before, rawBefore, src, srcPath, dst, dstPath, err)
					return false
				}()
				if done {
					return
				}
			}
		}

		matrixPairs := []pair{personalToProject, projectToProject, sameSpaceFolder, sameSpaceRename,
			overwriting(personalToProject), overwriting(sameSpaceFolder)}
		matrixFixtures := []fixture{fileFixture, treeFixture}

		Context("when a step of a move fails", func() {
			for _, fx := range matrixFixtures {
				for _, pr := range matrixPairs {
					It(fmt.Sprintf("leaves the storage as it was when moving %s %s", fx.name, pr.name), func() {
						matrix(fx, pr, errInjected, func(s *suite, step string, before Snapshot, rawBefore map[string]string, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string, err error) {
							if strings.HasPrefix(step, movetx.FinishPrefix) {
								Expect(err).ToNot(HaveOccurred())
								s.env.Restart()
								s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
								return
							}
							Expect(err).To(MatchError(errInjected))
							expectRawUnchanged(rawBefore, s.env.Raw())
							expectUnchanged(before, s.snapshot())
							Expect(s.env.PendingMoves()).To(BeEmpty())

							By("moving again without a failure")
							Expect(s.move(src, srcPath, dst, dstPath)).To(Succeed())
							s.expectMovedCompletely(before, src, srcPath, dst, dstPath)
						})
					})
				}
			}
		})

		Context("when the process stops in the middle of a move", func() {
			for _, fx := range matrixFixtures {
				for _, pr := range matrixPairs {
					It(fmt.Sprintf("recovers to the state before or after moving %s %s", fx.name, pr.name), func() {
						matrix(fx, pr, movetx.ErrSimulatedCrash, func(s *suite, _ string, before Snapshot, rawBefore map[string]string, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string, _ error) {
							s.env.Restart()
							Expect(s.env.PendingMoves()).To(BeEmpty(), "recovery left moves pending")
							after := s.snapshot()
							if len(unchangedDiffs(before, after)) == 0 {
								expectRawUnchanged(rawBefore, s.env.Raw())
								return
							}
							if src.GetSpaceId() != dst.GetSpaceId() {
								// the recovery need not bring back the grants of a move it undid,
								// they may have changed since the process stopped
								withoutGrants := before.clone()
								dropGrants(withoutGrants, src, path.Clean(srcPath))
								if len(unchangedDiffs(withoutGrants, after)) == 0 {
									return
								}
							}
							expectMoved(before, after, src.GetSpaceId(), path.Clean(srcPath), dst.GetSpaceId(), path.Clean(dstPath))
							s.expectReplacedTrashed(before, dst, path.Clean(dstPath))
						})
					})
				}
			}
		})

		Context("when a move is refused", func() {
			// refused checks that the move fails as expected and changes nothing
			refused := func(s *suite, src *provider.ResourceId, srcPath string, dst *provider.ResourceId, dstPath string, match func(error) bool) {
				before := s.snapshot()
				rawBefore := s.env.Raw()
				err := s.move(src, srcPath, dst, dstPath)
				Expect(err).To(HaveOccurred())
				Expect(match(err)).To(BeTrue(), "unexpected error %T: %v", err, err)
				expectRawUnchanged(rawBefore, s.env.Raw())
				expectUnchanged(before, s.snapshot())
				Expect(s.env.PendingMoves()).To(BeEmpty())
			}

			It("refuses a folder with a locked file below", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				_, err := s.env.FS().SetLock(s.env.Ctx(), ref(s.projectA, "src/sub/b.bin"), &provider.Lock{
					LockId: "the-lock", Type: provider.LockType_LOCK_TYPE_EXCL, User: ownerID(s),
				})
				Expect(err).ToNot(HaveOccurred())
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var locked errtypes.IsLocked
					return errors.As(err, &locked)
				})
			})

			It("refuses a folder with a file below that is still processed", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				Expect(s.env.FS().MarkProcessing(s.env.Ctx(), ref(s.projectA, "src/sub/b.bin"), true, "a-session")).To(Succeed())
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var processing errtypes.IsResourceProcessing
					var tooEarly errtypes.IsTooEarly
					return errors.As(err, &processing) || errors.As(err, &tooEarly)
				})
			})

			uploadInProgress := func(err error) bool {
				var tooEarly errtypes.IsTooEarly
				return errors.As(err, &tooEarly)
			}

			It("refuses a folder with an upload below that still receives bytes", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.uploads = []storage.OpenUpload{{SpaceID: s.projectA.GetSpaceId(), NodeID: "new-node", ParentID: s.nodeID(s.projectA, "src/sub/deeper")}}
				refused(s, s.projectA, srcPath, s.projectB, "moved", uploadInProgress)
			})

			It("refuses a folder with an upload into it that still receives bytes", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.uploads = []storage.OpenUpload{{SpaceID: s.projectA.GetSpaceId(), NodeID: "new-node", ParentID: s.nodeID(s.projectA, srcPath)}}
				refused(s, s.projectA, srcPath, s.projectB, "moved", uploadInProgress)
			})

			It("refuses a file a new version of which still receives bytes", func() {
				s = setup()
				srcPath := fileFixture.build(s, s.projectA)
				s.uploads = []storage.OpenUpload{{SpaceID: s.projectA.GetSpaceId(), NodeID: s.nodeID(s.projectA, srcPath), ParentID: s.projectA.GetOpaqueId()}}
				refused(s, s.projectA, srcPath, s.projectB, "moved", uploadInProgress)
			})

			It("refuses a destination space without enough quota", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				small := s.addSpace(1000)
				refused(s, s.projectA, srcPath, small, "moved", func(err error) bool {
					var insufficient errtypes.IsInsufficientStorage
					return errors.As(err, &insufficient)
				})
			})

			It("refuses a source the user may not move", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				id := s.snapshot()[s.projectA.GetSpaceId()][srcPath].OpaqueID
				s.env.SetPermissions(func(_, nodeID, _ string) *provider.ResourcePermissions {
					if nodeID == id {
						return &provider.ResourcePermissions{Stat: true, ListContainer: true, InitiateFileDownload: true, ListGrants: true, ListFileVersions: true}
					}
					return nil
				})
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var denied errtypes.IsPermissionDenied
					return errors.As(err, &denied)
				})
			})

			It("refuses to move a source the user may not delete into another space", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				id := s.snapshot()[s.projectA.GetSpaceId()][srcPath].OpaqueID
				s.env.SetPermissions(func(_, nodeID, _ string) *provider.ResourcePermissions {
					if nodeID == id {
						p := node.OwnerPermissions()
						p.Delete = false
						return p
					}
					return nil
				})
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var denied errtypes.IsPermissionDenied
					return errors.As(err, &denied)
				})
			})

			It("refuses to move a source out of a folder the user may not delete in into another space", func() {
				s = setup()
				treeFixture.build(s, s.projectA)
				id := s.snapshot()[s.projectA.GetSpaceId()]["src"].OpaqueID
				s.env.SetPermissions(func(_, nodeID, _ string) *provider.ResourcePermissions {
					if nodeID == id {
						p := node.OwnerPermissions()
						p.Delete = false
						return p
					}
					return nil
				})
				refused(s, s.projectA, "src/sub", s.projectB, "moved", func(err error) bool {
					var denied errtypes.IsPermissionDenied
					return errors.As(err, &denied)
				})
			})

			It("refuses a destination the user may not create in", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.mkdir(s.projectB, "readonly")
				id := s.snapshot()[s.projectB.GetSpaceId()]["readonly"].OpaqueID
				s.env.SetPermissions(func(_, nodeID, parentID string) *provider.ResourcePermissions {
					if nodeID == id || (nodeID == "" && parentID == id) {
						return &provider.ResourcePermissions{Stat: true, ListContainer: true, ListGrants: true}
					}
					return nil
				})
				refused(s, s.projectA, srcPath, s.projectB, "readonly/moved", func(err error) bool {
					var denied errtypes.IsPermissionDenied
					var notFound errtypes.IsNotFound
					return errors.As(err, &denied) || errors.As(err, &notFound)
				})
			})

			It("refuses an existing destination", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.upload(s.projectB, "moved", content(10, 10))
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var exists errtypes.IsAlreadyExists
					return errors.As(err, &exists)
				})
			})

			It("refuses to replace a destination when the space has too little quota even without it", func() {
				s = setup()
				s.upload(s.personal, "src.bin", content(20, 5500))
				small := s.addSpace(5000)
				s.upload(small, "moved", content(21, 1000))
				s.overwrite = true
				refused(s, s.personal, "src.bin", small, "moved", func(err error) bool {
					var insufficient errtypes.IsInsufficientStorage
					return errors.As(err, &insufficient)
				})
			})

			It("refuses to replace a locked destination", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.upload(s.projectB, "moved", content(10, 10))
				_, err := s.env.FS().SetLock(s.env.Ctx(), ref(s.projectB, "moved"), &provider.Lock{
					LockId: "lock", Type: provider.LockType_LOCK_TYPE_EXCL, User: ownerID(s),
				})
				Expect(err).ToNot(HaveOccurred())
				s.overwrite = true
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var locked errtypes.IsLocked
					return errors.As(err, &locked)
				})
			})

			It("refuses to replace a destination the user may not delete", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.upload(s.projectB, "moved", content(10, 10))
				id := s.snapshot()[s.projectB.GetSpaceId()]["moved"].OpaqueID
				s.env.SetPermissions(func(_, nodeID, _ string) *provider.ResourcePermissions {
					if nodeID == id {
						p := node.OwnerPermissions()
						p.Delete = false
						return p
					}
					return nil
				})
				s.overwrite = true
				refused(s, s.projectA, srcPath, s.projectB, "moved", func(err error) bool {
					var denied errtypes.IsPermissionDenied
					return errors.As(err, &denied)
				})
			})

			It("refuses to replace the root of a space", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				s.overwrite = true
				refused(s, s.projectA, srcPath, s.projectB, ".", func(error) bool { return true })
			})

			It("refuses to replace a folder the moved node is in", func() {
				s = setup()
				treeFixture.build(s, s.projectA)
				s.overwrite = true
				refused(s, s.projectA, "src/sub/deeper", s.projectA, "src/sub", func(err error) bool {
					var bad errtypes.IsBadRequest
					return errors.As(err, &bad)
				})
			})

			It("refuses to move a folder into itself", func() {
				s = setup()
				srcPath := treeFixture.build(s, s.projectA)
				refused(s, s.projectA, srcPath, s.projectA, "src/sub/moved", func(err error) bool { return true })
			})
		})

		Context("when moves run concurrently", Label("concurrency"), func() {
			// where returns the spaces and paths a node is found at
			where := func(snap Snapshot, id string) []string {
				var found []string
				for sid, sp := range snap {
					for p, e := range sp {
						if e.OpaqueID == id {
							found = append(found, sid+":"+p)
						}
					}
				}
				return found
			}

			It("moves a node only once when it is moved to two places at the same time", func() {
				for i := 0; i < 10; i++ {
					func() {
						env := newEnv()
						defer env.Cleanup()
						s := newSuite(env)
						srcPath := treeFixture.build(s, s.projectA)
						before := s.snapshot()
						id := before[s.projectA.GetSpaceId()][srcPath].OpaqueID

						var wg sync.WaitGroup
						errs := make([]error, 2)
						for j, dst := range []*provider.ResourceId{s.projectB, s.personal} {
							wg.Add(1)
							go func() {
								defer GinkgoRecover()
								defer wg.Done()
								errs[j] = s.move(s.projectA, srcPath, dst, "moved")
							}()
						}
						wg.Wait()

						Expect(where(s.snapshot(), id)).To(HaveLen(1))
						switch {
						case errs[0] == nil && errs[1] == nil:
							Fail("both moves succeeded")
						case errs[0] == nil:
							expectMoved(before, s.snapshot(), s.projectA.GetSpaceId(), srcPath, s.projectB.GetSpaceId(), "moved")
						case errs[1] == nil:
							expectMoved(before, s.snapshot(), s.projectA.GetSpaceId(), srcPath, s.personal.GetSpaceId(), "moved")
						default:
							expectUnchanged(before, s.snapshot())
						}
						Expect(env.PendingMoves()).To(BeEmpty())
					}()
				}
			})

			It("loses nothing when a node is deleted while it is moved", func() {
				for i := 0; i < 10; i++ {
					func() {
						env := newEnv()
						defer env.Cleanup()
						s := newSuite(env)
						srcPath := treeFixture.build(s, s.projectA)
						before := s.snapshot()
						id := before[s.projectA.GetSpaceId()][srcPath].OpaqueID

						var wg sync.WaitGroup
						var moveErr, deleteErr error
						wg.Add(2)
						go func() {
							defer GinkgoRecover()
							defer wg.Done()
							moveErr = s.move(s.projectA, srcPath, s.projectB, "moved")
						}()
						go func() {
							defer GinkgoRecover()
							defer wg.Done()
							_, deleteErr = env.FS().Delete(env.Ctx(), ref(s.projectA, srcPath))
						}()
						wg.Wait()

						found := where(s.snapshot(), id)
						trashed := 0
						for _, root := range s.spaces {
							items, err := env.FS().ListRecycle(env.Ctx(), ref(root, "."), "", "")
							Expect(err).ToNot(HaveOccurred())
							trashed += len(items)
						}
						Expect(len(found)+trashed).To(Equal(1), "move: %v, delete: %v, found: %v, trashed: %d", moveErr, deleteErr, found, trashed)
						if moveErr == nil && deleteErr != nil {
							expectMoved(before, s.snapshot(), s.projectA.GetSpaceId(), srcPath, s.projectB.GetSpaceId(), "moved")
						}
						Expect(env.PendingMoves()).To(BeEmpty())
					}()
				}
			})

			It("loses no upload into a folder while it is moved", func() {
				for i := 0; i < 10; i++ {
					func() {
						env := newEnv()
						defer env.Cleanup()
						s := newSuite(env)
						srcPath := treeFixture.build(s, s.projectA)
						uploaded := content(int64(1000+i), 3000)

						var wg sync.WaitGroup
						var moveErr, uploadErr error
						wg.Add(2)
						go func() {
							defer GinkgoRecover()
							defer wg.Done()
							moveErr = s.move(s.projectA, srcPath, s.projectB, "moved")
						}()
						go func() {
							defer GinkgoRecover()
							defer wg.Done()
							uploadErr = env.Upload(ref(s.projectA, srcPath+"/new.txt"), uploaded)
						}()
						wg.Wait()

						snap := s.snapshot()
						folder := snap[s.projectA.GetSpaceId()][srcPath]
						if moveErr == nil {
							folder = snap[s.projectB.GetSpaceId()]["moved"]
							Expect(snap[s.projectA.GetSpaceId()]).ToNot(HaveKey(srcPath))
						}
						Expect(folder.OpaqueID).ToNot(BeEmpty(), "the folder is gone, move: %v, upload: %v", moveErr, uploadErr)
						if uploadErr == nil {
							var found []Node
							for _, sp := range snap {
								for p, e := range sp {
									if path.Base(p) == "new.txt" {
										found = append(found, e)
									}
								}
							}
							Expect(found).To(HaveLen(1), "move: %v", moveErr)
							Expect(found[0].Content).To(Equal(hash(bytes.NewReader(uploaded))))
						}
						Expect(env.PendingMoves()).To(BeEmpty())
					}()
				}
			})
		})
	})
}
