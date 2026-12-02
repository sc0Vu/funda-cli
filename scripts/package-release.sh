#!/usr/bin/env bash
# Build compressed release archives for every supported platform.
# Usage: scripts/package-release.sh vX.Y.Z [outdir]
# Output: <outdir>/funda_<os>_<arch>.tar.gz (.zip on Windows) and
#         <outdir>/checksums.txt (SHA-256). Names carry no version so
#         https://github.com/sc0Vu/funda-cli/releases/latest/download/<name>
#         always points at the newest release; `funda version` reports it.
set -euo pipefail

version="${1:?usage: $0 VERSION [OUTDIR]}"
out="${2:-dist}"
targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"

root="$(cd "$(dirname "$0")/.." && pwd)"
rm -rf "$out"
mkdir -p "$out"
out="$(cd "$out" && pwd)"

for target in $targets; do
  goos="${target%/*}"
  goarch="${target#*/}"
  name="funda_${goos}_${goarch}"
  stage="$(mktemp -d)"
  mkdir -p "$stage/$name"
  bin="funda"
  [ "$goos" = windows ] && bin="funda.exe"

  echo "building $name"
  (cd "$root" && CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=${version}" \
    -o "$stage/$name/$bin" ./cmd/funda)
  cp "$root/README.md" "$stage/$name/"
  [ -f "$root/LICENSE" ] && cp "$root/LICENSE" "$stage/$name/"
  [ -f "$root/examples/monitor.yaml" ] && cp "$root/examples/monitor.yaml" "$stage/$name/monitor.example.yaml"
  [ -f "$root/skills/funda-cli/SKILL.md" ] && cp "$root/skills/funda-cli/SKILL.md" "$stage/$name/SKILL.md"

  if [ "$goos" = windows ]; then
    (cd "$stage" && zip -qr9 "$out/$name.zip" "$name")
  else
    tar -C "$stage" -czf "$out/$name.tar.gz" "$name"
  fi
  rm -rf "$stage"
done

cd "$out"
if command -v sha256sum >/dev/null; then
  sha256sum funda_* > checksums.txt
else
  shasum -a 256 funda_* > checksums.txt
fi
cat checksums.txt
