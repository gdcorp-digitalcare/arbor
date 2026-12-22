package catalog

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// CodeOf is the catalog as the handler runtime sees it: code by build
// digest (domain.CodeSource), and nothing else.
func CodeOf(b Builds) domain.CodeSource { return code{b} }

type code struct{ b Builds }

func (c code) Code(ctx context.Context, app, digest string) (domain.Code, error) {
	b, err := c.b.GetBuild(ctx, app, digest)
	if err != nil {
		return domain.Code{}, err
	}
	return b.Code(), nil
}

// Tunables is the fleet's tunables kept in the catalog, as domain.Tunables:
// writable, durable.
func Tunables(c Config, clock domain.Clock) domain.Tunables { return tunables{c: c, clock: clock} }

type tunables struct {
	c     Config
	clock domain.Clock
}

func (t tunables) Writable() bool { return true }

func (t tunables) Get(ctx context.Context, key string) (domain.TunableValue, bool, error) {
	all, err := t.c.ListTunables(ctx)
	if err != nil {
		return domain.TunableValue{}, false, err
	}
	v, ok := all[key]
	return v, ok, nil
}

func (t tunables) All(ctx context.Context) (map[string]domain.TunableValue, error) {
	return t.c.ListTunables(ctx)
}

func (t tunables) Set(ctx context.Context, key string, v domain.TunableValue) error {
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = t.clock.Now()
	}
	return t.c.PutTunable(ctx, key, v)
}

func (t tunables) Unset(ctx context.Context, key string) error { return t.c.DeleteTunable(ctx, key) }
