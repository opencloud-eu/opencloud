package osu_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestOsu(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "OpenSearch Query Builder Suite")
}
