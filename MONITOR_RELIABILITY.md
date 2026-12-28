# Monitoring reliability update

## Changes
- One database-level lease prevents concurrent check cycles. Note: a check exceeding the two-hour lease can overlap a later check; a heartbeat is needed for truly unbounded runs.
- Initial watch baseline is captured **before** the first sync. Already-known references are suppressed when `notify_existing=false`, in every later cycle too, until they come back on the market as a new generation; references discovered in that sync are eligible. `--no-notify` still initializes the watch, deliberately establishing a no-alert baseline.
- A single 404 is `suspected_removed`; a subsequent successful fetch does not increment the reopening generation. A confirmed removal (two 404s or 410), or an explicitly unavailable/under-option listing, followed by confirmed active status increments it, judged against the last confirmed status so an unreadable status or a single 404 in between does not hide it.
- Notification jobs are stored in SQLite, claimed atomically, and retried with exponential backoff, up to five attempts within 24 hours, even after the listing stops matching. Delivery is at-least-once; a crash after sending but before committing can produce a duplicate.
- Never-fetched references and overdue status checks share `enrich_limit` per watch city, each with about half of it (new references get the odd slot; either may use what the other leaves), so neither starves the other. A changed sitemap `lastmod` is refreshed before its scheduled recheck.
- A confirmed price reduction is recorded separately and can generate `price_drop` alerts; previous listing-generation alerts are retained. Event keys carry a timestamp, so a repeated drop to the same price alerts again. Drops of half the price or more, or read from a page that was not the listing, are parse errors and never alert.
- HTTP 403/429/5xx preserve the last good property data. An active listing becomes unknown, preventing new notifications until successful verification; other statuses (removed, under option, unavailable, suspected removed) are kept. A source whose sync fails finds no new references that cycle; its known listings are still refreshed, and the check fails only when every sync failed.

## Remaining limitations
- Live Funda/MVGM crawling, Telegram, and SMTP need end-to-end testing.
- Price drops are detected on successfully fetched details, but no dedicated property revision/episode identity exists for republished listings with different IDs.
- The refresh queue does not have separate strict quotas for new, changed and overdue listings.
- A long-running check should renew its lease; currently it expires after two hours.
- Older `notification_events` history is preserved; `notification_jobs` holds all current alerts and automatic applications.
- Automatic applications through `funda agent` use fenced leases (`lease_token`), and a listing is applied to once whichever watches match it. An agent whose lease ran out may already have applied on the site; its late `sent` report is recorded as applied, but the site itself has no idempotency key.

## Usage
Back up your SQLite DB before running the updated CLI. Then run `funda check --config examples/monitor.json` once manually and inspect the results before enabling systemd/cron.
