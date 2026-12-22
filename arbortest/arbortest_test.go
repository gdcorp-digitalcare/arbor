package arbortest_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The harness boots a real node on the memory stores with the scripted
// model: an app built from its sources answers a caller through the real
// engine, and the ledger shows it.
func TestHarnessRunsAnAppEndToEnd(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		return scripted.Text("the shop opens at nine")
	}))
	// Seed 03 is the first agent (01 and 02 are plain actors): one chat root.
	app := n.PublishDir("../examples/seed/03-labels")
	assert.Equal(t, "seed-labels", app)
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")

	cust := n.Identity("cust-1", domain.AudienceCustomer)
	assert.True(t, cust.HasScope(domain.ScopeSessionsWrite), "the scope table's row for the audience")
	ses := n.OpenAs(cust, app, nil)
	front := n.Say(ses.Session.ID, "front", "when do you open?", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) > 0 })
	assert.Equal(t, []string{"the shop opens at nine"}, arbortest.Replies(r, front))
	require.NotEmpty(t, n.Model.Requests(), "the scripted model was asked")
	assert.Contains(t, arbortest.Dump(r), "reply")
}

// Over HTTP: the node's whole listener with a minted bearer token.
func TestHarnessServesHTTPWithMintedTokens(t *testing.T) {
	n := arbortest.New(t)
	ana := n.Identity("ana", "player")
	get := func(path, token string) (int, string) {
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodGet, n.URL()+path, nil)
		require.NoError(t, err)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	code, body := get("/v1/me", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"ana"`, "the minted token signs ana in")
	code, body = get("/v1/capabilities", "")
	require.Equal(t, http.StatusOK, code, body)
	assert.True(t, json.Valid([]byte(body)))
	ops := n.Identity("ops", domain.AudienceEmployee)
	code, _ = get("/v1/sessions", ops.Token)
	assert.Equal(t, http.StatusOK, code, "an employee is an operator by the default scope table")
	code, _ = get("/v1/sessions", ana.Token)
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = get("/v1/sessions?mine=true", ana.Token)
	assert.Equal(t, http.StatusOK, code, "but anyone signed in lists their own")
}

// An app given as a file tree (a go:embed, an fs.FS) publishes the same way.
func TestHarnessPublishesAFileTree(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(os.DirFS("../examples/seed/01-echo"))
	assert.Equal(t, "seed-echo", app)
	assert.True(t, strings.HasPrefix(n.OpenAs(n.Identity("ops", domain.AudienceEmployee), app, nil).Session.ID, "seed-echo.00000000-0000-4000-8000-"), "deterministic ids, UUID-shaped, placed by app")
}

// A responder asks what was said of the whole request: a report that landed
// after the question does not hide it.
func TestAnyUserTextContainsReadsEveryUserMessage(t *testing.T) {
	req := model.Request{Items: []domain.Item{
		domain.UserText("join reporter"),
		domain.FunctionCall("c1", "spawn", `{}`),
		domain.UserText("[report from a1] done"),
		domain.AssistantText("join elsewhere"),
		domain.SystemText("Your children: join"),
	}}
	assert.True(t, arbortest.AnyUserTextContains(req, "join reporter"), "an older user message")
	assert.True(t, arbortest.AnyUserTextContains(req, "report from"), "the newest")
	assert.False(t, arbortest.AnyUserTextContains(req, "elsewhere"), "an assistant message is not asked")
	assert.False(t, arbortest.AnyUserTextContains(req, "Your children"), "nor a system one")
}
