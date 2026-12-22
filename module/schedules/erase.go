package schedules

import (
	"context"
	"fmt"

	"github.com/loaapp/arbor/module"
)

// Paused is a schedule a partition's erase found: Name of the app.
type Paused struct {
	App  string
	Name string
}

// PausePartition pauses every schedule of app that fires into the
// partition, because the partition is being erased: a tick that fired
// after it would open a session there and bring the partition back. It
// pauses in the module's own state (Run.PausedReason), never in the
// app's configuration: the declaration and schedule.<name>.* stay as they
// are, the schedule reads as paused, and only Resume (an operator's
// explicit act) lets it fire again, re-creating the partition as any
// first fire would. It answers the schedules it paused and those that were
// paused already (by the settings, or by an earlier erase), so a retry
// reports them too. The empty partition names none.
func (m *Module) PausePartition(ctx context.Context, app, partition string) (paused, already []Paused, err error) {
	if partition == "" {
		return nil, nil, nil
	}
	scheds, err := m.d.Source.Schedules(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := m.d.Clock.Now()
	for _, s := range scheds {
		if s.App != app || s.Partition != partition {
			continue
		}
		p := Paused{App: s.App, Name: s.Name}
		if s.Paused {
			already = append(already, p)
			continue
		}
		did, err := m.d.Store.Pause(ctx, s.App, s.Name, PausedPartitionErased, now)
		if err != nil {
			return paused, already, fmt.Errorf("schedule %s of %s could not be paused: %w", s.Name, s.App, err)
		}
		if did {
			paused = append(paused, p)
		} else {
			already = append(already, p)
		}
	}
	m.Kick()
	return paused, already, nil
}

// Resume lets a schedule the module paused (PausedReason) fire again, and
// says whether it was paused: the operator's resume clears this beside
// the settings' own. A run there is none of is no error.
func (m *Module) Resume(ctx context.Context, app, name string) (bool, error) {
	did, err := m.d.Store.Resume(ctx, app, name, m.d.Clock.Now())
	if err != nil {
		return false, err
	}
	m.Kick()
	return did, nil
}

// SessionPurged implements module.SessionPurger.
//
// A purged session leaves the firing log: its id and the error text of the
// firings that reached it are cleared (the module is told of every purged
// session, declared by its bundle or not). The firings and runs stay, with
// their tick, time and outcome, since the schedule's history is its own:
// a cleared link says "a session was here" is no more, and a deleted row
// would say a firing never happened.
func (m *Module) SessionPurged(ctx context.Context, s module.SessionRef) error {
	_, err := m.d.Store.ClearSession(ctx, s.ID)
	return err
}
