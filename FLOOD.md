# Flood risk

`funda flood` shows how deep the water could get at a listing or postcode
if the flood defences (dikes, dunes, dams) fail. Watches can filter on it
(`max_flood_depth`) or show it in alerts (`show_flood`). The data comes from
free public services. None of them needs an account or API key.

```sh
funda flood 3011AD                 # a postcode
funda flood 3011AD 10              # a postcode and house number (more precise)
funda flood 12345678               # a stored listing (--source NAME if the ID is ambiguous)
funda flood --city utrecht         # every fetched Utrecht listing without flood data (--limit 50)
funda flood --json 3011AD
```

```text
Location: 3011 AD
Flood: up to 0.6 m if flood defences fail (extremely low probability)
By probability: high dry · medium dry · low dry · very low dry · extremely low 0.6 m
Source: LIWO (Rijkswaterstaat), point from PDOK
Checked: 2026-12-18T09:56:40Z
```

`funda view` prints a `Flood:` line, and `view --json` includes a `flood`
object, once the location is in the cache.

## Where the data comes from

1. **PDOK Locatieserver** (`api.pdok.nl/bzk/locatieserver`) turns the
   postcode into coordinates. With a house number it finds that address;
   with only a postcode it uses the middle of the postcode area.
2. **LIWO** (Landelijk Informatiesysteem Water en Overstromingen,
   Rijkswaterstaat, `basisinformatie-overstromingen.nl/geoserver`) gives
   the maximum water depth at that point. funda-cli reads all five layers
   `MaximaleWaterdiepteNederland_Kaart1` to `Kaart5` in one WMS
   `GetFeatureInfo` request. The service lists no fees and no access
   constraints.
3. **overstroomik.nl** (Rijkswaterstaat's public flood check) is the
   fallback when PDOK does not know the postcode, or when a listing has no
   postcode. It is asked the way its own search form asks: by the
   listing's coordinates, else its address and city. This is not a
   documented API, so it may break when the site changes. It gives the
   maximum depth only, without probability classes. It uses the same LIWO
   flood scenarios.

A location that no service can place is stored as "not found". Failed
requests (timeouts, server errors) are not stored, so they are retried on
the next call.

## Probability classes

LIWO publishes one maximum-depth map per probability class. funda-cli
labels them:

| funda-cli | LIWO class | Layer |
|---|---|---|
| high | grote kans | `Kaart1` |
| medium | middelgrote kans | `Kaart2` |
| low | kleine kans | `Kaart3` |
| very low | zeer kleine kans | `Kaart4` |
| extremely low | extreem kleine kans | `Kaart5` |

The guidance for these maps gives about 1/10, 1/100 and 1/1,000 per year
for the high, medium and low classes. The two lowest classes are rarer
than that. "Max depth" is the deepest value over all five classes, the
same worst case that overstroomik.nl shows. The summary names the most
likely class in which the location floods at all.

Not covered: flooding from heavy rain, groundwater, overloaded sewers or
small ditches. Depths are computed on cells of about 100 × 100 m, so
neighbouring houses can differ, and upper floors can stay dry.

## Cache

Results go in the `flood_lookups` table, one row per location key:

| Key | Used for |
|---|---|
| `pc:3011AD` | a listing with a full postcode, or `funda flood 3011AD` |
| `pc:3011AD#10` | `funda flood 3011AD 10` |
| `ll:51.9228,4.4791` | a listing without a postcode but with coordinates |
| `q:coolsingel 10, rotterdam` | a listing with only an address |

Listings that share a postcode share one lookup, and a location is never
looked up again unless you pass `--refresh`. Flood maps change rarely,
so the cache does not expire.

## In the monitor

```yaml
watches:
  - name: utrecht-rent
    source: funda
    city: utrecht
    category: rent
    max_flood_depth: 0.5   # skip listings that could flood deeper than 0.5 m
    show_flood: true       # add a "🌊 Flood:" line to alerts
    notify: [telegram_personal]
```

- `max_flood_depth` (meters) drops matches whose max depth is greater than
  this value. `0` keeps only locations that stay dry. Leave it out for no
  filter. Setting it also turns on `show_flood`.
- `show_flood: true` adds the flood line to this watch's alerts without
  filtering:
  `🌊 Flood: up to 0.6 m if flood defences fail (extremely low probability)`.
- Flood lookups happen only for watches that set one of these fields. They
  run for matches only (after the price, area, bedroom and postcode
  filters), at most one per new postcode.
- If a lookup fails, or no service can place the location, the listing is
  kept (a warning is logged), so a service outage never hides a match.
