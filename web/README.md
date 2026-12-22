# web

The Arbor operator console: React 19, TypeScript, Vite, TanStack Query,
wouter, on its own design kit (`src/design/`, no component library; read
`AGENTS.md` first). It talks only to the `/v1` routes of the node it is served
from. The console is at `/ui/` (the environment's Overview), the kit's story
page at `/ui/kit`.

## Develop

A node must be running (`./bin/arbor serve` or `arbor node`; the proxy assumes
port 8787, override with `ARBOR_API=http://host:port`).

```sh
pnpm install          # once, at the repo root (workspace: sdk + web)
make web-dev          # = pnpm -C web dev: Vite on http://localhost:5173/ui/
```

Vite serves the app at `/ui/` (the same path the node serves it at, so
`arbor serve --ui-dev http://127.0.0.1:5173` can proxy it untouched) with hot
reload, and proxies `/v1` and `/healthz` to the node. API calls are
written `/v1/…`, exactly as the node serves them (the API is at the root).

## Build

```sh
make web              # pnpm install --frozen-lockfile && pnpm -C web build
make build            # runs `web` first, then go build: the binary embeds ui/dist
```

`vite build` writes to `../ui/dist` (`index.html`, hashed `assets/*`,
`icon.svg`). `ui/ui.go` embeds that directory with `//go:embed dist/*` and
serves it at `/ui/`: `index.html` for the page and every extension-less
path (client-side routes reload cleanly, `Cache-Control: no-cache`),
`assets/*` as immutable for a year (Vite hashes the names). Only
`ui/dist/README.md` is committed; a Go build without the web step still
serves `/ui/` with a page that says how to build it.

## Checks

```sh
pnpm -C web typecheck
pnpm -C web test
go test ./ui/         # includes: every /v1 literal in web/src is a route httpapi registers
```
