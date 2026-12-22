//go:build integration

package scenarios_test

import "testing"

func TestAHeldNeedSaysAnsweredOnPostgres(t *testing.T) { runNeedState(t, postgresShared) }
