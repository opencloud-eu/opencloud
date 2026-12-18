[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0) [![GoDoc](https://godoc.org/github.com/opencloud-eu/reva?status.svg)](https://godoc.org/github.com/opencloud-eu/reva)
[![Go Report Card](https://goreportcard.com/badge/github.com/opencloud-eu/reva)](https://goreportcard.com/report/github.com/opencloud-eu/reva) 
================

![REVA Logo](https://raw.githubusercontent.com/cs3org/logos/efd3d2649478193e74f3de5a41247445941026b6/reva/logo.jpg)

REVA is an interoperability platform. It connects storage, sync and share platforms and application providers, and it does it in a vendor and platform neutral way by using the [CS3 APIS](https://github.com/cs3org/cs3apis).

## Installation

[Download](https://github.com/opencloud-eu/reva/releases) to get the latest available release.

## Build and run it yourself

You need to have [Go](https://golang.org/doc/install) (version 1.16 or higher), [git](https://git-scm.com/) and [make](<https://en.wikipedia.org/wiki/Make_(software)>) installed. Some of these commands may require `sudo`, depending on your system setup.

#### Build

```
$ git clone -b main https://github.com/opencloud-eu/reva
$ cd reva
$ make build
```

## Run tests

Reva's codebase continuously undergoes testing at various levels.

To understand which tests exist, you can have a look at the [Makefile](https://github.com/opencloud-eu/reva/blob/main/Makefile).

The tests run by OpenCloud's instance of [Woodpecker CI/CD](https://woodpecker-ci.org/) are defined in the [.woodpecker](https://github.com/opencloud-eu/reva/tree/main/.woodpecker) folder.

NB: The [tests/oc-integration-tests/ci](https://github.com/opencloud-eu/reva/tree/main/tests/oc-integration-tests/ci) and [tests/oc-integration-tests/local](https://github.com/opencloud-eu/reva/tree/main/tests/oc-integration-tests/local) folders contain the configuration fixtures that are used to start up the Reva instance to test (on CI/CD or on your local system, respectively), for the acceptance tests ("ownCloud legacy integration tests").

### Unit tests

This runs the `<unit>_test.go` files that appear next to some of the `<unit>.go` files in the code tree.

For instance `pkg/utils/utils_test.go` contains unit tests for `pkg/utils/utils.go`.

To run all of them you can do `make test`.

If you see `TestGetManagerWithInvalidUser/Nil_in_user` fail, [try removing](https://github.com/cs3org/reva/issues/1736) `/etc/revad/users.json` on your system.

To run a single one of them you can do:

```sh
$ go test `go list ./pkg/utils/...`
ok  	github.com/opencloud-eu/reva/v3/pkg/utils	0.374s
```

### Integration tests (GRPC)

See [tests/integration](https://github.com/opencloud-eu/reva/tree/main/tests/integration).
This requires Redis.

```sh
export REDIS_ADDRESS=127.0.0.1:6379
make test-integration
```

You can get more verbose output with `ginkgo -v -r tests/integration/`.

NB: This will work better on Linux than on MacOS because of issues with static linking (`library not found for -lcrt0.o`).

### Acceptance tests (ownCloud legacy)

See [Running Acceptance Tests](https://github.com/opencloud-eu/reva/tree/main/tests/acceptance).

## License

To promote free and unrestricted adoption of [CS3 APIs](https://github.com/cs3org/cs3apis) and the reference
implementation [REVA](https://github.com/cs3org/reva) by all EFSS implementations and all platforms and
application providers, both community and commercial, Open Source and
Open Core, [CERN](https://home.cern/) released the source code repositories under [Apache 2.0 license](https://github.com/cs3org/reva/blob/master/LICENSE).

Further evolution of the CS3 APIs will be driven by the needs of the
Educational and Research community with the goal of maximizing the
portability of the applications and service extensions.

REVA is distributed under [Apache 2.0 license](https://github.com/opencloud-eu/reva/blob/main/LICENSE).

## Logo

REVA logo's have been designed and contributed to the project by Eamon Maguire.

## Disclaimer

There is no backward compatibility promises and semantic versioning yet.
Semantic versioning will be added once v1.0.0 is reached.

If you want to use it, vendor it. It is always OK to change things to make things better.
The API is not 100% correct in the first commit.
