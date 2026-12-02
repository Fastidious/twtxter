# twtxter — run `make help` for the list of targets.

GO        ?= go
BIN       ?= bin
APP       := twtxter
PKG       := ./...
# Version: the release tag (v1.2.3 gives 1.2.3) when HEAD is exactly at one,
# otherwise the default in cmd/twtxter/main.go. Go records the git commit,
# which twtxter shows next to the version. Override with
# `make build VERSION=1.2.3`.
VERSION   ?= $(shell git describe --tags --exact-match 2>/dev/null | sed 's/^v//')
LDFLAGS   := -s -w $(if $(VERSION),-X main.version=$(VERSION))
DEMO_DIR  ?= $(CURDIR)/.demo
DEMO_ADDR ?= 127.0.0.1:8765
FUZZTIME  ?= 30s
# The goreleaser that `make snapshot` and `make release` run, at a pinned
# version; GORELEASER=goreleaser uses one on the PATH instead.
GORELEASER ?= $(GO) run github.com/goreleaser/goreleaser/v2@v2.20.2

.DEFAULT_GOAL := build
.PHONY: help build install run demo test race cover fuzz perf vet fmt fmt-check tidy check snapshot snapshot-signed release clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z_-]+:.*## / {printf "  \033[1m%-16s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build bin/twtxter
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/$(APP) ./cmd/$(APP)

install: ## Install twtxter into $GOBIN (or $GOPATH/bin)
	$(GO) install -trimpath -ldflags '$(LDFLAGS)' ./cmd/$(APP)

run: build ## Build and run twtxter with your config
	$(BIN)/$(APP) $(ARGS)

demo: build ## Run twtxter against the fixture feeds (throwaway data in .demo/)
	@$(GO) build -o $(BIN)/fixtureserver ./tools/fixtureserver
	@mkdir -p $(DEMO_DIR)
	@$(BIN)/fixtureserver -addr $(DEMO_ADDR) -dir $(DEMO_DIR) > $(DEMO_DIR)/server.log 2>&1 & pid=$$!; \
	 trap 'kill $$pid 2>/dev/null' EXIT INT TERM; \
	 for i in 1 2 3 4 5 6 7 8 9 10; do [ -f $(DEMO_DIR)/config.toml ] && break; sleep 0.2; done; \
	 XDG_DATA_HOME=$(DEMO_DIR)/data XDG_CACHE_HOME=$(DEMO_DIR)/cache $(BIN)/$(APP) --config $(DEMO_DIR)/config.toml

test: ## Run the tests
	$(GO) test $(PKG)

race: ## Run the tests with the race detector
	$(GO) test -race $(PKG)

cover: ## Run the tests and open a coverage report
	@mkdir -p $(BIN)
	$(GO) test -coverprofile=$(BIN)/coverage.out $(PKG)
	$(GO) tool cover -html=$(BIN)/coverage.out

fuzz: ## Fuzz the twt text and feed parsers (FUZZTIME=30s each)
	$(GO) test ./internal/twtxt -run '^$$' -fuzz '^FuzzParseText$$' -fuzztime $(FUZZTIME)
	$(GO) test ./internal/twtxt -run '^$$' -fuzz '^FuzzParseFeed$$' -fuzztime $(FUZZTIME)

perf: ## Performance check: 500 feeds / 50k twts
	TWTXTER_PERF=1 $(GO) test ./internal/ui -run TestPerformance -v

vet: ## Run go vet
	$(GO) vet $(PKG)

fmt: ## Format the code
	gofmt -w .

fmt-check: ## Fail if any file needs formatting
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

tidy: ## Tidy go.mod and go.sum
	$(GO) mod tidy

check: fmt-check vet test ## Formatting, vet and tests (what CI should run)

snapshot: ## Build every release archive into dist/, publishing nothing
	$(GORELEASER) release --snapshot --clean

snapshot-signed: ## The same, with the macOS binaries signed and notarised
	GORELEASER="$(GORELEASER)" scripts/release.sh --snapshot

release: ## Tag the next version (TAG=v0.2.0 picks one) and publish it
	GORELEASER="$(GORELEASER)" scripts/release.sh $(TAG)

clean: ## Remove build output, release archives and demo data
	rm -rf $(BIN) dist $(DEMO_DIR)
