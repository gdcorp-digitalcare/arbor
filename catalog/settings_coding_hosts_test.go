package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

// Where a workspace lives is the environment's: no session's setting, no actor's
// override and no bundle can choose a backend or the size of a host.
func TestWhereAWorkspaceLivesIsOnlyTheEnvironmentsToSay(t *testing.T) {
	w := shipped()
	keys := []string{"coding.workspace.provisioner", "coding.workspace.host.cpus", "coding.workspace.host.memory_mib", "coding.workspace.host.pids"}
	for _, key := range keys {
		pol, ok := w.KeyPolicy(key)
		require.True(t, ok, key)
		assert.Equal(t, domain.Scopes{domain.LevelEnv}, pol.Scopes, "%s is the environment's alone", key)
		assert.True(t, pol.Live, "%s is read when a workspace opens, live", key)
		assert.False(t, pol.Secret, key)
	}
	for _, key := range keys {
		err := w.CheckSession(domain.SessionSettings{key: json.RawMessage(`"docker"`)})
		require.Error(t, err, "a session's open names %s", key)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		var scoped bool
		for _, d := range domain.As(err).Details {
			scoped = scoped || (d.Field == "settings."+key && d.Code == "scope")
		}
		assert.True(t, scoped, "%s is refused for its scope: %+v", key, domain.As(err).Details)
	}

	// an actor's override of the key is refused where it is written and is no part of what a workspace reads
	doc := domain.AppSettings{}.WithSection(codingmod.Name, json.RawMessage(`{"workspace":{"provisioner":"local"}}`))
	doc.Actors = map[string]domain.ActorTuning{"fixer": {Sections: map[string]json.RawMessage{codingmod.Name: json.RawMessage(`{"workspace":{"provisioner":"docker","host":{"cpus":64}}}`)}}}
	var refused []string
	for _, d := range w.SectionDetails(doc) {
		refused = append(refused, d.Field)
	}
	assert.Contains(t, refused, "actor.fixer.coding.workspace.provisioner")
	assert.Contains(t, refused, "actor.fixer.coding.workspace.host.cpus")
	cfg, err := codingmod.ConfigOf(&doc, "fixer")
	require.NoError(t, err)
	require.NotNil(t, cfg.Workspace)
	assert.Equal(t, "local", cfg.Workspace.Provisioner, "the actor's override is not read")
	assert.Nil(t, cfg.Workspace.Host)
}
