lint:
	go fmt ./...
	go vet ./...
build:
	go build ./cmd/funda
test:
	go test ./...

# Build release archives locally into dist/ (CI does this on release publish).
.PHONY: release
release:
	scripts/package-release.sh $${VERSION:-dev} dist

.PHONY: wasm
wasm:
	GOOS=js GOARCH=wasm go build -o site/funda.wasm ./cmd/funda-wasm
	GOROOT=$$(go env GOROOT); src=$$GOROOT/lib/wasm/wasm_exec.js; [ -f $$src ] || src=$$GOROOT/misc/wasm/wasm_exec.js; cp $$src site/wasm_exec.js

# macOS app bundle (Funda.app) into dist/; needs macOS.
.PHONY: app
app:
	scripts/macos-app.sh $${VERSION:-dev} dist
