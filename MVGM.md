# MVGM integration

The CLI now supports MVGM / ikwilhuren.nu alongside Funda.

## Sync MVGM listings

```bash
funda sync --source mvgm --city utrecht
```

## Fetch MVGM detail pages

```bash
funda enrich --source mvgm --city utrecht --limit 50
```

MVGM detail data is stored in the existing `listings` table plus a new
`rental_details` table for rental-specific information:

- service cost
- deposit
- available-from text
- parsed income rule
- estimated required annual income
- raw income-condition text

Listing identity is stored as `(source, id)`. MVGM IDs are no longer prefixed; `source="mvgm"` distinguishes them from Funda IDs.

## Search both sources

```bash
funda search --source all --city utrecht --category rent --max-price 1600 --min-area 45 --fetched
```

Or only MVGM:

```bash
funda search --source mvgm --city utrecht --fetched
```

## Estimate MVGM income eligibility

```bash
funda search \
  --source mvgm \
  --city utrecht \
  --fetched \
  --income 60000 \
  --savings 50000 \
  --max-price 1600
```

For the estimate, qualifying income is:

```text
gross annual income + 10% of own assets
```

The parser preserves the raw listing restriction text because MVGM rules can
vary by property/complex. Current MVGM general guidance is 3.5–4x monthly rent;
some current Utrecht listings state 42x kale monthly rent for rent above €1,600.
The CLI therefore treats the computed eligibility as an estimate, not a final
approval decision.

## View one MVGM listing

```bash
funda view --source mvgm 'utrecht-3513db-72-jongeneelstraat-197fbf230a6a841cde0e761f0428cf01'
```

This includes MVGM-specific service cost, deposit, availability and income rule.

## Apply to an MVGM listing

```sh
funda apply --source mvgm <listing-id>
```

Opens the viewing-request form (`ikwilhuren.nu/bezichtigingsaanvraag/<hash>/`)
in apply's Chrome window. It needs a free ikwilhuren.nu account: log in once
in that window; the login stays in apply's Chrome profile.

MVGM accepts 5 open viewing requests per account. This is the only source
with such a limit in funda-cli. When 5 applications recorded with
`funda apply` are still open (listing not removed or unavailable), `apply`
warns and lists them. Remove one yourself at `ikwilhuren.nu/mijnwoning/`
(keep requests showing "Drawing viewing requests closes at ...", they are
still in the draw), then:

```sh
funda apply remove --source mvgm <listing-id>          # local only
funda apply remove --site --source mvgm <listing-id>   # also on ikwilhuren.nu
```

With `--site`, funda opens `/mijnwoning/` in apply's Chrome window, finds
the request whose card links to the listing's `/object/<hash>/`, shows the
site's text ("Remove your interest in ...") and asks `y/N`. After `y` it
clicks the trash icon and Yes in the site's confirm dialog
(`#dataConfirmModal`) and checks the request is gone. Requests still in a
draw ("Drawing viewing requests closes at ...") are refused unless
`--force`. Removal on MVGM is permanent.

Opening the viewing-request form marks you as interested ("I am
interested") even when you send nothing. Requests sent outside
`funda apply` are not counted.

## HTTP impersonation

MVGM uses the same `internal/client` package as Funda, so the existing
`impersonate-http` browser profiles are reused:

```bash
funda sync --source mvgm --city utrecht --profile chrome
```


## Source-aware schema

`listing_refs`, `listings`, and `rental_details` store `source` explicitly and use `(source, id)` as their key. On startup, a legacy database is migrated automatically: old unprefixed IDs become `source=funda`, while `mvgm:<slug>` becomes `source=mvgm`, `id=<slug>`.
