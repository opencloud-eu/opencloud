# Reva

![REVA Logo](https://raw.githubusercontent.com/cs3org/logos/efd3d2649478193e74f3de5a41247445941026b6/reva/logo.jpg)

Reva connects storage, sync and share platforms and application providers through the [CS3 APIs](https://github.com/cs3org/cs3apis). Storage, sharing and WebDAV in OpenCloud come from it: the services of OpenCloud start the services of Reva with their own configuration.

This directory is part of the Go module of OpenCloud, so its packages are imported as `github.com/opencloud-eu/opencloud/reva/...`. Their Go API can change at any time.

## History

The code started as [cs3org/reva](https://github.com/cs3org/reva). OpenCloud forked it in January 2025 and developed it in the repository [opencloud-eu/reva](https://github.com/opencloud-eu/reva), until it was merged into this one with its history. In the commit messages from before the merge, references such as `opencloud-eu/reva#123` and `cs3org/reva/pull/123` point to the issues and pull requests of those repositories. [CHANGELOG.md](CHANGELOG.md) lists the changes up to the last release of opencloud-eu/reva. Later changes are in the changelog of OpenCloud.

## Build

`revad` is the daemon of Reva. OpenCloud doesn't ship it, but the integration tests start it.

```sh
make -C reva build    # builds reva/cmd/revad/revad
```

## Tests

The tests of Reva have their own targets, the `make test` of the repository root leaves them out. They run with the race detector.

```sh
make -C reva test               # unit tests
make -C reva test-integration   # builds revad and runs tests/integration against it
make -C reva test-benchmark     # runs tests/benchmark
```

To run the tests of one package:

```sh
go test -race ./reva/pkg/utils/...
```

The tests of the posix storage driver need `inotifywait` from the inotify-tools.

The CI runs the unit, integration and benchmark tests as the pipelines `test-reva-unit`, `test-reva-integration` and `test-reva-benchmark`, see [.woodpecker.star](../.woodpecker.star).

## Linter and mocks

Reva has its own golangci-lint configuration in [.golangci.yaml](.golangci.yaml), which the lint of the repository root leaves out, and its own mockery configuration in [.mockery.yaml](.mockery.yaml).

```sh
make -C reva lint          # runs golangci-lint
make -C reva go-generate   # generates the mocks
```

The CI pipeline `lint-reva` runs both. It fails on every finding of the linter, and when the generated mocks differ from the ones in the repository.

## License

To promote free and unrestricted adoption of [CS3 APIs](https://github.com/cs3org/cs3apis) and the reference
implementation [REVA](https://github.com/cs3org/reva) by all EFSS implementations and all platforms and
application providers, both community and commercial, Open Source and
Open Core, [CERN](https://home.cern/) released the source code repositories under [Apache 2.0 license](https://github.com/cs3org/reva/blob/master/LICENSE).

Reva is distributed under the [Apache 2.0 license](LICENSE).

## Logo

REVA logo's have been designed and contributed to the project by Eamon Maguire.
