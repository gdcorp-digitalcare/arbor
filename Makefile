BIN := bin/arbor

.PHONY: build release client web web-dev sdk-types seed test test-integration gate load live lint tidy db-reset sdk-install sdk-test

# The binary embeds the built web app (ui/dist), the built client
# (client/dist, which the node's registry serves as @arbor/client) and the
# SDK's declarations (script/tsgen/sdkdts), so build them first (web chains
# client).
# The version, commit and build time are stamped into the binary (arbor
# --version, and every node's fleet reflection).
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILT   ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
PKG     := github.com/loaapp/arbor
LDFLAGS := -X $(PKG).Version=$(VERSION) -X $(PKG).Commit=$(COMMIT) -X $(PKG).BuiltAt=$(BUILT)

# Apps need no build step here: a node builds them from sources at boot
# (arbor serve --app examples/care-ts), so there is no dist to drift from
# its app.ts (model.md §6: Arbor compiles; it never accepts prebuilt code).
build: web sdk-types
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/arbor

# The release archives (the Release workflow runs this on a v* tag): under
# dist/, one gzipped tar per platform holding the one binary, and their
# SHA-256 sums. Nothing in the binary needs cgo (SQLite is modernc's), so one
# machine builds every platform; a darwin/arm64 binary is signed ad hoc by
# the linker wherever it is built. A release without the SDK's declarations
# fails before it builds (its binary's --version would say
# "sdk-types: missing").
DIST      ?= dist
PLATFORMS ?= darwin/arm64 linux/arm64 linux/amd64
release: web sdk-types
	@ls script/tsgen/sdkdts/*.d.ts >/dev/null 2>&1 || { echo "make release: script/tsgen/sdkdts holds no .d.ts after sdk-types: the binary would ship without the SDK's declarations (pnpm -C sdk install, then make sdk-types)" >&2; exit 1; }
	rm -rf $(DIST) && mkdir -p $(DIST)
	set -e; for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS) -s -w" -o $(DIST)/arbor ./cmd/arbor; \
	  tar -C $(DIST) -czf $(DIST)/arbor-$(VERSION)-$$os-$$arch.tar.gz arbor; \
	  rm $(DIST)/arbor; \
	done
	cd $(DIST) && (sha256sum *.tar.gz 2>/dev/null || shasum -a 256 *.tar.gz) > checksums.txt

# The SDK's public types as .d.ts, emitted into script/tsgen/sdkdts for the
# binary to embed and serve to the editor (GET /v1/admin/sdk/types).
sdk-types:
	pnpm -C sdk run types

# @arbor/client's dist, embedded by client.go: the node packs it at boot and
# its registry serves it at /npm/@arbor/client (docs/2026-10-10-design-application.md §8).
client:
	pnpm install --frozen-lockfile && pnpm -C client -s build

# The pnpm workspace (pnpm-workspace.yaml) covers sdk, client and web; one
# install at the root serves them. Output lands in ui/dist for ui/ui.go to
# embed.
# Vite bundling Monaco needs more than node's default ~2 GB heap on small
# runners (GitHub's ubuntu-latest OOMed at exactly that).
web: export NODE_OPTIONS ?= --max-old-space-size=4096
web: client
	pnpm install --frozen-lockfile && pnpm -C web build

# Vite on :5173, proxying /v1 to a running node (ARBOR_API, default :8787).
web-dev:
	pnpm -C web dev

# Publish the seed example apps (examples/seed/NN-name) to a running node:
# store prompts, a build from sources as latest, settings. SEED_FLAGS passes
# more (--only 06-team, --reset, --prompts). An empty token works against a
# node whose auth chain starts with local (serve's default) from loopback.
ARBOR_SERVER ?= https://127.0.0.1:8787
ARBOR_TOKEN  ?=
SEED_FLAGS   ?=
seed: build
	$(BIN) seed --server $(ARBOR_SERVER) --token "$(ARBOR_TOKEN)" $(SEED_FLAGS)

# The Go tests run tsc (the client's and the builder's end-to-end tests), so
# they need the pnpm workspace installed, as CI installs it before go test:
# a fresh checkout or worktree installs it first, and a lockfile newer than
# the install installs it again (pnpm writes node_modules/.modules.yaml).
node_modules/.modules.yaml: pnpm-lock.yaml
	pnpm install --frozen-lockfile && touch $@

test: node_modules/.modules.yaml
	go test -race -timeout 20m ./...

test-integration: node_modules/.modules.yaml
	go test -tags integration ./...

# The load test (docs/model.md §2.4, tests/load, build tag load: neither the
# unit nor the integration run picks it up): nodes booted in process on
# SQLite, and on embedded Postgres with a real Valkey (one node, and two on one
# Postgres; ARBOR_VALKEY_SERVER names the server, else they are left out), driven
# by arbor soak --load; the day's report lands in docs/load/<date>.md and
# .json. It measures the wall clock, so run it with nothing else running (it
# waits until no gate, go test or other arbor process runs). LOAD_CONFIGS,
# LOAD_SESSIONS, LOAD_TURNS, LOAD_LATENCIES, LOAD_RUNS and LOAD_RUN_FROM
# narrow or extend it.
load: node_modules/.modules.yaml
	go test -tags load -run '^TestLoad$$' -timeout 4h -count=1 -v ./tests/load/

# The provider's live checks against the real Anthropic API (docs/soak.md,
# "Live provider checks"): a few cents a run, local only, required before the
# merge word on a pull request that touches model/ or loop/.
live:
	scripts/live/provider.sh

# The pre-merge gate: CI's list, and the integration suite by what changed (scripts/gate.sh).
gate: node_modules/.modules.yaml
	scripts/gate.sh

# gofmt -l exits 0 whatever it lists: a file it names fails the target
lint:
	@out="$$(gofmt -l .)" && if [ -n "$$out" ]; then echo "gofmt needs to be run on:"; echo "$$out"; exit 1; fi
	go vet ./...

tidy:
	go mod tidy

db-reset:
	dropdb --if-exists arbor && createdb arbor

sdk-install:
	pnpm install

sdk-test:
	pnpm -C sdk run typecheck && pnpm -C sdk test
