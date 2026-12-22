package scenarios_test

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"context"
	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// lostReplyStore is the in-memory kernel store whose next user message
// insert applies and then fails as a call whose reply was lost does (the
// store's own injectors cover the lease, claim and commit calls, not the
// insert): the caller hears unavailable although the message landed.
type lostReplyStore struct {
	*memory.CoordinationStore
	arm atomic.Bool
}

func (s *lostReplyStore) InsertMessage(ctx context.Context, m domain.Message, now time.Time) (int64, bool, error) {
	seq, stored, err := s.CoordinationStore.InsertMessage(ctx, m, now)
	if err == nil && m.Kind == domain.KindUserMsg && s.arm.CompareAndSwap(true, false) {
		return 0, false, domain.Unavailable("store reply lost: InsertMessage applied (injected)", nil)
	}
	return seq, stored, err
}

// The defect the keyed post cures (customer impact): a client's post that
// applied, its reply lost, retried, was applied twice. Through the edge:
// the first post lands and answers 503, the retry under the same key
// answers the first message's id and seq, marked repeated, and no second
// turn runs.
func TestAPostWhoseReplyWasLostIsNotAppliedTwice(t *testing.T) {
	store := &lostReplyStore{CoordinationStore: memory.NewCoordinationStore()}
	n := arbortest.New(t, arbortest.WithResponder(keyedGateModel),
		arbortest.WithConfig(func(c *arbor.Config) {
			c.AudienceScopes = map[domain.Audience][]string{"player": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
		}),
		arbortest.WithArborOptions(
			arbor.WithStores(store, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
			arbor.WithCatalog(catmem.New())))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(keyedGateApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"host": {domain.AdmitAudience("player")}}})
	ana := n.Identity("ana", "player")
	sid := n.OpenAs(ana, app, nil).Session.ID
	desk := n.Roots(sid)["desk"]
	require.NotEmpty(t, desk)

	type answer struct {
		Code      string `json:"code"`
		Retryable bool   `json:"retryable"`
		MessageID string `json:"message_id"`
		Seq       int64  `json:"seq"`
		Repeated  bool   `json:"repeated"`
	}
	post := func(path, key string) (int, answer) {
		t.Helper()
		code, raw := arbortest.HTTP(t, n, http.MethodPost, path, ana.Token, map[string]any{"payload": map[string]any{"text": "hello"}}, "Idempotency-Key", key)
		var a answer
		require.NoError(t, json.Unmarshal(raw, &a), string(raw))
		return code, a
	}
	userMessages := func() (seqs []int64) {
		for _, e := range n.Ledger(sid).Entries {
			if e.Entry == "message" && e.Kind == string(domain.KindUserMsg) && e.ToAgent == desk {
				seqs = append(seqs, e.Seq)
			}
		}
		return seqs
	}
	base := "/v1/apps/" + app + "/sessions/" + sid

	store.arm.Store(true)
	code, lost := post(base+"/roots/desk/messages", "k-lost")
	assert.Equal(t, http.StatusServiceUnavailable, code, "the first attempt's reply was lost: a 5xx envelope")
	assert.True(t, lost.Retryable)
	landed := userMessages()
	require.Len(t, landed, 1, "although the insert applied")
	n.WaitQuiet(sid)

	code, again := post(base+"/roots/desk/messages", "k-lost")
	assert.Equal(t, http.StatusAccepted, code)
	assert.True(t, again.Repeated)
	assert.Equal(t, landed[0], again.Seq, "the first attempt's seq")
	assert.Contains(t, again.MessageID, "key:")
	after := n.WaitQuiet(sid)
	assert.Equal(t, landed, userMessages(), "one message")
	assert.Equal(t, []string{"ok"}, arbortest.Replies(after, desk), "no second turn started: "+arbortest.Dump(after))

	// by the actor's id the same key is the same message; another key,
	// another message and a second turn
	code, byID := post(base+"/agents/"+desk+"/messages", "k-lost")
	assert.Equal(t, http.StatusAccepted, code)
	assert.True(t, byID.Repeated)
	assert.Equal(t, again.MessageID, byID.MessageID)
	code, other := post(base+"/agents/"+desk+"/messages", "k-other")
	assert.Equal(t, http.StatusAccepted, code)
	assert.False(t, other.Repeated)
	n.Kick()
	assert.Len(t, userMessages(), 2)
	rest := n.WaitQuiet(sid)
	assert.Equal(t, []string{"ok", "ok"}, arbortest.Replies(rest, desk))

	// the key is checked: the same key with another body is refused
	code, raw := arbortest.HTTP(t, n, http.MethodPost, base+"/roots/desk/messages", ana.Token, map[string]any{"payload": map[string]any{"text": "bye"}}, "Idempotency-Key", "k-lost")
	assert.Equal(t, http.StatusConflict, code, string(raw))
	assert.Contains(t, string(raw), domain.CodeIdempotencyKey)
	assert.Len(t, userMessages(), 2)
}
