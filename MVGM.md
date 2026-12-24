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

### Apply automatically

```sh
funda apply --source mvgm --auto --dry-run <listing-id>   # walk the form, send nothing
funda apply --source mvgm --auto <listing-id>             # send it
```

MVGM prefills every step of its viewing-request form from your account:
your details, your work and income, and the documents uploaded with an
earlier request. Send one request by hand first, so the site has them.
With `--auto`, funda opens the form in apply's Chrome window and clicks
**Save and next** on each step. On the declaration step it ticks only
this listing; the "similar homes" MVGM offers keep the site's choice.
Then it clicks **Send form** and checks `/mijnwoning/` shows the request.
If a step does not advance (something required is empty, a new document
is asked), it stops with the site's message and sends nothing.

funda first opens the listing page. When MVGM shows "This house has
many viewing requests", funda skips the listing and sends nothing. The
listing page is checked, not the form, because opening the form already
registers your interest. When MVGM refuses a request (it redirects with
a message such as "Het object is verhuurd onder voorbehoud,
bezichtigingsaanvraag momenteel niet mogelijk"), funda stops with that
message.

Before sending, funda removes cards on `/mijnwoning/` that can no
longer get a viewing:

- a viewing request whose draw closed more than a day ago
  (`--draw-grace`, default `24h`) without an invitation ("Request
  viewing" status): it lost the draw;
- a listing with no viewings left, where only your interest is
  registered (see below);
- an interest where no request was sent ("Interest" status, from
  opening a form), except for the listing being applied to.

It reads `/mijnwoning/` in English (`?lang=en`, which also switches the
site to English in apply's Chrome window). It never removes requests
still in a draw or later stages (invitation, viewing, offer, contract). It also leaves alone a card it cannot read: one
with neither a status nor the "no more viewings possible" text, or
one without a listing link. If 5 requests
are still open after that, it stops. It also stops if the listing
already has a request, and before "Send form" if the declaration step
has no checkbox for this listing. `--dry-run` goes up to the declaration step
without sending and removes nothing.

A listing can run out of viewings. MVGM still accepts the form, but only
registers your interest: the card on `/mijnwoning/` has no status and
says "There are currently no more viewings possible". This takes no
request slot. `--auto` then removes that interest and fails with the
site's text. It does not send the form again for that listing.

In the monitor, `auto_apply: true` on an MVGM watch does this for each
new or reopened match. The match's alert becomes "Applied automatically"
on success. On failure, the alert says why, and funda tries again with
the alert backoff, at most 5 times; when the last try fails you get one
"Automatic application failed" alert. Final answers are not retried: a
popular listing, a refused request, no viewings left or an existing
request make the attempt `skipped`, and the alert says "Not applied
automatically" with the reason. Attempts show in the alert history
as provider `auto_apply` (in the web UI's Alerts page: "funda
(auto-apply)", status "applied" or "failed" with the reason). `--no-notify` turns it off. The monitor needs
a desktop with Chrome and your login in apply's Chrome profile, so this
does not work in the Docker image by itself; there, add an `agent`
section and run `funda agent` on your desktop (README, "Applying from
another machine"). The web UI has an **Apply
automatically** button on MVGM listings.

## HTTP impersonation

MVGM uses the same `internal/client` package as Funda, so the existing
`impersonate-http` browser profiles are reused:

```bash
funda sync --source mvgm --city utrecht --profile chrome
```


## Source-aware schema

`listing_refs`, `listings`, and `rental_details` store `source` explicitly and use `(source, id)` as their key. On startup, a legacy database is migrated automatically: old unprefixed IDs become `source=funda`, while `mvgm:<slug>` becomes `source=mvgm`, `id=<slug>`.
