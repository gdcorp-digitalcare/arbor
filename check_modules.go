package arbor

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// checkModules is the module registry as the consistency checker reaches
// it (usecase.ModuleChecker): the modules that check the rows they keep
// (module.SessionChecker), by name, in name order.
type checkModules struct{ r *module.Registry }

func (c checkModules) Names() []string {
	var out []string
	for _, name := range c.r.Names() {
		if m, _ := c.r.Get(name); m != nil {
			if _, ok := m.(module.SessionChecker); ok {
				out = append(out, name)
			}
		}
	}
	return out
}

func (c checkModules) CheckRows(ctx context.Context, name string, h domain.CheckHost, q domain.CheckRowsQuery) (domain.CheckRowsPage, error) {
	m, _ := c.r.Get(name)
	k, ok := m.(module.SessionChecker)
	if !ok {
		return domain.CheckRowsPage{}, fmt.Errorf("module %s does not check its rows", name)
	}
	return k.CheckRows(ctx, h, q)
}
