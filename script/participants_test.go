package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// participantsApp answers every turn with what beforeTurn saw: the present
// participants and the batch's kinds, speakers and client-event subtypes.
const participantsApp = `import { agent, bundle } from '@arbor/sdk';

const front = agent('front', { instructions: 'help' })
  .participants(['customer', 'staff'])
  .clientEvents({ subtypes: ['participant_joined', 'participant_left'] })
  .hooks({
    beforeTurn: (ctx) => ctx.answer(JSON.stringify({
      participants: ctx.participants,
      messages: ctx.messages.map((m) => m.kind === 'user_msg'
        ? { kind: m.kind, speaker: m.payload.speaker ?? null }
        : { kind: m.kind, payload: m.payload }),
    })),
  });

export default bundle({
  app: 'duo',
  roots: [front],
  session: { roles: { customer: { max: 1, principal: true }, staff: { max: 2, join: 'invite' } }, exposed: [front] },
});
`

// The hook ctx lists the session's present participants (id, role, name;
// never the subject), a user message carries its speaker, and a
// participant_joined client event reaches beforeTurn as an ordinary
// client_event message (model.md §4 "Participants").
func TestHooksSeeParticipantsAndTheJoinedEvent(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(participantsApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "duo", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	assert.Equal(t, []string{"customer", "staff"}, app.Manifest.AdmittedRoles("front"))

	left := t0.Add(time.Minute)
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "duo", Release: "1.0.0"},
		Status:     domain.SessionRunning,
		Participants: []domain.Participant{
			{ID: "p1", Role: "customer", Subject: "session:s1", Audience: domain.AudienceAnonymous, JoinedAt: t0},
			{ID: "p2", Role: "staff", Subject: "emp-7", Audience: domain.AudienceEmployee, Name: "Sam", JoinedAt: t0},
			{ID: "p3", Role: "staff", Subject: "emp-9", Audience: domain.AudienceEmployee, Name: "Ana", JoinedAt: t0, LeftAt: &left},
		},
	}
	row := domain.Agent{ID: "front-1", SessionID: "s1", DefinitionURN: "duo:front:1", Status: domain.AgentRunning}
	due := []domain.Message{
		msg(1, domain.KindClientEvent, `{"type":"participant_joined","participant":"p2","role":"staff"}`),
		msg(2, domain.KindUserMsg, `{"text":"hello","speaker":{"participant":"p2","role":"staff"}}`),
		msg(3, domain.KindUserMsg, `{"text":"operator here"}`),
	}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: due})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	var reply struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(outboxOf(out)[0].Payload, &reply))
	assert.JSONEq(t, `{
	  "participants": [
	    {"id": "p1", "role": "customer", "present": true},
	    {"id": "p2", "role": "staff", "name": "Sam", "present": true}
	  ],
	  "messages": [
	    {"kind": "client_event", "payload": {"type": "participant_joined", "participant": "p2", "role": "staff"}},
	    {"kind": "user_msg", "speaker": {"participant": "p2", "role": "staff"}},
	    {"kind": "user_msg", "speaker": null}
	  ]
	}`, reply.Text)
	assert.NotContains(t, reply.Text, "emp-7", "subjects never reach the sandbox")
}
