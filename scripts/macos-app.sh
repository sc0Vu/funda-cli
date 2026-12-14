#!/bin/sh
# Build Funda.app, a macOS app bundle that opens the web UI (funda app).
# Usage: scripts/macos-app.sh VERSION OUTDIR. Needs macOS (lipo, sips,
# iconutil). The bundle holds a universal (amd64 + arm64) funda binary,
# pure Go (CGO_ENABLED=0). It is signed ad hoc only (no Apple Developer
# ID): macOS asks once before the first launch (System Settings, Privacy &
# Security, Open Anyway; or right-click, Open).
set -eu
version=${1:-dev}
out=${2:-dist}
app="${out:?}/Funda.app"
tmp=$(mktemp -d)
trap 'rm -rf -- "${tmp:?}"' EXIT

rm -rf -- "${app:?}"
# The binary is not in MacOS/: the launcher "Funda" would clash with
# "funda" on case-insensitive filesystems.
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/bin"
for arch in amd64 arm64; do
	CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X main.version=$version" -o "$tmp/funda-$arch" ./cmd/funda
done
lipo -create -output "$app/Contents/Resources/bin/funda" "$tmp/funda-amd64" "$tmp/funda-arm64"

# Icon: every size iconutil expects, from the 1024 px master.
set_dir="$tmp/funda.iconset"
mkdir -p "$set_dir"
for s in 16 32 128 256 512; do
	sips -z $s $s packaging/macos/icon-1024.png --out "$set_dir/icon_${s}x${s}.png" >/dev/null
	d=$((s * 2))
	sips -z $d $d packaging/macos/icon-1024.png --out "$set_dir/icon_${s}x${s}@2x.png" >/dev/null
done
iconutil -c icns "$set_dir" -o "$app/Contents/Resources/funda.icns"

sed "s/@VERSION@/$version/g" packaging/macos/Info.plist > "$app/Contents/Info.plist"
plutil -lint "$app/Contents/Info.plist" >/dev/null
cp packaging/macos/launcher.sh "$app/Contents/MacOS/Funda"
chmod 755 "$app/Contents/MacOS/Funda" "$app/Contents/Resources/bin/funda"
# Ad hoc signature: without any signature a downloaded app is reported as
# "damaged" instead of "from an unidentified developer".
codesign --force --deep --sign - "$app"
echo "built $app"
