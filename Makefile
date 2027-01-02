BINDIR ?= $(HOME)/.local/bin
GO ?= go
export GOTOOLCHAIN ?= go$(shell awk '$$1 == "go" {print $$2}' go.mod)
export GOWORK := off
VERSION ?= dev
REVISION := $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)

.PHONY: build install test check clean help
help:
	@printf '%s\n' \
		'make help          List contributor targets' \
		'make build         Build bin/gust' \
		'make test          Run unit tests' \
		'make check         Format, vet, race tests and docs' \
		'make coverage      Report untested Go blocks in the current change' \
		'make pagescheck    Check interactive Pages views against BASE' \
		'make plan          List open roadmap tasks' \
		'make smoke         Build the Zig example end to end' \
		'GUST_TEST_ZIG=zig make check  Run the same Zig compiler tests as CI' \
		'See docs/cookbook/development.md for the full target list.'

build:
	GO="$(GO)" VERSION="$(VERSION)" REVISION="$(REVISION)" scripts/headless.sh scripts/build.sh bin/gust

install: build
	@BINDIR="$(BINDIR)" scripts/install.sh binary

.PHONY: install-skill
install-skill:
	@scripts/install.sh skill

test:
	scripts/headless.sh $(GO) test ./...

.PHONY: coverage
BASE ?= origin/main
.PHONY: pagescheck
pagescheck:
	scripts/headless.sh node scripts/cache-freshness.mjs "$(BASE)"
	scripts/headless.sh node --test scripts/cache-*.test.mjs
	scripts/headless.sh $(GO) test -count=1 -timeout 2m -run '^(TestPages|TestSourceInventory)' ./internal/fleet ./scripts/projectcheck

coverage:
	mkdir -p .scratch
	scripts/headless.sh $(GO) test -timeout 10m -covermode=atomic -coverprofile=.scratch/coverage.out ./...
	scripts/headless.sh $(GO) tool cover -func=.scratch/coverage.out -o .scratch/coverage-functions.txt
	tail -1 .scratch/coverage-functions.txt
	scripts/headless.sh $(GO) run ./scripts/changecheck --base "$(BASE)" .scratch/coverage.out

check:
	scripts/headless-test.sh
	scripts/headless.sh scripts/install-test.sh
	scripts/hooks/require-background-test.sh
	@gofmt="$$($(GO) env GOROOT)/bin/gofmt"; \
	unformatted="$$("$$gofmt" -s -l cmd internal scripts docs examples)" || exit 1; \
	if [ -n "$$unformatted" ]; then \
		printf '%s\n' "$$unformatted"; \
		echo 'make check: gofmt these files' >&2; \
		exit 1; \
	fi
	@if command -v zig >/dev/null; then zig fmt --check scripts internal/zig internal/shim examples && zig fmt --check --ast-check --exclude scripts/projectcheck/build.zig scripts internal/zig internal/shim examples; else echo "skip zig fmt: zig is not on PATH"; fi
	scripts/headless.sh $(GO) mod tidy -diff
	scripts/headless.sh $(GO) vet ./...
	scripts/headless.sh env GOOS=linux GOARCH=arm64 $(GO) vet ./...
	scripts/headless.sh env GOOS=darwin GOARCH=amd64 $(GO) vet ./...
	scripts/headless.sh env GOOS=darwin GOARCH=arm64 $(GO) vet ./...
	@if [ -z "$$GUST_TEST_ZIG" ]; then echo "skip Zig compiler tests: set GUST_TEST_ZIG"; fi
	scripts/headless.sh env GO="$(GO)" scripts/go-test-report.sh -race -timeout 10m ./...
	if [ "$$($(GO) env GOARCH)" = amd64 ]; then scripts/headless.sh env GO="$(GO)" GOEXPERIMENT=simd scripts/go-test-report.sh -race -timeout 10m ./internal/zig; else echo "skip SIMD zig tests: GOARCH is not amd64"; fi
	@if command -v uv >/dev/null; then scripts/headless.sh uv run --offline --no-project scripts/compare-builds-test.py; else echo "skip compare-builds-test.py: uv is not on PATH"; fi
	@if command -v node >/dev/null; then scripts/headless.sh node --test scripts/cache-*.test.mjs; else echo "skip cache page tests: node is not on PATH"; fi

clean:
	rm -rf bin dist

.PHONY: plan
plan:
	@awk '/^##+ / { section = $$0 } /^- \[ \] / { if (last != section) { print "\n" section; last = section } print; remaining++ } END { print "\nOpen tasks:", 0 + remaining }' docs/roadmaps/plan.md

.PHONY: nixcheck
nixcheck: build
	scripts/headless.sh bash scripts/nix-check.sh bin/gust

.PHONY: go-latest
go-latest:
	curl -qfsSL --max-time 30 --proto '=https' 'https://go.dev/dl/?mode=json' | scripts/headless.sh $(GO) run ./scripts/release check-go

.PHONY: nativeclientscheck
nativeclientscheck: build
	scripts/headless.sh bash scripts/nativeclients/check.sh $(NATIVECLIENTS_FLAGS)

.PHONY: smoke
smoke: build
	scripts/zig-smoke.sh

.PHONY: fleetcheck containercheck ccodecheck cosmocheck distcccheck wirecheck shimbench projectcheck
fleetcheck: build
	scripts/headless.sh go run ./scripts/fleetcheck

projectcheck: build
	scripts/headless.sh $(GO) run ./scripts/projectcheck $(PROJECTCHECK_FLAGS)

.PHONY: rustcheck
RUSTCHECK_FLAGS ?=
rustcheck: build
	scripts/headless.sh $(GO) test ./scripts/rustcheck -count=1 -v -timeout=15m -run '^TestCargo(Workspace|Incremental|WorkerState|Folders)$$' -args -rust-gust="$(CURDIR)/bin/gust" $(RUSTCHECK_FLAGS)

.PHONY: zigsurvey zigsurvey-public-coverage
ZIGSURVEY_FLAGS ?= --project examples/zig -- -Doptimize=small
zigsurvey: build
	scripts/headless.sh $(GO) run ./scripts/zigsurvey $(ZIGSURVEY_FLAGS)

zigsurvey-public-coverage: build
	@set -eu; stage=$$(mktemp -d); trap 'rm -rf "$$stage"' EXIT; \
	scripts/headless.sh $(GO) test -count=1 -cover -covermode=atomic ./scripts/zigsurvey -args -test.gocoverdir="$$stage"; \
	scripts/headless.sh $(GO) build -cover -covermode=atomic -o "$$stage/zigsurvey" ./scripts/zigsurvey; \
	GOCOVERDIR="$$stage" scripts/headless.sh "$$stage/zigsurvey" --public --check-shared; \
	scripts/headless.sh $(GO) tool covdata percent -i="$$stage" -pkg=gust/scripts/zigsurvey

wirecheck: build
	scripts/headless.sh $(GO) run ./scripts/wirebench

.PHONY: turbocheck
turbocheck: build
	scripts/headless.sh bash scripts/cppcheck/turbo.sh

.PHONY: kernelwire
kernelwire: build
	scripts/headless.sh bash scripts/kernelwire/check.sh "$(KERNEL_ARCHIVE)"

# The package holds the files that a release would publish for this system.
.PHONY: walkthrough
walkthrough:
	@set -eu; stage=$$(mktemp -d); trap 'rm -rf "$$stage"' EXIT; file="gust_$$(cat VERSION)_linux_amd64"; \
	GUST_BUILD_SHIM=on VERSION="$$(cat VERSION)" scripts/headless.sh scripts/build.sh "$$stage/$$file"; \
	(cd "$$stage" && sha256sum "$$file" > checksums.txt); \
	scripts/headless.sh $(GO) run ./scripts/walkthrough --assets "$$stage"; \
	GUST_TEST_RELEASE="$$stage" scripts/headless.sh $(GO) test -count=1 -run '^TestBroken' ./scripts/walkthrough

containercheck: build
	scripts/headless.sh scripts/container-check.sh

ccodecheck: build
	scripts/headless.sh $(GO) run ./scripts/ccodecheck

cosmocheck: build
	scripts/headless.sh $(GO) run ./scripts/cosmocheck

.PHONY: harecheck
harecheck: build
	GUST_WORKER_BIN="$(CURDIR)/bin/gust" scripts/headless.sh $(GO) test -count=1 -run '^TestHare' ./internal/app ./internal/worker
	scripts/headless.sh bash scripts/harecheck/check.sh bin/gust
	@if test -n "$(HARE_PROJECT)"; then scripts/headless.sh bash scripts/harecheck/check.sh bin/gust "$(HARE_PROJECT)"; fi

.PHONY: c3check
C3_MODE ?= --offline
c3check: build
	scripts/headless.sh bash scripts/c3check.sh bin/gust "$(C3_PROJECT)" "$(C3_MODE)"

.PHONY: filccheck
FILC_ARCHIVE ?= .scratch/filc-0.687-linux-x86_64.tar.xz
ZLIB_ARCHIVE ?= .scratch/zlib-1.4.tar.gz
filccheck: build
	scripts/headless.sh bash scripts/cppcheck/filc.sh bin/gust "$(FILC_ARCHIVE)" "$(ZLIB_ARCHIVE)"

distcccheck: build
	scripts/headless.sh $(GO) run ./scripts/distcccheck

bin/zig-shim: export GUST_BUILD_SHIM = on
bin/zig-shim: build
	test "$$(uname -sm)" = "Linux x86_64"
	install -m 755 internal/shim/generated/linux_amd64 bin/zig-shim

shimbench: bin/zig-shim
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '-s -w' -o bin/shimbench ./scripts/shimbench
	scripts/headless.sh bin/shimbench -samples 24 -starts 300

.PHONY: traditional-smoke shimcheck buildtoolcheck bitbakecheck
traditional-smoke: build
	scripts/traditional-smoke.sh

buildtoolcheck: build
	scripts/headless.sh env GUST_TEST_BUILD_TOOLS="$(CURDIR)/bin/gust" $(GO) test -count=1 -v -run '^TestBuildTools$$' ./scripts/cppcheck

bitbakecheck: build
	scripts/headless.sh env GUST_TEST_BITBAKE="$(CURDIR)/bin/gust" $(GO) test -count=1 -v -run '^TestBitBake$$' ./scripts/cppcheck

# Test the same embedded payload as the release stage. Use the prepared
# executable when a package build has just compiled all four targets.
SHIM_TEST_BIN ?= $(CURDIR)/internal/shim/generated/linux_amd64
shimcheck:
	test -x "$(SHIM_TEST_BIN)"
	scripts/headless.sh zig test internal/shim/shim.zig
	GUST_TEST_SHIM="$(SHIM_TEST_BIN)" scripts/headless.sh $(GO) test -race -tags=gustshim -count=1 ./internal/shim ./internal/traditional

.PHONY: engines enginecheck enginebench
engines: bin/zig-shim
	scripts/headless.sh scripts/enginebench/build.sh

enginecheck: engines
	scripts/headless.sh zig test scripts/enginebench/zigengine/main.zig
	GUST_TEST_ZIG=zig GUST_TEST_SHIM="$(CURDIR)/bin/zig-shim" scripts/headless.sh $(GO) test -race ./scripts/enginebench/... ./scripts/enginesummary
	scripts/headless.sh bin/enginebench --jobs 4 --samples 1

enginebench: engines
	scripts/headless.sh bin/enginebench --jobs 32 --slots 4 --samples 24

.PHONY: portagecheck
portagecheck: build
	scripts/headless.sh bash scripts/portage/check.sh bin/gust

.PHONY: input-check reprocheck
input-check:
	scripts/headless.sh $(GO) run ./scripts/cppcheck
	scripts/headless.sh $(GO) run ./scripts/rustcheck

.PHONY: links
links:
	scripts/check-links.sh

# Set REBUILD_REQUIRE=all to fail when a tool is missing.
.PHONY: rebuildcheck rebuildtools
REBUILD_TOOLS ?= $(CURDIR)/.scratch/rebuild-tools
REBUILD_REQUIRE ?=
rebuildcheck: build
	scripts/headless.sh $(GO) test -count=1 -v -timeout 25m ./scripts/rebuildcheck -args -gust="$(CURDIR)/bin/gust" \
		-tools="$(wildcard $(REBUILD_TOOLS))" -require="$(REBUILD_REQUIRE)"

rebuildtools:
	scripts/rebuildcheck/tools.sh "$(REBUILD_TOOLS)" gradle maven sbt c3 hare swift

.PHONY: jvmcheck
jvmcheck: build
	GUST_TEST_JVM="$(CURDIR)/bin/gust" scripts/headless.sh $(GO) test -timeout 15m -count=1 -v ./scripts/jvmcheck

reprocheck: build
	scripts/headless.sh $(GO) run ./scripts/reprocheck

REBREW ?= rebrew
.PHONY: rebrew-stock-check
rebrew-stock-check: build
	scripts/headless.sh uv run --offline --no-project scripts/rebrew-stock-check.py --gust bin/gust --rebrew "$(REBREW)"
