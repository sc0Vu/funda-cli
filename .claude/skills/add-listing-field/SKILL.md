---
name: add-listing-field
description: Add a new property attribute (e.g. year built, plot area) to stored listings end to end - model, parsers, SQLite migration, search filter, CLI output and tests. Use when asked to capture, store, show or filter on a new listing field.
---

# Add a listing field

Follow the path `postal_code` took. Do every step; a missed scan column or
upsert placeholder fails silently or at runtime.

1. **Model** - `internal/model/model.go`: add the field to `Listing` with a
   snake_case `json` tag. If it needs normalization, add helpers in their own
   file in `internal/model` with tests (see `postcode.go`).
2. **Funda parser** - fill it in `FundaListingResponse.ToListing()`. Prefer
   stable sources first (`AddressDetails`, `Price`, `KenmerkByID`), then
   `Advertising.TargetingOptions`, then `FastView`. Add any missing JSON
   fields to the response structs.
3. **MVGM parser** - `internal/mvgm/mvgm.go` `Fetch`: add a regexp to the
   `var (...)` block and set the field. Skip only if MVGM pages lack it, and
   say so.
4. **Migration** - `internal/store/sqlite.go` `init()`: append
   `{"listings", "<column>", "<TYPE>"}` to the migration list. Do not edit the
   `CREATE TABLE` statements or `migrateSourceSchema`; migrations are
   additive.
5. **Store** - in `UpsertListing` add the column to the INSERT column list,
   one more `?`, the `ON CONFLICT ... SET` list and the args. In `Search` add
   `COALESCE(l.<column>, <zero>)` to the SELECT and the matching `&l.<Field>`
   to `rows.Scan` in the same position.
6. **Filter** (if requested) - add a field to `SearchQuery`, a `where` clause
   with `?` args (never string-concatenate user input), and wire it into
   `runSearch` flags, `game.go` if relevant, and `monitor.Watch` +
   `checkCycle` for watch filters. Validate watch values in `monitor.Load`.
7. **Output** - `runSearch` table, `runView`, and `formatListingMessage` if
   alerts should show it.
8. **Tests** - model parsing test, a store test with `t.TempDir()` that
   upserts and searches, config validation test if a watch field was added.
9. **Docs** - README search/monitoring sections, `examples/monitor.json` and
   `examples/monitor.yaml` for watch fields.

Verify:

```sh
gofmt -l $(git ls-files '*.go') internal
go vet ./... && go test ./...
cp funda.db /tmp/migrate-check.db && FUNDA_DB=/tmp/migrate-check.db go run ./cmd/funda search --fetched --limit 3
```

The last command proves the migration runs on an existing database. Note in
the summary that previously enriched listings stay empty until re-fetched.
