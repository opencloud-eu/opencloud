# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Release notes for versions older than `v2.2.8` are on the
[GitHub releases page](https://github.com/gookit/config/releases).

## [Unreleased]

## [v2.2.11] - 2026-12-11

### Added

- With `ParseTime`, a duration target now accepts the standard Go duration forms
  (`1h30m`, `1.5s`, `300ms`) instead of only a number plus one unit. #243

### Fixed

- `DumpToFile()` encodes the data before it opens the target file, so a failed
  encoder no longer leaves a truncated (empty) config file behind. #239
- `LoadOSEnvByFilter()` keeps the spaces inside an env value, like `LoadOSEnv()`
  does, by splitting on the first `=` instead of trimming the value. #241
- `LoadSMap()` creates the data map when it is nil, so a string-map load after
  `SetData(nil)` no longer panics. #240
- `Options.SetTagName()` no longer panics when `Options.DecoderConfig` is nil. #246
- Decoding into a defined string type (eg. `type Level string`) no longer panics
  on the type assertion inside the value decode hook. #242
- `AddDriver()` keeps the registered format names unique, and `DelDriver()` drops
  the format from `DriverNames()`: the name list can no longer repeat an entry or
  list a format that is not loadable any more. #244

### Changed

- Dependencies: `gookit/goutil` v0.8.6 → v0.10.0, `gookit/ini/v2` v2.3.3 → v2.3.5,
  and the indirect `go-viper/mapstructure/v2` → v2.5.0, `goccy/go-yaml` → v1.19.2.

## [v2.2.10] - 2026-11-06

### Added

- `Get()` accepts an array index in a key path, eg. `parent.child[1]`. #231

### Fixed

- `StringMap()` parses env values for `map[string]string` results. #232
- Environment variables are expanded in string slices. #230
- A negative slice index in a key path returns an error instead of panicking. #221
- The int/uint readers keep the full `int64` range on 32-bit platforms, read `uint`
  with the platform width, reset an out-of-range float value like the int readers,
  and no longer return the clamped value of an out-of-range `int64`. #228
- Negative durations are parsed during struct decoding. #236
- The root map is initialized when writing after `SetData(nil)`. #237
- Data writes run under the data lock together with their hook, the lock is
  released before the set hooks run, inspection reads are locked while the data is
  replaced, and the read caches are cleared when a value is set. #225 #229 #235
- `DumpTo`/`DumpToFile` return the errors of a configuration write. #224

## [v2.2.9] - 2026-07-04

### Added

- Docs: a debounce reload example for the file watcher.

### Fixed

- `ReloadFiles()` resets the loaded data before re-reading the files, so keys that
  were removed from a file do not stay in the config.
- `Duration()` parses Go duration strings such as `300s` and `1h30m`. #218

## [v2.2.8] - 2026-05-05

### Added

- `LoadFilesByFilter()` loads config files picked by a filter function.
- `LoadOSEnvByFilter()` loads the OS environment variables picked by a filter
  function, with an optional config key for each of them.

### Fixed

- Panic and wrong results in `Exists()` and `GetValue()`. #206
- Parsing of a zero duration that carries a unit. #202

### Changed

- The minimum Go version is now 1.21.

[Unreleased]: https://github.com/gookit/config/compare/v2.2.11...HEAD
[v2.2.11]: https://github.com/gookit/config/compare/v2.2.10...v2.2.11
[v2.2.10]: https://github.com/gookit/config/compare/v2.2.9...v2.2.10
[v2.2.9]: https://github.com/gookit/config/compare/v2.2.8...v2.2.9
[v2.2.8]: https://github.com/gookit/config/compare/v2.2.7...v2.2.8
