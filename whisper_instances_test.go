package arbor_test

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// whisperInstancesApp: a desk per participant and one table, each of which,
// told anything, whispers to every participant of the session by name.
const whisperInstancesApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk').receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    for (const p of ctx.participants) ctx.emit('whisper', { text: 'desk-whispers-to-' + p.id }, { for: p.id });
  }
}).participants(['player']).instance('participant');

const table = actor('table').receive((ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    for (const p of ctx.participants) ctx.emit('whisper', { text: 'table-whispers-to-' + p.id }, { for: p.id });
  }
}).participants(['player']);

export default bundle({
  app: 'whispers',
  roots: [table, desk],
  session: { roles: { player: { max: 4, principal: true } }, exposed: [table, desk] },
});
`

// The coverage audit's console row (docs/tasks.md; defect pass D3): with an
// instanced root per participant, a whisper one instance addresses to
// another participant did not reach her. That is the rule: a participant
// reads an entry when she reaches the actor that emitted it and its
// audience admits her (usecase outboxPage; domain.ReadFilter), and another
// participant's instance is out of her reach: what it emits, even for her,
// is its participant's business. The same whisper from a root she reaches
// reaches her. What one participant's instance means another to read goes
// through a root they share, or a send to the other's instance
// (desk[<key>], a peer edge).
func TestAWhisperFromAnotherParticipantsInstanceDoesNotReachHer(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(whisperInstancesApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"player": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}}})
	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	sid := n.Open(app, nil).Session.ID
	seats := map[string]string{}
	for name, p := range map[string]arbortest.Caller{"ana": ana, "bo": bo} {
		seat, err := arbortest.CallAs(p.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
		seats[name] = seat.ID
	}
	n.Say(sid, "desk", "psst", ana) // ana's own desk
	n.Say(sid, "table", "hello", ana)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		text := arbortest.Dump(r)
		return strings.Contains(text, "desk-whispers-to-"+seats["bo"]) && strings.Contains(text, "table-whispers-to-"+seats["bo"])
	})

	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "desk-whispers-to-"+seats["ana"], "ana reads her desk's whisper to her")
	assert.NotContains(t, body, "desk-whispers-to-"+seats["bo"], "and not its whisper to bo")

	code, body = arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox", bo.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "table-whispers-to-"+seats["bo"], "bo reads the shared table's whisper to him")
	assert.NotContains(t, body, "desk-whispers-to-", "and nothing of ana's desk, its whisper to him included: he does not reach it")
}
