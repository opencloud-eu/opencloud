# Maintainer targets; see "Maintaining dependencies" in CONTRIBUTING.md.  Nothing here commits or pushes.
.PHONY: deps deps-check deps-update deps-audit test test-race vet bin/ginkgo

# The weekly refresh: update everything, report what is left, run the gates; exits non-zero if any of them failed.
deps:
	scripts/deps.sh all

# Read-only report; exits non-zero if anything needs attention.
deps-check:
	scripts/deps.sh check

# Set the go directive to the oldest supported Go minor (at the lowest patch the dependencies need), update all dependencies and GitHub Actions.
deps-update:
	scripts/deps.sh update

# Exits non-zero unless everything that differs from BASE (default origin/master), committed or not, is nothing but dependency versions. Run it after committing the refresh.
deps-audit:
	scripts/deps.sh audit $(BASE)

vet:
	go vet ./...

# The suites run as the plans in .ginkgo/plans.jsonc, with the ginkgo CLI built from go.mod into bin/.
# By default a plan is scaled to fit this machine's cores; `make test TEST_PROCS=8` sets the total instead,
# and `GINKGO_FLAGS=--focus=Eventually` narrows the run.
PLAN_SCALE = $(if $(TEST_PROCS),max-procs:$(TEST_PROCS),fit)

# Always rebuilt (go caches it), so the CLI matches go.mod.
bin/ginkgo:
	go build -o bin/ginkgo github.com/onsi/ginkgo/v2/ginkgo

test: bin/ginkgo
	bin/ginkgo -plan=test -plan-proc-scale=$(PLAN_SCALE) $(GINKGO_FLAGS)
	go test ./...

test-race: bin/ginkgo
	bin/ginkgo -plan=race -plan-proc-scale=$(PLAN_SCALE) $(GINKGO_FLAGS)
	go test ./...
