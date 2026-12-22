//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/plantest"
	"github.com/loaapp/arbor/store/postgres"
)

// The young-plan survey's seeder (youngplan_survey_test.go): every row is
// written through the store's own calls, as a node writes it, each body
// distinct. A session is a chat: an exposed root that spawned four children
// in its first turn, and then, every turn, a user message posted to it
// (InsertMessage), a claim of the root and the commit of one step that
// consumes it and replies to the outside, every tenth turn a guardrail fact
// beside; the replies are delivered in bulk (markDelivered), as the pump
// would have. A rich session (the survey's subject) is the same with a
// fifth child, a listener whose subscription (an actor-target binding the
// spawn declares) delivers each of the root's replies to it, consumed by
// it after each turn, and a child whose lifetime ends an hour after the
// seed's time (so a sweep has one actor to close).

// seedTime is when every seed row is written; the probes run at surveyNow.
func seedTime() time.Time { return plantest.SeedTime() }

// surveyNow is the probes' time: two hours past the seed, past the
// expiring child's lifetime and the hour's lease every claim of the seed
// took.
func surveyNow() time.Time { return coordtest.T0().Add(2 * time.Hour) }

// chat is one seeded session.
type chat struct {
	id, root, listener string
	app                string   // "seed" for the subject and the young sessions, one of twenty others for the rest
	children           []string // c1 to c4; c4 expires in a rich session
	rich               bool
	turns              int // the root's turns so far
}

func newChat(id string, rich bool) *chat {
	c := &chat{id: id, root: id + "-root", app: "seed", rich: rich}
	for i := 1; i <= 4; i++ {
		c.children = append(c.children, fmt.Sprintf("%s-c%d", id, i))
	}
	if rich {
		c.listener = id + "-l"
	}
	return c
}

// agents is every agent of the session, the root first.
func (c *chat) agents() []string {
	out := append([]string{c.root}, c.children...)
	if c.listener != "" {
		out = append(out, c.listener)
	}
	return out
}

// filler is distinct text for a body, from its key (plantest.Filler).
func filler(key string) string { return plantest.Filler(key) }

func replyBody(c *chat, n int) []byte { return plantest.ReplyBody(c.id, n) }

// spec is c as plantest's chat, whose seed calls this package's share.
func (c *chat) spec() plantest.Chat {
	return plantest.Chat{ID: c.id, Root: c.root, Listener: c.listener, App: c.app, Children: c.children, Rich: c.rich}
}

type seeder struct {
	pool *pgxpool.Pool
	s    *postgres.CoordinationStore
}

func newSeeder(t *testing.T, pool *pgxpool.Pool) *seeder {
	t.Helper()
	s, err := postgres.NewCoordinationStore(context.Background(), pool)
	require.NoError(t, err)
	return &seeder{pool: pool, s: s}
}

// commit is one claimed step of agent (plantest.CommitTurn).
func (sd *seeder) commit(ctx context.Context, agent string, n int, sends ...domain.Send) error {
	return plantest.CommitTurn(ctx, sd.s, agent, n, sends...)
}

// open creates c and makes its first turn (plantest.OpenChat).
func (sd *seeder) open(ctx context.Context, c *chat) error {
	c.turns = 1
	return plantest.OpenChat(ctx, sd.s, c.spec())
}

// turn is one more turn of c: a user message posted to its root, the
// root's step consuming it and replying (every tenth a fact beside), and a
// rich session's listener consuming the delivery.
func (sd *seeder) turn(ctx context.Context, c *chat) error {
	at := seedTime()
	c.turns++
	n := c.turns
	if _, _, err := sd.s.InsertMessage(ctx, domain.Message{ID: fmt.Sprintf("%s-u%d", c.id, n), SessionID: c.id, ToAgent: c.root, Kind: domain.KindUserMsg,
		Payload: []byte(fmt.Sprintf(`{"text":"question %d of %s: %s"}`, n, c.id, filler(c.id+"/q/"+fmt.Sprint(n)))), DeliverAt: at, CreatedAt: at}, at); err != nil {
		return err
	}
	sends := []domain.Send{{To: domain.ToOutside, Type: "reply", Body: replyBody(c, n)}}
	if n%10 == 0 {
		sends = append(sends, domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: []byte(fmt.Sprintf(`{"n":%d}`, n))}))
	}
	if err := sd.commit(ctx, c.root, n, sends...); err != nil {
		return err
	}
	if c.listener != "" {
		return sd.commit(ctx, c.listener, n)
	}
	return nil
}

// parallel runs f over chats with workers goroutines, in order within a
// worker. The survey's growth runs it with one, so its database is the
// same, page for page, every run (a plan the planner makes for the grown
// database depends on the tables' sizes in pages, which interleaved writers
// change from run to run).
func parallel(chats []*chat, workers int, f func(*chat) error) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(chats))
	work := make(chan *chat)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range work {
				if err := f(c); err != nil {
					errs <- fmt.Errorf("%s: %w", c.id, err)
				}
			}
		}()
	}
	for _, c := range chats {
		work <- c
	}
	close(work)
	wg.Wait()
	close(errs)
	return <-errs
}

// markDelivered marks every reply delivered, as the pump would have, but
// the last reply of each of keep (the rows a stream has yet to be given).
func (sd *seeder) markDelivered(t *testing.T, keep ...*chat) {
	t.Helper()
	var roots []string
	for _, c := range keep {
		roots = append(roots, c.root)
	}
	_, err := sd.pool.Exec(context.Background(), `UPDATE outbox_event o SET pumped_at = o.created_at
		 WHERE o.pumped_at IS NULL AND o.for_whom <> '@none'
		   AND NOT (o.agent_id = ANY ($1) AND o.pos = (SELECT max(x.pos) FROM outbox_event x WHERE x.agent_id = o.agent_id AND x.kind = 'reply'))`, roots)
	require.NoError(t, err)
}

// postDue posts c's root one more user message and leaves it due.
func (sd *seeder) postDue(t *testing.T, c *chat) {
	t.Helper()
	at := seedTime()
	_, _, err := sd.s.InsertMessage(context.Background(), domain.Message{ID: c.id + "-due", SessionID: c.id, ToAgent: c.root, Kind: domain.KindUserMsg,
		Payload: []byte(fmt.Sprintf(`{"text":"waiting %s"}`, filler(c.id+"/due"))), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
}

// grow writes sessions plain chats of rounds turns each and the subject's
// perRound turns a round, round by round (each round a turn of every
// session in turn, so their rows interleave as concurrent sessions' do),
// then marks every reply delivered
// but the subject's last and that of every hundredth session, and posts
// the subject a message left due. midway, if set, runs after round 2.
func (sd *seeder) grow(t *testing.T, sessions, rounds, perRound int, subject *chat, midway func()) []*chat {
	t.Helper()
	ctx := context.Background()
	var chats []*chat
	for i := range sessions {
		c := newChat(fmt.Sprintf("g%04d", i), false)
		c.app = fmt.Sprintf("seed-%02d", i%20)
		chats = append(chats, c)
	}
	all := append([]*chat{subject}, chats...)
	require.NoError(t, parallel(all, 1, func(c *chat) error {
		if err := sd.open(ctx, c); err != nil {
			return err
		}
		if c == subject {
			for range perRound - 1 {
				if err := sd.turn(ctx, c); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	for r := 2; r <= rounds; r++ {
		require.NoError(t, parallel(all, 1, func(c *chat) error {
			n := 1
			if c == subject {
				n = perRound
			}
			for range n {
				if err := sd.turn(ctx, c); err != nil {
					return err
				}
			}
			return nil
		}))
		if r == 2 && midway != nil {
			midway()
		}
	}
	keep := []*chat{subject}
	for i := 0; i < len(chats); i += 100 {
		keep = append(keep, chats[i])
	}
	sd.markDelivered(t, keep...)
	sd.postDue(t, subject)
	return chats
}

// young is the young database: the rich session y0 (three turns, its
// last reply not delivered, a message due) and two plain ones of two
// turns, y1 and y2. Every table is a page or two.
func (sd *seeder) young(t *testing.T) *chat {
	t.Helper()
	ctx := context.Background()
	y0 := newChat("y0", true)
	plain := []*chat{newChat("y1", false), newChat("y2", false)}
	for _, c := range append([]*chat{y0}, plain...) {
		require.NoError(t, sd.open(ctx, c))
		for range map[bool]int{true: 2, false: 1}[c.rich] {
			require.NoError(t, sd.turn(ctx, c))
		}
	}
	sd.markDelivered(t, y0)
	sd.postDue(t, y0)
	return y0
}
