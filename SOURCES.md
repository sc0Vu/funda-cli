# Listing sources

`funda --source NAME` and the `source` field of a watch accept these keys.
Run `funda sync --help` to see the list built into your binary.

| Key | Site | Categories | Discovery | Notes |
|---|---|---|---|---|
| `funda` | funda.nl | rent, buy, newbuild | Nationwide sitemap per category | Detail API; full fields incl. postcode |
| `mvgm` | ikwilhuren.nu (MVGM) | rent | Per city search pages | Income rule, drawings; suburbs filed under the main city. See [MVGM.md](MVGM.md) |
| `kamernet` | kamernet.nl | rent | Nationwide listings sitemap (~1,800 listings) | Rooms, studios, apartments |
| `housinganywhere` | housinganywhere.com | rent | One city search page per city | Mid-term furnished; first 23 results per city only |
| `vesteda` | vesteda.com | rent | Nationwide sitemap (~480 units) | Mid-rent landlord; no postcode |
| `canvas` | canvas-world.com (Greystar) | rent | Sitemap, then each Dutch building page | One listing per room type, not per flat; Amsterdam (Bullewijk, Diemen) and Utrecht |
| `ourdomain` | thisisourdomain.nl (Greystar) | rent | `/book-now` page; Presendoo API for Bullewijk | One listing per unit type (South East, Diemen); one per flat in Bullewijk |

```sh
funda sync    --source kamernet --category rent          # nationwide, city ignored
funda sync    --source housinganywhere --city utrecht    # one city per sync
funda sync    --source vesteda                           # nationwide
funda enrich  --source vesteda --city utrecht --limit 25
funda sync    --source canvas --city amsterdam           # buildings in one city
funda sync    --source ourdomain --city amsterdam
funda search  --source all --city utrecht --fetched
```

## Field coverage

| Field | kamernet | housinganywhere | vesteda |
|---|---|---|---|
| Price | monthly rent | monthly rent (EUR, flat pricing) | kale huur |
| Living area | yes | yes; rooms use the private room size | yes |
| Bedrooms | apartments only | yes | yes |
| Postcode | yes | yes, sometimes only 4 digits (`3513`) | no |
| Address | street only | street only | street and number |
| Coordinates | postcode centre point | yes | yes |
| Energy label | when shown | when present | yes |
| Status | available / unavailable | available / unavailable (hidden); deleted listings are a 404 | available, under_offer, rented, rented_subject_to_conditions |
| Income requirement | no | no | yes (one-earner gross monthly income) |
| Rental details | deposit, available from, utilities in conditions | deposit, monthly service costs, available from, stay rules | service costs, available from, required income |

| Field | canvas | ourdomain (unit types) | ourdomain Bullewijk (flats) |
|---|---|---|---|
| ID | floor plan number | unit-type slug | `amsterdam-bullewijk-<unit no>`, e.g. `amsterdam-bullewijk-15-a7` |
| Price | lowest monthly rent of the room type | "base rent from" of the unit type, excl. service charges | the flat's base rent, excl. service costs |
| Living area | lower bound of the size range | lower bound of the size range | the flat's |
| Bedrooms | from the room-type name (`1-bed`, `2 Bedroom`); studios 0 | from the name or card; studios 0 | the flat's |
| Postcode | the building's | the building's (page footer) | the flat's |
| Address | building street and room-type name | building street and unit-type name | street, house number and unit type |
| Coordinates | no | the building's | no |
| Energy label | no | no | yes |
| Status | available (units free), rented (none free), unknown (no count) | available ("Available Now"), coming_soon, unknown ("Check Availability") | available ("For rent"), under option ("Reserved", "Toegewezen"), rented ("Rented", "Rented with reservation", "Not available") |
| Rental details | none | lowest service charge; furnishing in conditions | service costs, deposit, unit type in conditions |
| Contact page (`apply`) | the listing page | the listing page | the flat's Presendoo page with its contact form |

## Limits

- **Postcode watches never match Vesteda**, because its pages carry no
  postcode. Use a Vesteda watch with `city`/`cities` and no `postcodes`.
- **HousingAnywhere** returns at most the first 23 results per city: further
  result pages need a query string that its `robots.txt` disallows. Nearby
  towns on the search page are dropped unless they are a watch city.
  Listings are stored under the city you synced or watched, as you typed
  it (lower case), not the site's name: a `den haag` watch stores
  `den haag`, not `the hague`. A deleted or missing listing page is
  reported as a 404, so it goes through `suspected_removed` and `removed`.
- **Kamernet** hides house numbers; coordinates are the postcode centre.
- **Vesteda** sitemap `lastmod` values are not updated per unit, so changes
  are picked up by the regular `refresh_after` refresh, not by lastmod.
- **Canvas and OurDomain list room/unit types, not single flats**, except
  OurDomain Bullewijk. Per-unit availability for the other buildings lives
  in RentCafe (`securerc.co.uk`), behind a Cloudflare challenge that is not
  solved or bypassed, so it is not used. A Canvas status flips to
  `available` when the building page reports at least one free unit of
  that type. Both are Greystar sites: Diemen and Bullewijk appear in both.
- **Canvas** reads the building pages' embedded Next.js data. Floor plans
  without a numeric ID are skipped, so Rotterdam Blaak and Brainpark
  (another page template) yield nothing for now. A floor plan that leaves
  its building page is reported as a 404, so it goes through the normal
  `suspected_removed` and `removed` states. A building page with no
  readable floor plans at all (a challenge page or a layout change) fails
  the fetch instead, so the stored status is kept. Sync skips a building
  page that fails to load, with a warning, and keeps the other buildings'
  floor plans; it fails only when every building page failed. Floor plans
  whose page gives no unit count have no status, so they never alert.
- **OurDomain** prices are typed by hand on the site; unreadable ones such
  as `€ 1,11.39` stay unknown. "Check Availability" gives no status, so
  those unit types never alert; only "Available Now" does. The status
  comes from the book-now page: when it fails to load, the fetch fails and
  the stored status is kept. A unit type no longer on the book-now page is
  reported as a 404 even if its own page still loads.
- **OurDomain Bullewijk** (and any other building whose book-now cards
  link to `<project>.presendoo.app`) is listed per flat from Presendoo's
  public JSON API (`api.presendoo.app/public/api/projects/...`): the unit
  list and availabilities on every sync, plus one larger per-unit fields
  request (about 1.5 MB) when flats are fetched. Responses are reused for
  10 minutes. Its unit-type cards are skipped, and unit-type listings
  stored before are retired with a 410, so they go to `removed`. A flat
  Presendoo no longer lists is a 404. If Presendoo fails during a sync, the
  building is skipped with a warning and the other buildings are kept.
- **Automatic applications on Bullewijk flats** (`funda apply --auto`,
  watch `auto_apply`): Presendoo signs you up for the flats in your
  browser's favourites. funda makes the flat the only favourite, opens
  "Schrijf je in met jouw favorieten!", fills email, first and last name
  and phone, answers "Ben je ingeschreven bij een gemeente in
  Nederland?" from `apply.residence` (`nl`, `eu`, `non_eu`), turns on the
  two consent switches and presses Verzend. The privacy consent includes
  **a credit check by EDR**, so funda does this only with
  `apply.auto_consent: true`. It refuses flats the dialog shows as rented.
  There is no CAPTCHA. Other OurDomain listings (Diemen, South East) are
  not supported. `--dry-run` fills the dialog without sending.
- Requests are sequential and follow each site's `robots.txt`; no login,
  no search APIs (Presendoo's public availability API, which its own
  unit pages call, is the one JSON API used), no challenge handling. Kamernet, HousingAnywhere,
  Vesteda and OurDomain restrict automated access in their terms of use
  (OurDomain: personal, non-commercial use only); Canvas's terms were not
  reviewed. Running these sources is your decision and responsibility.
  Keep `enrich_limit` low.
