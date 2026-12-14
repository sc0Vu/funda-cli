---
name: cut-release
description: Cut a funda-cli GitHub release so CI tests it and uploads compressed binaries. Use when the user asks to release, tag, publish a version, or ship binaries.
disable-model-invocation: true
---

# Cut a release

Pushing a `v*` tag (or publishing a release in the GitHub UI) triggers
`.github/workflows/release.yml`: it runs vet and race tests on the tag,
creates the GitHub release with generated notes if it does not exist, then `scripts/package-release.sh` builds
`funda_<os>_<arch>.tar.gz` (`.zip` for Windows; no version in the name) for linux, darwin and
windows on amd64 and arm64, plus `checksums.txt`, and uploads them to the
release. A `macos-app` job on a macOS runner then uploads `Funda_macOS.zip`
(`scripts/macos-app.sh`, ad hoc signed) and `Funda_macOS.zip.sha256`. Binaries report the tag via `funda version`.

Publishing is outward-facing. Confirm the version and target commit with the
user before step 4. No `gh` login is needed to publish.

1. Make sure `main` is clean and pushed, and CI is green:
   `git status`, `git fetch && git status -sb`, `gh run list --branch main --limit 3`.
2. Pick the version (semver, `v` prefix). Last one: `git ls-remote --tags origin`.
3. Optional local dry run: `make release VERSION=vX.Y.Z` then inspect `dist/`.
4. Publish by tagging the pushed `main` commit:
   `git tag -a vX.Y.Z -m vX.Y.Z origin/main && git push origin vX.Y.Z`
   Or, without local git, have the user run Actions > Release > Run workflow
   on `main` with the version; CI creates the tag at the branch head.
5. Watch it: `gh run list --workflow release.yml --limit 1`, then
   `gh run watch <id>`.
6. Verify assets: `gh release view vX.Y.Z --json assets -q '.assets[].name'`
   should list 6 archives, `checksums.txt`, `Funda_macOS.zip` and
   `Funda_macOS.zip.sha256`.

If the run failed after the release was published, fix on `main`, then rerun
for the same tag with
`gh workflow run release.yml -f tag=vX.Y.Z` (the tag still points at the old
commit; move it only if the user agrees). Uploads use `--clobber`, so reruns
replace assets.
