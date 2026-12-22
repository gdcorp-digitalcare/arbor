package tokens

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
)

// The fleet's key managed (docs/2026-11-11-design-identity.md §9.2, §9.3): the first
// key ensured, by the token source at its first assertion and by the node
// at boot, and the operations `arbor admin fleet-key` runs on the machine
// against the fleet's store. Each is over Keys alone, so the commands, the
// source and the tests share them.

// EnsureKey is the fleet's active key, made when there is none: a new key
// put if absent and set active if none is, then the active key read back,
// so of two callers starting at once on one empty Keys one key wins and
// the loser deletes its own and returns the winner's. An activation that
// fails after its put returns the failure and leaves the key put: it is
// pending, so nothing signs with it, and `fleet-key list` shows it and
// `fleet-key rm` removes it. log may be nil.
func EnsureKey(ctx context.Context, keys Keys, log *slog.Logger) (Key, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if k, err := keys.Active(ctx); err == nil || !domain.HasCode(err, CodeKeyNotFound) {
		return k, err
	}
	mine, err := NewKey()
	if err != nil {
		return Key{}, err
	}
	if err := keys.Put(ctx, mine); err != nil && !domain.HasCode(err, CodeKeyExists) {
		return Key{}, err
	}
	switch err := keys.SetActive(ctx, mine.Kid, ""); {
	case err == nil:
		log.InfoContext(ctx, "the fleet's key was made: register its public half at the issuer", slog.String("kid", mine.Kid))
	case domain.HasCode(err, CodeActiveChanged):
		// another node was first: its key is the fleet's
		if _, err := keys.Delete(ctx, mine.Kid); err != nil {
			log.WarnContext(ctx, "a fleet key that lost the race to be the first could not be deleted", slog.String("kid", mine.Kid), slog.String("error", domain.CodeOf(err)))
		}
	default:
		return Key{}, err
	}
	return keys.Active(ctx)
}

// AddKey makes a new key and puts it, pending: the operator registers its
// public half at the issuer before making it active (ActivateKey).
func AddKey(ctx context.Context, keys Keys) (Key, error) {
	k, err := NewKey()
	if err != nil {
		return Key{}, err
	}
	if err := keys.Put(ctx, k); err != nil {
		return Key{}, err
	}
	k.Active = false
	return k, nil
}

// ActivateKey makes the key under kid the one the fleet signs with, the
// key that was active becoming pending, and returns it: CodeKeyNotFound
// when kid is not held, CodeActiveChanged when another writer changed the
// active key between the read and the write.
func ActivateKey(ctx context.Context, keys Keys, kid string) (Key, error) {
	prev := ""
	switch cur, err := keys.Active(ctx); {
	case err == nil:
		prev = cur.Kid
	case !domain.HasCode(err, CodeKeyNotFound):
		return Key{}, err
	}
	if err := keys.SetActive(ctx, kid, prev); err != nil {
		return Key{}, err
	}
	return keys.Get(ctx, kid)
}

// RemoveKey erases the key under kid: the active key is refused
// (CodeActiveChanged), and a kid not held is CodeKeyNotFound.
func RemoveKey(ctx context.Context, keys Keys, kid string) error {
	removed, err := keys.Delete(ctx, kid)
	if err != nil {
		return err
	}
	if !removed {
		return KeyNotFound(kid)
	}
	return nil
}
