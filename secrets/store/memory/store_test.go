package memory_test

import (
	"testing"

	"github.com/loaapp/arbor/secrets"
	"github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/secrets/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) secrets.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (secrets.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

func TestFaults(t *testing.T) {
	storetest.RunFaults(t, func(*testing.T) storetest.Faulty { return memory.New() })
}
