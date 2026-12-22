package arbor

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/price"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/usecase"
)

// wireProviders builds the providers' use cases (docs/2026-10-08-design-providers.md):
// on the catalog, listing a provider's models through the node's model APIs
// (the engine's registry, else the one WithProviders gave, else the built-in three), and
// showing each model's price from the sheets (the live one, then the
// built-in rates) beside the price typed on it.
func (a *App) wireProviders(store catalog.Providers, clock domain.Clock, apis func() []string, engine *Engine, deps Deps) {
	builtIn := price.BuiltIn()
	var live *price.Live
	registry := deps.Providers
	if engine != nil {
		live = engine.Prices
		if engine.Models != nil {
			registry = engine.Models
		}
	}
	if registry == nil {
		registry = providers.Default()
	}
	sheet := func(ctx context.Context, api, model string) (domain.ModelPrice, bool) {
		req := price.Request{Provider: api, Model: model}
		if live != nil {
			if p, ok := live.PerMillion(ctx, req); ok {
				return p, true
			}
		}
		return builtIn.PerMillion(req)
	}
	a.ListProviders = usecase.ListProviders{Store: store, SheetPrice: sheet}
	a.GetProvider = usecase.GetProvider{Store: store, SheetPrice: sheet}
	a.ListProviderModels = usecase.ListProviderModels{Store: store, SheetPrice: sheet}
	a.PutProvider = usecase.PutProvider{Store: store, Clock: clock, APIs: apis, SheetPrice: sheet, EnvRefs: a.EnvRefs}
	a.DeleteProvider = usecase.DeleteProvider{Store: store}
	a.RefreshProvider = usecase.RefreshProvider{Store: store, Clock: clock, List: registry.ListModels, SheetPrice: sheet}
	if engine != nil && engine.ProviderPrices != nil {
		// a put or a refresh on this node prices with it at once
		pp := engine.ProviderPrices
		a.PutProvider.OnPut = func(ctx context.Context) { _ = pp.Refresh(ctx) }
		a.RefreshProvider.OnPut = a.PutProvider.OnPut
	}
}
