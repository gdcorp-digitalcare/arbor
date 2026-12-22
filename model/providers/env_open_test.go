package providers_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/secrets"
)

// listedEnv is the node's environment link with the operator's list set to
// names, reading the test process's variables (t.Setenv).
func listedEnv(t *testing.T, names ...string) secrets.Env {
	t.Helper()
	list := ""
	for i, n := range names {
		if i > 0 {
			list += ","
		}
		list += n
	}
	pol, err := domain.NewEnvRefPolicy(list, "")
	require.NoError(t, err)
	return secrets.Env{Policy: pol, Lookup: os.LookupEnv}
}
