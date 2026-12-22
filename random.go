package arbor

import (
	"github.com/loaapp/arbor/domain"
)

// WithRandom replaces the node's source of randomness (a seeded one in
// tests): what every Go tool draws from through its call's handle
// (domain.ToolCall.Random) and what Math.random draws from in the script
// sandbox. Default: domain.NewRandom, seeded from crypto/rand.
func WithRandom(r domain.Random) Option { return func(d *Deps) { d.Random = r } }

// Random is the node's source of randomness: the one WithRandom injected,
// or the default the node made. A test draws from it rather than making
// a second source beside the one the tools use.
func (a *App) Random() domain.Random { return a.random }
