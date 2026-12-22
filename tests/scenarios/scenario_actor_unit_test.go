package scenarios_test

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// The actor as an operator unit (docs/scenarios/rpg.md "From the operator's
// chair"): a cap per definition, agents.<name>.caps, reaches every actor of
// it. Here the worker's cap is the settings' alone (no operator set it on
// the row): spawned by the boss's hook, the worker takes it from the pinned
// definition and trips it; the boss, another definition, has none.
func scnCapsByDefinition(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(capsApp)}})
	workerCap := domain.Cap{Counter: "units", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 2, Action: domain.CapRefuse}}}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		Actors: map[string]domain.ActorTuning{"worker": {Caps: []domain.Cap{workerCap}}}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	boss := n.Say(sid, "boss", "spawn", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, boss)) == 1 })
	worker := childOf(t, r, boss)
	assert.Equal(t, []domain.Cap{workerCap}, arbortest.AgentOf(t, r, worker).Caps, "the worker's definition's cap, from the pinned definition")
	assert.Empty(t, arbortest.AgentOf(t, r, boss).Caps, "the boss is another definition")

	n.Say(sid, "boss", "work 3", ops)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(heard(r, boss, "refused")) == 1 })
	assert.Equal(t, int64(2), arbortest.AgentOf(t, r, worker).Meter["units"], "two calls ran, the third was refused: %s", arbortest.Dump(r))
	assert.Contains(t, heard(r, boss, "refused")[0], domain.CodeCapRefused)
	require.Len(t, heard(r, boss, domain.TypeCapReached), 1, "the crossing is a cap_reached the parent hears")
}

// actorUnitApp is a lead agent that spawns one scout agent.
const actorUnitApp = `import { agent, bundle } from '@arbor/sdk';

const scout = agent('scout', { instructions: 'You scout one road and report.' });
const lead = agent('lead', { instructions: 'You lead the scouts.' })
  .wake('chat')
  .subagents({ template: scout, when: 'one road to scout' });

export default bundle({ app: 'roads', roots: [lead], session: { exposed: [lead] } });
`

// A model override per actor (agents.<name>.model) and a cap per actor
// (agents.<name>.caps) reach a root of that definition and a child the
// agent loop spawns: the lead asks its own model, the scout asks its own,
// and the scout's cap on model calls trips on its first call.
func scnModelAndCapsByDefinitionReachAChild(t *testing.T, boot booter) {
	var (
		mu     sync.Mutex
		models = map[string][]string{} // by who asked: lead | scout
	)
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		who := "lead"
		if strings.HasPrefix(req.Instructions, "You scout") {
			who = "scout"
		}
		mu.Lock()
		models[who] = append(models[who], req.Model)
		mu.Unlock()
		if who == "scout" {
			return scripted.Text("the north road is clear")
		}
		if scnCalls(req, "spawn") == 0 {
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]string{"template": "scout", "name": "north", "task": "scout the north road"}})
		}
		return scripted.Text("sent a scout")
	}))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorUnitApp)}})
	scoutCap := domain.Cap{Counter: domain.CounterModelCalls, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapNotify}}}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)}},
		Actors: map[string]domain.ActorTuning{
			"lead":  {Model: &domain.ModelConfig{Model: "lead-model"}},
			"scout": {Model: &domain.ModelConfig{Model: "scout-model"}, Caps: []domain.Cap{scoutCap}},
		}})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	lead := n.Say(sid, "lead", "scout the north road", ops)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		kids := childrenOf(r, lead)
		return len(kids) == 1 && capReached(r, kids[0]) != nil
	})
	scout := childrenOf(r, lead)[0]
	assert.Equal(t, []domain.Cap{scoutCap}, arbortest.AgentOf(t, r, scout).Caps, "the scout's definition's cap, from the pinned definition: %s", arbortest.Dump(r))
	assert.Empty(t, arbortest.AgentOf(t, r, lead).Caps)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, models["lead"])
	require.NotEmpty(t, models["scout"])
	for _, m := range models["lead"] {
		assert.Equal(t, "lead-model", m, "the root runs on its definition's model")
	}
	for _, m := range models["scout"] {
		assert.Equal(t, "scout-model", m, "the spawned child runs on its definition's model")
	}
	var notice struct {
		Counter string `json:"counter"`
		Action  string `json:"action"`
	}
	require.NoError(t, json.Unmarshal(capReached(r, scout), &notice))
	assert.Equal(t, domain.CounterModelCalls, notice.Counter)
	assert.Equal(t, string(domain.CapNotify), notice.Action)
}

// capReached is the payload of the first cap_reached event agent wrote, nil
// when none.
func capReached(r usecase.ReadLedgerResult, agent string) json.RawMessage {
	for _, e := range r.Entries {
		if e.Entry == "event" && e.Kind == domain.TypeCapReached && e.FromAgent == agent {
			return e.Payload
		}
	}
	return nil
}
