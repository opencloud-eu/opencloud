// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

package tree

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/pkg/xattr"
	"github.com/rs/zerolog"

	"github.com/opencloud-eu/reva/v3/pkg/storage/fs/posix/options"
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

var _ = Describe("checkACLs", func() {
	var (
		dir    string
		logs   *bytes.Buffer
		t      *Tree
		failed = func(path, name string, value []byte) error {
			if strings.Contains(path, "posixfs-acl-check-dst-") {
				return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.EPERM}
			}
			// the test ACL on the source "can be set" even where the file system has none
			if name == posixACLAccessAttr {
				return nil
			}
			return xattr.Set(path, name, value)
		}
	)

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		logs = &bytes.Buffer{}
		log := zerolog.New(logs)
		t = &Tree{log: &log, options: &options.Options{}}
	})

	It("refuses to start where the ACL check fails", func() {
		err := t.checkACLs(dir, failed)
		Expect(err).To(MatchError(ContainSubstring("restoring versions and rolling back uploads would fail")))
		Expect(logs.String()).To(BeEmpty())
	})

	It("only logs a warning where the ACL check fails, with start_despite_acl_check_failure", func() {
		t.options.StartDespiteACLCheckFailure = true
		Expect(t.checkACLs(dir, failed)).To(Succeed())
		Expect(logs.String()).To(ContainSubstring(`"level":"warn"`))
		Expect(logs.String()).To(ContainSubstring("restoring versions and rolling back uploads would fail"))
	})

	It("logs nothing where the ACL check passes, with start_despite_acl_check_failure", func() {
		t.options.StartDespiteACLCheckFailure = true
		noACLs := func(path, name string, value []byte) error {
			return &xattr.Error{Op: "xattr.set", Path: path, Name: name, Err: syscall.ENOTSUP}
		}
		Expect(t.checkACLs(dir, noACLs)).To(Succeed())
		Expect(logs.String()).To(BeEmpty())
	})
})
