//go:build integration

package scenarios_test

import "testing"

func TestAChildHoldIsAnsweredByItsParentOnPostgres(t *testing.T) { runChildHold(t, postgresShared) }
