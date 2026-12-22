package usecase_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testEnvRefs is the list of variables the fixtures' settings name: the
// node lists them (--env-refs) as the tests' operator would.
func testEnvRefs(t *testing.T) domain.EnvRefPolicy {
	t.Helper()
	p, err := domain.NewEnvRefPolicy("SOME_TOKEN,CARE_GATEWAY_TOKEN,TENANT,ACCOUNT,CLOUDFLARE_GW_API_TOKEN,BILLING_URL", "")
	require.NoError(t, err)
	return p
}
