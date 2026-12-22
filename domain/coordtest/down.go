package coordtest

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again (the node's loops do at their next tick), and the
// edge answers 503, not 500. It calls every method of
// domain.CoordinationStore (downCalls, checked against the interface), the
// watches among them: a watch on a store that is down is refused, so a node
// started on one fails its start instead of polling a dead store.
func RunDown(t *testing.T, open func(t *testing.T) (s domain.CoordinationStore, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		calls := downCalls(t, s)
		require.Equal(t, reflect.TypeOf((*domain.CoordinationStore)(nil)).Elem().NumMethod(), len(calls),
			"downCalls names every method of the store")
		down()
		ctx := context.Background()
		names := make([]string, 0, len(calls))
		for name := range calls {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			err := calls[name](ctx)
			assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", name, err)
		}
	})
}

// downCalls writes what the calls name while the store is up (a session
// with a running actor, a message, a claim, an archive to import) and is
// every method of the store as one call each, with arguments a store that
// is up would act on: nothing a call refuses before it reaches the store.
func downCalls(t *testing.T, s domain.CoordinationStore) map[string]func(context.Context) error {
	t.Helper()
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	arc := archiveFrom(t, s, s1ID)
	imp := importCmd(arc)
	fork := domain.ForkCmd{From: s1ID, At: arc.Head, NewID: beside(s1ID, id("fork")),
		AgentIDs:   map[string]string{f.one.ID: beside(s1ID, rawID("fone")), f.two.ID: beside(s1ID, rawID("ftwo"))},
		BindingIDs: map[string]string{}, By: "op-1"}
	for _, b := range arc.Bindings {
		fork.BindingIDs[b.ID] = beside(s1ID, rawID("fbind"))
	}
	g := newForest(s2ID)
	at := T0().Add(time.Minute)
	return map[string]func(context.Context) error{
		// Sessions
		"CreateSession": func(c context.Context) error {
			return s.CreateSession(c, g.session, []domain.Agent{g.one, g.two}, []domain.Message{boot(g, g.one), boot(g, g.two)}, nil)
		},
		"GetSession":    func(c context.Context) error { _, err := s.GetSession(c, s1ID); return err },
		"ForkSession":   func(c context.Context) error { _, err := s.ForkSession(c, fork, at); return err },
		"ImportSession": func(c context.Context) error { _, err := s.ImportSession(c, imp, at); return err },
		"FindSessions": func(c context.Context) error {
			_, err := s.FindSessions(c, domain.SessionFilter{App: "care"})
			return err
		},
		"TallySessions": func(c context.Context) error {
			_, err := s.TallySessions(c, domain.SessionFilter{App: "care", Now: T0()}, domain.TallyQuery{Counts: true, Facets: true})
			return err
		},
		"ListPartitions":   func(c context.Context) error { _, err := s.ListPartitions(c, "care"); return err },
		"SetCaps":          func(c context.Context) error { return s.SetCaps(c, s1ID, "", nil) },
		"TerminateSession": func(c context.Context) error { _, err := s.TerminateSession(c, s1ID, at); return err },
		"ArchiveSession": func(c context.Context) error {
			return s.ArchiveSession(c, s1ID, domain.SessionArchive{Ref: "a.jsonl.gz", Size: 1, Head: arc.Head, At: at})
		},
		"DeleteSession":        func(c context.Context) error { _, err := s.DeleteSession(c, s1ID); return err },
		"OwedLifecycleCalls":   func(c context.Context) error { _, err := s.OwedLifecycleCalls(c, "", 0); return err },
		"DeferLifecycleCall":   func(c context.Context) error { return s.DeferLifecycleCall(c, s1ID, 1, at) },
		"AckLifecycleCall":     func(c context.Context) error { return s.AckLifecycleCall(c, s1ID, 1) },
		"AdvanceClock":         func(c context.Context) error { _, err := s.AdvanceClock(c, s1ID, time.Second, at); return err },
		"MarkPartitionErasing": func(c context.Context) error { return s.MarkPartitionErasing(c, "care", "acme", at.Add(time.Hour)) },
		// Actors
		"ListAgents": func(c context.Context) error { _, err := s.ListAgents(c, s1ID); return err },
		"GetAgent":   func(c context.Context) error { _, err := s.GetAgent(c, one.ID); return err },
		"EnsureRootInstance": func(c context.Context) error {
			_, _, err := s.EnsureRootInstance(c, instance(f, "assist", "p1"), at)
			return err
		},
		"TerminateSubtree": func(c context.Context) error { _, err := s.TerminateSubtree(c, f.two.ID, at); return err },
		"KillSubtree":      func(c context.Context) error { _, err := s.KillSubtree(c, f.two.ID, at); return err },
		"Sweep":            func(c context.Context) error { _, err := s.Sweep(c, at); return err },
		// Participants
		"JoinParticipant": func(c context.Context) error {
			_, err := s.JoinParticipant(c, s1ID, staff("s-1", at), 3)
			return err
		},
		"LeaveParticipant": func(c context.Context) error { _, err := s.LeaveParticipant(c, s1ID, "p1", at); return err },
		"IdentifyParticipant": func(c context.Context) error {
			_, err := s.IdentifyParticipant(c, s1ID, "p1", "cust-2", domain.AudienceCustomer, nil, at)
			return err
		},
		// Inbox
		"InsertMessage": func(c context.Context) error {
			_, _, err := s.InsertMessage(c, userMsg(f, one, "again", at), at)
			return err
		},
		"PeekDue": func(c context.Context) error { _, err := s.PeekDue(c, one.ID, at); return err },
		"MessageByID": func(c context.Context) error {
			_, _, err := s.MessageByID(c, s1ID, id("none"))
			return err
		},
		// Bindings
		"ListBindings": func(c context.Context) error { _, err := s.ListBindings(c, s1ID); return err },
		"StreamBacklog": func(c context.Context) error {
			_, err := s.StreamBacklog(c, domain.StreamQuery{Session: s1ID})
			return err
		},
		"MarkDelivered": func(c context.Context) error { return s.MarkDelivered(c, rawID("bind"), 1, at) },
		"OutsideSince":  func(c context.Context) error { _, err := s.OutsideSince(c, s1ID, 0, 0); return err },
		// Claims
		"ClaimAgent": func(c context.Context) error { _, _, err := s.ClaimAgent(c, f.two.ID, nodeA, ttl, at); return err },
		"ClaimDue":   func(c context.Context) error { _, err := s.ClaimDue(c, nodeA, ttl, 10, at); return err },
		"RenewLeases": func(cx context.Context) error {
			_, err := s.RenewLeases(cx, nodeA, []string{one.ID}, ttl, at)
			return err
		},
		"ReleaseLease": func(cx context.Context) error { return s.ReleaseLease(cx, one.ID, c.Agent.Epoch) },
		"WatchWork":    func(c context.Context) error { return watchDown(c, s.WatchWork) },
		"WatchEvict":   func(c context.Context) error { return watchDown(c, s.WatchEvict) },
		// Steps
		"CommitStep": func(cx context.Context) error {
			return s.CommitStep(cx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
				Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true}}, at)
		},
		"AppendEvents": func(c context.Context) error {
			return s.AppendEvents(c, s1ID, []domain.LedgerEvent{{AgentID: one.ID, Kind: "note", Payload: raw(`{}`)}}, at)
		},
		"LoadSteps": func(cx context.Context) error { _, err := s.LoadSteps(cx, one.ID, c.Agent.Epoch); return err },
		// Ledger
		"LedgerSince":  func(c context.Context) error { _, err := s.LedgerSince(c, s1ID, 0, 0); return err },
		"LedgerEvents": func(c context.Context) error { _, err := s.LedgerEvents(c, s1ID, nil, 0, 0); return err },
		"SessionSnapshot": func(c context.Context) error {
			_, err := domain.SessionSnapshotOf(c, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true})
			return err
		},
		"ActorLedger": func(c context.Context) error { _, err := s.ActorLedger(c, s1ID, one.ID, 0, 0, false); return err },
	}
}

// watchDown opens a watch and, should the store grant it, ends it at once:
// the error is the store's answer.
func watchDown[T any](ctx context.Context, watch func(context.Context) (<-chan T, error)) error {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err := watch(wctx)
	return err
}
