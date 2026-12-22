//go:build !measure

package load_test

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/store/integtest"
)

// claimObserver is K-56's measure of the claim lock's sections
// (claim_sections_measure_test.go, the measure tag); without the tag it does
// nothing.
type claimObserver struct{}

func observeClaims([]*arbortest.Node) *claimObserver { return nil }

func (*claimObserver) report(*testing.T, load, int) {}

// traceClaimDue does nothing without the measure tag.
func traceClaimDue(int) integtest.PoolOption { return func(*pgxpool.Config) {} }

func (*claimObserver) begin() {}
func (*claimObserver) end()   {}
