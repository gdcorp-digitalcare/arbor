# client/dist

The built `@arbor/client` (`make client`: `pnpm -C client build`), embedded in the binary by `client.go` so the node serves it from its registry (`/npm/@arbor/client`). Only this file is committed; a binary built without the step answers `unavailable.client_not_built` for the client.
