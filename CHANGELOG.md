# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed
- **Client (mem, redis)**: the bucket and collection registries (`WithBucket`, `Bucket`, `Buckets`,
  `RemoveBucket`, `Collection`, `Collections`, `RemoveCollection`) were unsynchronized maps;
  concurrent use could crash the process with `concurrent map read and map write`.
- **Bucket (redis)**: concurrent `UpdateWithTs` calls on one key could store an older value over a
  newer one; the timestamp check and the write are now one transaction.
- **Bucket (redis)**: doc labels were updated read-modify-write, so concurrent `AddLabels` /
  `RemoveLabels` lost labels (5 of 20 survived in a test) and left the doc and the label index
  disagreeing; `Delete` racing a label change left index entries behind. Label changes and `Delete`
  are now transactions. `AddLabels` on a doc that no longer exists returns an error instead of
  recreating it.
- **Bucket (redis)**: a label containing `,` was split into several labels and could not be cleaned
  up on delete. Labels are now escaped in storage (`%`→`%25`, `,`→`%2C`); labels without those
  characters are stored exactly as before.
- **Bucket (mem)**: `Remove` left the removed docs usable: a doc handle the caller still held could
  read its value and add labels, which put the removed key back into the label index; `Keys` then
  returned it, and an AND label filter panicked with a nil-pointer dereference. Removed docs are now
  marked deleted (operations fail, as after `Delete`) and their expiry timers are stopped.
- **Doc expiry (mem, redis)**: an expiry belongs to the key, not to the doc handle. In redis each
  `Doc(key)` handle had its own timer, so `CancelExpire` or `Delete`/`Remove` through another handle
  did not stop it and the callback still fired. In mem a replaced timer that was already firing could
  clear the new one. `Expire` now replaces any expiry set for the key, `CancelExpire`, `Remove`,
  `Delete` and `Clear` cancel it, and a cancelled or replaced callback never runs.
- **Bucket `Scan` (mem, redis)**: the backends matched patterns differently. Redis returned the
  bucket's key-index entry as an extra `""` key for `*`, and scanned the whole Redis keyspace; mem
  used `path.Match`, where `*` stops at `/` and `[` patterns can fail. Both now use Redis glob
  semantics (`*` matches `/`, `?`, `[...]`, `[^...]`, `\` escapes) and return only the bucket's keys;
  redis iterates the bucket's key index with `SSCAN`. An empty pattern matches every key.
- **Clear / Delete (redis)**: bucket `Clear`/`Delete`, collection `ClearAll`/`Delete` and timeline
  `Clear` built their `SCAN` pattern from the name unescaped, so a name containing `*`, `?` or `[`
  also deleted other buckets', collections' or timelines' data (clearing bucket `b*` deleted bucket
  `bx`). Names are now escaped in the pattern.
- **Bucket (redis)**: `Docs` and `Values` failed the whole call when one key's command failed (e.g.
  `WRONGTYPE`), instead of returning the other keys' results with a `*model.BatchError`, as
  documented and as the memory backend does.
- **Collection (mem)**: `Remove` with no members returned an error; it is now a no-op, as in the
  redis backend.
- **Doc (redis)**: `WithTime` on a deleted doc succeeded and left a partial hash behind (outside the
  key index, so never cleaned up). `Time` and `Labels` on a deleted doc returned empty values; `Time`
  on an existing doc that was never timestamped returned an error. Now, as in the memory backend,
  `WithTime`, `Time` and `Labels` fail for a deleted doc, and `Time` returns the zero time for a doc
  without a timestamp.
- **Module path** is now `github.com/leonkaihao/cache/v3`. `go.mod` still declared `/v2` while the
  release was tagged v3.0.0, so Go modules rejected that tag and v3 could not be installed.
  Update imports from `github.com/leonkaihao/cache/v2/...` to `github.com/leonkaihao/cache/v3/...`.
- **Timeline (mem)**: `GetAt`, `GetRange` and `GetAffectedRange` omitted a field whenever the query
  time fell between two of its points. Range snapshots now carry every field's latest value.
- **Timeline (mem)**: a rejected non-force `Append` no longer leaves earlier fields written.
- **Timeline (redis)**: force-overwriting a value at an existing timestamp replaced it instead of
  storing a second value next to it, which made reads pick a value by sort order and skewed `MaxCount`.
- **Timeline (redis)**: `Insert` at an older timestamp no longer moves the key's latest update time
  backwards, so `Keys(AfterTs)` matches the memory backend.
- **Timeline (redis)**: `Remove` treated key names as glob patterns: removing `k*` deleted `k1`'s data.
- **Timeline (redis)**: `Timeline` and `GetAffectedRange` return "key not found" for unknown keys, as
  the memory backend does.
- **Timeline (redis)**: read errors were discarded and looked like missing data. Batch reads now return
  `*model.BatchError` with per-key errors; other keys keep their results.
- **Timeline (redis)**: concurrent non-force writes to the same timestamp could both succeed.

### Changed
- **Names (breaking)**: bucket, collection and timeline names must not contain `/` (use `:` for
  hierarchy). In Redis a name containing `/` could address another object's data (bucket `a/K/x`,
  key `y` and bucket `a`, key `x/K/y` were the same Redis key) and its `Clear` could delete it.
  `NewBucket` returns an error wrapping the new `model.ErrInvalidName`; `Collection` and `Timeline`
  return an object whose methods all return it. The rule is the same in both backends.
- **Timeline (breaking)**: keys must be non-empty and must not contain `/`. Every method that takes a
  key returns an error wrapping the new `model.ErrInvalidKey` (batch reads report it per key in
  `*model.BatchError`); `model.ValidateTimelineKey` checks a key up front. In the Redis layout `/`
  separates key and field, so a key such as `a/F/x` read and overwrote fields of key `a`. Field
  names are not restricted. Both backends enforce the rule. Data written under such keys by earlier
  versions can still be listed with `Keys` and removed with `Clear`.
- **Timeline**: retention trims a field when that field is written; writes to other fields leave it
  unchanged. A policy set with `WithOptions` applies to each field at its next write.
- **Timeline**: `TimeValue` snapshots in one `GetRange`/`GetAffectedRange` result may share
  `*FieldTimeValue` pointers for unchanged fields; treat results as read-only.
- **Timeline (redis)**: requires Redis 6.2+ (Lua scripting, `ZADD GT`). Storage layout is unchanged.

### Performance
- **Label filters (redis)**: bucket and timeline `Keys(LabelFilter)` are evaluated inside Redis by a
  Lua script in one round trip, instead of fetching every label set's members to the client. The
  smallest filter step supplies the candidates (sized with `SCARD`); timeline `AfterTs` is applied in
  the same script. Filtering 10 000 keys down to 10: 4.7 ms → 0.18 ms (bucket) and 5.1 ms → 0.18 ms
  (timeline), 1.1 MB → 2 KB allocated. A single label: 0.55 → 0.40 ms. A filter that matches every
  key across 8 labels is about 8% slower (3.4 → 3.7 ms) but allocates 95% less. Results are
  unchanged. The interface is unchanged.
- **Timeline (redis)**: `GetRange` and `GetAffectedRange` take 2 round trips regardless of key and
  snapshot count (were 1 + K*(1+T)); `GetAt`/`GetLatest` take 2 for any number of keys (1 with a
  field filter); `Append` is one round trip including retention; `Remove` takes 2 for any number of
  keys and no longer scans the keyspace. GetRange over 1000 points: 104 ms -> 0.9 ms; Append with
  retention: 3.9 ms -> 0.27 ms; Remove of 10 keys: 9.8 ms -> 0.4 ms (local Redis 7).
- **Timeline (mem)**: range queries use a k-way merge instead of per-timestamp lookups and a bubble
  sort: GetRange over 1000 points 1.5 ms -> 0.31 ms. Field filters are looked up directly.

### Tests
- Every test that needs Redis is now behind the `integration` build tag; `make test` / plain
  `go test ./...` never connect to Redis (redis timeline tests used to connect to `localhost:6379`).
- New `make test/coverage` (unit + integration, `-race`, fails below `COVERAGE_MIN`, default 80%);
  CI uploads its `coverage.txt` to Codecov. Shared test suites (`pkg/client/test`) and samples
  (`cmd/`) are excluded from the figure. Coverage: 36.9% → 91.0%; every library package ≥ 89%.
- Tests for `pkg/coding`, `pkg/logger`, `pkg/model` labels and members maps, and `internal/invalid`.
- The shared `TimelineTestSuite` now runs on both backends, with regression tests for the above.
- New shared `TimelineBenchSuite` with identical workloads for both backends.
- All Redis tests honour `REDIS_ADDR`.

## [2.1.0]

### Added
- **Timeline**: New `CacheTimeline` interface for time-indexed state storage
  - Support for sparse field updates (only changed fields stored per timestamp)
  - Out-of-order event insertion with `Insert()` method
  - Time-based queries: `GetAt()`, `GetExact()`, `GetRange()`, `GetLatest()`, `Timeline()`
  - Recomputation support with `GetAffectedRange()`
  - Configurable retention policies (count + duration with min/max strategies)
  - Per-key retention policy overrides
  - Microsecond-precision timestamps with automatic normalization
  - Atomic field merging for concurrent writes to same timestamp
  - Memory and Redis backend implementations
- New timeline constants in `pkg/consts/consts.go`:
  - `TIMELINE_PREFIX = "T@"`
  - `TS_PREFIX = "TS/"`
  - `RETENTION_PREFIX = "R/"`
- Timeline methods on `CacheClient` interface:
  - `Timeline(name string) CacheTimeline`
  - `Timelines() []CacheTimeline`
  - `RemoveTimeline(name string) error`
- Comprehensive test suites for timeline functionality
- Timeline examples in `cmd/sample-mem/main.go` and `cmd/sample-redis/main.go`
- Timeline documentation in `examples/timeline/README.md`

### Changed
- Updated README.md with Timeline section and examples
- Extended project structure to include timeline components

## [2.0.0] - Previous Release

### Changed
- All operations now accept `context.Context` as first parameter
- All operations now return errors instead of panicking
- Production-safe error handling throughout
- Redis client accepts `WithTimeout()` option

### Breaking Changes
- Context parameter added to all methods
- Error returns added to all operations
- Several method signatures changed for consistency

See previous CHANGELOG for detailed v2.0.0 changes.
