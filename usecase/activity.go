package usecase

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The day's activity the environment's and an app's views read
// (docs/2026-11-08-design-console-views.md §3, §4): the sessions running now and those
// active since the day before began, each read whole at one position
// (its row, its actors, its parks and crashed turns, its steps since the
// day before), and the figures summed from them: spend by hour against
// the day before, turns and how many crashed, steps and their rate, what
// waits on a human. Store-backed, so every node's sessions count; bounded
// by ActivitySessions sessions (Activity.Truncated says the bound was met)
// and a session's ActivitySteps newest steps of the two days. An archived
// session's rows are in its archive file and count nothing.

// ActivitySessions bounds the sessions the day's figures read.
const ActivitySessions = 1000

// ActivitySteps bounds the steps one session's figures read (the newest
// of the window); EnvViews.ActivitySteps and ReadView.MaxSteps override it,
// 0 meaning this.
const ActivitySteps = 10_000

// ActivityCoord is what the figures read of the kernel's store.
type ActivityCoord interface {
	FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error)
	SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error)
}

// activitySession is one session as the day's figures read it.
type activitySession struct {
	session domain.Session
	agents  []domain.Agent
	parks   map[string]domain.Park
	steps   []domain.TurnStep
	crashes []time.Time
}

// gatherActivity reads the sessions of app ("" every app) running or closing now (a closing
// session has not ended, however old) or
// created or closed since since.
func gatherActivity(ctx context.Context, coord ActivityCoord, app string, since time.Time, stepLimit int) ([]activitySession, bool, error) {
	if stepLimit <= 0 {
		stepLimit = ActivitySteps
	}
	seen := map[string]bool{}
	var candidates []domain.Session
	truncated := false
	for _, f := range []domain.SessionFilter{{App: app, Status: domain.SessionRunning, Limit: ActivitySessions}, {App: app, Status: domain.SessionClosing, Limit: ActivitySessions}, {App: app, Limit: ActivitySessions}} {
		ss, err := coord.FindSessions(ctx, f)
		if err != nil {
			return nil, false, err
		}
		if len(ss) >= ActivitySessions {
			truncated = true
		}
		for _, s := range ss {
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			if s.Status == domain.SessionRunning || s.Status == domain.SessionClosing || !s.CreatedAt.Before(since) || (s.ClosedAt != nil && !s.ClosedAt.Before(since)) {
				candidates = append(candidates, s)
			}
		}
	}
	if len(candidates) > ActivitySessions {
		candidates, truncated = candidates[:ActivitySessions], true
	}
	out := make([]activitySession, 0, len(candidates))
	for _, s := range candidates {
		snap, err := domain.SessionSnapshotOf(ctx, coord, domain.SnapshotQuery{SessionIDs: []string{s.ID}, Steps: true, StepsCommittedSince: since, StepLimit: stepLimit,
			EventKinds: []string{domain.LedgerEventPark, domain.LedgerEventTurnCrashed}})
		if domain.HasCode(err, "not_found") {
			continue // gone since the listing
		}
		if err != nil {
			return nil, false, err
		}
		a := activitySession{session: snap.Session, agents: snap.Agents, parks: domain.LastParks(snap.Events), steps: snap.Steps}
		for _, e := range snap.Events {
			if e.Kind == domain.LedgerEventTurnCrashed && !e.At.Before(since) {
				a.crashes = append(a.crashes, e.At)
			}
		}
		out = append(out, a)
	}
	return out, truncated, nil
}

// DayFigures is the day's figures over some sessions.
type DayFigures struct {
	Spend DaySpend `json:"spend_today"`
	Turns DayTurns `json:"turns_today"`
	Steps DaySteps `json:"steps"`
}

// DaySpend is the spend since the day began, the day before's to the same
// time, and the day's hours so far (index 0 the day's first hour), in
// micro-dollars, from the steps' cost records.
type DaySpend struct {
	SpentMicros int64   `json:"spent_micros"`
	PriorMicros int64   `json:"prior_micros"`
	Hourly      []int64 `json:"hourly"`
}

// DayTurns is the turns the day ended (final steps) and the ones that
// crashed (turn_crashed).
type DayTurns struct {
	Turns  int `json:"turns"`
	Failed int `json:"failed"`
}

// DaySteps is the steps the day committed and the rate over its last
// minute.
type DaySteps struct {
	Today     int     `json:"today"`
	PerSecond float64 `json:"per_second"`
}

// dayFigures sums the figures of ss for the day that began at day, as of
// now.
func dayFigures(ss []activitySession, day, now time.Time) DayFigures {
	hours := int(now.Sub(day)/time.Hour) + 1
	if hours < 1 {
		hours = 1
	}
	f := DayFigures{Spend: DaySpend{Hourly: make([]int64, hours)}}
	prior, priorEnd, minute := day.Add(-24*time.Hour), now.Add(-24*time.Hour), now.Add(-time.Minute)
	lastMinute := 0
	for _, s := range ss {
		for _, st := range s.steps {
			at, cost := st.CommittedAt, st.Meter.Get(domain.CounterCostMicros)
			switch {
			case !at.Before(day) && !at.After(now):
				f.Spend.SpentMicros += cost
				if h := int(at.Sub(day) / time.Hour); h >= 0 && h < hours {
					f.Spend.Hourly[h] += cost
				}
				f.Steps.Today++
				if st.Final {
					f.Turns.Turns++
				}
				if at.After(minute) {
					lastMinute++
				}
			case !at.Before(prior) && at.Before(priorEnd):
				f.Spend.PriorMicros += cost
			}
		}
		for _, at := range s.crashes {
			if !at.Before(day) {
				f.Turns.Failed++
			}
		}
	}
	f.Steps.PerSecond = float64(lastMinute) / 60
	return f
}

// SessionNeedIn is a needs-me item with the session (and app) it is in,
// and the session's labels as the session list's row carries them
// (labelsOf).
type SessionNeedIn struct {
	SessionNeed
	Session    string         `json:"session"`
	ExternalID string         `json:"external_id,omitempty"`
	App        string         `json:"app"`
	Labels     []SessionLabel `json:"labels"`
}

// sessionNeeds is what waits on a human in a session, the one definition
// every view counts by: view/sessions' rows and counts.needs_me (the
// sessions with at least one), the hub's and views/apps' needs_me (the
// items) and needs_me_sessions (the sessions), the needs-me lists. A
// session that ended (closed, archived) has none; one running or closing
// has needsOf's. may is needsOf's.
func sessionNeeds(s domain.Session, agents []domain.Agent, parks map[string]domain.Park, may func(domain.HeldCall) bool) []SessionNeed {
	switch s.Status {
	case domain.SessionClosed, domain.SessionArchived:
		return []SessionNeed{}
	}
	return needsOf(agents, parks, may)
}

// needsOf is what waits on a human in a running session: its held calls
// and its parks (a park whose retries are spent, or a limit at the edge's,
// is failed), each with the
// routes it admits; may says whether the reader may answer a call.
func needsOf(agents []domain.Agent, parks map[string]domain.Park, may func(domain.HeldCall) bool) []SessionNeed {
	out := []SessionNeed{}
	for _, a := range agents {
		for _, h := range domain.Shown(a).Held {
			requested, expires := h.RequestedAt, h.ExpiresAt
			n := SessionNeed{Kind: "held", Agent: a.ID, Actor: a.DisplayName(), CallID: h.CallID, Tool: h.Tool, Reason: string(h.Reason),
				Arguments: h.Arguments, Params: h.Params, Prompt: h.Prompt, Interrupted: h.Interrupted, To: h.To, Routes: map[string]string{"answer": RouteCallAnswer}}
			if may != nil {
				n.MayAnswer = may(h)
			}
			if !requested.IsZero() {
				n.RequestedAt = &requested
			}
			if !expires.IsZero() {
				n.ExpiresAt = &expires
			}
			out = append(out, n)
		}
		if a.Status != domain.AgentParked {
			continue
		}
		p := parks[a.ID]
		at := p.At
		n := SessionNeed{Kind: "park", Agent: a.ID, Actor: a.DisplayName(), Reason: p.Reason, Error: p.Error, Step: p.Step,
			Code: p.Code, Message: p.Message, Details: p.Details,
			Routes: map[string]string{"unpark": RouteAgentUnpark, "caps": RouteCapsSet}}
		if !at.IsZero() {
			n.At = &at
		}
		if p.Resumable() {
			// the model, not the bundle: its retry wakes spent, or a
			// limit at the edge
			n.Kind, n.RetryAttempt = "failed", p.RetryAttempt
		}
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool { return needSince(out[i]).Before(needSince(out[j])) })
	return out
}
