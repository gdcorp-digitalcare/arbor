# ui/dist

Built by `make web` (`pnpm -C web build`); the Go binary embeds this directory
(`ui/ui.go`, `//go:embed dist/*`). Only this file is committed so the embed
pattern always matches; the build output is ignored. Without a build the node
serves a page at `/ui/` that says how to build it. Vite empties this directory
on each build and copies this file back from `web/public/README.md`.
