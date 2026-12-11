// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"errors"
	"os"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pkg/xattr"
	"github.com/rs/zerolog"
)

var _ = Describe("checkACLCopy", func() {
	var (
		dir string
		t   *Tree
	)

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		nop := zerolog.Nop()
		t = &Tree{log: &nop}
	})

	// the files the check creates, which it must remove again
	leftovers := func() []string {
		entries, err := os.ReadDir(dir)
		Expect(err).ToNot(HaveOccurred())
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}

	posixACLSupported := func() bool {
		f, err := os.CreateTemp(dir, "probe-")
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Close()).To(Succeed())
		defer func() { _ = os.Remove(f.Name()) }()
		err = xattr.Set(f.Name(), posixACLAccessAttr, posixACLForUser(uint32(os.Geteuid())))
		if errors.Is(err, syscall.ENOTSUP) {
			return false
		}
		Expect(err).ToNot(HaveOccurred())
		return true
	}

	It("passes where ACLs can be copied", func() {
		if !posixACLSupported() {
			Skip("the file system doesn't support POSIX ACLs")
		}
		Expect(t.checkACLCopy(dir, xattr.Set)).To(Succeed())
		Expect(leftovers()).To(BeEmpty())
	})

	It("passes where the file system has no ACLs", func() {
		noACLs := func(path, name string, value []byte) error {
			if name == posixACLAccessAttr {
				return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.ENOTSUP}
			}
			return xattr.Set(path, name, value)
		}
		Expect(t.checkACLCopy(dir, noACLs)).To(Succeed())
		Expect(leftovers()).To(BeEmpty())
	})

	It("fails where an ACL can't be copied", func() {
		if !posixACLSupported() {
			Skip("the file system doesn't support POSIX ACLs")
		}
		copyFails := func(path, name string, value []byte) error {
			if strings.Contains(path, "posixfs-acl-check-dst-") {
				return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.EPERM}
			}
			return xattr.Set(path, name, value)
		}
		err := t.checkACLCopy(dir, copyFails)
		Expect(err).To(MatchError(ContainSubstring("restoring versions and rolling back uploads would fail")))
		Expect(errors.Is(err, syscall.EPERM)).To(BeTrue())
		Expect(leftovers()).To(BeEmpty())
	})

	It("passes where the test ACL can't be set, as it can't tell then", func() {
		setFails := func(path, name string, value []byte) error {
			if name == posixACLAccessAttr {
				return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.EINVAL}
			}
			return xattr.Set(path, name, value)
		}
		Expect(t.checkACLCopy(dir, setFails)).To(Succeed())
		Expect(leftovers()).To(BeEmpty())
	})
})
