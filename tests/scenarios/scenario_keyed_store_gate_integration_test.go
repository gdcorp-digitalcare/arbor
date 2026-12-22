//go:build integration

package scenarios_test

import "testing"

func TestAKeyedPostRepeatedAfterItsTurnOnPostgres(t *testing.T) { runKeyedStoreGate(t, postgresShared) }
