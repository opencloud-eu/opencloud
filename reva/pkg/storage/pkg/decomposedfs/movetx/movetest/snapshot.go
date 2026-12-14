// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package movetest

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	provider "github.com/cs3org/go-cs3apis/cs3/storage/provider/v1beta1"
	"github.com/opencloud-eu/opencloud/reva/pkg/errtypes"
	"github.com/opencloud-eu/opencloud/reva/pkg/storagespace"
	"google.golang.org/protobuf/encoding/prototext"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Revision is a revision of a file as the storage returns it.
type Revision struct {
	Key     string
	Size    uint64
	Mtime   uint64
	Content string
}

// Node is a file or folder as the storage returns it, without the values that change whenever
// anything below changes, like the etag.
type Node struct {
	Path      string
	SpaceID   string
	OpaqueID  string
	Type      provider.ResourceType
	Size      uint64
	Mtime     string
	Checksum  string
	Metadata  map[string]string
	Content   string
	Revisions []Revision
	Grants    []string
}

// Space is the content of a space, keyed by path, "." for its root.
type Space map[string]Node

// Snapshot is the content of all spaces, keyed by space id.
type Snapshot map[string]Space

func hash(r io.Reader) string {
	h := sha256.New()
	_, err := io.Copy(h, r)
	Expect(err).ToNot(HaveOccurred())
	return hex.EncodeToString(h.Sum(nil))
}

func formatGrant(g *provider.Grant) string {
	grantee := g.GetGrantee()
	id := grantee.GetUserId().GetOpaqueId() + grantee.GetGroupId().GetOpaqueId()
	return fmt.Sprintf("%s:%s:%s", grantee.GetType(), id, prototext.Format(g.GetPermissions()))
}

func all(*provider.ResourceInfo) bool { return true }

func (s *suite) entry(info *provider.ResourceInfo, p string) Node {
	fs, ctx := s.env.FS(), s.env.Ctx()
	ref := &provider.Reference{ResourceId: info.GetId(), Path: "."}
	e := Node{
		Path:     p,
		SpaceID:  info.GetId().GetSpaceId(),
		OpaqueID: info.GetId().GetOpaqueId(),
		Type:     info.GetType(),
		Size:     info.GetSize(),
		Mtime:    fmt.Sprintf("%d.%09d", info.GetMtime().GetSeconds(), info.GetMtime().GetNanos()),
		Checksum: info.GetChecksum().GetSum(),
		Metadata: map[string]string{},
	}
	for k, v := range info.GetArbitraryMetadata().GetMetadata() {
		e.Metadata[k] = v
	}
	grants, err := fs.ListGrants(ctx, ref)
	Expect(err).ToNot(HaveOccurred(), "listing the grants of %s", p)
	for _, g := range grants {
		e.Grants = append(e.Grants, formatGrant(g))
	}
	sort.Strings(e.Grants)
	if info.GetType() != provider.ResourceType_RESOURCE_TYPE_FILE {
		return e
	}
	_, r, err := fs.Download(ctx, ref, all)
	var tooEarly errtypes.IsTooEarly
	switch {
	case errors.As(err, &tooEarly):
		e.Content = "still processed"
	default:
		Expect(err).ToNot(HaveOccurred(), "downloading %s", p)
		e.Content = hash(r)
		_ = r.Close()
	}

	revisions, err := fs.ListRevisions(ctx, ref)
	Expect(err).ToNot(HaveOccurred(), "listing the revisions of %s", p)
	for _, rev := range revisions {
		_, rr, err := fs.DownloadRevision(ctx, ref, rev.GetKey(), all)
		Expect(err).ToNot(HaveOccurred(), "downloading revision %s of %s", rev.GetKey(), p)
		e.Revisions = append(e.Revisions, Revision{Key: rev.GetKey(), Size: rev.GetSize(), Mtime: rev.GetMtime(), Content: hash(rr)})
		_ = rr.Close()
	}
	sort.Slice(e.Revisions, func(i, j int) bool { return e.Revisions[i].Key < e.Revisions[j].Key })
	return e
}

func (s *suite) snapshotSpace(root *provider.ResourceId) Space {
	fs, ctx := s.env.FS(), s.env.Ctx()
	sp := Space{}
	info, err := fs.GetMD(ctx, &provider.Reference{ResourceId: root, Path: "."}, []string{"*"}, nil)
	Expect(err).ToNot(HaveOccurred())
	seen := map[string]string{}
	var walk func(info *provider.ResourceInfo, p string)
	walk = func(info *provider.ResourceInfo, p string) {
		if other, ok := seen[info.GetId().GetOpaqueId()]; ok {
			Fail(fmt.Sprintf("node %s is listed at %s and at %s", info.GetId().GetOpaqueId(), other, p))
		}
		seen[info.GetId().GetOpaqueId()] = p
		sp[p] = s.entry(info, p)
		if info.GetType() != provider.ResourceType_RESOURCE_TYPE_CONTAINER {
			return
		}
		children, err := fs.ListFolder(ctx, &provider.Reference{ResourceId: info.GetId(), Path: "."}, []string{"*"}, nil)
		Expect(err).ToNot(HaveOccurred(), "listing %s", p)
		for _, c := range children {
			walk(c, path.Join(p, c.GetName()))
		}
	}
	walk(info, ".")
	return sp
}

// snapshot reads the content of all spaces of the suite through the storage.
func (s *suite) touchedRoot(before Snapshot, space *provider.ResourceId) {
	sid := space.GetSpaceId()
	root := before[sid]["."]
	root.Mtime = s.snapshotSpace(space)["."].Mtime
	before[sid]["."] = root
}

func (snap Snapshot) clone() Snapshot {
	c := Snapshot{}
	for sid, sp := range snap {
		c[sid] = Space{}
		for p, n := range sp {
			c[sid][p] = n
		}
	}
	return c
}

func dropGrants(before Snapshot, space *provider.ResourceId, path string) {
	sp := before[space.GetSpaceId()]
	for p, n := range sp {
		if p == path || strings.HasPrefix(p, path+"/") {
			n.Grants = nil
			sp[p] = n
		}
	}
}

func (s *suite) snapshot() Snapshot {
	snap := Snapshot{}
	for _, root := range s.spaces {
		snap[root.GetSpaceId()] = s.snapshotSpace(root)
	}
	return snap
}

func isBelow(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func isAncestor(p, of string) bool {
	return p == "." || strings.HasPrefix(of, p+"/")
}

// expectMoved checks that after is before with the node at srcPath in srcSpace moved to
// dstPath in dstSpace, with all its content, revisions and metadata, replacing what was at
// dstPath before. A move into another space drops the grants, as the shares of the source
// space do not apply there.
func expectMoved(before, after Snapshot, srcSpace, srcPath, dstSpace, dstPath string) {
	want := Snapshot{}
	for sid, sp := range before {
		want[sid] = Space{}
		for p, e := range sp {
			want[sid][p] = e
		}
	}
	moved := before[srcSpace][srcPath]
	Expect(moved.Path).ToNot(BeEmpty(), "the source %s is missing in the snapshot before", srcPath)
	movedSize := int64(moved.Size)
	replacedSize := int64(before[dstSpace][dstPath].Size)
	for p := range before[dstSpace] {
		if isBelow(p, dstPath) {
			delete(want[dstSpace], p)
		}
	}
	for p, e := range before[srcSpace] {
		if !isBelow(p, srcPath) {
			continue
		}
		delete(want[srcSpace], p)
		e.Path = dstPath + strings.TrimPrefix(p, srcPath)
		e.SpaceID = dstSpace
		if srcSpace != dstSpace {
			e.Grants = nil
		}
		want[dstSpace][e.Path] = e
	}

	for sid, sp := range want {
		got := after[sid]
		Expect(got).ToNot(BeNil(), "space %s is missing after the move", sid)
		var diffs []string
		for p, w := range sp {
			g, ok := got[p]
			if !ok {
				diffs = append(diffs, fmt.Sprintf("missing: %s", p))
				continue
			}
			ancestor := (sid == srcSpace && isAncestor(p, srcPath)) || (sid == dstSpace && isAncestor(p, dstPath))
			if ancestor && w.Type == provider.ResourceType_RESOURCE_TYPE_CONTAINER {
				// the size and the time of the folders above the source and the destination change
				if p == "." {
					size := int64(w.Size)
					if sid == srcSpace {
						size -= movedSize
					}
					if sid == dstSpace {
						size += movedSize - replacedSize
					}
					if int64(g.Size) != size {
						diffs = append(diffs, fmt.Sprintf("size of the root of %s: got %d, want %d", sid, g.Size, size))
					}
				}
				g.Size, w.Size = 0, 0
				g.Mtime, w.Mtime = "", ""
			}
			if d := diffEntry(w, g); d != "" {
				diffs = append(diffs, d)
			}
		}
		for p := range got {
			if _, ok := sp[p]; !ok {
				diffs = append(diffs, fmt.Sprintf("unexpected: %s in space %s", p, sid))
			}
		}
		sort.Strings(diffs)
		Expect(diffs).To(BeEmpty(), "space %s after the move", sid)
	}
}

func diffEntry(want, got Node) string {
	var d []string
	if want.SpaceID != got.SpaceID {
		d = append(d, fmt.Sprintf("space id %q != %q", got.SpaceID, want.SpaceID))
	}
	if want.OpaqueID != got.OpaqueID {
		d = append(d, fmt.Sprintf("id %q != %q", got.OpaqueID, want.OpaqueID))
	}
	if want.Type != got.Type {
		d = append(d, fmt.Sprintf("type %v != %v", got.Type, want.Type))
	}
	if want.Size != got.Size {
		d = append(d, fmt.Sprintf("size %d != %d", got.Size, want.Size))
	}
	if want.Mtime != got.Mtime {
		d = append(d, fmt.Sprintf("mtime %s != %s", got.Mtime, want.Mtime))
	}
	if want.Checksum != got.Checksum {
		d = append(d, fmt.Sprintf("checksum %s != %s", got.Checksum, want.Checksum))
	}
	if want.Content != got.Content {
		d = append(d, "content differs")
	}
	if !slices.Equal(want.Revisions, got.Revisions) {
		d = append(d, fmt.Sprintf("revisions %v != %v", got.Revisions, want.Revisions))
	}
	if !slices.Equal(want.Grants, got.Grants) {
		d = append(d, fmt.Sprintf("grants %v != %v", got.Grants, want.Grants))
	}
	for k, v := range want.Metadata {
		if got.Metadata[k] != v {
			d = append(d, fmt.Sprintf("metadata %s %q != %q", k, got.Metadata[k], v))
		}
	}
	for k := range got.Metadata {
		if _, ok := want.Metadata[k]; !ok {
			d = append(d, fmt.Sprintf("unexpected metadata %s", k))
		}
	}
	if len(d) == 0 {
		return ""
	}
	return want.Path + ": " + strings.Join(d, ", ")
}

func unchangedDiffs(before, after Snapshot) []string {
	var diffs []string
	for sid, sp := range before {
		for p, w := range sp {
			g, ok := after[sid][p]
			if !ok {
				diffs = append(diffs, fmt.Sprintf("missing: %s in space %s", p, sid))
				continue
			}
			if d := diffEntry(w, g); d != "" {
				diffs = append(diffs, d)
			}
		}
		for p := range after[sid] {
			if _, ok := sp[p]; !ok {
				diffs = append(diffs, fmt.Sprintf("unexpected: %s in space %s", p, sid))
			}
		}
	}
	sort.Strings(diffs)
	return diffs
}

// expectUnchanged checks that the storage reads as it did before.
func expectUnchanged(before, after Snapshot) {
	Expect(unchangedDiffs(before, after)).To(BeEmpty(), "the content of the spaces")
}

func rawDiffs(before, after map[string]string) []string {
	var diffs []string
	for p, w := range before {
		g, ok := after[p]
		switch {
		case !ok:
			diffs = append(diffs, "missing: "+p)
		case g != w:
			diffs = append(diffs, fmt.Sprintf("changed: %s: %s != %s", p, g, w))
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			diffs = append(diffs, "unexpected: "+p)
		}
	}
	sort.Strings(diffs)
	return diffs
}

// expectRawUnchanged checks that the files of the storage are as they were before.
func expectRawUnchanged(before, after map[string]string) {
	Expect(rawDiffs(before, after)).To(BeEmpty(), "the files of the storage")
}

func formatID(id *provider.ResourceId) string {
	return storagespace.FormatResourceID(id)
}
