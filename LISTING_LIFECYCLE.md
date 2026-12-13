# Listing lifecycle and reopening

`funda check` / `funda watch` now use a separate `listing_lifecycle` table, migrated automatically on opening the SQLite database. Existing property rows and the old notification history are preserved. A new `notification_events` table tracks each listing generation separately, so a confirmed reactivation using the **same** `(source, listing_id)` can trigger another notification.

## Status checks

- A successful enrichment sets `active` only for a recognized availability indicator (`available`, `beschikbaar`, `te huur`, `te koop`). An unknown indicator is `unknown`, not automatically active.
- `under_offer`, `rented_subject_to_conditions`, etc. are `under_option`; sold/rented are `unavailable`.
- First HTTP 404: `suspected_removed`; second 404 or HTTP 410: `removed`. Neither is deleted from SQLite. `removed` listings are hidden from `funda search`, `funda serve` and `GET /api/v1/listings` (lookups by ID still find them); `funda search --removed` or `removed=only` lists them, `removed=include` shows them alongside the rest. Price games still use them.
- HTTP 403, 429, 5xx, transport errors: retain stored property details but set lifecycle availability to `unknown` until a successful verification; do not send new alerts on uncertain availability.
- Reappearance with the same source ID after `removed`, `suspected_removed`, `unavailable` or `under_option` increments `generation` when confirmed active; notification keys include generation.
- The `status_refresh` configuration specifies intervals by status; `next_check_at` prevents rechecking removed entries every cycle.

## Reappearance with a different ID

A new `(source, id)` is stored as a **new listing**, not automatically merged with the previous one. Some portals republish the same address under a new ID, and matching by address alone is unsafe (apartments, reused addresses, different units). A future optional `property_identity` / `listing_episodes` model can compare normalized address + postcode + unit + source details, flag probable duplicates, and allow user-confirmed linking. Do not assume IDs remain stable.

## Current behavior and limitations

- The lifecycle generation table is independent of the older `notification_deliveries`. When upgrading, run `funda check --no-notify` first to inspect data and verify the watch configuration. That run initializes each new watch: listings known before it are baselined and never alert (unless `notify_existing` is true); listings first discovered during it can still alert on the next normal check.
- References discovered during a watch's first cycle are not baselined, because the baseline is captured before discovery.
- A notification for a reactivated property may still be skipped if its details were not refreshed successfully or its status cannot be parsed.
- `check` takes a database lock (2-hour lease), so a second `check` or `watch` cycle on the same SQLite file refuses to run instead of overlapping.
- Ctrl+C or SIGTERM stops `check`, `watch` and `enrich` between listings, or aborts the fetch in flight. An interrupted fetch is not recorded as a failure, the lock is released, and the process exits with status 130. A second Ctrl+C force-quits.
- A force-quit (second Ctrl+C, `kill -9`, crash) leaves the check lock behind, so the next `check` or `watch` cycle fails with `another funda check is already running` until the 2-hour lease expires. `funda serve` shows the lock under `GET /api/v1/monitor`. If you are sure no other check is running, clear it with `sqlite3 funda.db "DELETE FROM monitor_check_lock;"`.
- Failed notifications are retried with exponential backoff (2, 4, 8 ... up to 64 minutes) for at most 5 attempts per job; see `notification_jobs`.
