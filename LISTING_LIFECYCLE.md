# Listing lifecycle and reopening

`funda check` / `funda watch` now use a separate `listing_lifecycle` table, migrated automatically on opening the SQLite database. Existing property rows and the old notification history are preserved. A new `notification_events` table tracks each listing generation separately, so a confirmed reactivation using the **same** `(source, listing_id)` can trigger another notification.

## Status checks

- A successful enrichment sets `active` only for a recognized availability indicator (`available`, `beschikbaar`, `te huur`, `te koop`). An unknown indicator is `unknown`, not automatically active.
- `under_offer`, `onder optie`, `rented_subject_to_conditions`, etc. are `under_option`; sold/rented are `unavailable`.
- First HTTP 404: `suspected_removed`; second 404 or HTTP 410: `removed`. Neither is deleted from SQLite. `removed` listings are hidden from `funda search`, `funda serve` and `GET /api/v1/listings` (lookups by ID still find them); `funda search --removed` or `removed=only` lists them, `removed=include` shows them alongside the rest. Price games still use them.
- MVGM answers a gone listing with a redirect from its `/object/...` page to the listings overview (`/aanbod/`) instead of 404. funda-cli records that as 410, so the listing is `removed` at once, and the overview page is not stored as the listing.
- HTTP 403, 429, 5xx, transport errors: retain stored property details. An `active` listing becomes `unknown` until a successful verification, so no alert is sent on uncertain availability. Any other status (`removed`, `suspected_removed`, `under_option`, `unavailable`) is kept, together with the 404 count: a removed listing stays hidden, `404, 503, 404` still confirms removal, and a later reactivation still counts as reopened.
- Reappearance with the same source ID after `removed`, `unavailable` or `under_option` increments `generation` when confirmed active; notification keys include generation. A single 404 (`suspected_removed`) followed by an active fetch does not: one 404 is often a hiccup, and the listing was already alerted. Reappearance is judged against the last confirmed status (`confirmed_status`), so a page whose status cannot be read (`unknown`) or a single 404 between `unavailable` and `active` does not hide a reopening.
- A price drop alerts once per drop. The same drop happening again later (1000 to 900, back to 1000, to 900 again) is a new event and alerts again. A watch or provider added later is only told about a drop while the listing still has the dropped price.
- If one source fails to sync (403, a site redesign), the check finds no new references from it that cycle but still refreshes its known listings (alerting only on a fresh, successful detail fetch) and carries on with the other sources; it fails only when every sync failed. New references and due rechecks share `enrich_limit`, each with about half of it (new references get the odd slot), so a city with many active listings still fetches its new ones.
- Every status change (`active`, `under_option`, `unavailable`, `removed`) is also kept, dated, in `listing_status_events` for market statistics. `funda stats build` runs the same check for any city; see [STATS.md](STATS.md#status).
- The `status_refresh` configuration specifies intervals by status; `next_check_at` prevents rechecking removed entries every cycle.

## Reappearance with a different ID

A new `(source, id)` is stored as a **new listing**, not automatically merged with the previous one. Some portals republish the same address under a new ID, and matching by address alone is unsafe (apartments, reused addresses, different units). A future optional `property_identity` / `listing_episodes` model can compare normalized address + postcode + unit + source details, flag probable duplicates, and allow user-confirmed linking. Do not assume IDs remain stable.

## Current behavior and limitations

- The lifecycle generation table is independent of the older `notification_deliveries`. When upgrading, run `funda check --no-notify` first to inspect data and verify the watch configuration. That run initializes each new watch: listings known before it are baselined and never alert, in that run or later, until they come back on the market as a new generation (unless `notify_existing` is true); listings first discovered during it can still alert on the next normal check.
- References discovered during a watch's first cycle are not baselined, because the baseline is captured before discovery.
- A notification for a reactivated property may still be skipped if its details were not refreshed successfully or its status cannot be parsed.
- `check` takes a database lock (2-hour lease), so a second `check` or `watch` cycle on the same SQLite file refuses to run instead of overlapping.
- Ctrl+C or SIGTERM stops `check`, `watch` and `enrich` between listings, or aborts the fetch in flight. An interrupted fetch is not recorded as a failure, the lock is released, and the process exits with status 130. A second Ctrl+C force-quits.
- A force-quit (second Ctrl+C, `kill -9`, crash) leaves the check lock behind, so the next `check` or `watch` cycle fails with `another funda check is already running` until the 2-hour lease expires. `funda serve` shows the lock under `GET /api/v1/monitor`. If you are sure no other check is running, clear it with `sqlite3 funda.db "DELETE FROM monitor_check_lock;"`.
- Failed notifications are retried with exponential backoff (2, 4, 8 ... up to 64 minutes) for at most 5 attempts per job; see `notification_jobs`.
