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

```sh
funda sync    --source kamernet --category rent          # nationwide, city ignored
funda sync    --source housinganywhere --city utrecht    # one city per sync
funda sync    --source vesteda                           # nationwide
funda enrich  --source vesteda --city utrecht --limit 25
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
| Status | available / unavailable | available / removed / hidden | available, under_offer, rented, rented_subject_to_conditions |
| Income requirement | no | no | yes (one-earner gross monthly income) |
| Rental details | deposit, available from, utilities in conditions | deposit, monthly service costs, available from, stay rules | service costs, available from, required income |

## Limits

- **Postcode watches never match Vesteda**, because its pages carry no
  postcode. Use a Vesteda watch with `city`/`cities` and no `postcodes`.
- **HousingAnywhere** returns at most the first 23 results per city: further
  result pages need a query string that its `robots.txt` disallows. Nearby
  towns on the search page are dropped unless they are a watch city.
- **Kamernet** hides house numbers; coordinates are the postcode centre.
- **Vesteda** sitemap `lastmod` values are not updated per unit, so changes
  are picked up by the regular `refresh_after` refresh, not by lastmod.
- Requests are sequential and follow each site's `robots.txt`; no login,
  no search APIs, no challenge handling. Kamernet, HousingAnywhere and
  Vesteda restrict automated access in their terms of use: running these
  sources is your decision and responsibility. Keep `enrich_limit` low.
