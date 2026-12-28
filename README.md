# funda-cli

**Project website:** https://sc0vu.github.io/funda-cli/ (GitHub Pages; see [`site/README.md`](site/README.md) for setup).

A lightweight local CLI for personal Dutch housing research.

The first version deliberately separates three concerns:

1. **Discovery** — read listing URLs from Funda sitemaps.
2. **Enrichment** — optionally fetch structured details through an adapter.
3. **Search** — query a local SQLite database without repeatedly hitting a remote service.

The bundled enrichment adapter calls Funda API, thanks for `pyfunda`. Funda does not provide a public consumer developer API; internal endpoints may change and use may be subject to Funda's terms. Keep request volume low and use this for personal research.

## Install

Download a prebuilt binary from
[GitHub Releases](https://github.com/sc0Vu/funda-cli/releases): pick
`funda_<os>_<arch>.tar.gz` (`.zip` on Windows; os is `linux`, `darwin` or
`windows`, arch is `amd64` or `arm64`), check it against `checksums.txt`,
extract, and put `funda` on your `PATH`. On macOS you can instead download
`Funda_macOS.zip`, the desktop app (see [Desktop and phone app](#desktop-and-phone-app)).

```bash
curl -fsSLO https://github.com/sc0Vu/funda-cli/releases/latest/download/funda_linux_amd64.tar.gz
tar -xzf funda_linux_amd64.tar.gz
sudo mv funda_linux_amd64/funda /usr/local/bin/
funda version
```

## Build from source

Requires Go 1.25+.

```bash
go mod tidy
go build -o funda ./cmd/funda
```

## First run

Discover rental listings from the sitemap using a browser-profile Go HTTP client:

```bash
./funda sync --category rent --profile chrome
```

Available profiles are `chrome`, `firefox`, `safari`, `edge`, `ios`, and `chrome_android`. The transport reproduces browser-like TLS/HTTP behavior, but the CLI does not implement CAPTCHA/challenge solving, proxy rotation, or retries intended to defeat an explicit access restriction.

Review the references discovered by the sitemap with the same `search` command used for enriched listings:

```bash
./funda search --city utrecht --category rent
```

Only show references that do not have detail data yet:

```bash
./funda search --city utrecht --category rent --unfetched
```

Show the full Funda URL as well:

```bash
./funda search --unfetched --url
```

Unfetched rows show `-` for price, area, bedrooms, and energy label. These fields become available after detail enrichment.

Enrich a small batch:

```bash
./funda enrich --city utrecht --category rent --limit 20
```

Now search locally by structured fields:

```bash
./funda search \
  --city utrecht \
  --category rent \
  --max-price 2200 \
  --min-area 50 \
  --fetched
```

Listings confirmed removed from the source (a second 404 or a 410) are
hidden from `search` and `funda serve`; their rows stay in SQLite. List only
those with `--removed`:

```bash
./funda search --city utrecht --removed
```

Narrow results to postcode areas. Each entry is a prefix: a district (`35`),
a 4-digit area (`3511`) or a full postcode (`3511 AB`). An inclusive range
`LO-HI` takes two entries of the same form (`1181-1189`, `3511AA-3511KZ`).
Separate several entries with commas. Postcodes come from listing details,
so only fetched listings match:

```bash
./funda search --city utrecht --postcode 3511,3512 --category rent
./funda search --postcode "3584 CS"
./funda search --postcode 1181-1189,1111-1113,1115
```

View one listing:

```bash
./funda view 12345678
```

Check the flood risk of a postcode or listing (maximum water depth if the
flood defences fail, from Rijkswaterstaat's LIWO maps, with overstroomik.nl as
fallback; results are cached in the database, one lookup per postcode):

```bash
./funda flood 3011AD
./funda flood 3011AD 10
./funda flood 12345678
./funda flood --city utrecht --limit 50
```

See [FLOOD.md](FLOOD.md) for the data sources and probability classes.

Check the neighbourhood of a postcode or listing: the Leefbaarometer safety
and livability scores of its 100 m grid cell, crime the police registered in
its neighbourhood over the last 12 months, and CBS figures (residents,
average WOZ value, share of rented homes). Results are cached per postcode:

```bash
./funda area 3512JE 21
./funda area 12345678
./funda area --city utrecht --limit 50
```

See [AREA.md](AREA.md) for the sources and what the scores mean.

Market statistics: how many listings were on the market, new or gone per
day, month or year, with median asking prices, filtered by cities or postcode
areas. They come from your own sync history, so they grow with every sync:

```bash
./funda stats --category rent --city utrecht --by day
./funda stats --category buy --city amstelveen,diemen --by month
./funda stats --category rent --postcode 35,1181-1189 --by month --from 2026-09
./funda stats --category buy --city utrecht --by month --segment price
```

They also show price cuts, how long the asking price held, the median
asking price of everything listed, how listings left, listings back on the
market, and median rental costs. `--segment price|area|bedrooms|energy|postcode`
splits the range to show which homes go fastest.

To see how many homes are still available, under option or rented/sold,
and how long homes take to be rented or sold, record listing statuses for
the cities you want. This fetches each listing page, one request per
listing:

```bash
./funda stats build --city utrecht --category rent --limit 500
```

or let the monitor do it every cycle with `status_check` in its config
(see [STATS.md](STATS.md#status)).

The web UI has the same view on its **Stats** page. See [STATS.md](STATS.md).

## Use with AI agents

[`skills/funda-cli/SKILL.md`](skills/funda-cli/SKILL.md) is an
[Agent Skill](https://agentskills.io) that teaches an agent to install and run
`funda`: the sync/enrich/search pipeline, postcode syntax, `--json` output and
watch configs. It is also included in every release archive.

For Claude Code, install it for all projects:

```bash
mkdir -p ~/.claude/skills/funda-cli
curl -fsSL https://raw.githubusercontent.com/sc0Vu/funda-cli/main/skills/funda-cli/SKILL.md \
  -o ~/.claude/skills/funda-cli/SKILL.md
```

Other agents that support the Agent Skills format can load the same folder;
otherwise paste the file into the agent's instructions. `search --json` and
`view --json` give machine-readable output.

## Development

See [`ARCHITECTURE.md`](ARCHITECTURE.md) for the package layout, data flow and
database schema. CI runs gofmt, vet and race tests on every push to `main` and
every pull request. To release, push a version tag (`git tag -a v1.2.3 -m
v1.2.3 && git push origin v1.2.3`) or run **Actions > Release > Run workflow**
with the version: CI tests it, tags the branch head if needed, creates the
GitHub release and attaches compressed
binaries for Linux, macOS and Windows (amd64 and arm64) plus `checksums.txt`,
and `Funda_macOS.zip` (the macOS app, built on a macOS runner, with
`Funda_macOS.zip.sha256`).
Archive names carry no version, so `releases/latest/download/<name>` links
always fetch the newest release.
Build the same archives locally with `make release VERSION=vX.Y.Z`.

## Database

Default database: `./funda.db`

Change it with:

```bash
export FUNDA_DB="$HOME/.local/share/funda/funda.db"
```

Tables:

```text
listing_refs   sitemap-discovered IDs, URLs, city, category, lastmod
listings       API-enriched price, area, rooms, energy label, etc.
flood_lookups  cached flood depth per postcode (funda flood, see FLOOD.md)
area_lookups   cached safety, livability, crime and neighbourhood figures per postcode (funda area, see AREA.md)
listing_status_events  each listing status change (available, under option, rented/sold, removed), for funda stats
```

## Why sitemap + local DB?

The CLI does not make a remote search request every time you type `funda search`.
The normal workflow is:

```text
sitemap -> listing_refs -> optional detail enrichment -> SQLite -> local search
```

This makes the user-facing search fast and keeps remote requests explicit and cacheable.

## Next milestones

- Throttle the request.
- Detect changed sitemap `lastmod` values and refresh only stale details.
- Add `--refresh` to `search`/`view`.
- Add JSON output for shell pipelines.
- Add saved searches and favorites.
- Add a Bubble Tea TUI.
- Add provider abstraction for other Dutch housing sources.

## Sources

Besides Funda, funda-cli reads MVGM (ikwilhuren.nu), Kamernet,
HousingAnywhere, Vesteda, Canvas and OurDomain. All are rentals except
Funda. Canvas and OurDomain (both Greystar buildings) list room types,
not single flats, with the building's postcode, so postcode ranges select
whole buildings. The exception is OurDomain Bullewijk, which is listed per
flat (address, rent, m², bedrooms, energy label, real status) from its
Presendoo availability app, and `funda apply` opens that flat's contact
form; `funda apply --auto` can sign you up for it (see SOURCES.md: needs
`residence` and `auto_consent`, which includes an EDR credit check). See
[SOURCES.md](SOURCES.md) for discovery, field coverage and limits (for
example, Vesteda has no postcodes, so postcode watches never match it).

```bash
funda sync --source kamernet
funda sync --source vesteda
funda sync --source housinganywhere --city utrecht
funda enrich --source vesteda --city utrecht --limit 25
funda sync --source canvas --city amsterdam
funda sync --source ourdomain --city amsterdam
funda search --source ourdomain --postcode 1101-1105   # building postcodes
funda apply --source ourdomain amsterdam-bullewijk-15-a7  # a Bullewijk flat
```

### MVGM

See [MVGM.md](MVGM.md).

```bash
funda sync --source mvgm --city utrecht
funda enrich --source mvgm --city utrecht --limit 50
funda search --source mvgm --city utrecht --fetched --income 60000 --savings 50000
```

## Web UI and JSON API

`funda serve` starts a local web UI and a read-only JSON API over your
database:

```bash
./funda serve                      # http://127.0.0.1:8787
./funda serve --addr 127.0.0.1:9000
./funda serve --config monitor.yaml --watch   # also run the monitor
```

The UI lists listings with filters (source, category, city, postcode areas,
price, area, bedrooms), shows them on an OpenStreetMap map, and opens a detail
page with rental conditions, monitor lifecycle, price drops and when you
applied. Map tiles load from OpenStreetMap; everything else is served from the
binary.

With a monitor config (`--config`, or the default `$FUNDA_CONFIG` /
`./monitor.{json,yaml,yml}` when present) the UI also shows your watches,
the active listings each one matches now, the alert history and the
monitor's state. `--watch` runs the same loop as `funda watch` inside the
server (`--no-notify` turns alerts off); without it, run `funda watch`
separately: SQLite and the check lock handle both at once.

### Desktop and phone app

`funda app` opens the UI in its own Chrome (or Chromium, Edge) app window,
with no tabs or address bar. It reuses a funda server already running on
`--addr`, or starts one (`--config`, `--watch` as for `serve`) and stops it
when you quit the window. The window has its own Chrome profile, so it never
blocks **Apply in Chrome** or an agent. Set `FUNDA_CHROME` if Chrome is not
found.

```bash
./funda app --config monitor.yaml --watch
```

The UI follows your system's light or dark setting; the header button
switches between Auto, Light and Dark, remembered per browser.

The UI is also an installable web app: in Chrome or Edge, use **Install** in
the address bar for a window and Dock or Start-menu icon. On a phone, reach
your computer over Tailscale (`tailscale serve 8787` gives an HTTPS name),
start the server with `--allow-host your-mac.tailnet.ts.net`, and use **Add
to Home Screen**. The server has no login: never expose it to the internet.

On macOS, download `Funda_macOS.zip` from the
[latest release](https://github.com/sc0Vu/funda-cli/releases/latest/download/Funda_macOS.zip),
unzip it and move `Funda.app` to Applications, or build it with `make app`
(`dist/Funda.app`). It is a universal binary signed ad hoc only, not with an
Apple Developer ID, so macOS blocks the first launch: open **System Settings >
Privacy & Security** and click **Open Anyway** (or right-click the app,
**Open**). The bundle also contains the CLI at
`Funda.app/Contents/Resources/bin/funda`. It runs `funda app` with the data
folder `~/Library/Application Support/funda-cli/` (or `$FUNDA_HOME`): put or
symlink `funda.db` and `monitor.yaml` there. Logs go to
`~/Library/Logs/funda-app.log`.

### Run in the background: `funda service`

`funda service install` runs `funda serve --watch` as a background service
of your user: it starts at login and restarts after a crash. On macOS it
is a LaunchAgent (`~/Library/LaunchAgents/io.github.sc0vu.funda.plist`,
logs in `~/Library/Logs/funda.log`); on Linux a systemd user unit
(`~/.config/systemd/user/funda.service`, logs with `journalctl --user -u
funda`). `--agent` installs `funda agent` instead (`--server`,
`--token-env`, `--config` as for the agent).

```sh
export TELEGRAM_BOT_TOKEN=... TELEGRAM_CHAT_ID=...   # what the config names
funda service install --config monitor.yaml --print   # show it, change nothing
funda service install --config monitor.yaml
funda service status
funda service uninstall
```

Services do not see your shell's environment, so install copies the
variables the config names (provider credentials, the agent token) and
`FUNDA_DB` (made absolute; default `./funda.db`) into the service
definition, readable by you only; `--print` shows it with secrets hidden.
Reinstall after changing them. It is a user service, not a system one:
automatic applications need Chrome and your login session. Stop any
`funda serve --watch` you started by hand first. Not available on
Windows: use Task Scheduler.

The server is for personal use: it has **no authentication**, so it listens
on localhost by default and logs a warning if `--addr` is not a loopback
address. It only answers requests whose `Host` header is a loopback name
(`localhost`, `127.0.0.1`, `[::1]`) or the host of a non-loopback `--addr`
(for `0.0.0.0` or an empty host: this machine's addresses and host name);
others get `421 Misdirected Request`, which blocks DNS rebinding pages from
reading your data. It never returns notification credentials or provider
settings, and URLs in stored send errors are replaced with `<url>`.

The UI can also apply, from a listing page or the **Apply** button on each
row of the listing tables: **Apply in Chrome** opens apply's
Chrome window on the machine running `funda serve`, prefilled as with
`funda apply`; you send the form there, then click **I sent it** to record
it. The **Applications** page lists recorded applications with each
capped source's count (MVGM: 5), and can forget one or remove it on the
site (MVGM), which first shows the site's own text and asks. Requests that
change something (`POST`, `DELETE`) must carry the header
`X-Funda-Action: 1` and, when they send an `Origin`, come from the server's
own host; other websites cannot add that header, so they cannot trigger
these actions (`403`).

| Endpoint | Returns |
|---|---|
| `GET /api/v1/listings` | `{"items": [...], "limit", "offset", "next_offset"}`. Items have the same fields as `funda search --json`. Query parameters: `source`, `category`, `city`, `postcode` (same syntax as `--postcode`), `min_price`, `max_price`, `min_area`, `min_bedrooms`, `details` (`fetched`, `unfetched`, `any`), `removed` (`include` or `only`; removed listings are hidden by default), `limit` (default 50, max 500), `offset`. |
| `GET /api/v1/listings/{source}/{id}` | One listing plus `first_seen_at`, `last_seen_at`, `rental_details`, `lifecycle`, `price_drops` and `applied_at`. |
| `GET /api/v1/sources` | Registered sources with their categories, `apply_limit` (open applications allowed, if capped) and `withdraw` (funda can remove applications on the site). |
| `GET /api/v1/cities` | Cities with their number of known listings. |
| `GET /api/v1/stats` | Market statistics as in `funda stats --json`. Query parameters: `source`, `category`, `city` (comma separated), `postcode`, `by` (`day`, `month`, `year`), `from`, `to`, `segment`. See [STATS.md](STATS.md). |
| `GET /api/v1/watches` | `{"configured", "config_path", "watches": [...]}`: each watch's filters (including `max_flood_depth`, `show_flood`, `min_safety` and `show_area` when set), providers (name and type only), whether it is initialized, and alert counts by status. |
| `GET /api/v1/watches/{name}/matches` | Active listings that pass the watch's filters now (`max_flood_depth` and `min_safety` use cached data only and keep listings without it), with `baseline`, `applied_at` and `last_notified_at`, cheapest first: `{"watch", "items", "total", "truncated"}`. At most the 1000 cheapest across all the watch's cities are returned; `total` counts all matches and `truncated` says if more exist. |
| `GET /api/v1/notifications` | Alert history, newest first: `watch`, `provider`, `event_type` (`new_match`, `reopened`, `price_drop`), `status`, `attempts`, `last_error` and the listing. Query parameters: `watch`, `status` (`pending`, `sending`, `sent`, `failed`, `skipped`), `limit`, `offset`. |
| `GET /api/v1/monitor` | Config, check lock, last heartbeat (`FUNDA_HEALTH_FILE`), and with `--watch` the loop's last and next check. |
| `GET /api/v1/applications` | `{"items", "limits", "available"}`: recorded applications (same fields as `funda apply list --json`) and, per capped source, `max`, `open`, `manage_url`, `keep_hint`, `reached`. |
| `POST /api/v1/apply/{source}/{id}` | Opens the prefilled form in Chrome; returns `target`, `message` and `limit`. One Chrome window at a time: `409` when busy, also when apply's Chrome profile is open elsewhere (another `funda apply`, an agent, a window left open). |
| `POST /api/v1/apply/{source}/{id}/finish` | Body `{"sent": true|false}`: closes Chrome; `true` records the application and remembers typed fields. |
| `DELETE /api/v1/applications/{source}/{id}` | Forgets a recorded application (not on the site). |
| `POST /api/v1/applications/{source}/{id}/withdraw` | Body `{"force": false}`: finds the request on the site and returns `token` and the site's `description`. Nothing is clicked yet. |
| `GET /api/v1/agent/jobs`, `POST /api/v1/agent/jobs/{id}` | For `funda agent` only (Bearer token, see "Applying from another machine"). |
| `POST /api/v1/withdrawals/{token}` | Body `{"confirm": true|false}`: `true` removes it on the site, `false` cancels. |

Errors are JSON `{"error": "..."}` with status 400 (bad filter or body),
403 (action without `X-Funda-Action` or from another origin), 404, 409
(Chrome busy, no apply section, request in a draw, ...) or 421
(unexpected `Host`).

```bash
curl -s 'http://127.0.0.1:8787/api/v1/listings?city=utrecht&category=rent&max_price=1800&details=fetched' | jq '.items[].address'
```

## Terminal map

Fetched listings with latitude/longitude can be rendered as a Unicode Braille map using live OpenStreetMap data from the Overpass API:

```bash
./funda map --source funda 12345678
./funda map --source mvgm --radius 800 --width 100 --height 30 some-listing-id
./funda view --source funda --map 12345678
```

The renderer requests nearby roads, buildings, waterways, water, parks, and grass areas and rasterizes their real OSM geometry into a 2x4-dot Braille canvas per terminal cell. The property is marked by a cross at the center. `--radius` is in meters. Map rendering requires network access; normal local search/view behavior remains offline unless `--map` or the `map` command is used.

## Games (experimental, offline)

Funda CLI includes two local games, each supporting **buy** and **rent**:

- **Guess the Price:** Estimate the advertised asking price or monthly rent. Prices and source listing URLs are hidden until you submit your guess. Optional Detective hints cost 100 points.
- **House Hunter:** Explore cached properties, schedule viewings, perform **fictional** inspections, and make simulated buying offers or rental applications. No real offers or applications are sent.

Games use enriched listings already stored in the local SQLite database. Run `sync` and `enrich` first; games do not fetch fresh property data.

```bash
# Five-round guessing games
./funda game guess --mode buy --city utrecht
./funda game guess --mode rent --city utrecht --detective

# Daily guessing challenges (UTC-based seed)
./funda game guess --mode buy --city utrecht --daily
./funda game guess --mode rent --city utrecht --daily

# House Hunter: buying and renting
./funda game hunter --mode buy --city utrecht --budget 375000
./funda game guess --mode buy --city utrecht --postcode 3511,3512
./funda game hunter --mode rent --city utrecht --income 4500 --income-multiplier 3
```

### Daily challenges

`--daily` generates a deterministic seed from the UTC date, city, game, and mode. **This does not guarantee identical properties for different players**: rounds are selected from each player's local database. Scores should only be compared when datasets match. There is no online leaderboard or globally synchronized daily challenge.

### Saving progress and scores

Completed game results are saved to a local history file **by default**. House Hunter also checkpoints progress so you can quit and resume later.

```bash
./funda game hunter --mode buy --city utrecht
./funda game hunter --mode buy --city utrecht --resume
./funda game hunter --mode buy --city utrecht --restart

# Disable local saving, or override its location
./funda game guess --mode buy --no-save
./funda game guess --mode buy --history-file ./game-history.json
./funda game hunter --mode buy --save-file ./hunter-save.json
```

The default history location is `~/.local/share/funda/game-history.json` on Linux, `~/Library/Application Support/funda/game-history.json` on macOS, and `%AppData%\funda\game-history.json` on Windows. House Hunter saves beside the default history file. Resume validates the saved property sequence and asking prices; if the local database has changed, restart the game instead.

### Controls and images

In House Hunter, use `v` for viewing, `i` for a fictional inspection, `e` for cached details, `a` for a simulated bid/application, `s` to skip, and `o` to open the original listing in a browser. The simulation has a 20-turn limit.

Optional photo URLs can be supplied using `--photos-file`; the game currently displays **links**, not native inline photos. `--image-mode auto|kitty|iterm2|link|none` selects the image capability preference, but actual inline listing-image integration is not yet implemented. Automatic photo extraction is deferred.

### Test and limitations

```bash
go test ./...
go test -race ./...
go build -o funda ./cmd/funda
```

Inspections, rival bids, and rental-selection outcomes are fictional. They must not be used to assess actual property condition, valuation, or application chances. The complete application test suite still requires verification in the project's configured Go environment. See [GAMES.md](GAMES.md) for more details and [RELEASE_CANDIDATE.md](RELEASE_CANDIDATE.md) for release status.

## Property monitoring (experimental)

The `check` and `watch` commands fetch/sync source listings, refresh missing or stale
property details, match configured watches and deliver notifications. They use the
same SQLite database as the existing CLI. Configuration is JSON or YAML,
chosen by file extension (`.yaml`/`.yml` is YAML, anything else JSON); see
`examples/monitor.json` and `examples/monitor.yaml`. The site's
[watch editor](https://sc0vu.github.io/funda-cli/watch-editor.html) builds
and edits the file in your browser (nothing is uploaded) and downloads
`monitor.yaml`. Without `--config`, commands use
`$FUNDA_CONFIG`, or else the first of `monitor.json`, `monitor.yaml`,
`monitor.yml` found in the current directory. Environment variables hold credentials; do not store
Telegram bot tokens in the config file.

```sh
export TELEGRAM_BOT_TOKEN='...'
export TELEGRAM_CHAT_ID='...'
funda notify test --config examples/monitor.json --provider telegram_personal
funda check --config examples/monitor.json
funda watch --config examples/monitor.json
```

Use `funda check` from cron or a systemd timer; `watch` is a long-running
process. Ctrl+C (or SIGTERM) stops `check`, `watch` and `enrich` cleanly
between listings and exits with status 130; a second Ctrl+C force-quits
and leaves the check lock to expire (see
[LISTING_LIFECYCLE.md](LISTING_LIFECYCLE.md)). Do not run concurrent checks against the same database. The first
successful check establishes a baseline when `notify_existing` is false. Each
watch can name multiple providers, and delivery status is stored per
watch/property/provider. A failed alert is retried with backoff (up to 5
tries, within 24 hours) in later checks, even after its listing stops
matching; alerts about a listing that has left the market are dropped. Supported providers: Telegram, HTTPS JSON webhook
and SMTP email (see [EMAIL_MONITORING.md](EMAIL_MONITORING.md)). A check refreshes up to
`enrich_limit` missing/stale properties per watch city, so a large initial backfill
may require several checks. A watch can cover several
cities with `"cities": ["amstelveen", "diemen"]` (combined with `city` if both
are set). Add `"postcodes": ["1181-1189", "3511", "3512AB"]` to alert only on
properties in those postcode areas (same syntax as `search --postcode`:
prefixes or inclusive ranges). Postcodes are matched in every listed city. At
least one city is required, because discovery and refresh run per city and
postcodes are only known after details are fetched. Use the city named on the
listing, e.g. `amstelveen` for 1181-1189, not `amsterdam`. Listings enriched before
postcode support have no postcode until their next refresh. The crawler relies on source visibility and cannot
guarantee immediate discovery. Check source terms and permitted reuse before
running a public alert service. Listings you recorded with `funda apply` get
no further alerts. Add `max_flood_depth: 0.5` (meters) to a watch to skip
listings that could flood deeper than that if the flood defences fail, or
`show_flood: true` to add the flood depth to its alerts; see
[FLOOD.md](FLOOD.md). Add `min_safety: 5` (1 to 9) to skip listings in
grid cells with a lower Leefbaarometer safety class, or `show_area: true` to
add the neighbourhood line to alerts; see [AREA.md](AREA.md).

### Logging

Logs go to stderr; command output (tables, `--json`) stays on stdout. Choose
the level with a global flag before the command, or with an environment
variable:

```sh
funda --log-level debug check --config monitor.yaml   # every HTTP request, sync and refresh step
funda --log-level warn watch --config monitor.yaml    # only failures
FUNDA_LOG_LEVEL=info FUNDA_LOG_FORMAT=json funda watch --config monitor.yaml
```

| Level | What you see |
|---|---|
| `debug` | HTTP requests with status and timing, sync counts, refresh candidates, each refreshed listing |
| `info` (default) | check start/finish, refresh totals, matches per watch, notifications sent, listings gone from their source (404, 410) |
| `warn` | other listing fetch failures (429, 5xx, timeouts), a check skipped because another check is running |
| `error` | failed checks, notifications or database writes |

To set a level per area, list `area=level` after an optional default level,
separated by commas. Areas without their own level use the default (`info`
when omitted):

```sh
funda --log-level info,client=debug watch --config monitor.yaml   # HTTP detail only
FUNDA_LOG_LEVEL=warn,monitor=info funda watch --config monitor.yaml
```

| Area | Covers |
|---|---|
| `client` | HTTP requests with status and timing |
| `sync` | `sync` and `enrich`: sync counts, enrich candidates and fetch failures |
| `monitor` | `check` and `watch`: cycles, refreshes, matches, notifications, health server |

Each log line carries a `component` field naming its area.

`--log-format json` emits one JSON object per line for log collectors. In
Docker, set `FUNDA_LOG_LEVEL` / `FUNDA_LOG_FORMAT` in `.env`.

Each alert shows the event (new match, back on the market, price drop with
old and new price; a drop of half the price or more, or one read from a
page that was not the listing, is a parse error and does not alert), rent or sale, address, postcode and city, price
(`/month` for rent), size, bedrooms, energy label, and the required gross
income when the source states one (MVGM, Vesteda), the flood outlook
for watches with `show_flood` or `max_flood_depth`, and the neighbourhood
(safety, livability, crime) for watches with `show_area` or `min_safety`.

Example cron entry (adjust binary and config paths):

```cron
*/10 * * * * /usr/local/bin/funda check --config /home/user/.config/funda/monitor.json
```

## Applying to listings

`funda apply` prepares an application to one listing; you send it yourself.
Add an `apply` section to your monitor config:

```yaml
apply:
  name: Sam de Vries
  # first_name/last_name: optional, for forms with separate fields. Without
  # them name is split at the first space ("Sam" / "de Vries").
  first_name: Sam
  last_name: de Vries
  email: sam@example.org
  phone: "0612345678"
  message: |
    Dear landlord, I would like to view {address} in {city}.
    Kind regards, {name}
  # Only for automatic applications on Presendoo (OurDomain Bullewijk):
  # residence: nl          # registered with a Dutch municipality (nl, eu, non_eu)
  # auto_consent: true     # let funda tick consent boxes, incl. an EDR credit check
```

Message placeholders: `{name}`, `{email}`, `{phone}`, `{address}`,
`{postcode}`, `{city}`, `{price}`, `{url}`. Unknown placeholders stay as
written.

```sh
funda apply --config monitor.yaml 44609198      # opens Chrome with the form filled
funda apply --no-browser 44609198               # only print the message
funda apply list                                # what you applied to (--json too)
funda apply remove --source mvgm <listing-id>   # forget one you withdrew on the site
funda apply remove --site --source mvgm <id>    # remove it on ikwilhuren.nu too (asks first)
funda apply --source mvgm --auto <id>           # MVGM: send it without clicking (--dry-run to try)
funda apply fields                              # form values remembered per site
funda apply fields --clear [--host www.funda.nl]
```

`apply` prints the message, then opens a visible Chrome window: on Funda
straight at the contact form (`makelaar-contact/?listingId=...`), on MVGM
at the viewing-request form (`ikwilhuren.nu/bezichtigingsaanvraag/...`),
on OurDomain Bullewijk flats at the flat's Presendoo page with its contact
form, on other sources at the listing page, where you open the contact
form yourself. MVGM needs a free ikwilhuren.nu account: log in once in the
window `apply` opens. The login stays in apply's own Chrome profile, so
later runs open the form directly. Its form has several steps; each
profile value goes into the first matching field only, so co-tenant
fields stay empty, and name prefixes (tussenvoegsel) and initials are
left for you. MVGM allows 5 open viewing requests per account: when 5
applications recorded in funda are still open (listing not removed or
unavailable), `apply` warns and lists them. Free a slot yourself at
`ikwilhuren.nu/mijnwoning/` (keep requests that show "Drawing viewing
requests closes at ...", they are still in the draw), then run
`funda apply remove --source mvgm <listing-id>`. Or let funda remove it:
`funda apply remove --site --source mvgm <listing-id>` opens
`/mijnwoning/` in apply's Chrome window, finds that listing's interest or
viewing request, shows the site's own text ("Remove your interest in ...")
and asks `y/N`. Only after `y` does it click the trash icon and Yes in the
site's dialog, then it checks the request is gone. It refuses requests
still in a draw unless you add `--force`. Removal on MVGM is permanent.
`funda apply --auto` sends an MVGM viewing request by itself, using the
details and documents saved in your ikwilhuren.nu account. It first
removes cards that can no longer get a viewing: lost draws, listings with
no viewings left, and interests where no request was sent. It skips
listings MVGM marks as having many viewing requests. A watch with
`auto_apply: true` does it for each new match. See
[MVGM.md](MVGM.md#apply-automatically) before turning it on.
Opening the viewing-request form (as `apply` does) already marks you as
interested in the listing, even if you send nothing. Requests sent outside
funda are not counted. If
the listing's details are missing or older than this feature, `apply`
fetches them first. The window fills empty, visible form fields, matched by
field type, name, id and label: your message in the first visible text box
only, and name, email and phone by field type and name. Combined name fields
("Voor- en achternaam", "Volledige naam", "Full name") get your full name;
"Voornaam" and "Achternaam" get the first and last part. A bare "Naam" or
"Name" gets the full name, or the first name when the form also asks for
the last name. Hidden fields and
captcha fields (reCAPTCHA, hCaptcha, Turnstile) are never touched. For a
minute after the page opens it fills forms that appear later, and fills a
field again if the page clears it while loading; it never overwrites a
value, and fields you edited yourself are left alone. It never submits or
clicks anything: check the form, complete
any check the site shows, and send it yourself. Then answer `y` at the prompt
to record the application. Watches do not alert again on listings you
applied to. If a field is not filled, run
`funda --log-level debug apply ...`: it lists the page's fields (type, name,
id and label, never values) so a matching rule can be added.

Other fields you fill in by hand (income, household size, move-in date,
dropdowns, radio buttons) are remembered per site and field name once you
answer `y`, and filled in for you on that site next time. Values are kept
only for applications you confirm. Message boxes, passwords, hidden and
file fields, payment fields and checkboxes (such as consent boxes) are never
remembered or ticked for you. Remembered values sit unencrypted in the
local database; see them with `funda apply fields` and delete them with
`--clear`. The fill script runs in an isolated part of the page, so the
site's own scripts cannot read the remembered values.

Chrome or Chromium must be installed, so `apply` runs on your own machine,
not in the Docker image. The window uses its own profile folder, so a login
(for example to your Funda account) is kept between runs. The folder is
`$FUNDA_BROWSER_PROFILE`, or else `funda-cli/browser-profile` in your user
config folder (`~/Library/Application Support` on macOS, `~/.config` on
Linux), created with mode 0700. It holds your session cookies: do not share
or commit it. Run `funda fetch` first if the listing has no details yet, or
`{address}` and `{price}` stay empty.

### Applying from another machine: `funda agent`

Automatic applications need Chrome with your site login. When the monitor
runs where that is missing (a server, the Docker image), let a desktop
apply for it. Add an `agent` section to the monitor's config:

```yaml
agent:
  token_env: FUNDA_AGENT_TOKEN   # the variable holding a long random token
```

The monitor then queues watches' automatic applications instead of
opening Chrome; the match's alert says "Queued for automatic application
by your funda agent". `funda serve` (with the same config and token, on an
address the desktop can reach, e.g. `--addr 0.0.0.0:8787` behind
Tailscale) hands them out. On the desktop, log in to the site once in
apply's Chrome window (`funda apply ...`), then run:

```sh
export FUNDA_AGENT_TOKEN=...      # same token
funda agent --server http://monitor-host:8787 [--config monitor.yaml]
```

The agent long-polls `GET /api/v1/agent/jobs` with
`Authorization: Bearer <token>`, applies with its own Chrome profile and
the `apply` section of its own `--config` (your details stay on the
desktop), and reports `sent`, `skipped` (a final answer, such as a popular
listing) or `failed` (retried with backoff) to `POST
/api/v1/agent/jobs/{id}`. The server records the application and alerts
"Applied automatically" or "Not applied automatically" with the reason; a
`failed` application is retried up to 5 times, and the last failure alerts
"Automatic application failed". If applications wait `offline_after`
(default `30m`, in the `agent` section) and no agent has asked for work in
that time, the watches' providers get one "funda agent has not checked in"
alert per outage. The web UI's **Monitor** page shows the agent's last
check-in and the waiting applications.
The server only sends a listing; the scripts that run on the site are in
the agent's binary. A job is leased for 10 minutes; if the agent does not
report, it is handed out again. Each claim carries a `lease` token that the
report echoes; a report from a lease that ran out is refused (`404`), but a
late `sent` is still recorded as applied. A listing is applied to once even
when several `auto_apply` watches match it: its other jobs are skipped once
it is applied, and are not handed out while one of them is leased. Upgrade
the server and the agent together. `--once` handles one job and exits.

