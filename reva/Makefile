SHELL := bash
NAME := reva

ifneq (, $(shell command -v go 2> /dev/null)) # suppress `command not found warnings` for non go targets in CI
include ../.bingo/Variables.mk
endif
include ../.make/default.mk

REVAD := cmd/revad/revad
GOLANGCI_LINT_TIMEOUT ?= 450s

# revad runs the reva services without OpenCloud around them. It is only built
# for the integration tests, OpenCloud doesn't ship it.
.PHONY: build
build:
	go build -o $(REVAD) ./cmd/revad

.PHONY: clean
clean:
	@echo "- $(NAME): clean"
	@rm -f $(REVAD) coverage.out

.PHONY: go-mod-tidy
go-mod-tidy:
	@echo "- $(NAME): go-mod-tidy"
	@go mod tidy

.PHONY: go-generate
go-generate: $(MOCKERY)
	$(MOCKERY)

# The unit tests. Those of the posix driver need inotifywait (inotify-tools).
.PHONY: test
test:
	go test -race -timeout 30m -coverprofile coverage.out $$(go list ./... | grep -v -e /tests/integration -e /tests/benchmark)

.PHONY: go-coverage
go-coverage:
	@if [ ! -f coverage.out ]; then $(MAKE) test  &>/dev/null; fi;
	@go tool cover -func coverage.out | tail -1 | grep -Eo "[0-9]+\.[0-9]+"

# The integration tests start revad processes and talk to them.
.PHONY: test-integration
test-integration: build
	cd tests/integration && go test -race -timeout 15m ./...

# The run time depends a lot on the disk of the machine: on the CI runners it
# varies between 3 and more than 10 minutes, the default timeout of go test.
.PHONY: test-benchmark
test-benchmark:
	cd tests/benchmark && go test -timeout 30m

# reva has a lint configuration of its own (.golangci.yaml), which the
# configuration in the root of the repository leaves reva to.
.PHONY: lint
lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run --modules-download-mode vendor --timeout $(GOLANGCI_LINT_TIMEOUT)

.PHONY: lint-fix
lint-fix: $(GOLANGCI_LINT)
	gofmt -w .
	$(GOLANGCI_LINT) run --modules-download-mode vendor --fix
