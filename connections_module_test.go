package arbor_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	connmod "github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/usecase"
)

// connectedApp declares a person's Jira and the app's GitHub.
const connectedApp = `import { agent, bundle } from '@arbor/sdk';
const front = agent('front', { instructions: 'Help.' }).wake('chat');
export default bundle({ app: 'support', roots: [front], session: { exposed: [front] },
  uses: { connections: {
    jira: { provider: 'atlassian', scopes: ['read:jira-work', 'offline_access'] },
    repo: { provider: 'github', scopes: ['repo'], as: 'app' },
  } } });
`

func userRoles() map[string][]domain.Admit {
	return map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}
}

// The node registers the connections module: a bundle may declare
// uses.connections, the operator's publish is refused while a declared
// connection's recipe is a shipped template no admin completed or absent,
// and the environment may refuse the module as any component.
func TestTheNodeTakesADeclaredConnection(t *testing.T) {
	n := arbortest.New(t)
	require.NotNil(t, n.App.Connections)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(connectedApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: userRoles()})
	op := domain.WithIdentity(n.Ctx, domain.ServiceIdentity("operator"))

	_, err := n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.Error(t, err, "the shipped atlassian and github recipes have no client yet")
	assert.Equal(t, domain.CodeInvalidSettings, domain.CodeOf(err))
	fields := map[string]string{}
	for _, d := range domain.As(err).Details {
		fields[d.Field] = d.Code
	}
	assert.Equal(t, "incomplete", fields["connections.jira.provider"])
	assert.Equal(t, "incomplete", fields["connections.repo.provider"])

	for _, name := range []string{"atlassian", "github"} {
		r, err := n.App.Stores.Catalog.GetConnectionRecipe(n.Ctx, name)
		require.NoError(t, err)
		r.ClientID, r.ClientSecret, r.Shipped = "client-"+name, "secret:"+name+"_client", false
		require.NoError(t, n.App.Stores.Catalog.PutConnectionRecipe(n.Ctx, r))
	}
	_, err = n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.NoError(t, err, "complete recipes")

	deleted, err := n.App.Stores.Catalog.DeleteConnectionRecipe(n.Ctx, "github")
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.Error(t, err)
	assert.Contains(t, detailsOf(err), "connections.repo.provider", "a recipe absent blocks")

	off := false
	n.PutSettings(domain.AppSettings{App: app, Roles: userRoles(), Capabilities: map[string]domain.CapabilityPolicy{"arbor:connections": {Allow: &off}}})
	_, err = n.App.PublishRevision.Do(op, usecase.PublishRevisionCmd{App: app, Strict: true})
	require.Error(t, err)
	assert.Contains(t, detailsOf(err), "capability.arbor:connections", "refused as any component")
}

// A person's erase removes their connections' statuses with their scope
// of the secret plane.
func TestAParticipantsEraseRemovesTheirConnectionStatuses(t *testing.T) {
	n := arbortest.New(t)
	ctx := context.Background()
	alice := connmod.ParticipantHolder("support", "okta|alice")
	bob := connmod.ParticipantHolder("support", "okta|bob")
	for _, h := range []connmod.Holder{alice, bob} {
		require.NoError(t, n.App.Connections.Store().PutStatus(ctx, connmod.Status{Holder: h, Name: "jira", UpdatedAt: n.Clock.Now()}))
	}
	op := domain.WithIdentity(n.Ctx, domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminWrite}})
	_, err := n.App.EraseParticipant.Do(op, usecase.EraseParticipantCmd{App: "support", Subject: "okta|alice"})
	require.NoError(t, err)
	got, err := n.App.Connections.Store().ListStatus(ctx, alice)
	require.NoError(t, err)
	assert.Empty(t, got)
	got, err = n.App.Connections.Store().ListStatus(ctx, bob)
	require.NoError(t, err)
	assert.Len(t, got, 1, "bob's stay")
}
