package usecase

import (
	"context"
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
)

// view/quality on a session (docs/2026-11-08-design-console-views.md §5, §6.1 "a session's
// Quality"): the session page knows only the id, so the view resolves the
// app from the session read and hands the quality module's reading of the
// session (its grades with each eval's threshold and readable n, the
// matches not graded and due, its probes, its cases, the app's evals)
// beside the session's head, labels and step count. A ledger reader's, as
// the journal is: grades read the session's ledger.

// SessionQualityView is view/quality of a session.
type SessionQualityView struct {
	AsOf    time.Time       `json:"as_of"`
	Head    SessionHead     `json:"head"`
	Labels  []SessionLabel  `json:"labels"`
	Steps   SessionSteps    `json:"steps"`
	Quality json.RawMessage `json:"quality"`
}

// Quality runs view/quality for the caller, resolved against the session.
func (u SessionViews) Quality(ctx context.Context, c domain.Caller) (SessionQualityView, error) {
	if u.Get == nil || u.QualityOf == nil {
		return SessionQualityView{}, domain.New("unavailable.views", "this node serves no quality view of a session (the quality module is off)")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionQualityView{}, err
	}
	q, err := u.QualityOf(ctx, r.get.Session.App, r.get.Session.ID, r.get.Session.Labels)
	if err != nil {
		return SessionQualityView{}, err
	}
	return SessionQualityView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)}, Quality: q}, nil
}
