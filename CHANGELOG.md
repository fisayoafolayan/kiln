# Changelog

## [Unreleased]

### Fixed
- New projects failed to compile after `go mod tidy`: it picked the latest bob,
  which the generated models don't build against. `kiln generate` now adds bob
  to `go.mod` at the version it was built against, or points at the right
  version if `go.mod` requires another one.
- `kiln generate` on SQLite exited 0 without generating the API layer.
- `?sort=` was ignored for every column except the last.
- `PATCH` with nothing to change returned 500.
- Integer primary keys didn't compile on MySQL and SQLite.
- `--no-bob` and `kiln diff` dropped many-to-many endpoints and treated columns
  with a database default as required on create.
- CHECK and NOT NULL constraint violations returned 500 on every driver. They
  now return 422.
- Postgres array columns produced code that didn't compile. Arrays
  (`pq.StringArray`, `pgtypes.Array[T]`, nullable variants) now map to Go
  slices. Enum arrays are still unsupported.

### Added
- `PATCH` clears a nullable column when sent an explicit `null`.
- Cursor pagination: `GET /users?cursor=` returns `{data, page_size,
  next_cursor}` ordered by primary key. Needs a single string, UUID or integer
  key; incompatible with `sort`.
- `generate.tests: true` generates a fake store and starter tests per table.
  Starter tests now import `gofrs/uuid` when the key is a UUID.
- `rejectUnknownFields` constant in `helpers.go` (off by default).
- `PORT` env var for the generated server (default `8080`).

### Changed
- Generated code targets bob v0.51.0 (was v0.42.0).
- `Create` is a single insert-then-load call (`Insert(setter).One`) on every
  driver instead of insert plus a manual reload. MySQL UUID keys are still
  generated in Go so the inserted row can be reloaded by key.
- `PATCH` and `DELETE` are a single statement on Postgres and SQLite. MySQL
  `PATCH` still looks the row up first.
- Constraint violations are detected from typed driver errors, not messages.
- `decodeJSON` rejects trailing data and returns 413 for oversized bodies.

### Internal
- CI runs golangci-lint, and the end-to-end suite against SQLite, Postgres 18
  and MySQL 8 as service containers.
- End-to-end suite: generates, compiles and runs an API against each database,
  then exercises the endpoints. Run locally with `make test/e2e`, or with
  `KILN_E2E_POSTGRES_DSN` / `KILN_E2E_MYSQL_DSN` set for the database runs.
- Parser parity test between the bob adapter and the `--no-bob` parser.
- Templates moved to `//go:embed` files.

### Upgrading
`helpers.go` is write-once, so existing projects keep their copy and keep
working. For `PATCH` with `null` and typed error detection, delete it and
re-run `kiln generate` (save any edits first).
