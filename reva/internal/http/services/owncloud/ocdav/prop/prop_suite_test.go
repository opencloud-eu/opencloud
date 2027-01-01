package prop_test

import (
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestProp(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Prop Suite")
}
