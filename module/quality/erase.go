package quality

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/loaapp/arbor/module"

	"github.com/loaapp/arbor/domain"
)

// DeletePartition implements module.PartitionDeleter: what the module
// keeps of the partition's sessions goes when the partition is erased.
// A case records the app and partition its prefix first came from (the
// session's own, or the origin of the import or restore it was cut from: a
// replay of a case, an archive restored), so the cases that hold the
// partition's content are found by that pair, in whichever app they live (a
// case cut from an import of another app's archive lives in the importing
// app, and its prefix file in that app's home). A fresh start's case names
// the partition its replays open in and holds none of its content: it stays.
// The module removes, in this order, so that a call that fails part-way is
// finished by the next one, for the app and for each other app that holds
// such a case or probe:
//
//  1. the runs and replays of those cases. A run whose every case is
//     erased (a probe of the partition's session, the module's only run
//     over its own case, among them) is removed whole; a run that also has
//     other cases keeps them and loses only the erased cases' replays. A
//     run still running is cancelled first. The replay sessions still kept
//     (and the judges' and simulated users' sessions) are let go, and the
//     grades they took (quality_grade rows naming them) removed, before the
//     replay row that names them is;
//  2. the grades, matches and follows that record the partition (the live
//     sessions the monitors graded), the app's own;
//  3. the cases, last, each with its prefix file, from its own app's home,
//     when no other case holds it (a prefix is one session's file, so no
//     case of another partition holds it) and its transcript, which is the
//     row's.
//
// Benchmarks and experiments are the app's: one that owned only erased
// cases stays, with none (a benchmark's score history is numbers, an
// experiment's conclusion the author's words). A step that fails does not
// stop the others; the call then fails naming what stayed, and the cases
// stay too, so the erase made again finds the rest. Made again after it
// finished it removes nothing. The empty partition (an app with none) is
// never erased: nothing is found by it.
func (m *Module) DeletePartition(ctx context.Context, app, partition string) error {
	if partition == "" {
		return nil
	}
	apps, casesIn, probesIn, err := m.partitionScope(ctx, app, partition)
	if err != nil {
		return err
	}
	what := "partition " + partition + " of " + app
	var left []error
	for _, a := range apps {
		var rows func(context.Context) error
		if a == app {
			rows = func(ctx context.Context) error { return m.d.Store.DeletePartitionRows(ctx, app, partition, nil) }
		}
		if err := m.erase(ctx, a, what, casesIn[a], probesIn[a], rows); err != nil {
			left = append(left, err)
		}
	}
	return errors.Join(left...)
}

// partitionScope is what holds the partition's content, by app: the cases (the
// app's own first among the apps) and the probe runs found by their origin.
func (m *Module) partitionScope(ctx context.Context, app, partition string) (apps []string, casesIn map[string][]Case, probesIn map[string][]Run, err error) {
	cases, err := m.d.Store.ListCasesOfOrigin(ctx, app, partition)
	if err != nil {
		return nil, nil, nil, err
	}
	probes, err := m.d.Store.ListProbeRunsOfOrigin(ctx, app, partition)
	if err != nil {
		return nil, nil, nil, err
	}
	casesIn, probesIn = map[string][]Case{}, map[string][]Run{}
	apps = []string{app}
	note := func(a string) {
		if !slices.Contains(apps, a) {
			apps = append(apps, a)
		}
	}
	for _, c := range cases {
		casesIn[c.App] = append(casesIn[c.App], c)
		note(c.App)
	}
	for _, r := range probes {
		probesIn[r.App] = append(probesIn[r.App], r)
		note(r.App)
	}
	return apps, casesIn, probesIn, nil
}

// QuiescePartition implements module.PartitionQuiescer: before the erase
// looks for sessions that have not ended, the runs that hold the partition
// are cancelled and let settle (their replays terminated and purged by the
// run's own goroutine), so a replay of a case cut from the partition, a copy
// of its ledger, or a fresh start opened in it never refuses the erase. A run
// that also holds other partitions' cases is cancelled whole, as the erase's
// own removal of it does. It waits for each to settle until the context ends
// (the error says which run did not). Made again with nothing running it does
// nothing.
func (m *Module) QuiescePartition(ctx context.Context, app, partition string) error {
	if partition == "" {
		return nil
	}
	apps, casesIn, probesIn, err := m.partitionScope(ctx, app, partition)
	if err != nil {
		return err
	}
	// a fresh start's case holds none of the partition's content, but its
	// replays open sessions in it
	own, err := m.d.Store.ListCases(ctx, app, CaseFilter{})
	if err != nil {
		return err
	}
	for _, c := range own {
		if c.Origin.Fresh() && c.Origin.Partition == partition {
			casesIn[app] = append(casesIn[app], c)
		}
	}
	var stays []error
	for _, a := range apps {
		held := map[string]bool{}
		for _, c := range casesIn[a] {
			held[c.ID] = true
		}
		runs := slices.Clone(probesIn[a])
		if len(held) > 0 {
			all, err := m.d.Store.ListRuns(ctx, a, RunFilter{})
			if err != nil {
				return err
			}
			for _, r := range all {
				if slices.ContainsFunc(r.Cases, func(c string) bool { return held[c] }) {
					runs = append(runs, r)
				}
			}
		}
		for _, r := range runs {
			if r.Status.Final() {
				// a node that died after CancelRun wrote cancelled and before
				// the run let go of its replays leaves live sessions on a
				// final run, which boot never resumes: let them go here (an
				// idempotent release), after the run's own goroutine, if one
				// is still at it, has settled
				select {
				case <-m.Settled(r.ID):
				case <-ctx.Done():
					stays = append(stays, fmt.Errorf("run %s did not settle before the erase's context ended (erase again to finish): %w", r.ID, ctx.Err()))
					continue
				}
				if m.d.Host != nil {
					if err := m.letGo(ctx, r); err != nil {
						stays = append(stays, fmt.Errorf("run %s: its replays could not be let go: %w", r.ID, err))
					}
				}
				continue
			}
			if _, err := m.CancelRun(ctx, a, r.ID); err != nil && !domain.HasCode(err, CodeRunStatus) {
				stays = append(stays, fmt.Errorf("run %s could not be cancelled: %w", r.ID, err))
				continue
			}
			select {
			case <-m.Settled(r.ID):
			case <-ctx.Done():
				stays = append(stays, fmt.Errorf("run %s did not settle before the erase's context ended (erase again to finish): %w", r.ID, ctx.Err()))
			}
		}
	}
	return errors.Join(stays...)
}

// SessionPurged implements module.SessionPurger: a purged session takes
// what the module keeps of it as a live session, which an archive
// (SessionDeleted) leaves: its grades, its matches, its follow and the
// probe runs of it, found by the session they probe (the store's index,
// never a read of every run of the app). The cases cut from it stay with
// their prefix files, runs and replays: a case is a deliberate copy that
// outlives a purge, removed by deleting the case or erasing its partition
// (DeletePartition), and the purge names them (KeptAfterPurge). The grades
// a run took of a replay are the run's own and stay when the replay's
// session is purged. The module is told of every purged session, whether a
// monitor followed it or not (a session graded on demand never declared the
// module). Idempotent; a session it knows nothing of is no error.
func (m *Module) SessionPurged(ctx context.Context, s module.SessionRef) error {
	if s.ID == "" {
		return nil
	}
	probes, err := m.d.Store.ListProbeRunsOfSession(ctx, s.App, s.ID)
	if err != nil {
		return err
	}
	return m.erase(ctx, s.App, "session "+s.ID+" of "+s.App, nil, probes,
		func(ctx context.Context) error { return m.d.Store.DeleteSessionRows(ctx, s.App, s.ID) })
}

// erase removes what cases (the app's, found by their origin), the probe
// runs probes (the app's, removed whole) and the rows rows removes (nil:
// none) hold: the runs and replays first (a run whose every case is erased,
// or a probe, whole), then the rows, then the cases themselves, last, since
// they are what finds the rest. A step that fails does not stop the others;
// the call then fails naming what stayed, and the cases stay, so the next
// call finishes.
func (m *Module) erase(ctx context.Context, app, what string, cases []Case, probes []Run, rows func(context.Context) error) error {
	erased := map[string]bool{}
	for _, c := range cases {
		erased[c.ID] = true
	}
	probe := map[string]bool{}
	runs := slices.Clone(probes)
	for _, r := range probes {
		probe[r.ID] = true
	}
	if len(cases) > 0 {
		all, err := m.d.Store.ListRuns(ctx, app, RunFilter{})
		if err != nil {
			return err
		}
		for _, r := range all {
			if !probe[r.ID] && slices.ContainsFunc(r.Cases, func(c string) bool { return erased[c] }) {
				runs = append(runs, r)
			}
		}
	}
	var stays []error
	for _, r := range runs {
		if err := m.eraseRun(ctx, app, r, erased, probe[r.ID]); err != nil {
			stays = append(stays, err)
		}
	}
	if rows != nil {
		if err := rows(ctx); err != nil {
			stays = append(stays, fmt.Errorf("the grades, matches and follows: %w", err))
		}
	}
	if len(stays) > 0 {
		return fmt.Errorf("quality: erasing %s left what follows in app %s, and its cases stay with it (erase it again to finish): %w", what, app, errors.Join(stays...))
	}
	var left []error
	for _, c := range cases {
		if err := m.DeleteCase(ctx, app, c.ID); err != nil && !domain.HasCode(err, CodeCaseNotFound) {
			left = append(left, fmt.Errorf("case %s: %w", c.ID, err))
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("quality: erasing %s left cases in app %s (erase it again to finish): %w", what, app, errors.Join(left...))
	}
	return nil
}

// eraseRun removes a run's replays of the erased cases (the whole run when
// whole holds: a probe, or every case erased): each replay's sessions let
// go and the grades naming them removed first, then its row.
func (m *Module) eraseRun(ctx context.Context, app string, r Run, erased map[string]bool, probe bool) error {
	whole := probe || len(r.Cases) > 0 && !slices.ContainsFunc(r.Cases, func(c string) bool { return !erased[c] })
	if !r.Status.Final() {
		if _, err := m.CancelRun(ctx, app, r.ID); err != nil && !domain.HasCode(err, CodeRunStatus) {
			return fmt.Errorf("run %s could not be cancelled: %w", r.ID, err)
		}
		select {
		case <-m.Settled(r.ID):
		case <-ctx.Done():
			return fmt.Errorf("run %s did not settle before the erase's context ended (erase again to finish): %w", r.ID, ctx.Err())
		}
	}
	replays, err := m.d.Store.ListReplays(ctx, r.ID)
	if err != nil {
		return fmt.Errorf("run %s: its replays could not be read: %w", r.ID, err)
	}
	var stays []error
	for _, res := range replays {
		if !whole && !erased[res.Case] {
			continue
		}
		sessions := replaySessions(res)
		if len(sessions) > 0 && m.d.Host == nil {
			stays = append(stays, fmt.Errorf("run %s, case %s: sessions %v stay: the node has no host to let them go", r.ID, res.Case, sessions))
			continue
		}
		var failed []string
		for _, s := range sessions {
			if err := m.release(ctx, s); err != nil {
				failed = append(failed, s)
				stays = append(stays, fmt.Errorf("run %s, case %s: session %s stays: %w", r.ID, res.Case, s, err))
			}
		}
		if len(failed) > 0 {
			continue
		}
		if err := m.d.Store.DeletePartitionRows(ctx, app, "", sessions); err != nil {
			stays = append(stays, fmt.Errorf("run %s, case %s: the grades of its replays stay: %w", r.ID, res.Case, err))
			continue
		}
		if !whole {
			if err := m.d.Store.DeleteReplays(ctx, r.ID, res.Case); err != nil {
				stays = append(stays, fmt.Errorf("run %s, case %s: its replays stay: %w", r.ID, res.Case, err))
			}
		}
	}
	if len(stays) > 0 {
		return errors.Join(stays...)
	}
	if whole {
		if err := m.d.Store.DeleteRun(ctx, app, r.ID); err != nil && !domain.HasCode(err, CodeRunNotFound) {
			return fmt.Errorf("run %s stays: %w", r.ID, err)
		}
	}
	return nil
}

// replaySessions are the sessions a replay still keeps: its own and its
// repeats', the simulated users', and the judges' of the grades it holds.
func replaySessions(res Replay) []string {
	var out []string
	add := func(s string) {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	grades := func(gs []Grade) {
		for _, g := range gs {
			add(g.Session)
			if g.Judge != nil {
				add(g.Judge.Session)
			}
		}
	}
	add(res.Session)
	if res.Simulated != nil {
		add(res.Simulated.Session)
	}
	grades(res.Grades)
	for _, rp := range res.Repeats {
		add(rp.Session)
		if rp.Simulated != nil {
			add(rp.Simulated.Session)
		}
		grades(rp.Grades)
	}
	return out
}

// KeptAfterPurge implements module.PurgeKeeper: the app's cases cut from
// the purged session, each holding a copy of a prefix of it, which a purge
// leaves; nil when there are none.
func (m *Module) KeptAfterPurge(ctx context.Context, s module.SessionRef) (*domain.PurgedKept, error) {
	if s.ID == "" {
		return nil, nil
	}
	cases, err := m.d.Store.ListCasesOfSession(ctx, s.App, s.ID)
	if err != nil || len(cases) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(cases))
	for _, c := range cases {
		ids = append(ids, c.ID)
	}
	return &domain.PurgedKept{
		What:   "quality cases holding a prefix of the purged session",
		Count:  len(ids),
		IDs:    ids,
		Remove: "a case is a deliberate copy that outlives a purge: delete the case (arbor quality case rm), or erase its partition",
	}, nil
}
