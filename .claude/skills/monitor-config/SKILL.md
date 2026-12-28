---
name: monitor-config
description: Write, convert or debug a funda-cli monitor config (monitor.json or monitor.yaml) - watches, cities, postcode areas, filters and notification providers. Use when the user wants to watch properties in an area, set up alerts, or asks why a watch gets no matches.
---

# Monitor config

Schema source of truth: `internal/monitor/config.go` (`Config`, `Watch`,
`Provider`, validation in `Load`). JSON or YAML (`.yaml`/`.yml`), same field
names. Examples: `examples/monitor.json`, `examples/monitor.yaml`.

## Writing watches

- `source`: `funda` (rent, buy, newbuild), or rent-only `mvgm`, `kamernet`,
  `housinganywhere`, `vesteda`, `canvas`, `ourdomain` (see `SOURCES.md`).
  Vesteda has no postcodes: give Vesteda watches no `postcodes`, or they
  never match. Canvas and OurDomain listings carry their building's
  postcode, so postcode ranges work (OurDomain Bullewijk, postcode 1101,
  is listed per flat with real availability). Canvas and OurDomain buildings are
  filed under `amsterdam` (Diemen, Bullewijk, South East) or `utrecht`.
- `city` and/or `cities`: at least one. Use the city on the listing, which
  is often a suburb, not the nearest big city. Check what exists:
  `sqlite3 "${FUNDA_DB:-funda.db}" "SELECT city, COUNT(*) FROM listing_refs GROUP BY city ORDER BY 2 DESC"`
  For a postcode list, group the postcodes by their city and use one watch
  per group, or one watch with all those `cities`. Postcodes are matched in
  every city of the watch.
- `postcodes`: prefixes (`"35"`, `"3511"`, `"3511AB"`) or inclusive ranges
  of the same form (`"1181-1189"`, `"3511AA-3511KZ"`). Quote them in YAML.
- `max_price`, `min_area`, `min_bedrooms`: 0 means no filter.
- `max_flood_depth` (meters): skip matches whose worst-case flood depth
  (LIWO, see FLOOD.md) is greater. Unlike the filters above, `0` is a real
  filter: dry locations only. Leave it out for no filter. Listings whose
  flood data cannot be fetched are kept. `show_flood: true` adds the depth
  to alerts without filtering. Either field makes the monitor call PDOK,
  LIWO and maybe overstroomik.nl once per new postcode among the matches.
- `min_safety` (1 to 9): skip matches whose Leefbaarometer safety class
  (see AREA.md) is lower; 5 is the Dutch average. Listings without area
  data or score are kept. `show_area: true` adds the neighbourhood line to
  alerts without filtering. Either field makes the monitor call PDOK, the
  Leefbaarometer and CBS once per new postcode among the matches.
- `auto_apply: true` (MVGM watches; OurDomain watches for Bullewijk flats,
  which also need `apply.residence` and `apply.auto_consent`): send a
  viewing request to each new match without the user (see MVGM.md "Apply
  automatically"). Add it only when the user asks; it sends real
  applications. After 5 failed tries the watch's providers get one
  "Automatic application failed" alert.
- `agent: {token_env: NAME, offline_after: 30m}` (top level): queue
  automatic applications for a `funda agent` on another machine instead of
  opening Chrome here. `offline_after` (default 30m): alert once when a
  queued application waited that long and no agent asked for work.
- `status_check: {cities: [...], source: all, category: rent, limit: 50,
  older_than: 24h}` (top level, optional): each cycle, check up to `limit`
  listing pages in those cities (still listed, not checked for
  `older_than`) to record statuses for `funda stats`. One request per
  listing. Only listings a sync found: Funda syncs nationwide, city-scoped
  sources only the cities a watch syncs. `cities` is required.
- `notify`: names from `providers`. Provider credentials are env var names
  (`token_env`, `chat_id_env`, `url_env`, `username_env`, `password_env`);
  never put secrets in the file.
- Names must be unique. `notify_existing: false` means the first run only
  baselines existing listings and alerts on later ones.
- `apply` (optional, top level): `name`, `email`, `phone`, `message` for
  `funda apply`. `name`, a valid `email` and `message` are required when the
  section is present. `message` placeholders: `{name}`, `{email}`, `{phone}`,
  `{address}`, `{postcode}`, `{city}`, `{price}`, `{url}`. Listings recorded
  as applied get no more alerts, which can explain a missing alert.

## Checking a config

```sh
go run ./cmd/funda watch list --config monitor.yaml        # parses + validates
go run ./cmd/funda notify test --config monitor.yaml --provider NAME
FUNDA_DB=/tmp/check.db go run ./cmd/funda check --config monitor.yaml --no-notify
```

`check` hits live sites; ask before running it, and run it against a copy of
the database.

## No matches?

1. City spelled as in `listing_refs` (lower case is fine)?
2. Details fetched? Postcode, price and area exist only after enrichment;
   `enrich_limit` per city per check, so a backfill takes several checks.
3. Listings fetched before postcode support have empty `postal_code` until
   refreshed.
4. Baselined: listings known before the watch's first run do not alert
   unless `notify_existing` is true.
5. Inspect: `FUNDA_DB=... go run ./cmd/funda search --city X --postcode Y --fetched`.

Personal configs at the repo root (`monitor.json`, `monitor.yaml`) are
gitignored; keep them out of commits.
