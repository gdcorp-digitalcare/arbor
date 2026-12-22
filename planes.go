package arbor

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	catpg "github.com/loaapp/arbor/catalog/store/postgres"
	catsqlite "github.com/loaapp/arbor/catalog/store/sqlite"
	"github.com/loaapp/arbor/directory"
	dirmem "github.com/loaapp/arbor/directory/store/memory"
	dirpg "github.com/loaapp/arbor/directory/store/postgres"
	dirsqlite "github.com/loaapp/arbor/directory/store/sqlite"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/secrets"
	secmem "github.com/loaapp/arbor/secrets/store/memory"
	secpg "github.com/loaapp/arbor/secrets/store/postgres"
	secsqlite "github.com/loaapp/arbor/secrets/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
)

// The catalog and the directory are planes beside the kernel
// (docs/2026-10-04-design-catalog.md 5b, 5c), each with a store of its own in the
// node's database when there is one: their own tables beside the kernel's,
// migrated here, after the kernel's, at node start, the way a resource
// module's are (memory_module.go). Nothing assumes a catalog or directory
// write shares a transaction with a kernel write.

// CatalogStore is the catalog's store for a coordination store: its tables
// in the same database (SQLite through the kernel store's handle, Postgres
// through its pool); in process for any other store (the in-memory
// profile, a test's wrapper).
func CatalogStore(ctx context.Context, coord domain.CoordinationStore) (catalog.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := catsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "catalog"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := catpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "catalog"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return catmem.New(), nil
}

// DirectoryStore is the directory's store for a coordination store, placed
// as CatalogStore places the catalog's.
func DirectoryStore(ctx context.Context, coord domain.CoordinationStore) (directory.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := dirsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "directory"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := dirpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "directory"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return dirmem.New(), nil
}

// SecretStore is the secret plane's store for a coordination store
// (docs/configuration-model.md §7), placed as CatalogStore places the
// catalog's: secret_record beside the kernel's tables.
func SecretStore(ctx context.Context, coord domain.CoordinationStore) (secrets.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := secsqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "secrets"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := secpg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "secrets"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return secmem.New(), nil
}

// withPlanes fills what stores lacks of the catalog's, the directory's
// and the secret plane's stores (CatalogStore, DirectoryStore,
// SecretStore).
func withPlanes(ctx context.Context, stores Stores) (Stores, error) {
	var err error
	if stores.Catalog == nil {
		if stores.Catalog, err = CatalogStore(ctx, stores.Coord); err != nil {
			return Stores{}, err
		}
	}
	if stores.Directory == nil {
		if stores.Directory, err = DirectoryStore(ctx, stores.Coord); err != nil {
			return Stores{}, err
		}
	}
	if stores.Secrets == nil {
		if stores.Secrets, err = SecretStore(ctx, stores.Coord); err != nil {
			return Stores{}, err
		}
	}
	return stores, nil
}

// artifactsKernel is what the artifacts module reads: the session from the
// kernel, the app's current settings from the catalog (outside a session).
type artifactsKernel struct {
	domain.Sessions
	catalog.Settings
}

// pause waits d on timers (the node's, Deps.Timers) or until ctx is
// done, and says whether to go on: a service's retry after a lost
// connection or a failed store.
func pause(timers runtime.TimerSource, d time.Duration) func(context.Context) bool {
	return func(ctx context.Context) bool {
		select {
		case <-timers.After(d):
			return true
		case <-ctx.Done():
			return false
		}
	}
}

// rootKeyConvention is the root key's reference when --master-key-ref
// names none (docs/configuration-model.md §7; domain.RootKeyConvention, which
// the app references' policy also guards).
const rootKeyConvention = domain.RootKeyConvention

// nodeCipher is what the node seals values at rest with: the composer's
// (WithCipher); else the envelope cipher of the key hierarchy over the
// secret plane's store, under the root key --master-key-ref names (or the
// convention, secret:env/root), resolved by the node's environment or the
// composer's resolver and never by the plane itself; else, with no root
// to be had, the identity cipher and a warning at boot. A root asked for
// by name and not had, or not 32 bytes of base64, is a boot error that
// never carries the value.
func nodeCipher(ctx context.Context, cfg Config, deps Deps, store secrets.Store, clock domain.Clock, logger *slog.Logger) (domain.Cipher, error) {
	if deps.Cipher != nil {
		return deps.Cipher, nil
	}
	ref := strings.TrimSpace(cfg.MasterKeyRef)
	asked := ref != ""
	if !asked {
		ref = rootKeyConvention
	}
	// the node's own read: no settings value reaches it, and --env-refs
	// does not bound it
	lookup := deps.EnvLookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	v, err := secrets.ResolveRootRef(ctx, deps.Secrets, lookup, ref)
	if err != nil || v == "" {
		if asked {
			return nil, domain.Invalid("--master-key-ref "+ref+" does not resolve on this node", domain.FieldDetail("master_key_ref", "unresolved", domain.CodeOf(err)))
		}
		logger.WarnContext(ctx, "secrets are stored in clear: this node has no root key (--master-key-ref, or secret:env/root); the secret plane's records are not encrypted",
			slog.String("warning", "secrets_in_clear"))
		return domain.IdentityCipher{}, nil
	}
	root, err := secrets.ParseRootKey(v)
	if err != nil {
		e := domain.As(err)
		e.Reason = "the root key " + ref + " names is not 32 bytes of base64"
		return nil, e
	}
	return secrets.NewEnvelopeCipher(store, root, clock)
}

// nodeEnvRefs is the list of process variables an app's reference may read:
// --env-refs, else on a --dev node what its .env files filled (the reserved
// names dropped, never refused: it is the loader's, not the operator's
// word). A list that names or covers a reserved variable is a boot error.
func nodeEnvRefs(cfg Config, deps Deps) (domain.EnvRefPolicy, error) {
	list := cfg.EnvRefs
	if strings.TrimSpace(list) == "" && cfg.Dev {
		probe, err := domain.NewEnvRefPolicy("", cfg.MasterKeyRef)
		if err != nil {
			return domain.EnvRefPolicy{}, err
		}
		var names []string
		for _, n := range deps.DevEnvRefs {
			if !probe.Reserved(n) && domain.ValidEnvName(n) {
				names = append(names, n)
			}
		}
		list = strings.Join(names, ",")
	}
	return domain.NewEnvRefPolicy(list, cfg.MasterKeyRef)
}
