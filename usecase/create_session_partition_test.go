package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Partitions at session creation (model.md §2 "The hierarchy"): the bundle
// names the input, and the session declaration says where the value
// comes from (session.partition.from, docs/2026-11-06-design-exposure.md D3).

// campaignManifestWith is the campaign app with its partition under mode
// ("" the default), its value taken from from ("" the input).
func campaignManifestWith(mode, from string) string {
	p := map[string]any{"by": "campaign"}
	if mode != "" {
		p["mode"] = mode
	}
	if from != "" {
		p["from"] = from
	}
	decl, err := json.Marshal(map[string]any{"partition": p, "exposed": []string{"table"}})
	if err != nil {
		panic(err)
	}
	return `{"app": "rpg", "roots": ["table"], "session": ` + string(decl) + `,
  "inputs": {"campaign": "string", "mood": "string"},
  "agents": {"table": {"modules": {}}}}`
}

func campaignSettings() domain.AppSettings {
	return domain.AppSettings{App: "rpg",
		Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceEmployee), domain.AdmitAudience(domain.AudienceService)}}}
}

func newCampaignEnv(t *testing.T, from string) *env {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, campaignManifestWith("", from))
	_, err := e.putSettings.Do(as(service), envDoc(campaignSettings()))
	require.NoError(t, err)
	e.revise(t, "rpg")
	return e
}

func inputsOf(t *testing.T, s domain.Session) map[string]any {
	t.Helper()
	var p struct {
		Inputs map[string]any `json:"inputs"`
	}
	require.NoError(t, json.Unmarshal(s.Params, &p))
	return p.Inputs
}

func TestCreateSession_PartitionFromInput(t *testing.T) {
	e := newCampaignEnv(t, "")
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	assert.Equal(t, "ashfall", res.Session.Partition)
	stored, err := e.coord.GetSession(context.Background(), res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "ashfall", stored.Partition, "pinned on the row")
	assert.Equal(t, "ashfall", inputsOf(t, stored)["campaign"], "the agents read the same value")

	res, err = e.create.Do(as(service), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "redmoor"}`)})
	require.NoError(t, err, "a service may choose it")
	assert.Equal(t, "redmoor", res.Session.Partition)

	// an untrusted caller never chooses a partition
	player := domain.Identity{Subject: "pat", Audience: "player"}
	for _, id := range []domain.Identity{domain.Anonymous(), player} {
		_, err = e.create.Do(as(id), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
		assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "%s: %v", id.Audience, err)
	}
	// the partition input is required, and well formed
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"mood": "grim"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	_, err = e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "two words"}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	found, err := usecase.FindSessions{Coord: e.coord}.Do(as(employee), domain.SessionFilter{App: "rpg", Partition: "ashfall"})
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "ashfall", found[0].Partition)
}

func TestCreateSession_PartitionFromIdentity(t *testing.T) {
	e := newCampaignEnv(t, "identity.attr:campaign")
	pat := domain.Identity{Subject: "pat", Audience: "player", Attributes: map[string][]string{"campaign": {"redmoor"}}}
	res, err := e.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err, "anyone the role map admits; the input is overwritten")
	assert.Equal(t, "redmoor", res.Session.Partition)
	assert.Equal(t, "redmoor", inputsOf(t, res.Session)["campaign"])

	_, err = e.create.Do(as(domain.Anonymous()), usecase.CreateSessionCmd{App: "rpg"})
	assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "anonymous has no attribute: %v", err)

	e2 := newCampaignEnv(t, "identity.subject")
	res, err = e2.create.Do(as(pat), usecase.CreateSessionCmd{App: "rpg"})
	require.NoError(t, err)
	assert.Equal(t, "pat", res.Session.Partition)
}

func TestCreateSession_NoPartitionDeclared(t *testing.T) {
	e := newEnv(t)
	res := e.createCare(t, customer)
	assert.Equal(t, "", res.Session.Partition)
}

func TestForkSession_KeepsThePartition(t *testing.T) {
	e := newCampaignEnv(t, "")
	res, err := e.create.Do(as(employee), usecase.CreateSessionCmd{App: "rpg", Params: json.RawMessage(`{"campaign": "ashfall"}`)})
	require.NoError(t, err)
	ledger, err := e.coord.LedgerSince(context.Background(), res.Session.ID, 0, 0)
	require.NoError(t, err)
	require.NotEmpty(t, ledger)
	var created int64 // the end of the session's creation
	for _, e := range ledger {
		if e.ForkPoint && created == 0 {
			created = e.Pos
		}
	}
	require.NotZero(t, created)
	fork := usecase.ForkSession{Coord: e.coord, Clock: e.clock, IDs: e.ids, Dev: true}
	out, err := call(as(employee), fork.Coord, res.Session.ID, "", fork.Do, usecase.ForkSessionCmd{At: created})
	require.NoError(t, err)
	assert.Equal(t, "ashfall", out.Session.Partition)
}
