package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Promote (docs/2026-11-08-design-eval-v2.md §3 "Candidate", docs/2026-10-23-design-overlay.md
// §3.2, §5, §11): an experiment concluded on a candidate stages the
// candidate's overlay into the app's draft, for the operator to review and
// publish like any other change; the draft's publish makes the revision.
// Nothing is published here, and nothing is written beside the draft: no
// prompt version, no tag. Every key a candidate may patch promotes as it
// is (prompt.<id>: {text} stays text, tool.<name>.* stays). Two forms, the
// operator's choice (§3.2, "the base question"):
//
//   - from latest (the default): the overlay merged into the draft as it
//     is (created over the newest revision and the live configuration when
//     the app has none), the note appended (the host's PatchDraft).
//   - from tested: the experiment's base revision's document with the
//     overlay over it, staged over the newest revision, so the review shows
//     every key it reverts as a change; a pending draft is refused
//     (CodePromoteDraft: staging would replace it).
//
// Either way the answer carries the diff of the experiment's base against
// the draft's base, key by key (BaseDiff), and, when it is not empty, the
// warning base_moved. A promote is never refused for a moved base.
//
// The draft is the catalog's and the experiment the module's, two writes
// no transaction holds together, so they are ordered for a retry: the
// promote is recorded as begun on the candidate first (Candidate.Promoting),
// then the host stages the draft, then the conclusion is recorded. A
// failure after the stage leaves the experiment open with the promote
// begun; the same promote asked again (the same from) tells the host so
// (Host.Promote's again), and the host answers the draft pending as this
// promote's own, whatever its note says (from tested it would otherwise
// refuse it, CodePromoteDraft; from latest merge it again), so the retry
// records the conclusion.

// The promote's refusals.
const (
	// CodePromoteDraft refuses a promote from tested while the app has a
	// draft pending (staging the candidate's would replace it).
	CodePromoteDraft = "conflict.quality_promote_draft"
)

// What a promote stages over (ConcludeBody.From).
const (
	PromoteFromLatest = "latest"
	PromoteFromTested = "tested"
)

// WarnBaseMoved is the warning of a promote whose experiment's base is
// another revision than the draft's base: its details name the keys in
// which the two differ (BaseDiff).
const WarnBaseMoved = "base_moved"

// BaseDiff is one key in which the experiment's base and the draft's base
// differ: the key, and its value in each (JSON; null when absent).
type BaseDiff struct {
	Key    string          `json:"key"`
	Tested json.RawMessage `json:"tested"`
	Latest json.RawMessage `json:"latest"`
}

// PromoteResult is what the host's Promote did: the draft staged (as the
// draft route reads it, JSON) and the keys in which the tested base
// revision and the draft's base revision differ, with the two revisions'
// numbers.
type PromoteResult struct {
	Draft    json.RawMessage
	BaseDiff []BaseDiff
	Tested   int
	Latest   int
}

// Warning is one warning of a promote, as the error envelope spells one.
type Warning struct {
	Code    string          `json:"code"`
	Reason  string          `json:"reason"`
	Details []domain.Detail `json:"details"`
}

// promoted is a promote done: what the host answered, the base diff and
// the warnings as the conclusion answers them, and the form it took.
type promoted struct {
	res      PromoteResult
	diff     []BaseDiff
	warnings []Warning
	from     string
}

// promote stages candidate c of experiment e into the app's draft (the
// host's Promote, from latest or tested: "" is latest), acting as the
// caller in ctx. The draft's note names the experiment, the candidate and
// its rank in the experiment's latest run that ranked it; note is the
// author's, first. req.invalid.params for a from that is neither;
// unavailable.quality_run on a node without a host.
func (m *Module) promote(ctx context.Context, e Experiment, c Candidate, from, note, by string) (promoted, error) {
	if m.d.Host == nil {
		return promoted{}, noHost()
	}
	switch from {
	case "":
		from = PromoteFromLatest
	case PromoteFromLatest, PromoteFromTested:
	default:
		return promoted{}, domain.Invalid("a promote stages over latest or tested", domain.FieldDetail("from", "enum", "latest | tested"))
	}
	about := fmt.Sprintf("experiment %s, candidate %s", e.ID, c.Name)
	runs, err := m.d.Store.ListRuns(ctx, e.App, RunFilter{Owner: OfExperiment(e.ID), Status: RunDone})
	if err != nil {
		return promoted{}, err
	}
	for _, r := range runs { // newest first
		var s Summary
		if r.Holdout || len(r.Summary) == 0 || json.Unmarshal(r.Summary, &s) != nil || len(s.Ranked) == 0 {
			continue
		}
		for _, a := range s.Arms {
			if a.Arm == c.Name && a.Rank > 0 {
				about += fmt.Sprintf(", ranked %d of %d in run %s", a.Rank, len(s.Arms), r.ID)
			}
		}
		break
	}
	text := strings.TrimSpace(note)
	if text == "" {
		text = "Promoted from " + about
	} else {
		text += " (" + about + ")"
	}
	again := c.Promoting != nil && c.Promoting.From == from // an earlier attempt of this promote may have staged the draft
	if _, err := m.update(ctx, e.App, e.ID, func(x *Experiment) error {
		if err := open(x); err != nil {
			return err
		}
		for i := range x.Candidates {
			if cc := &x.Candidates[i]; cc.Name == c.Name {
				cc.Promoting = &Promotion{At: m.d.Clock.Now().UTC(), By: by, From: from}
			}
		}
		return nil
	}); err != nil {
		return promoted{}, err
	}
	res, err := m.d.Host.Promote(ctx, e.App, Base{Revision: e.Base}, c.Overlay, from, text, again)
	if err != nil {
		return promoted{}, err
	}
	out := promoted{res: res, diff: res.BaseDiff, warnings: []Warning{}, from: from}
	if out.diff == nil {
		out.diff = []BaseDiff{}
	}
	if len(res.BaseDiff) > 0 {
		w := Warning{Code: WarnBaseMoved, Reason: fmt.Sprintf("the candidate was tested on r%d and the draft stands over r%d; these keys differ", res.Tested, res.Latest)}
		for _, d := range res.BaseDiff {
			w.Details = append(w.Details, domain.FieldDetail(d.Key, "moved", fmt.Sprintf("%s is %s on r%d, %s on r%d", d.Key, d.Tested, res.Tested, d.Latest, res.Latest)))
		}
		out.warnings = append(out.warnings, w)
	}
	return out, nil
}
