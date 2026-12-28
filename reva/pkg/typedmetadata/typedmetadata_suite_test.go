package typedmetadata_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTypedmetadata(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Typedmetadata Suite")
}
