package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/catalog/catalogtest"
	"github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/tunablestest"
)

func TestContract(t *testing.T) {
	catalogtest.Run(t, func(t *testing.T) catalog.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	catalogtest.RunDown(t, func(*testing.T) (catalog.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

func TestFaults(t *testing.T) {
	catalogtest.RunFaults(t, func(t *testing.T) catalogtest.Faulty { return memory.New() })
}

type clock struct{ now time.Time }

func (c clock) Now() time.Time { return c.now }

func TestTunablesContract(t *testing.T) {
	tunablestest.Run(t, func(t *testing.T, seed map[string]string) domain.Tunables {
		s := memory.New()
		for k, v := range seed {
			require.NoError(t, s.PutTunable(context.Background(), k, domain.TunableValue{Value: v, UpdatedAt: tunablestest.T0()}))
		}
		return catalog.Tunables(s, clock{tunablestest.T0()})
	})
}
