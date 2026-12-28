# funda-cli

Go CLI that syncs Dutch housing listings (Funda, MVGM) into local SQLite,
searches them, plays price games, and monitors watches with alerts.
Read `ARCHITECTURE.md` for packages, data flow, schema and the monitor cycle.

## Commands

```sh
go build ./...                 # or: make build
go test ./...                  # or: make test; CI also runs -race
go vet ./...
gofmt -l $(git ls-files '*.go')  # CI fails on any output
GOOS=js GOARCH=wasm go build -o /dev/null ./cmd/funda-wasm
make wasm                      # browser demo into site/
make release VERSION=v1.2.3    # release archives into dist/
```

Try the CLI against a throwaway database, never the user's `funda.db`:

```sh
FUNDA_DB=/tmp/funda-test.db go run ./cmd/funda search --city utrecht
go run ./cmd/funda watch list --config examples/monitor.yaml
```

## Rules

- Pure Go only. Builds use `CGO_ENABLED=0`; do not add cgo dependencies.
- Schema changes are additive: add columns via the migration lists in
  `internal/store/sqlite.go`. Never drop or rename columns or tables.
- `internal/model` must not import other internal packages.
- Sources are looked up in `internal/sources`; never switch on source names
  in commands or the monitor. Source packages must not import
  `internal/sources` (it imports them).
- `internal/webdemo` must stay offline: no `os`, network, `store`, `client`
  or `app` imports.
- Monitor config field names come from `json` tags; YAML reuses them. Add
  validation and defaults in `monitor.Load`.
- Postcodes are stored normalized (`3511AB`); parse user input with
  `model.ParsePostcodes` (prefixes and `LO-HI` ranges).
- Credentials only via environment variables named in config.
- Diagnostics go through `logging.From(ctx)` (debug/info/warn/error) to
  stderr; never `fmt.Fprint(os.Stderr, ...)`. Stdout is for command output
  only. Do not log secrets or full notification bodies.
- Tests use `t.TempDir()` databases and no network.
- Do not commit `*.db`, root `/monitor.json` or `/monitor.yaml` (personal
  configs), `.env` or `dist/`. `examples/` configs are tracked.
- Scratch files (DB backups, captured pages, headers) go in `/local/`,
  which is gitignored.
- Update `README.md` and the relevant topic doc (`EMAIL_MONITORING.md`,
  `LISTING_LIFECYCLE.md`, `GAMES.md`, `DOCKER.md`, `FLOOD.md`, `AREA.md`, `STATS.md`)
  when behavior changes.

## Skills

- `.claude/skills/`: skills for developing this repo: `add-data-source`,
  `add-listing-field`, `monitor-config`, `cut-release`.
- `skills/funda-cli/SKILL.md`: user-facing skill that teaches any agent to
  use the `funda` command. Ships in release archives. Keep it in sync when
  flags, JSON fields or config fields change.
