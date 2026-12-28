# Neighbourhood: safety, livability and crime

`funda area` describes the surroundings of a postcode or listing: how safe
and livable the 100 m around it are, how much crime the police registered in
its neighbourhood, and a few neighbourhood figures. All sources are free
public data and need no account.

```sh
funda area 3512JE 21              # postcode and house number
funda area 3512JE                 # postcode (its centre)
funda area 44502923               # a stored listing
funda area --city utrecht --limit 50   # fill the cache for a city's fetched listings
funda area --json 3512JE 21
```

```text
Location: 3512 JE 21
Neighbourhood: Domplein, Neude, Janskerkhof (BU03440611), Utrecht
Safety: 2/9 (well below average)
Livability: 9/9 (excellent) · physical 5/9 · social 4/9 · amenities 9/9 · housing 6/9
  Leefbaarometer 2024, 100 m grid cell E1367N4558; higher is better, 5 is about average.
Crime: 909 registered from 2025-12 to 2026-11, 3 home burglaries; 361.4 per 1,000 residents
  Police figures by crime location: city centres count visitors' incidents too.
Neighbourhood figures (CBS 2025): 2515 residents · avg WOZ €589,000 · 75% of homes rented
```

There is no score for a single house: the finest level is the 100 × 100 m
grid cell around it.

## Sources

| What | Source | Level | Licence |
|---|---|---|---|
| Point for a postcode or address | [PDOK Locatieserver](https://www.pdok.nl/) | address | open |
| Neighbourhood of the nearest address | PDOK Locatieserver reverse | address | open |
| Safety, livability and the other scores | [Leefbaarometer](https://www.leefbaarometer.nl/) 2024 (Ministry of BZK), WMS at `geo.leefbaarometer.nl/lbm3/wms` | 100 m grid | public domain |
| Registered crime | Police via CBS, table 47022NED | neighbourhood, month | CC BY 4.0 |
| Residents, average WOZ value, share rented | CBS key figures of neighbourhoods 2025, table 86165NED | neighbourhood | CC BY 4.0 |

A lookup makes four or five requests. Results are cached in `area_lookups`,
one row per location (postcode, else coordinates or address), and never
expire: `--refresh` asks again. Locations that cannot be placed are cached
too; failed requests are not.

## The scores

The Leefbaarometer estimates livability from about 100 indicators (homes,
residents, amenities, safety, environment) for every 100 m grid cell.

- **Livability** is the overall score, 1 to 9: very poor, poor,
  insufficient, weak, sufficient, more than sufficient, good, very good,
  excellent.
- **Safety** ("overlast en onveiligheid": nuisance and crime), **physical**
  environment, **social** cohesion, **amenities** and **housing** stock
  compare one dimension with the Dutch average, 1 to 9: 1–2 well below, 3–4
  below, 5 average, 6–7 above, 8–9 well above. Higher is always better.

Cells with too few homes have no score. A city centre can be excellent
overall (amenities) and still score low on safety, as in the example.

## Crime

Registered crime is what the police recorded where it happened, over the 12
most recent months CBS has published (usually up to last month). The total
covers every crime type; home burglaries ("diefstal/inbraak woning") are
shown on their own.

Per 1,000 residents makes neighbourhoods comparable, but busy places
(centres, stations, nightlife) count visitors' incidents against few
residents, so their rate looks very high. Compare like with like. CBS leaves
out the figures of small neighbourhoods; then only the count is shown.

## Watches

```yaml
watches:
  - name: utrecht-rent
    city: utrecht
    category: rent
    min_safety: 5        # skip listings whose safety class is below 5 (1–9)
    show_area: true      # add the neighbourhood line to alerts
```

`min_safety` skips matches whose Leefbaarometer safety class is lower. A
listing whose area data cannot be fetched, or that has no score, is kept.
`show_area` adds a line to alerts; it is on whenever `min_safety` is set:

```text
🏘 Neighbourhood: safety 6/9 (above average) · livability 7/9 (good) · 42.5 crimes per 1,000 residents a year, 3 burglaries · avg WOZ €412k · 58% rented
```

`funda view` prints the same line, and `funda view --json` includes `area`,
for listings already in the cache. `GET /api/v1/watches` reports
`min_safety` and `show_area`; a watch's match list applies `min_safety` from
cached data only.

## Limits

- Leefbaarometer 2024 is the latest measurement; it is updated every two
  years.
- The neighbourhood comes from the nearest address within 250 m; points
  farther away fall back to the Leefbaarometer's own neighbourhood map,
  which may follow older boundaries than the crime table.
- A postcode is looked up at its centre, so listings in one postcode share
  one result.
