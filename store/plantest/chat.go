package plantest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// The young-plan survey's chat (store/postgres, youngplan_seed_test.go), the
// shape a seed's sessions take in both packages: an exposed root that spawns
// four children in its first turn, replies to the outside every turn, and,
// in a rich chat, a fifth child, a listener whose subscription delivers each
// of the root's replies to it; every body distinct, every row written
// through the store's own calls.

// SeedTime is when every seed row is written.
func SeedTime() time.Time { return coordtest.T0() }

// Chat is one seeded session's ids.
type Chat struct {
	ID, Root, Listener string
	App                string   // the session's app
	Children           []string // c1 to c4; c4 expires an hour after the seed in a rich chat
	Rich               bool
}

// NewChat is the chat of session id, app "seed".
func NewChat(id string, rich bool) Chat {
	c := Chat{ID: id, Root: id + "-root", App: "seed", Rich: rich}
	for i := 1; i <= 4; i++ {
		c.Children = append(c.Children, fmt.Sprintf("%s-c%d", id, i))
	}
	if rich {
		c.Listener = id + "-l"
	}
	return c
}

// Agents is every agent of the chat, the root first.
func (c Chat) Agents() []string {
	out := append([]string{c.Root}, c.Children...)
	if c.Listener != "" {
		out = append(out, c.Listener)
	}
	return out
}

// Filler is distinct text for a body, from its key.
func Filler(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:]) + hex.EncodeToString(h[:16])
}

// ReplyBody is the body of the root's reply in turn n of chat id.
func ReplyBody(id string, n int) []byte {
	return []byte(fmt.Sprintf(`{"text":"%s turn %d: %s"}`, id, n, Filler(id+"/reply/"+fmt.Sprint(n))))
}

// Child is the agent row of the chat's child id.
func (c Chat) Child(id string) domain.Agent {
	at := SeedTime()
	life := at.Add(30 * 24 * time.Hour)
	if c.Rich && id == c.Children[3] {
		life = at.Add(time.Hour)
	}
	return domain.Agent{ID: id, SessionID: c.ID, ParentID: c.Root, DefinitionURN: "seed:child:1", Status: domain.AgentInitializing,
		State: []byte(`{}`), MaxLifetimeAt: life, CreatedAt: at}
}

// CommitTurn is one claimed step of agent through s: what is due consumed,
// sends written; its status running when it was initializing. The lease is
// left to lapse (the next claim is the same node's).
func CommitTurn(ctx context.Context, s *postgres.CoordinationStore, agent string, n int, sends ...domain.Send) error {
	at := SeedTime()
	cl, ok, err := s.ClaimAgent(ctx, agent, "n", time.Hour, at)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("claim %s refused", agent)
	}
	st := domain.Step{Recorded: []byte(fmt.Sprintf(`[{"agent":%q,"n":%d,"t":%q}]`, agent, n, Filler(agent+"/step/"+fmt.Sprint(n)))),
		State: []byte(fmt.Sprintf(`{"n":%d}`, n)), Send: sends, Done: true}
	for _, m := range cl.Due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	if cl.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	return s.CommitStep(ctx, domain.StepCommit{AgentID: agent, Epoch: cl.Agent.Epoch, Step: 1, Node: "n", Out: st}, at)
}

// OpenChat creates c through s and makes its first turn: the root spawns
// its children (and a rich chat's listener, with its subscription),
// replies, and each child consumes its boot.
func OpenChat(ctx context.Context, s *postgres.CoordinationStore, c Chat) error {
	at := SeedTime()
	root := domain.Agent{ID: c.Root, SessionID: c.ID, DefinitionURN: "seed:root:1", Status: domain.AgentInitializing, State: []byte(`{}`),
		Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)}, MaxLifetimeAt: at.Add(30 * 24 * time.Hour), CreatedAt: at}
	if err := s.CreateSession(ctx, domain.Session{ID: c.ID, EntryAgent: root.ID, Status: domain.SessionRunning, CreatedAt: at,
		Definition: domain.Definition{App: c.App, Release: "1.0.0", Build: "b1"}}, []domain.Agent{root},
		[]domain.Message{{ID: c.ID + "-boot", SessionID: c.ID, ToAgent: root.ID, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}}, nil); err != nil {
		return err
	}
	boot := func(id string) domain.Message {
		return domain.Message{SessionID: c.ID, ToAgent: id, FromAgent: c.Root, Kind: domain.KindBoot, Payload: []byte(`{}`), DeliverAt: at, CreatedAt: at}
	}
	var sends []domain.Send
	for _, id := range c.Children {
		sends = append(sends, domain.SpawnSend(c.Child(id), boot(id)))
	}
	if c.Listener != "" {
		sub := domain.Binding{ID: c.ID + "-sub", Session: c.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: c.Root},
			Types: []string{"reply"}, Made: domain.MadeByDefinition, StartNow: true}
		sends = append(sends, domain.SpawnSend(c.Child(c.Listener), boot(c.Listener), sub))
	}
	sends = append(sends, domain.Send{To: domain.ToOutside, Type: "reply", Body: ReplyBody(c.ID, 1)})
	if err := CommitTurn(ctx, s, c.Root, 1, sends...); err != nil {
		return err
	}
	for _, id := range c.Agents()[1:] {
		if err := CommitTurn(ctx, s, id, 1); err != nil {
			return err
		}
	}
	return nil
}
