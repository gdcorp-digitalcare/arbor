#!/bin/bash
# The pre-merge gate (docs/model.md §2 "Stress tests"): lint, the unit suite under
# race, the SDK, the console's typecheck and tests, the UI package, the build; and,
# by what the tree changes against the base: a store, a contract suite, the SQL or
# go.mod runs the whole integration suite under race; any other Go, SDK, seed or app
# change runs the root package's and tests/'s integration-tagged scenarios (the seeds
# end to end, the stories, the floors and the chaos decorator on Postgres; no race);
# documents, the page, the console or the CLI alone run none. INTEGRATION=1 forces
# the whole suite. CI (.github/workflows/ci.yml) is the net after the push.
#
#   make gate                       the checkout against origin/main
#   scripts/gate.sh <tree> [<base>] a worktree against a base
set -u
tree=${1:-$(git rev-parse --show-toplevel)}
base=${2:-origin/main}
cd "$tree" || exit 2
changed=$( { git diff --name-only "$base"...HEAD; git diff --name-only HEAD; git ls-files --others --exclude-standard; } 2>/dev/null | sort -u )
stores='^(store/|catalog/store/|directory/store/|module/[^/]+/store/|sql/|domain/coordtest/|.*storetest/|archive/|go\.mod$|go\.sum$)'
code='\.(go|ts|tsx|yaml|json)$'
skip='^(docs/|web/|cli/|README\.md|CLAUDE\.md|\.github/)'
mode=none
if [ -n "${INTEGRATION:-}" ] || printf '%s\n' "$changed" | /usr/bin/grep -Eq "$stores"; then mode=all
elif printf '%s\n' "$changed" | /usr/bin/grep -E "$code" | /usr/bin/grep -Evq "$skip"; then mode=root; fi
pnpm install --frozen-lockfile >/dev/null 2>&1
make lint && go test -race -timeout 20m ./... && make sdk-test \
  && (cd web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm exec vitest run) \
  && go test ./ui/ \
  && case $mode in
       all) echo "integration: the whole suite (a store changed)"; go test -race -tags integration -timeout 25m ./... ;;
       root) echo "integration: the root package's and tests/'s scenarios (code changed, no store)"; go test -tags integration -timeout 15m . ./tests/... ./telemetry/... ;;
       *) echo "integration: skipped (documents, the console or the CLI alone; INTEGRATION=1 forces the whole suite)" ;;
     esac \
  && make build && echo GATE_OK
