package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// `arbor revision get <r12|12> --app <app>` GETs the revision view.
func TestRevisionGetRequest(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"revision":{"number":12}}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, Token: "tok"}

	for _, arg := range []string{"12", "r12"} {
		revision := newRevisionCmd(cfg)
		revision.SetArgs([]string{"get", arg, "--app", "care"})
		require.NoError(t, revision.ExecuteContext(context.Background()))
	}
	assert.Equal(t, []string{"/v1/admin/apps/care/revisions/12", "/v1/admin/apps/care/revisions/12"}, paths)

	revision := newRevisionCmd(cfg)
	revision.SetArgs([]string{"get", "x", "--app", "care"})
	revision.SetOut(io.Discard)
	revision.SetErr(io.Discard)
	err := revision.ExecuteContext(context.Background())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Len(t, paths, 2, "nothing sent")
}
