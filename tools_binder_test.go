package arbor

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tools/mcp"
)

type binderSessions map[string]domain.Session

func (b binderSessions) GetSession(_ context.Context, id string) (domain.Session, error) {
	s, ok := b[id]
	if !ok {
		return domain.Session{}, domain.NotFound("session", id)
	}
	return s, nil
}

type binderRecipes []domain.ConnectionRecipe

func (b binderRecipes) ListConnectionRecipes(context.Context) ([]domain.ConnectionRecipe, error) {
	return b, nil
}

// A tools file's server is bound by its entry's connection, or by the
// app's declared connection whose recipe is an mcp recipe of its URL; a
// connection the app does not declare is an error (the server is not
// offered), and a server no connection names is shared.
func TestTheMCPBinder(t *testing.T) {
	manifest, err := json.Marshal(domain.Manifest{App: "support", Roots: []string{"front"}, Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}},
		Agents: map[string]domain.AgentDef{"front": {}}, Uses: map[string]json.RawMessage{
			domain.ConnectionsModule: json.RawMessage(`{"work":{"provider":"workmcp"},"jira":{"provider":"atlassian"}}`)}})
	require.NoError(t, err)
	s := domain.Session{ID: "s1", App: "support", Partition: "acme", Participants: []domain.Participant{{ID: "p1", Subject: "cust-alice"}}}
	s.Manifest = manifest
	b := mcpBinder{sessions: binderSessions{"s1": s}, recipes: binderRecipes{{Name: "workmcp", Kind: domain.RecipeMCP, URL: "https://mcp.example/v1/mcp/"}}}
	agent := domain.Agent{ID: "w1", SessionID: "s1", Principal: domain.ParticipantPrincipal("p1")}
	ctx := context.Background()

	got, ok, err := b.Bind(ctx, agent, mcp.Server{Name: "work", URL: "https://mcp.example/v1/mcp"})
	require.NoError(t, err)
	require.True(t, ok, "bound by the recipe's URL")
	assert.Equal(t, "work", got.Name)
	assert.Equal(t, domain.CallerOfRecord{App: "support", Partition: "acme", Session: "s1", Agent: "w1", Principal: domain.ParticipantPrincipal("p1"), Subject: "cust-alice"}, got.Who)

	got, ok, err = b.Bind(ctx, agent, mcp.Server{Name: "j", URL: "https://other.example/mcp", Connection: "jira"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "jira", got.Name, "by the entry's connection")

	_, _, err = b.Bind(ctx, agent, mcp.Server{Name: "x", URL: "https://other.example/mcp", Connection: "github"})
	assert.True(t, domain.HasCode(err, "not_found.connection"), "%v", err)

	_, ok, err = b.Bind(ctx, agent, mcp.Server{Name: "docs", URL: "https://docs.example/mcp"})
	require.NoError(t, err)
	assert.False(t, ok, "no connection names it: shared")
}
