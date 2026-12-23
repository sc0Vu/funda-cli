# Market statistics

`funda stats` and the web UI's **Stats** page count, per day, month or
year, how many listings were on the market, how many were new and how many
left, with the median asking price of the new ones. Filter by source,
category, cities and postcode areas. With listing statuses recorded (see
[Status](#status)) they also show how many were available, under option or
rented/sold, and how long homes took to be taken.

The numbers come from your own sync history (`listing_refs.first_seen_at`
and `last_seen_at`) and need no extra requests. They grow with every
`funda sync`, `check` or `watch`; the more often you sync, the sharper
they get.

```sh
funda stats --category rent                          # last 30 days, all cities
funda stats --category rent --city utrecht --by day --from 2026-12-01
funda stats --category buy --city amstelveen,diemen --by month
funda stats --category rent --postcode 35,1181-1189 --by month
funda stats --category buy --by year --json
funda stats --category buy --city utrecht --by month --segment price
```

```text
all rent listings in utrecht, by month
Data from 2026-09-11 to 2026-12-18 (sync history)

   Period  On market  New  Left  Syncs  Median price (new)  Median €/m²
  2026-09        301   22   165      2              €2,323          €27
  2026-10        283  147    91      1                €500          €25
  2026-11        423  231   150     25              €1,528          €25
  2026-12        391  106   103     15              €1,930          €24
```

The Stats page shows one column at a time as a line or bar chart (the
**Line**/**Bar** switch above the chart; the choice stays in the page URL as
`chart=bar`), with the full table below. Hover over the chart, or focus it
and use the arrow keys, to read a period. A median with no priced new
listings is left out of the chart (a gap), not drawn as zero.

## Options

| Flag | API parameter | Meaning |
|---|---|---|
| `--source` | `source` | `all` (default) or one source |
| `--category` | `category` | `rent`, `buy`, `newbuild` or `all` (default; prices are shown only for one category) |
| `--city` | `city` | cities, comma separated, as the listing names them (`amstelveen`, not `amsterdam`) |
| `--postcode` | `postcode` | postcode areas, as in `search --postcode`: prefixes (`35` is roughly the Utrecht region) and ranges (`1181-1189`) |
| `--by` | `by` | `day` (default), `month` or `year` |
| `--from`, `--to` | `from`, `to` | `2026`, `2026-11` or `2026-11-01`; default: the last 30 days, the last 12 months, or all years, ending at the latest sync |
| `--segment` | `segment` | also split the whole range by `price`, `area`, `bedrooms`, `energy` or `postcode` (see [Segments](#segments)); `price` needs a category |
| `--json` | | print the report as JSON |

`GET /api/v1/stats` takes the same parameters and returns the `--json`
report: `source`, `category`, `cities`, `postcodes`, `by`, `from`, `to`,
`data_from`, `data_to`, `listings`, and `periods` with `period`,
`on_market`, `new`, `left`, `sync_days`, `priced`, `median_price`,
`median_price_per_m2`, `status_tracked`, `available`, `under_option`,
`rented_or_sold`, `unknown`, `taken`, `taken_gone`, `taken_timed`,
`median_days_to_taken`, `avg_days_to_taken`, `months_of_supply`,
`left_taken`, `left_available`, `left_unchecked`, `reopened`, `relisted`,
`price_cuts`, `median_price_cut_pct`, `cut_timed`, `median_days_to_cut`,
`median_price_listed`, `median_service_cost`, `median_deposit` and
`median_required_income`; `status_known` counts listings with a recorded
status and `status_since` is the day the status history started. With
`segment`, `segment_by` names it and `segments` lists the groups with
`segment`, `listings`, `median_price`, `taken`, `taken_timed`,
`median_days_to_taken`, `avg_days_to_taken`, `price_cut` and
`median_price_cut_pct`.

## What the columns mean

- **On market**: listings that were listed at any time in the period.
- **New**: listings first seen by a sync in the period.
- **Left**: listings last seen in the period that later syncs no longer
  found, or that the monitor confirmed removed (see
  [LISTING_LIFECYCLE.md](LISTING_LIFECYCLE.md)). A listing leaves the
  source's listings when it is rented, sold or withdrawn; funda-cli cannot
  tell which.
- **Syncs**: days in the period on which a sync found new listings. Days
  without a sync have no new or left listings; they are counted on the
  next sync day. Read daily numbers with this column in mind.
- **Median price (new)**, **Median €/m²**: over the period's new listings
  that have fetched details (`funda enrich`, or the monitor's refresh).
  Listings without details have no price, and details with neither an
  address nor a living area are left out (a page that was not the
  listing, such as the overview page a gone MVGM listing redirects to).

## Status

The sitemap shows whether a home is listed, not whether it is still free:
Funda keeps homes listed while they are under option and for a while after
they are rented or sold. Each listing page says which. funda-cli records
every status it reads in `listing_status_events`: a row per change, dated
when it was seen. Two things read listing pages:

- the monitor (`funda check`, `watch`, `serve --watch`), for its watches;
- `funda stats build`, for any city you choose.

```sh
funda stats build --city utrecht --category rent --dry-run   # how many to check
funda stats build --city utrecht --category rent              # 200 listing pages
funda stats build --city utrecht,amersfoort --limit 1000 --delay 2s
funda stats build --category rent --limit 500                 # every city
```

`stats build` checks listings that the latest sync still found and that
were never checked, then those checked longest ago; it skips listings
checked in the last `--older-than` (default `24h`) and listings already
confirmed removed. It makes one request per listing, `--delay` (default
`1s`) apart, and stops after `--limit` (default `200`). It records the
status exactly like the monitor (a page that answers 404 twice, or 410,
marks the listing removed; see [LISTING_LIFECYCLE.md](LISTING_LIFECYCLE.md))
and stores the listing's details as `funda enrich` does. Run it again,
or from cron, to keep statuses fresh: how often you check sets how precise
the dates below are. Ctrl+C stops it between listings.

The monitor can do this for you every cycle: add `status_check` to the
monitor config.

```yaml
status_check:
  cities: [utrecht, amersfoort]   # required
  category: rent                  # rent (default), buy, newbuild or all
  source: all                     # all (default) or one source
  limit: 50                       # listing pages per cycle (default 50)
  older_than: 24h                 # skip listings checked more recently (default 24h)
```

Each `check`/`watch`/`serve --watch` cycle then checks up to `limit`
listings in those cities after refreshing the watches' listings, with the
same rules as `stats build`. It only sees listings a sync found: Funda
syncs nationwide, but city-scoped sources such as MVGM only sync the cities
a watch covers.

The history starts the first time a version with it opens the database
(`status_since`). It then copies in every status the monitor already knew,
dated at its last check. Periods that ended before that day show `-`
(`status_tracked: false` in JSON): there is no record of what their
statuses were.

With a history, `funda stats` prints a second table:

```text
Status: 440 of 797 listings checked at least once, history since 2026-12-18.
   Period  Available  Under option  Rented/sold  Unknown  Taken (gone)  Days to taken (median / avg)
  2026-11          -             -            -        -             -                             -
  2026-12        141           108           13        0         0 (0)                             -
```

- **Available**, **Under option**, **Rented/sold**, **Unknown**: listings
  still on the market at the end of the period's last day (or the
  report's end; a listing last seen or removed that day is gone), by their
  last known status then. **Unknown** have no readable status: never
  checked, or every check failed or showed a status funda-cli does not
  recognise (such as "in voorbereiding"). A listing first checked available counts as available
  since it was first seen; one first checked in any other state counts as
  unknown until that check.
- **Taken (gone)**: listings seen available and then, in the period, seen
  under option, rented or sold, or gone from the source's listings (or
  confirmed removed) after their last check found them available. Gone
  ones are counted on the day they were last seen, and shown in brackets:
  most were let or sold between two checks, but a withdrawn home looks the
  same. A listing first checked when already under option is not counted:
  when it was taken is unknown.
- **Days to taken (median / avg)**: from first seen to the check that found
  it taken, over the period's taken listings that are new since the first
  full sync (count in brackets). This is the average renting (or selling)
  time. The real moment lies between that check and the one before it, so
  check often for sharp numbers: daily checks make it accurate to a day.

- **Months of supply**: listings available at the period's end divided by
  the listings taken per month in the period. It says how long the
  available homes would last at the current pace: lower is a tighter
  market. Empty when nothing was taken.

The Stats page has the same table, and charts **Available**, **Under
option**, **Taken**, **Median days to taken** and **Months of supply**.

## Market

A third table shows what happens to asking prices and how listings leave:

```text
   Period  Price cuts (median)  Days to first cut  Median price (listed)  Left: taken / available / unchecked  Reopened  Relisted
  2026-11            10 (5.1%)             12 (7)                 €1,927                          0 / 0 / 150         -         -
  2026-12            11 (6.1%)            32 (10)                 €1,850                          9 / 4 / 129        17         0
```

- **Price cuts (median)**: price drops recorded in the period, with their
  median size in percent of the old price. Only listings the monitor
  refreshes get price drops recorded, so these lean toward your watches.
  Drops on a page that was not the listing, and drops of half the price or
  more, are parse errors and left out.
- **Days to first cut**: from first seen to the listing's first price drop,
  for listings new since the first full sync (count in brackets): how long
  an asking price holds.
- **Median price (listed)**: the median asking price of every listing on the
  market on the period's last day, not only the new ones. It uses each
  listing's latest known price, so past periods show today's prices of the
  homes listed then. Shown for one category only.
- **Left: taken / available / unchecked**: the period's **Left** listings by
  their last known status before they left. Taken: under option, rented or
  sold, the usual end. Available: let or sold between two checks, or
  withdrawn; funda-cli cannot tell which, so this is the most withdrawals
  there can have been. Unchecked: no status recorded.
- **Reopened**: listings available again after being under option, rented
  or sold: a deal that fell through.
- **Relisted**: listings available again after the monitor confirmed them
  removed. Both need the status history (`-` before it).

For `--category rent`, a fourth table shows the median **service costs**,
**deposit** and **required income** (per year) of the period's new listings
with fetched rental details. Not every source publishes these.

## Segments

`--segment` splits the whole report range by one property of the listing,
to show which homes go fastest and which get their price cut:

```text
By bedrooms, 2026-10-01 to 2026-12-23:
  Segment  Listings  Median price  Taken  Days to taken (median / avg)  Price cut (median)
        1       129        €1,553     14                5 / 13.0 (14)            7 (6.5%)
        2       193        €2,200     12                8 / 11.9 (12)            7 (5.7%)
        3        55        €2,250      3                66 / 46.0 (3)            2 (1.7%)
  unknown       196             -      0                            -                   0
```

| Segment | Groups |
|---|---|
| `price` | rent: < €1,000, €1,000–1,500, €1,500–2,000, €2,000–2,500, ≥ €2,500; buy and new build: < €300k, €300–400k, €400–500k, €500–750k, €750k–1M, ≥ €1M |
| `area` | < 40, 40–60, 60–80, 80–100, 100–150, ≥ 150 m² |
| `bedrooms` | 0 (a studio, or a page that did not say) to 4, then 5+ |
| `energy` | one group per letter: A holds A+ to A++++ and A1 to A4 |
| `postcode` | four-digit postcode areas, most listings first |

**Listings** counts listings on the market at any time in the range;
**unknown** holds those without fetched details. **Taken** and **days to
taken** are as in the status table. **Price cut** counts listings with a
recorded price drop in the range. Segments use each listing's latest known
details. The Stats page has a **Split by** choice for this.

## How history is read

Sync history is kept per group: per source and category for sources that
sync nationwide (Funda, Kamernet, Vesteda), and per city as well for
sources that sync one city at a time (MVGM and others).

A group's data starts at its **first full sync**: the first day that found
at least 10% of all the group's listings. Listings found on or before that
day were already on the market, so they are not counted as new, and earlier
days (with only a few stray listings) are left out. A listing that the
group's latest sync did not find has left the market.

## Limits

- Postcodes are known only for listings with fetched details, so a
  postcode filter counts those listings only. A city filter counts every
  discovered listing.
- Funda's sitemap and the other sources show what they list, not the whole
  housing market.
- Gaps between syncs make new and left listings pile up on the next sync.
  Monthly and yearly views smooth this out.
- Listings removed from the database are not counted. funda-cli does not
  delete listings by itself.
- Statuses exist only from when they are first checked; there is no
  history from before.
- Funda and the other sources show asking prices only, so there are no
  sale or final rent prices. Days to taken needs at least two checks of a
  listing: one available, one taken.
