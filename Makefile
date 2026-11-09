# Astroxy Makefile. Targets mirror the workflow: build the frontend, embed
# it into the Go binary, run, test and lint.

GO ?= go
GOPROXY_ENV := GOPROXY=https://goproxy.cn,direct
BUILD_TAGS := dist

.PHONY: all build web run test test-core cover vet clean fmt help

all: web build

# build compiles the Go binary with the embedded SPA (requires `make web` first).
build:
	$(GOPROXY_ENV) $(GO) build -tags $(BUILD_TAGS) -o bin/astroxy ./cmd/astroxy

# web installs deps and builds the Next.js frontend (static export), then
# mirrors web/out into internal/web/dist so the embed directive picks it up.
web:
	cd web && npm ci && npm run build
	@test -f web/out/index.html
	@mkdir -p internal/web/dist
	@find internal/web/dist -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf -- {} +
	@cp -r web/out/. internal/web/dist/

# run builds and runs the server with the default config.
run: build
	./bin/astroxy -config configs/config.yaml

# test runs the full Go test suite.
test:
	$(GOPROXY_ENV) $(GO) test ./...

# test-core runs only the core packages (no api/scheduler/clash).
test-core:
	$(GOPROXY_ENV) $(GO) test ./internal/model/... ./internal/config/... ./internal/source/... ./internal/geo/... ./internal/store/... ./internal/checker/...

# cover writes an HTML coverage report.
cover:
	$(GOPROXY_ENV) $(GO) test -coverprofile=coverage.txt ./...
	$(GO) tool cover -html=coverage.txt -o coverage.html

# vet runs go vet across the module.
vet:
	$(GOPROXY_ENV) $(GO) vet ./...

# fmt runs gofmt on the Go sources.
fmt:
	$(GO) fmt ./...

# clean removes build artifacts.
clean:
	rm -rf bin internal/web/dist coverage.txt coverage.html
