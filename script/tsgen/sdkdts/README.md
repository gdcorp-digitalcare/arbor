# script/tsgen/sdkdts

The SDK's public types as `.d.ts` files, emitted by `make sdk-types`
(`pnpm -C sdk run types`, which runs `tsc -p sdk/tsconfig.types.json` with
this directory as its outDir). The Go binary embeds this directory
(`script/tsgen/sdk.go`, `//go:embed sdkdts`) and serves it to the editor at
`GET /v1/admin/sdk/types` as `node_modules/@arbor/sdk/<path>`, so Monaco
resolves `import ... from '@arbor/sdk'` the way tsc does.

Only this file is committed so the embed pattern always matches; the emitted
declarations are ignored. A binary built without the step serves only the
generated `arbor.d.ts` (the `arbor:*` host modules) and says so in `version`.
