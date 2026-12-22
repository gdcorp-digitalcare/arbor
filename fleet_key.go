package arbor

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/tokens"
)

// OpenFleetKeys is the fleet's keys as `arbor admin fleet-key` reaches
// them on the machine (docs/2026-11-11-design-identity.md §9.3): the coordination
// store cfg names opened as `arbor admin bootstrap` opens it (beside a
// node that may be running on it), the secret plane's store beside it,
// and the node's cipher under cfg.MasterKeyRef resolved from the
// environment, as a node resolves it. No route: the keys never travel
// over HTTP. On a store whose secrets are in clear (no root key) every
// call of the keys is refused with domain.CodeTokenSource. The closer
// closes the store.
func OpenFleetKeys(ctx context.Context, cfg Config) (tokens.Keys, func() error, error) {
	store := cfg.Store
	if cfg.InMemory {
		store = "memory"
	}
	if store == "" {
		store = cfg.PostgresURL
	}
	coord, closer, err := openCoord(ctx, cfg, store, nil, sqlite.OpenBeside)
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (tokens.Keys, func() error, error) {
		_ = closer()
		return nil, nil, err
	}
	sec, err := SecretStore(ctx, coord)
	if err != nil {
		return fail(err)
	}
	clock := SystemClock{}
	// the cipher's own warning (secrets in clear) is not printed: the
	// keys refuse in its place, and the command says so
	cipher, err := nodeCipher(ctx, cfg, Deps{}, sec, clock, slog.New(slog.DiscardHandler))
	if err != nil {
		return fail(err)
	}
	return FleetKeys(&secrets.Plane{Store: sec, Cipher: cipher, Clock: clock, Grace: cfg.SecretGrace}), closer, nil
}
