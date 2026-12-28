# Architecture

funda-cli is a single Go binary (`cmd/funda`) that keeps a local SQLite
database of Dutch housing listings, lets you search it offline, and can run as
a monitor that sends alerts. Everything is pure Go (`CGO_ENABLED=0`), so it
cross-compiles to Linux, macOS and Windows and to WebAssembly for the site demo.

## Data flow

```
 discovery            enrichment              local use
 ---------            ----------              ---------
 Funda sitemap  ─┐                        ┌─> search / view / map
 (per category)  ├─> listing_refs ─> fetch ─> listings ─┼─> game guess / hunter
 MVGM pages     ─┘   (id, url, city,   details  (price, area,  └─> check / watch ─> notify
 (per city)          category, lastmod)          postcode, ...)        (telegram, webhook, smtp)
```

1. **Discovery** (`funda sync`). `internal/sitemap` reads the Funda sitemap
   index for a category (rent, buy, newbuild) across the whole country; the
   city comes from the listing URL. `internal/mvgm` scrapes MVGM search pages
   for one city. Both produce `model.ListingRef` rows in `listing_refs`.
2. **Enrichment** (`funda enrich`, `funda fetch`). `internal/enrich` calls the
   Funda listing-detail JSON API; `internal/mvgm` parses MVGM detail HTML (plus
   rental conditions into `rental_details`). Both produce `model.Listing`
   rows in `listings`. Details such as price, area and postcode only exist
   after this step.
3. **Local use**. `search`, `view`, `map`, `stats`, `serve` and the games read SQLite only.
   `map`/`view --map` render OpenStreetMap data from Overpass
   (`internal/termmap`).
4. **Monitoring** (`funda check`, `funda watch`). See below.

All HTTP to listing sources goes through `internal/client`, which wraps
`impersonate-http` to send browser-like TLS/HTTP requests.

## Packages

| Path | Role |
|---|---|
| `cmd/funda` | CLI entry point, `version`, `health` subcommand and optional HTTP health server. |
| `cmd/funda-wasm` | WebAssembly entry point; exposes `fundaExec` to `site/demo.js`. |
| `internal/app` | Command parsing and orchestration for every subcommand, including the monitor cycle (`monitor.go`, which also runs watches' `auto_apply` as notification jobs of provider `auto_apply`), games (`game.go`) and the apply flow shared by the CLI and the web UI (`applyflow.go`: prefilled apply, automatic apply, site removal) and remote apply agents (`agent.go`: the queue behind `/api/v1/agent/*` and the `funda agent` client). |
| `internal/api` | `funda serve`: JSON API under `/api/v1/` (listings, watches and their matches, alert history, monitor state, and apply actions through the `Actions` interface: apply, applications, forget, remove on site, automatic apply; state-changing requests need the `X-Funda-Action: 1` header and a same-host `Origin`) and the web UI (`ui/`, plain JS plus vendored Leaflet, embedded in the binary). No authentication; one middleware wraps every request. `serve --watch` runs `watchLoop` from `internal/app` in a goroutine and reports it through `Server.Monitor`. The UI is an installable web app (`manifest.webmanifest`, `service-worker.js` caching only the UI shell, never `/api/`). `funda app` (`internal/app/desktop.go`) opens it in a Chrome app window with its own profile (`app-profile`, never apply's); `make app` wraps that in `Funda.app` (`scripts/macos-app.sh`, `packaging/macos/`). `funda service` (`internal/app/service.go`) installs `serve --watch` or `agent` as a launchd LaunchAgent or systemd user unit. |
| `internal/model` | Shared types (`Listing`, `ListingRef`, `RentalDetails`), Funda JSON response parsing, postcode parsing/matching. No internal imports. |
| `internal/store` | SQLite access (`modernc.org/sqlite`): schema, additive migrations, search, lifecycle, notification jobs, check lock, recorded applications and remembered form values (`apply_fields`). |
| `internal/sources` | Source registry: the `Source` interface (`Sync`, `Fetch`, categories, city-scoped or nationwide) and adapters for Funda and MVGM. Every command and the monitor look sources up here. |
| `internal/kamernet`, `internal/housinganywhere`, `internal/vesteda`, `internal/canvas`, `internal/ourdomain` | Further rental sources (see `SOURCES.md`). |
| `internal/sitemap` | Funda sitemap discovery. |
| `internal/enrich` | Funda listing-detail fetch. |
| `internal/mvgm` | MVGM discovery and detail parsing; `/mijnwoning/` request cards and site removal (`withdraw.go`); automatic viewing requests (`autoapply.go`: skip popular listings, remove cards that cannot get a viewing, walk the 4-step form). |
| `internal/client` | Browser-impersonating HTTP client. |
| `internal/alert` | Pure alert-message formatter shared by the monitor and the browser demo (`notify` command). |
| `internal/logging` | Logger setup (`log/slog`, text or JSON, level from `--log-level`/`FUNDA_LOG_LEVEL`, with per-component overrides such as `info,client=debug`), a `Logger` interface, and context helpers `WithLogger`/`From`/`For` (`For` tags a logger with a component: `client`, `sync` or `monitor`). |
| `internal/monitor` | Monitor config loading/validation (JSON or YAML) and notification providers. |
| `internal/apply` | Applicant profile (`apply` config section), message templates, the contact-form fill script (profile values, then values remembered per host; reports fields the user changes by hand), and the browser profile folder. Never submits; automatic sending lives in the sources (`sources.AutoApplier`). |
| `internal/browser` | Opens a visible Chrome window (`chromedp`, pure Go) with a persistent profile, a script that runs on each page in an isolated JavaScript world, and a binding that passes the script's reports back to Go. Used by `apply`, site removal and automatic apply. |
| `internal/game`, `internal/gameimage` | Offline price-guessing and House Hunter games, saves, history, optional photos. |
| `internal/termmap` | Terminal map rendering from Overpass data. |
| `internal/stats` | Market statistics (`funda stats`, `GET /api/v1/stats`, the UI's Stats page): on market, new, left and median prices per day, month or year, computed from `listing_refs` first/last seen times, plus status columns and days to taken from `listing_status_events`; `funda stats build` fills that history for any city through the monitor's `refreshListing`. Sync history is judged per group (source and category, plus city for city-scoped sources), starting at the group's first full sync. See `STATS.md`. |
| `internal/flood` | Flood outlook lookup (`funda flood`, watch `max_flood_depth`/`show_flood`): PDOK Locatieserver places a postcode, LIWO WMS gives the maximum depth per probability class, overstroomik.nl is the fallback. Plain `net/http` (public government services, not listing sources). See `FLOOD.md`. |
| `internal/area` | Neighbourhood lookup (`funda area`, watch `min_safety`/`show_area`): PDOK places the location and names the neighbourhood of the nearest address, the Leefbaarometer WMS gives the 100 m grid scores, CBS OData gives police crime (47022NED) and neighbourhood figures (86165NED). Plain `net/http`. See `AREA.md`. |
| `internal/webdemo` | Offline command interpreter over fictional data for the browser demo (`search`, `show`, `guess`, `notify`), plus the site watch editor's helpers (`ConfigToJSON` for YAML import, `Postcodes`; `site/watch-editor.js`, whose source list `internal/sources/site_test.go` checks). Must not import `store`, `client` or `app`. |
| `site/` | Static GitHub Pages site and browser terminal demo. |

## Database

One SQLite file (`FUNDA_DB`, default `./funda.db`), WAL mode. Schema is created
and migrated in `store.Open`; migrations are **additive only** (new tables,
`ALTER TABLE ... ADD COLUMN`) so existing data survives upgrades.

| Table | Contents |
|---|---|
| `listing_refs` | Discovered listings. Primary key `(source, id)`. |
| `listings` | Fetched details, including `postal_code` (normalized, e.g. `3511AB`), `contact_url` (contact-form page, Funda only) and `enriched_lastmod`. |
| `rental_details` | MVGM rent conditions, income rule, drawings. |
| `listing_lifecycle` | Availability status, next check time, generation for reopened listings. See `LISTING_LIFECYCLE.md`. |
| `notification_jobs`, `notification_events`, `notification_deliveries` | Alert queue and delivery history (older tables kept for compatibility). |
| `watch_baseline_refs`, `monitor_watches` | Which listings existed before a watch's first run. |
| `price_drop_events` | Recorded price drops. |
| `monitor_check_lock` | Single-row lease so only one `check` runs at a time. |
| `listing_status_events` | One row per listing status change (`active`, `under_option`, `unavailable`, `removed`), written by `RecordFetchSuccess`/`RecordFetchFailure` in the same transaction as `listing_lifecycle`. Seeded once from `listing_lifecycle`; `stats_meta.status_history_since` records when, and stats show no status counts for earlier periods. Read by `internal/stats` for the status columns and days to taken. |
| `flood_lookups` | Flood outlook cache, keyed by `model.FloodKey` (postcode, else coordinates or address). Never expires; `funda flood --refresh` replaces a row. |
| `area_lookups` | Neighbourhood cache (`model.AreaInfo` as JSON), keyed by `model.LocationKey` (same keys as flood). Never expires; `funda area --refresh` replaces a row. |

## Monitor cycle

`checkCycle` in `internal/app/monitor.go`, run once by `check` and on an
interval by `watch` and `serve --watch` (both through `watchLoop`). Watch
filters come from `monitor.Watch.Query`, `Watch.Accepts` and
`Watch.AcceptsFlood` and `Watch.AcceptsArea`, which the API's match list
uses too (flood and area data from the cache only):

1. Take the check lock.
2. For watches not yet initialized, baseline the listings already known in
   their cities (unless `notify_existing`).
3. Discover: Funda sitemap once per category; MVGM once per city.
4. Refresh: for each watch city, fetch up to `enrich_limit` missing, stale or
   due listings; update lifecycle status and price-drop events.
5. Match: search each watch city with the watch filters (price, area,
   bedrooms, postcodes), skip inactive and baseline listings, queue one job per
   provider and event (`new_match`, `reopened`, `price_drop`), then claim and
   send. Watches with `max_flood_depth` or `show_flood` look up each match's
   flood outlook first (cached per postcode in `flood_lookups`); the alert
   reads it from the cache. Watches with `min_safety` or `show_area` do the
   same with `area_lookups`.
6. Retry: send alert jobs that are due again (failed past their backoff, a
   lease that ran out), whether or not their listing still matched in step 5,
   so an "Applied automatically" alert is not lost when the listing is now
   skipped as applied. Jobs queued over 24 hours ago are left; listing alerts
   (`new_match`, `reopened`, `price_drop`) whose listing left the market or
   changed generation are skipped.
7. Write the heartbeat file (`FUNDA_HEALTH_FILE`) used by `funda health`.

A watch needs at least one city because discovery and refresh are per city and
postcodes are only known after enrichment. Postcode areas filter inside those
cities.

## Configuration

`internal/monitor.Load` reads JSON, or YAML when the file ends in `.yaml` or
`.yml` (converted to JSON, so the `json` struct tags are the single source of
field names). Credentials are referenced by environment variable name, never
stored in the file.

## Builds and releases

- `make build`, `make test`, `make lint`, `make wasm`.
- CI (`.github/workflows/ci.yml`): gofmt check, vet, race tests, wasm build,
  Linux cross-builds, Docker image build.
- Release (`.github/workflows/release.yml`): on a pushed `v*` tag, a manual
  run with a version (tags the branch head), or a release published in the
  UI, run tests, create the release if missing, then `scripts/package-release.sh` builds stripped binaries for
  linux/darwin/windows × amd64/arm64, packs `funda_<os>_<arch>.tar.gz`
  (`.zip` on Windows; no version in the name, so `releases/latest/download`
  links stay stable),
  writes `checksums.txt`, and uploads them to the release.
- Docker (`Dockerfile`, `compose.yaml`): runs `funda watch` as a non-root user.
