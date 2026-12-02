---
name: add-data-source
description: Add a new listing source (a housing site or landlord portal, e.g. Pararius, a rental agency) to funda-cli end to end - discovery, detail parsing, CLI/monitor wiring, tests and docs. Use when asked to support, scrape, sync or monitor listings from a site other than Funda and MVGM.
---

# Add a data source

`internal/mvgm` is the reference implementation: copy its shape, not its
regexps. Read `ARCHITECTURE.md` (data flow) and `internal/mvgm/mvgm.go`
before starting.

## 0. Before writing code

Ask the user, and stop if the answers are not clear:

- Site URL and what to cover: rent, buy, newbuild; nationwide or per city.
- Whether they have checked the site's terms and `robots.txt` allow this
  personal, low-volume use. Fetch `robots.txt` yourself and report what it
  disallows. Do not add CAPTCHA solving, login bypass, proxy rotation or
  anything that defeats an access restriction.

Then inspect, with one request per page type (not a crawl):

1. Discovery: prefer a sitemap (`/sitemap.xml`, `robots.txt` `Sitemap:`
   lines), then a JSON API used by the site, then paginated HTML search.
2. A detail page: look for JSON-LD (`application/ld+json`), embedded JSON
   (`__NEXT_DATA__`, `window.__INITIAL_STATE__`) or an API before HTML
   regexps. Note where price, area, bedrooms, rooms, energy label,
   address, postcode, city, coordinates and status live.
3. A stable listing ID (in the URL or payload) and whether the URL contains
   the city and postcode.

Save trimmed samples as test fixtures (see step 4), with personal data such
as agent phone numbers removed.

## 1. Package `internal/<source>`

Pick a short lowercase source key, e.g. `pararius`. It is stored in every
row, used in `--source`, watch configs and IDs, and must never change.

Export `type Source struct{}` implementing `sources.Source` (see
`internal/sources/sources.go`) without importing `internal/sources` (that
package imports yours). `internal/kamernet`, `internal/vesteda` and
`internal/housinganywhere` are complete examples:

```go
func (Source) Key() string          // "pararius"
func (Source) Categories() []string // e.g. []string{"rent"}
func (Source) CityScoped() bool     // true: discovery per city; false: nationwide
func (Source) Sync(ctx context.Context, profile string, timeout time.Duration, city, category string) ([]model.ListingRef, error)
func (Source) Fetch(ctx context.Context, profile string, timeout time.Duration, ref model.ListingRef) (model.Listing, *model.RentalDetails, error)
```

Keep parsing in functions over `[]byte` so tests need no network; `Sync`
and `Fetch` are thin wrappers that do the HTTP.

Contract (the store, lifecycle and monitor rely on it):

- HTTP only through `client.NewClient(profile, timeout)` and `c.Get`, which
  logs requests at debug level and returns `*client.HTTPStatusError` on
  non-200. Return that error unwrapped or wrapped with `%w`: the monitor
  maps 404/410/429 to lifecycle states and retry delays.
- `ListingRef`: `Source` = key, `ID` stable and unique within the source,
  `URL` canonical and unique within the source (DB constraint
  `UNIQUE(source, url)`), `City` lower case as the site names it,
  `TransactionType` exactly `rent`, `buy` or `newbuild`, `LastMod` if the
  sitemap has it (drives refresh), `FirstSeenAt`/`LastSeenAt` = now (UTC).
- `Listing`: same `Source`, `ID`, `URL`, `City`, `TransactionType` as the
  ref; `Price` in euros (monthly for rent); `LivingArea` m²; `Bedrooms`,
  `Rooms`; `EnergyLabel` upper case (`A+++`..`G`); `PostalCode` via
  `model.NormalizePostcode` (empty if unknown, never guessed);
  `Latitude`/`Longitude`; `Status` such as `available`, `under_offer`,
  `rented`, `sold`, or the raw value lower-cased (see
  `LISTING_LIFECYCLE.md`); `FetchedAt` = `time.Now().UTC().Format(time.RFC3339)`.
- Leave a field zero rather than guessing. Filters treat 0 as unknown.
- Sync must dedupe, cap pagination (MVGM uses `maxPages`), respect
  `ctx.Done()`, and return an error when the page structure yields zero
  links (so a site redesign fails loudly instead of looking like "no
  listings").
- Source-specific extras: reuse `model.RentalDetails` if they fit (service
  cost, deposit, income rule, drawings). Otherwise add a new table via the
  `add-listing-field` skill's migration rules; do not overload columns.

## 2. Wire it in

Add `register(<pkg>.Source{})` to `init` in `internal/sources/sources.go`.
That is all: sync, enrich, fetch, the monitor, config validation and flag
help read the registry. Extend `TestRegistry`/`TestLoadNewSources` if the
source has unusual categories.

Rental details are shown and used (view, alerts, `--income` eligibility)
for any source whose `Fetch` returns non-nil `*model.RentalDetails`.

## 3. Be gentle

- Default to sequential requests, the CLI's existing 30s timeout, and the
  `enrich_limit` the user configured. Add no concurrency.
- Never retry in a tight loop; on 429 return the error and let the
  lifecycle schedule the retry.

## 4. Tests (no network)

In `internal/<source>/<source>_test.go`, with fixtures inline or under
`internal/<source>/testdata/`:

- discovery page or sitemap -> expected refs (IDs, URLs, city, category,
  dedupe, empty page error);
- detail page -> expected `Listing`, including postcode normalization,
  Dutch number formats (`€ 1.250`, `85,5 m²`) and a page missing optional
  fields;
- ID and postcode extraction from URLs;
- config: `monitor.Load` accepts the new source and rejects unsupported
  categories (`internal/monitor/config_test.go`).

## 5. Docs and surfaces

- `SOURCES.md`: a row in the sources table, field coverage and limits.
- `README.md` (sources list, sync/enrich examples), `ARCHITECTURE.md`
  (data flow diagram and package table), `CLAUDE.md` if a rule changes.
- `skills/funda-cli/SKILL.md`: sources, `--source` values, categories.
- `.claude/skills/monitor-config/SKILL.md`: allowed `source` values.
- `examples/monitor.json` and `examples/monitor.yaml`: one example watch.
- Site: hero terminal line "Sources ready" in `site/index.html`.

## 6. Verify

```sh
gofmt -l $(git ls-files '*.go') internal
go vet ./... && go test ./...
GOOS=js GOARCH=wasm go build -o /dev/null ./cmd/funda-wasm
```

Then, with the user's go-ahead (it hits the live site), a small smoke run
against a throwaway database:

```sh
export FUNDA_DB=/tmp/source-smoke.db
funda --log-level debug sync --source <key> --city utrecht --category rent
funda --log-level debug enrich --source <key> --city utrecht --limit 3
funda search --source <key> --fetched --json
```

Report HTTP status codes seen, how many refs and fetched listings came
back, and which fields stayed empty.
