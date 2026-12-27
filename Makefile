WAILS3 := go run -tags purego,production github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
GRADLE ?= ./gradlew
VERSION ?= dev
DIST_DIR ?= dist
HEADLESS_DIR ?= $(DIST_DIR)
BINDINGS_CMD := $(WAILS3) generate bindings -b -f "-tags=purego,production" ./cmd/mc-gost ./internal/ui

.PHONY: all bindings frontend-deps frontend-test frontend-check frontend frontend-drift guard-dist guard-headless test race vet staticcheck govulncheck build-release build-linux build-headless build-headless-linux build-windows build-headless-windows build-proxyprotov2udp-to-tcp mod-test mod-jar clean

all: test build-linux

guard-dist:
	@test -n "$(strip $(DIST_DIR))" || { echo "DIST_DIR must not be empty" >&2; exit 1; }

guard-headless:
	@test -n "$(strip $(HEADLESS_DIR))" || { echo "HEADLESS_DIR must not be empty" >&2; exit 1; }

bindings: frontend-deps
	$(BINDINGS_CMD)

frontend-deps:
	npm --prefix frontend ci

frontend-test: frontend-deps
	npm --prefix frontend run test

frontend-check: frontend-deps
	$(BINDINGS_CMD)
	npm --prefix frontend run check

frontend: frontend-deps
	$(BINDINGS_CMD)
	npm --prefix frontend run test
	npm --prefix frontend run check
	npm --prefix frontend run build

frontend-drift: frontend
	@if ! git diff --exit-code -- frontend/bindings internal/ui/assets >/dev/null; then \
		echo "generated frontend files differ from committed state; run 'make frontend' and commit them" >&2; \
		git status --short -- frontend/bindings internal/ui/assets >&2; \
		exit 1; \
	fi
	@if [ -n "$$(git status --porcelain -- frontend/bindings internal/ui/assets)" ]; then \
		echo "untracked or modified generated frontend files found; run 'make frontend' and commit them" >&2; \
		git status --short -- frontend/bindings internal/ui/assets >&2; \
		exit 1; \
	fi
	@echo "generated frontend files are current"

test:
	go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp
	go test -tags headless ./cmd/mc-gost
	CGO_ENABLED=0 go test -tags purego,production ./cmd/mc-gost

race:
	go test -race ./internal/... ./cmd/proxyprotov2udp-to-tcp
	go test -race -tags headless ./cmd/mc-gost

vet:
	CGO_ENABLED=0 go vet -tags purego,production ./...
	CGO_ENABLED=0 go vet -tags headless ./cmd/mc-gost

staticcheck:
	CGO_ENABLED=0 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags purego,production ./...
	CGO_ENABLED=0 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags headless ./cmd/mc-gost

govulncheck:
	CGO_ENABLED=0 go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -tags purego,production ./...
	CGO_ENABLED=0 go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -tags headless ./cmd/mc-gost

# Build all 12 release binaries into DIST_DIR using scripts/platforms.txt.
build-release: guard-dist frontend
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(DIST_DIR))" \
		scripts/build-release-binaries.sh

build-linux: guard-dist frontend
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(DIST_DIR))" \
		scripts/build-release-binaries.sh --variant desktop --target linux/amd64

build-windows: guard-dist frontend
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(DIST_DIR))" \
		scripts/build-release-binaries.sh --variant desktop --target windows/amd64

# Build all six headless binaries for the mod JAR manifest.
build-headless: guard-headless
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(HEADLESS_DIR))" \
		scripts/build-release-binaries.sh --variant headless

build-headless-linux: guard-headless
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(HEADLESS_DIR))" \
		scripts/build-release-binaries.sh --variant headless --target linux/amd64

build-headless-windows: guard-headless
	VERSION="$(VERSION)" DIST_DIR="$(abspath $(HEADLESS_DIR))" \
		scripts/build-release-binaries.sh --variant headless --target windows/amd64

build-proxyprotov2udp-to-tcp:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -trimpath -ldflags="-s -w" \
		-o bin/proxyprotov2udp-to-tcp ./cmd/proxyprotov2udp-to-tcp

mod-test:
	cd mod && $(GRADLE) test

mod-jar: guard-headless build-headless
	cd mod && $(GRADLE) -Pversion="$(VERSION)" \
		-PheadlessDir="$(abspath $(HEADLESS_DIR))" assemble

clean: guard-dist guard-headless
	rm -rf bin dist "$(DIST_DIR)" "$(HEADLESS_DIR)" mod/build mod/.gradle
	rm -f mc-gost mc-gost.exe
