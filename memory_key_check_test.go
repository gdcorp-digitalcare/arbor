package arbor_test

import (
	"encoding/json"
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

// Seed 13's whisper keeps what the table must not know: it writes the
// declared secrets note, and a working-memory note under a key that names a
// secret, in prose that mentions one. Neither is refused (the check reads
// what is remembered, never its key: found live on seed 13, 2026-11-05,
// where secret_plan and secret_mill were refused), and the table of the
// campaign's next evening sees the secrets note.
func TestSeedCampaignWhisperKeepsASecretForTheNextEvening(t *testing.T) {
	const secret = "The secret is that Ann plans to steal the temple bell."
	isWhisper := func(req model.Request) bool {
		return strings.HasPrefix(req.Instructions, "You are the game master, in a private line")
	}
	isTable := func(req model.Request) bool {
		return strings.HasPrefix(req.Instructions, "You are the game master of a long-running campaign")
	}
	n := arbortest.New(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		switch {
		case isWhisper(req) && !scripted.CalledSinceUser(req, "remember"):
			return scripted.Calls(
				scripted.Call{Name: "remember", Args: map[string]string{"key": "secrets", "text": secret}},
				scripted.Call{Name: "remember", Args: map[string]string{"key": "secret_plan", "text": "steal the bell at midnight"}},
			)
		case isWhisper(req):
			return scripted.Text("Your secret is safe with me.")
		case isTable(req):
			return scripted.Text("The torchlight flickers.")
		}
		return scripted.Text("ok")
	}))
	app := n.PublishDir("examples/seed/13-campaign")
	n.PutSettingsFile("examples/seed/13-campaign/settings.yaml")

	first := n.Open(app, map[string]any{"campaign": "ashfall"})
	sid := first.Session.ID
	ann := n.Identity("player-ann", domain.AudienceCustomer)
	_, err := arbortest.CallAs(ann.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: "Ann"})
	require.NoError(t, err)
	n.Say(sid, "whisper", "Tonight I will steal the bell.", ann)
	led := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, rep := range r.Agents {
			if len(arbortest.Replies(r, rep.ID)) > 0 {
				return true
			}
		}
		return false
	})
	var outputs []string // the remember calls' results, as the whisper read them next
	for _, req := range n.Model.Requests() {
		if !isWhisper(req) || !scripted.CalledSinceUser(req, "remember") {
			continue
		}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult {
				outputs = append(outputs, it.OutputText())
			}
		}
	}
	require.Len(t, outputs, 2, arbortest.Dump(led))
	for _, out := range outputs {
		assert.Contains(t, out, `"remembered":true`, "neither the key nor prose naming a secret is refused")
	}

	second := n.Open(app, map[string]any{"campaign": "ashfall"})
	n.Say(second.Session.ID, "table", "[dm Bo] A stranger enters the inn.", arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(second.Session.ID, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, second.Roots["table"])) > 0
	})
	seen := false
	for _, req := range n.Model.Requests() {
		if !isTable(req) || !strings.Contains(scripted.LastUserText(req), "A stranger enters") {
			continue
		}
		b, err := json.Marshal(req)
		require.NoError(t, err)
		seen = seen || strings.Contains(string(b), "Ann plans to steal the temple bell")
	}
	assert.True(t, seen, "the next evening's table sees the secrets note")
}
