---
name: funda-cli
description: Search Dutch rental and sale listings (Funda, MVGM) with the funda CLI - discover, fetch details, filter by city, postcode area or range, price, size and bedrooms, read results as JSON, and set up alert watches. Use when the user asks to find, compare, monitor or get alerts for housing in the Netherlands.
---

# funda-cli

`funda` keeps a local SQLite database of Dutch housing listings. Searching is
offline and fast; only `sync`, `enrich`, `fetch`, `check` and `watch` contact
listing sites.

## Setup

Check for the binary with `funda version`. If it is missing, download the
archive for the platform from the latest release and put `funda` on `PATH`:

```sh
# os: linux | darwin | windows (.zip)   arch: amd64 | arm64
curl -fsSLO https://github.com/sc0Vu/funda-cli/releases/latest/download/funda_linux_amd64.tar.gz
tar -xzf funda_linux_amd64.tar.gz && install funda_linux_amd64/funda ~/.local/bin/funda
```

Or build from source with Go 1.25+: `go install github.com/sc0vu/funda-cli/cmd/funda@latest`.

The database is `./funda.db` unless `FUNDA_DB` is set. Use one fixed path,
e.g. `export FUNDA_DB=~/.local/share/funda/funda.db`, so data persists between
sessions.

## Data pipeline

1. `funda sync --category rent|buy|newbuild` - discover all Funda listings of
   that category nationwide (references only: id, URL, city).
   Other rental sources (rent only): `--source kamernet` and
   `--source vesteda` (nationwide, city ignored), `--source mvgm --city X`,
   `--source housinganywhere --city X`, `--source canvas --city X` and
   `--source ourdomain --city X` (one city per sync).
2. `funda enrich --source SOURCE --city CITY --category rent --limit 25` -
   fetch details (price, area, bedrooms, energy
   label, postcode, coordinates) for listings that have none.
3. `funda search ... --json` - query locally.

Price, area, bedrooms and postcode filters only match listings with fetched
details. If a search returns `[]`, check `funda search --city CITY --unfetched
--limit 5` and enrich more before concluding nothing exists.

## Searching

```sh
funda search --city amstelveen --category rent --max-price 1800 --min-area 50 --fetched --json
funda search --postcode 1181-1189,1111-1113,1115 --category rent --json
funda view --json <listing-id>          # one listing, plus MVGM rental conditions and cached "flood" and "area"
```

Flags: `--source all|funda|mvgm|kamernet|housinganywhere|vesteda|canvas|ourdomain`, `--city`, `--postcode`, `--category
rent|buy|newbuild|all`, `--max-price`, `--min-area`, `--fetched`,
`--unfetched`, `--removed` (only listings confirmed removed by the source;
they are hidden otherwise), `--limit` (default 50), `--income`/`--savings` (MVGM income
eligibility estimate), `--url`, `--json`.

`--postcode` takes comma-separated areas. Each is a prefix (`35`, `3511`,
`3511A`, `3511 AB`) or an inclusive range of the same form (`1181-1189`,
`3511AA-3511KZ`).

JSON fields per listing: `source`, `id`, `url`, `transaction_type` (`rent`,
`buy`, `newbuild`), `city`, `address`,
`postal_code` (`3511AB`, empty if unknown), `price` (euros; monthly for
rent), `living_area` (m²), `bedrooms`, `rooms`, `energy_label`, `latitude`,
`longitude`, `status`, `fetched_at`, `has_details`, `contact_url` (Funda's
contact-form page, omitted when unknown); with `--income`:
`required_income`, `eligibility`.

`funda serve [--addr 127.0.0.1:8787]` serves a local web UI and a read-only
JSON API (no authentication; keep it on localhost). `GET
/api/v1/listings` takes the search filters as query parameters (`source`,
`category`, `city`, `postcode`, `min_price`, `max_price`, `min_area`,
`min_bedrooms`, `details=fetched|unfetched`, `removed=include|only`, `limit`, `offset`) and returns
`{"items": [...], "next_offset": N|null}` with the JSON fields above.
`GET /api/v1/listings/{source}/{id}` adds `rental_details`, `lifecycle`,
`price_drops` and `applied_at`. With `--config monitor.yaml` it also serves
`/api/v1/watches`, `/api/v1/watches/{name}/matches`,
`/api/v1/notifications` (`watch`, `status`, `limit`, `offset`) and
`/api/v1/monitor`; `--watch` runs the monitor loop in the same process.
`--allow-host NAME[,NAME]` accepts extra Host names (e.g. a Tailscale
`tailscale serve` name for phone access). `funda app [--config FILE]
[--watch]` opens the same UI in its own Chrome app window, starting a
server if none runs on `--addr` and stopping it when the window quits.
`funda service install|status|uninstall [--agent] [--config FILE]
[--print]` runs `serve --watch` (or `agent`) as a login service (launchd
on macOS, systemd user unit on Linux), copying the env vars the config
names into it; install it only when the user asks, after `--print`.
To write a `monitor.yaml` without editing YAML, point the user to the
watch editor at https://sc0vu.github.io/funda-cli/watch-editor.html
(runs in the browser, downloads the file).

City is the place on the listing, often a suburb: postcodes 1181-1189 are
`amstelveen`, not `amsterdam`. Combine `--postcode` without `--city` when
unsure.

## Alerts

Watches live in a JSON or YAML config (`.yaml`/`.yml`):

```yaml
providers:
  tg: {type: telegram, token_env: TELEGRAM_BOT_TOKEN, chat_id_env: TELEGRAM_CHAT_ID}
watches:
  - name: amstelveen-rent
    source: funda                 # or mvgm, kamernet, housinganywhere, vesteda, canvas, ourdomain (rent only)
    cities: [amstelveen, diemen]  # at least one city
    category: rent
    postcodes: ["1181-1189", "1111-1113"]
    max_price: 1800
    min_area: 50
    min_bedrooms: 1
    max_flood_depth: 0.5          # optional: skip listings that could flood deeper (meters; 0 = dry only)
    show_flood: true              # optional: add the flood depth to alerts
    min_safety: 5                 # optional: skip listings whose Leefbaarometer safety class (1-9) is lower
    show_area: true               # optional: add safety, livability, crime and neighbourhood figures to alerts
    notify: [tg]
```

Alerts list address, postcode, price, size, bedrooms, energy label and,
for MVGM and Vesteda, the required gross income. Watches with
`max_flood_depth` or `show_flood` also get a `🌊 Flood:` line, and watches
with `min_safety` or `show_area` a `🏘 Neighbourhood:` line. A listing
whose flood or area data cannot be fetched is kept.

## Market statistics

```sh
funda stats --category rent --city utrecht --by day          # last 30 days
funda stats --category buy --city amstelveen,diemen --by month --json
funda stats --category rent --postcode 35,1181-1189 --by year --from 2026
funda stats --category buy --city utrecht --by month --segment price
```

Flags: `--source`, `--category rent|buy|newbuild|all`, `--city A,B`,
`--postcode AREAS`, `--by day|month|year`, `--from`/`--to` (`2026`,
`2026-11` or `2026-11-01`), `--segment price|area|bedrooms|energy|postcode`
(`price` needs a category), `--json`. JSON: `{"by","from","to","data_from",
"data_to","listings","periods":[{"period","on_market","new","left",
"sync_days","priced","median_price","median_price_per_m2","available",
"status_tracked","under_option","rented_or_sold","unknown","taken",
"taken_gone","taken_timed",
"median_days_to_taken","avg_days_to_taken","months_of_supply",
"left_taken","left_available","left_unchecked","reopened","relisted",
"price_cuts","median_price_cut_pct","cut_timed","median_days_to_cut",
"median_price_listed","median_service_cost","median_deposit",
"median_required_income"}],"status_known","status_since","segment_by",
"segments":[{"segment","listings","median_price","taken","taken_timed",
"median_days_to_taken","avg_days_to_taken","price_cut",
"median_price_cut_pct"}]}`. Price cuts exist only for listings the monitor
refreshes; drops of 50% or more are ignored as parse errors.
`months_of_supply` is available listings over taken per month (lower is
tighter). `median_price_listed` uses each listing's latest price.
Periods with `status_tracked` false predate the status history (no status
counts). Taken includes `taken_gone`: last seen available, then gone. Status
columns (listings on the market at period end by last known status) and
days to taken (first seen to under option/rented/sold) need recorded
statuses: `funda stats build --city CITY [--category rent] [--limit 200]
[--older-than 24h] [--delay 1s] [--dry-run]` fetches listing pages (one
request each, so ask before large runs); the monitor records them for its
watches, and for more cities with the top-level config `status_check:
{cities: [...], category: rent, source: all, limit: 50, older_than: 24h}`. Numbers come
from the user's own sync history (from `data_from`), not from an official
market source; new and left pile up on the first sync after a gap
(`sync_days` 0 means no sync that period). Postcode filters count only
listings with fetched details. Prices are medians of new listings with
details, and only for a single category. `GET /api/v1/stats` takes the
same parameters. See STATS.md.

## Flood risk

```sh
funda flood 3011AD [10]        # postcode (and house number): max water depth if flood defences fail
funda flood <listing-id>       # a stored listing
funda flood --city utrecht     # fill the cache for a city's fetched listings (--limit 50)
funda flood --json 3011AD      # {"key","source","found","latitude","longitude","max_depth","depths","checked_at","class"}
```

`max_depth` is in meters (0 = stays dry). `depths` holds one value per
probability class, `high`, `medium`, `low`, `very low` and `extremely low`
(LIWO only). `class` is the most likely class in which the location floods.
`source` is `liwo` (postcode placed by PDOK) or `overstroomik` (fallback
when PDOK does not know the postcode). `found: false` means no service
could place the location. Results are cached per postcode in the database;
`--refresh` asks again. Not covered: rain, groundwater and sewer flooding.
See FLOOD.md.

## Neighbourhood: safety, livability, crime

```sh
funda area 3512JE [21]         # postcode (and house number)
funda area <listing-id>        # a stored listing
funda area --city utrecht      # fill the cache for a city's fetched listings (--limit 50)
funda area --json 3512JE 21    # {"key","found","latitude","longitude","livability_year","grid_code","livability","safety","physical","social","amenities","housing","buurt_code","buurt_name","municipality","figures_year","residents","avg_woz","rented_pct","crime_from","crime_to","crimes","burglaries","checked_at","crimes_per_1000"}
```

Scores are Leefbaarometer classes for the 100 m grid cell, 1 to 9, higher
is better. `livability` is overall (1 very poor to 9 excellent); `safety`,
`physical`, `social`, `amenities` and `housing` compare with the Dutch
average (5 = average). 0 means no score there. `crimes` and `burglaries`
are police-registered counts in the CBS neighbourhood (`buurt_code`) from
`crime_from` to `crime_to` (12 months, `YYYY-MM`); `crimes_per_1000` divides
by `residents`, which inflates busy centres. `avg_woz` is in euros. Cached
per postcode; `--refresh` asks again. See AREA.md.

Providers: `telegram`, `webhook` (`url_env`, HTTPS only), `smtp` (`host`,
`port` 465 or 587, `username_env`, `password_env`, `from`, `to`). Secrets are
environment variables; never write them into the file.

```sh
funda watch list --config monitor.yaml                 # validate and show
funda check --config monitor.yaml --no-notify          # one cycle, no alerts
funda check --config monitor.yaml                      # one cycle with alerts
```

Vesteda listings have no postcode, so `--postcode` and watch `postcodes`
never match them; filter Vesteda by city. HousingAnywhere covers only the
first 23 results per city. Canvas and OurDomain listings are room/unit
types in Greystar buildings, not single flats; their postcode is the
building's, so postcode ranges match whole buildings. OurDomain Bullewijk
is the exception: one listing per flat (IDs like
`amsterdam-bullewijk-15-a7`) with real status, size and energy label, and
`funda apply` opens the flat's Presendoo contact form. `funda apply --auto`
also works for Bullewijk flats if the apply section sets `residence`
(nl/eu/non_eu) and `auto_consent: true`; that consent includes an EDR
credit check, so never set it for the user without asking.

## Rules for agents

- Search the local database first. Run `sync`/`enrich` only when data is
  missing or stale, keep `--limit` small (25-50), and do not loop them: the
  sources rate-limit and their terms apply. Personal research use only.
- `funda check` without `--no-notify` sends real messages; ask the user
  first. `funda watch` runs forever; start it only in the background or as a
  service when the user asks.
- `funda game ...` is interactive; do not run it.
- `funda apply <id>` opens Chrome for the user to send an application
  themselves and waits for them at a prompt; run it only when the user asks.
  It never submits the form. MVGM opens its viewing-request form, which
  needs the user's ikwilhuren.nu login in apply's Chrome window. The
  `apply` config takes optional `first_name`/`last_name`. MVGM allows 5
  open requests: `apply` warns at 5 recorded open ones; after the user
  removes one at ikwilhuren.nu/mijnwoning/, `funda apply remove --source
  mvgm <id>` forgets it locally. `--site` also removes it on ikwilhuren.nu
  after a y/N prompt (irreversible; refuses requests in a draw without
  `--force`); run it only when the user names the listing and asks.
  `funda apply --auto <id>` (MVGM only) SENDS a viewing request without
  the user, using details saved in their ikwilhuren.nu account, and may
  first remove cards that can no longer get a viewing (lost draws,
  listings with no viewings left, interest-only entries). It skips
  listings MVGM marks as having many viewing requests; run it
  only when the user asks for that listing. `--dry-run` sends and removes
  nothing. Watch field `auto_apply: true` does it for each new MVGM match;
  add it only when the user asks. With a config `agent: {token_env: ...}`
  the monitor queues those applications and `funda agent --server URL`
  (token in `FUNDA_AGENT_TOKEN`) on a machine with Chrome sends them; it
  runs until stopped, so start it only when the user asks. Alerts: one
  after the 5th failed try, and one when queued applications waited
  `agent.offline_after` (default 30m) with no agent asking for work.
  `funda apply --no-browser <id>` prints the
  message from the config's `apply` template; `funda apply list --json`
  lists recorded applications (`source`, `listing_id`, `applied_at`,
  `address`, `city`, `price`, `url`). Watches skip applied listings.
  `funda apply fields --json` shows form values remembered per site
  (host, then field name, then value); they are personal data, so show them
  only when the user asks.
- Errors go to stderr as `error: ...` with exit code 1. Logs also go to
  stderr; add `--log-level debug` before the command (e.g. `funda --log-level
  debug enrich ...`) to see HTTP status codes when diagnosing failures, and
  `--log-level warn` to quiet routine output. Set a level per area with
  `--log-level info,client=debug` (areas: `client` for HTTP, `sync` for
  sync/enrich, `monitor` for check/watch).
- Report prices with their period (per month for rent) and link `url`.
