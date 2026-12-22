package coordtest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// ledgerPageScenarios: a ledger read in pages is the one read (docs/tasks.md
// K-81). A page costs its limit on every store (each reads of its four
// sources, messages, outbox rows, events and steps, only their first limit
// past the head), and the cut must not show: the pages' rows, joined, are
// the rows of one read with no limit, with none missing, none twice and in
// the same order.
var ledgerPageScenarios = map[string]func(*testing.T, LedgerStore){
	"LedgerPagesJoinToTheWholeRead":          testLedgerPagesJoinToTheWholeRead,
	"LedgerPagesOfEveryWidthAreTheWholeRead": testLedgerPagesOfEveryWidthAreTheWholeRead,
}

// LedgerPageWidths is the session widths (actors in the session) the
// width scenario reads in pages: each side of the width at which SQLite's
// page once switched from a seek per actor to the whole read (8, deleted
// with K-82's session columns, docs/bugs.md), kept as a session of a few
// actors and two of several.
func LedgerPageWidths() []int { return []int{2, 8, 9} }

// testLedgerPagesOfEveryWidthAreTheWholeRead: a session of each width of
// LedgerPageWidths, every actor with a step, a consumed message and an
// outbox row, reads in pages as it reads whole, from every position.
func testLedgerPagesOfEveryWidthAreTheWholeRead(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	for i, width := range LedgerPageWidths() {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			sid := fmt.Sprintf("%s-width-%d", s1ID, i)
			f := createForest(t, s, sid)
			one := bootAgent(t, s, f.one, T0())
			actors := []domain.Agent{one, bootAgent(t, s, f.two, T0())}
			for len(actors) < width {
				actors = append(actors, bootAgent(t, s, spawnChild(t, s, f, one, T0()), T0()))
			}
			for _, a := range actors {
				_, _, err := s.InsertMessage(ctx, userMsg(f, a, "wide", T0()), T0())
				require.NoError(t, err)
			}
			for _, a := range actors {
				c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
					Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
						Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: a.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{}`)})}}}, T0()))
				require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
			}
			whole, err := s.LedgerSince(ctx, sid, 0, 0)
			require.NoError(t, err)
			encode := func(rows []domain.LedgerEntry) []string {
				out := make([]string, len(rows))
				for i, r := range rows {
					b, err := json.Marshal(r)
					require.NoError(t, err)
					out[i] = string(b)
				}
				return out
			}
			want := encode(whole)
			for _, limit := range []int{7, 50} {
				got, err := s.LedgerSince(ctx, sid, 0, limit)
				require.NoError(t, err)
				require.Equal(t, want[:min(limit, len(want))], encode(got), "limit %d from the start", limit)
				// from every third position: each kind of row at a page's edge,
				// at a cost the contract suite can carry on every store
				for i := 0; i < len(whole); i += 3 {
					end := min(i+1+limit, len(whole))
					got, err := s.LedgerSince(ctx, sid, whole[i].Pos, limit)
					require.NoError(t, err)
					require.Equal(t, want[i+1:end], encode(got), "limit %d after %d", limit, whole[i].Pos)
				}
			}
		})
	}
}

// testLedgerPagesJoinToTheWholeRead seeds a session whose four sources
// interleave: three actors (two roots and a child), rounds of messages some
// of which a later round consumes (so a message's own row and the row that
// consumed it fall on either side of a page's edge), outbox rows of more than
// one actor, events and steps. Positions are the store's one sequence, so no
// two rows of a session share one (testLedgerPositionsAreUnique...; the
// SQLite ledger_pos row, Postgres's sequence, the memory store's counter).
// Read in pages of 1, 7 and 1000 from the start, and in pages of 7 and 100
// from every position, the rows are the whole read's.
func testLedgerPagesJoinToTheWholeRead(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	kid := spawnChild(t, s, f, one, T0())
	reply := func(a domain.Agent, epoch int64, n int) []domain.Send {
		return []domain.Send{
			domain.OutboxSend(domain.OutboxEvent{AgentID: a.ID, Epoch: epoch, Kind: "reply", Payload: raw(`{"n":` + string(rune('0'+n%10)) + `}`)}),
			domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{}`)}),
		}
	}
	for round := 0; round < 8; round++ {
		for _, to := range []domain.Agent{one, one, one, two, two, kid} {
			_, _, err := s.InsertMessage(ctx, userMsg(f, to, "round", T0()), T0())
			require.NoError(t, err)
		}
		for _, a := range []domain.Agent{one, two, kid} {
			c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
			require.NoError(t, err)
			if !ok {
				continue
			}
			due := seqs(c.Due)
			if len(due) > 2 {
				due = due[:2] // the rest wait for a later round
			}
			require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
				Out: domain.Step{Recorded: raw(`[]`), Consumed: due, Done: true, Send: reply(a, c.Agent.Epoch, round)}}, T0()))
			require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
		}
	}

	whole, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(whole), 100)
	kinds := map[string]int{}
	for _, e := range whole {
		kinds[e.Entry]++
	}
	for _, k := range []string{"message", "processed", "outbox", domain.EntryEvent, domain.EntryStep} {
		require.NotZero(t, kinds[k], "the seed has %s rows: %v", k, kinds)
	}
	encode := func(rows []domain.LedgerEntry) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			b, err := json.Marshal(r)
			require.NoError(t, err)
			out[i] = string(b)
		}
		return out
	}
	want := encode(whole)

	// from the start, joined: the whole read
	for _, limit := range []int{1, 7, 1000} {
		var joined []domain.LedgerEntry
		after, pages, split := int64(0), 0, 0
		seen := map[int64]int64{} // a message's seq -> the page that held its own row
		for {
			page, err := s.LedgerSince(ctx, s1ID, after, limit)
			require.NoError(t, err)
			if len(page) == 0 {
				break
			}
			require.LessOrEqual(t, len(page), limit)
			if len(joined)+len(page) < len(whole) {
				require.Len(t, page, limit, "a page is full while rows remain")
			}
			pages++
			for _, e := range page {
				switch e.Entry {
				case "message":
					seen[e.Seq] = int64(pages)
				case "processed":
					if p, ok := seen[e.Seq]; ok && p != int64(pages) {
						split++
					}
				}
			}
			joined = append(joined, page...)
			after = page[len(page)-1].Pos
		}
		assert.Equal(t, want, encode(joined), "pages of %d joined are the whole read", limit)
		if limit == 7 {
			assert.NotZero(t, split, "some message's row and its consumption are on two pages")
		}
	}

	// from every position, a page is the rows after it
	for _, limit := range []int{7, 100} {
		for i := range whole {
			end := min(i+1+limit, len(whole))
			got, err := s.LedgerSince(ctx, s1ID, whole[i].Pos, limit)
			require.NoError(t, err)
			require.Equal(t, want[i+1:end], encode(got), "limit %d after %d", limit, whole[i].Pos)
		}
	}
}
