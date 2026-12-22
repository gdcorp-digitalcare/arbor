package arbor

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/store/postgres"
)

// maintenanceReader is a coordination store that can say how its database
// is maintained (docs/read-write.md §4.6): *postgres.CoordinationStore,
// or a test's scripted store. A node on SQLite or the memory store has
// none.
type maintenanceReader interface {
	Maintenance(ctx context.Context) (postgres.Maintenance, error)
}

var _ maintenanceReader = (*postgres.CoordinationStore)(nil)

// maintenanceEvery is how old the holder's answer grows, by the node's
// clock, before it reads the store again.
const maintenanceEvery = 5 * time.Minute

// maintenanceTimeout bounds one read of the store's account.
const maintenanceTimeout = 10 * time.Second

// maintenanceNamed is how many tables a warning names; the rest are
// counted ("and N more").
const maintenanceNamed = 5

// storeMaintenance is the node's account of how its Postgres is
// maintained (docs/read-write.md §4.6): the last answer of the store's
// Maintenance read and the warnings it raised, store_autovacuum_off and
// store_never_analyzed, each since the read that first raised it. The
// boot never reads: the node starts with the state unknown and nothing
// raised, and its service (run) reads at once when it starts and again
// whenever the answer is five minutes old by the node's clock, on the
// node's timers, one read at a time, each bounded by maintenanceTimeout,
// so a read that waits (behind a table's lock) only ever delays itself;
// the reflection and /healthz read what it kept (warnings), never the
// store.
type storeMaintenance struct {
	src    maintenanceReader
	clock  domain.Clock
	timers runtime.TimerSource
	log    *slog.Logger

	reading sync.Mutex // held through a read: at most one at a time

	mu        sync.Mutex
	triedAt   time.Time                     // when the last read began, answered or not
	neverPrev map[string]bool               // the previous answer's never-analyzed tables; nil when it gave none or did not know
	raised    map[string]domain.NodeWarning // by code
	logged    map[string]bool               // the reasons of unknown parts logged in this run
}

// newStoreMaintenance is the holder over coord when it can say how its
// database is maintained, nothing read yet (its service reads); nil (none,
// and no warning ever) for any other store.
func newStoreMaintenance(coord domain.CoordinationStore, clock domain.Clock, timers runtime.TimerSource, log *slog.Logger) *storeMaintenance {
	src, ok := coord.(maintenanceReader)
	if !ok {
		return nil
	}
	return &storeMaintenance{src: src, clock: clock, timers: timers, log: log,
		raised: map[string]domain.NodeWarning{}, logged: map[string]bool{}}
}

// run is the node's service that reads the store at once (no read has
// been tried: triedAt is zero) and again whenever the answer is
// maintenanceEvery old, waiting on the node's timers (a test's fake
// ones), until the node stops.
func (m *storeMaintenance) run(ctx context.Context) {
	for {
		m.mu.Lock()
		wait := maintenanceEvery - m.clock.Now().Sub(m.triedAt)
		m.mu.Unlock()
		if wait > 0 {
			select {
			case <-m.timers.After(wait):
			case <-ctx.Done():
				return
			}
			continue
		}
		m.refresh(ctx)
		if ctx.Err() != nil {
			return
		}
	}
}

// refresh reads the store once (none while another read runs) and keeps
// the answer; a read that fails keeps the last one.
func (m *storeMaintenance) refresh(ctx context.Context) {
	if !m.reading.TryLock() {
		return
	}
	defer m.reading.Unlock()
	at := m.clock.Now()
	m.mu.Lock()
	m.triedAt = at
	m.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, maintenanceTimeout)
	ans, err := m.src.Maintenance(rctx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			m.log.WarnContext(ctx, "the store's maintenance state could not be read; the node keeps its last answer", slog.String("error", domain.CodeOf(err)))
		}
		return
	}
	m.apply(ctx, ans, at)
}

// apply keeps ans, read at at: the warnings it raises, each keeping the
// Since of the read that first raised it, one log line for each raised,
// changed or cleared, and one for each unknown part's reason the run has
// not logged yet.
func (m *storeMaintenance) apply(ctx context.Context, ans postgres.Maintenance, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var reasons []string
	parts := map[string][]string{}
	for _, u := range []struct{ part, why string }{
		{"autovacuum", ans.AutovacuumUnknown}, {"track_counts", ans.TrackCountsUnknown},
		{"tables with autovacuum disabled", ans.DisabledUnknown}, {"tables never analyzed", ans.NeverAnalyzedUnknown},
	} {
		if u.why == "" || m.logged[u.why] {
			continue
		}
		if parts[u.why] == nil {
			reasons = append(reasons, u.why)
		}
		parts[u.why] = append(parts[u.why], u.part)
	}
	for _, why := range reasons {
		m.logged[why] = true
		m.log.WarnContext(ctx, "the store's maintenance state could not be read, so it raises no warning for it", slog.String("parts", strings.Join(parts[why], ", ")), slog.String("reason", why))
	}

	next := map[string]string{}
	var off []string
	if (ans.AutovacuumUnknown == "" && !ans.Autovacuum) || (ans.TrackCountsUnknown == "" && !ans.TrackCounts) {
		off = append(off, serverOffReason)
	}
	if ans.DisabledUnknown == "" && len(ans.Disabled) > 0 {
		off = append(off, disabledReason(ans.Disabled))
	}
	if len(off) > 0 {
		next[domain.WarningStoreAutovacuumOff] = strings.Join(off, " ")
	}
	if ans.NeverAnalyzedUnknown == "" {
		var both []string
		now := make(map[string]bool, len(ans.NeverAnalyzed))
		for _, name := range ans.NeverAnalyzed {
			now[name] = true
			if m.neverPrev[name] {
				both = append(both, name)
			}
		}
		m.neverPrev = now
		if len(both) > 0 {
			next[domain.WarningStoreNeverAnalyzed] = neverAnalyzedReason(both)
		}
	} else {
		m.neverPrev = nil
	}

	for _, code := range maintenanceCodes() {
		was, had := m.raised[code]
		reason, has := next[code]
		switch {
		case has && !had:
			m.raised[code] = domain.NodeWarning{Code: code, Reason: reason, Since: at}
			m.log.WarnContext(ctx, reason, slog.String("warning", code))
		case has && reason != was.Reason:
			was.Reason = reason
			m.raised[code] = was
			m.log.WarnContext(ctx, reason, slog.String("warning", code))
		case !has && had:
			delete(m.raised, code)
			m.log.InfoContext(ctx, "cleared: "+was.Reason, slog.String("warning", code))
		}
	}
}

// maintenanceCodes is the holder's warnings in the order it gives them.
func maintenanceCodes() [2]string {
	return [2]string{domain.WarningStoreAutovacuumOff, domain.WarningStoreNeverAnalyzed}
}

// warnings is what the holder raised as of its last answer, a read of
// memory; none for a node with no holder.
func (m *storeMaintenance) warnings() []domain.NodeWarning {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []domain.NodeWarning
	for _, code := range maintenanceCodes() {
		if w, ok := m.raised[code]; ok {
			out = append(out, w)
		}
	}
	return out
}

// serverOffReason is store_autovacuum_off's words for the server's
// autovacuum, or its statistics, off.
const serverOffReason = "Postgres autovacuum is off (or statistics are not collected). Table statistics are not refreshed, so a connection can keep a plan made when a table was small for as long as it lives, up to an hour, and reads slow down as the tables grow. Turn autovacuum on, or run ANALYZE on a schedule."

// disabledReason is store_autovacuum_off's words for tables with
// autovacuum disabled by storage parameter.
func disabledReason(tables []string) string {
	if len(tables) == 1 {
		return "Autovacuum is disabled on 1 table by storage parameter: " + tables[0] + ". Its statistics are not refreshed, so a connection can keep a plan made when it was small for as long as the connection lives, up to an hour, and reads of it slow down as it grows. Reset autovacuum_enabled on it (ALTER TABLE … RESET (autovacuum_enabled)), or run ANALYZE on it on a schedule."
	}
	return fmt.Sprintf("Autovacuum is disabled on %d tables by storage parameter: %s. Their statistics are not refreshed, so a connection can keep a plan made when one of them was small for as long as the connection lives, up to an hour, and reads of them slow down as they grow. Reset autovacuum_enabled on them (ALTER TABLE … RESET (autovacuum_enabled)), or run ANALYZE on them on a schedule.",
		len(tables), namedTables(tables))
}

// neverAnalyzedReason is store_never_analyzed's words.
func neverAnalyzedReason(tables []string) string {
	if len(tables) == 1 {
		return "1 table has grown past a page and was never analyzed: " + tables[0] + ". Plans for it are made without statistics. Run ANALYZE, and check that autovacuum reaches this database."
	}
	return fmt.Sprintf("%d tables have grown past a page and were never analyzed: %s. Plans for them are made without statistics. Run ANALYZE, and check that autovacuum reaches this database.",
		len(tables), namedTables(tables))
}

// namedTables is up to maintenanceNamed names, then "and N more".
func namedTables(tables []string) string {
	if len(tables) <= maintenanceNamed {
		return strings.Join(tables, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(tables[:maintenanceNamed], ", "), len(tables)-maintenanceNamed)
}
