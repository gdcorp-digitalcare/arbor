package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runAdminIn(t *testing.T, url string, stdin string, args ...string) (string, error) {
	admin := newAdminCmd(&cliConfig{Server: url, Token: "tok"})
	admin.SetArgs(args)
	var out bytes.Buffer
	admin.SetOut(&out)
	admin.SetErr(io.Discard)
	admin.SetIn(strings.NewReader(stdin))
	err := admin.ExecuteContext(context.Background())
	return out.String(), err
}

// `arbor admin secret set` sends the value in the body, read from stdin,
// a file or an environment variable, never from the command line; the
// route's answer (a record without its value) is printed.
func TestSecretSetReadsTheValueOffTheCommandLine(t *testing.T) {
	srv, calls := providerServer(t, `{}`)
	_, err := runAdminIn(t, srv.URL, "tok-from-stdin\n", "secret", "set", "app/support/jira_token")
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "v")
	require.NoError(t, os.WriteFile(file, []byte("tok-from-file\n"), 0o600))
	_, err = runAdminIn(t, srv.URL, "", "secret", "set", "env/jira_token", "--from-file", file)
	require.NoError(t, err)
	t.Setenv("ARBOR_TEST_SECRET_VALUE", "tok-from-env")
	_, err = runAdminIn(t, srv.URL, "", "secret", "rotate", "app/support/partition/acme/hook", "--from-env", "ARBOR_TEST_SECRET_VALUE")
	require.NoError(t, err)
	require.Len(t, *calls, 3)
	assert.Equal(t, providerCall{Method: "PUT", Path: "/v1/admin/secrets/app/support/jira_token", Body: map[string]any{"value": "tok-from-stdin"}}, (*calls)[0],
		"one trailing newline is not the value's")
	assert.Equal(t, providerCall{Method: "PUT", Path: "/v1/admin/secrets/env/jira_token", Body: map[string]any{"value": "tok-from-file"}}, (*calls)[1])
	assert.Equal(t, providerCall{Method: "POST", Path: "/v1/admin/secrets/app/support/partition/acme/hook/rotate", Body: map[string]any{"value": "tok-from-env"}}, (*calls)[2])

	_, err = runAdminIn(t, srv.URL, "", "secret", "set", "env/x", "--from-env", "ARBOR_TEST_NOT_SET_ANYWHERE")
	assert.Error(t, err, "an unset variable is no value")
	_, err = runAdminIn(t, srv.URL, "", "secret", "set", "env/x")
	assert.Error(t, err, "an empty stdin is no value")
	_, err = runAdminIn(t, srv.URL, "v", "secret", "set", "x")
	assert.Error(t, err, "a path is a scope then a name")
	require.Len(t, *calls, 3, "nothing sent for a refused value")
}

func TestSecretListAndRm(t *testing.T) {
	srv, calls := providerServer(t, `{"secrets":[]}`)
	_, err := runAdminIn(t, srv.URL, "", "secret", "list")
	require.NoError(t, err)
	_, err = runAdminIn(t, srv.URL, "", "secret", "list", "--scope", "app/support", "--under")
	require.NoError(t, err)
	out, err := runAdminIn(t, srv.URL, "", "secret", "rm", "app/support/jira_token", "--yes", "--json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"scope":"app/support","name":"jira_token","deleted":true}`, out)
	require.Len(t, *calls, 3)
	assert.Equal(t, "/v1/admin/secrets", (*calls)[0].Path)
	assert.Equal(t, providerCall{Method: "DELETE", Path: "/v1/admin/secrets/app/support/jira_token"}, (*calls)[2])
}
