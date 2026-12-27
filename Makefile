WAILS3 := go run -tags purego,production github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
GRADLE ?= ./gradlew
VERSION ?= dev
HEADLESS_DIR ?= dist

.PHONY: all bindings frontend test race vet build-linux build-headless-linux build-windows build-headless-windows build-proxyprotov2udp-to-tcp mod-test mod-jar clean

all: test build-linux

bindings:
	$(WAILS3) generate bindings -b -f "-tags=purego,production" ./cmd/mc-gost ./internal/ui

frontend: bindings
	npm --prefix frontend ci
	npm --prefix frontend run build

test:
	go test ./internal/... ./e2e/... ./cmd/proxyprotov2udp-to-tcp
	go test -tags headless ./cmd/mc-gost

race:
	go test -race ./internal/...

vet:
	go vet ./...

build-linux: frontend
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -tags purego,production -trimpath \
		-ldflags="-X main.version=$(VERSION)" -o bin/mc-gost ./cmd/mc-gost

build-windows: frontend
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
		go build -tags purego,production -trimpath \
		-ldflags="-X main.version=$(VERSION) -H windowsgui" -o bin/mc-gost.exe ./cmd/mc-gost

build-headless-linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -tags headless -trimpath \
		-ldflags="-X main.version=$(VERSION)" \
		-o bin/mc-gost-headless-linux-amd64 ./cmd/mc-gost

build-headless-windows:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
		go build -tags headless -trimpath \
		-ldflags="-X main.version=$(VERSION) -H windowsgui" \
		-o bin/mc-gost-headless-windows-amd64.exe ./cmd/mc-gost

build-proxyprotov2udp-to-tcp:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -trimpath -ldflags="-s -w" \
		-o bin/proxyprotov2udp-to-tcp ./cmd/proxyprotov2udp-to-tcp

mod-test:
	cd mod && $(GRADLE) test

mod-jar:
	cd mod && $(GRADLE) -Pversion=$(VERSION) -PheadlessDir=$(abspath $(HEADLESS_DIR)) assemble

clean:
	rm -rf bin mod/build mod/.gradle
