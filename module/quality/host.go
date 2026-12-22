package quality

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Host is how a run drives the node (docs/2026-10-21-design-eval.md §6): the use cases
// the root hands the module (the schedules module's Poster is the
// pattern), each acting as the node's evals service identity, the
// platform's machinery (a run outlives the request that started it, and a
// node that boots again resumes it with no one's token; the operator who
// started it is the run's StartedBy). Every session it is handed is a replay
// the run started; the module never holds the kernel's store.
type Host interface {
	// Apps is the apps the node holds: where a node that boots looks for
	// the runs it was running.
	Apps(ctx context.Context) ([]string, error)
	// Roots is the root agents of app's latest revision: where a run
	// checks that the judge it names is an agent of its app.
	// not_found for an app the node does not have.
	Roots(ctx context.Context, app string) ([]string, error)
	// Fork starts a replay forked from a live session (spec.Session) at a
	// position (spec.At): a probe's (usecase.ForkSession as a replay).
	Fork(ctx context.Context, spec SessionSpec) (Started, error)
	// Import starts a replay of spec.App from a prefix file
	// (usecase.ImportSession as a replay); the replay's point is where the
	// file's head stands in its own positions.
	Import(ctx context.Context, spec SessionSpec, file []byte) (Started, error)
	// Open starts a fresh replay of spec.App (usecase.CreateSession of kind
	// replay, in spec.Partition when it names one): the explicit open
	// (docs/2026-10-23-design-ingress.md §3.8), on the base's revision (the newest's,
	// latest's, for none) at spec.Root ("" the first exposed root; any
	// root, exposed or not: the quality module is Arbor's own,
	// docs/2026-11-06-design-exposure.md D3), carrying no ingress; its point is 0.
	Open(ctx context.Context, spec SessionSpec) (Started, error)
	// Feed posts a fork's origin's next recorded input when the replay is
	// at rest (usecase.FeedReplay); Done says nothing is left to feed (a
	// replay that is no fork, an import of a prefix whose record ends at
	// its point, has nothing).
	Feed(ctx context.Context, session string) (Fed, error)
	// Post posts a given feed item to the replay: to its root (the entry
	// root when it names none), as the participant it names (delegated),
	// else as the service.
	Post(ctx context.Context, session string, item Given) error
	// Terminate ends the replay (usecase.TerminateSession): it closes with
	// its outcome, at once or after its actors' final turns.
	Terminate(ctx context.Context, session string) error
	// Snapshot is the replay read whole (its ledger, steps and outside
	// rows, domain.SnapshotQuery{Ledger, Steps, Outside}) and whether it is
	// at rest (usecase.AtRest).
	Snapshot(ctx context.Context, session string) (Reading, error)
	// Wait returns the first reading of the replay that done holds of,
	// reading it again as it moves; the context's error when ctx ends
	// first.
	Wait(ctx context.Context, session string, done func(Reading) bool) (Reading, error)
	// Compare is the replay against the baseline cell's, each read from
	// its own point (usecase.CompareSessions with From and FromB): the
	// summary of the rows.
	Compare(ctx context.Context, baseline, replay Started) (Comparison, error)
	// Archive moves a closed replay's rows into its archive file
	// (usecase.ArchiveSession); Purge removes it (usecase.PurgeSession).
	Archive(ctx context.Context, session string) error
	Purge(ctx context.Context, session string) error
	// Resolve is what each prompt pointer of base's document with overlay
	// over it resolves to now (the one resolution path a session takes,
	// docs/2026-10-23-design-overlay.md §3.7: the base's revision, or its label's,
	// latest's for none), by declared prompt id: a run's resolution at its
	// start (Run.Resolutions). An inline text resolves nothing and is left
	// out; a pointer that does not resolve is its error (not_found).
	Resolve(ctx context.Context, app string, base Base, overlay domain.Overlay) (map[string]domain.PinnedPrompt, error)
	// Revision is the revision base names now: its own, its label's,
	// latest's for none (not_found for a label or an app the node does not
	// have): a run's resolution of an arm's base when it is planned.
	Revision(ctx context.Context, app string, base Base) (int, error)
	// Live is app's live revisions: those its ingresses target now (a
	// label's resolved, a split's every side), each with the ingresses
	// targeting it, newest first.
	Live(ctx context.Context, app string) ([]LiveRevision, error)
	// Newest is app's newest revision's number (not_found for an app the
	// node does not have): where the benchmarks' heat map starts, the
	// serving revision (the latest label's, Revision) marked among them.
	Newest(ctx context.Context, app string) (int, error)
	// Promote stages overlay into app's draft (the draft use cases,
	// acting as the caller in ctx, never the quality service), writing
	// nothing else and publishing nothing: from PromoteFromLatest, the
	// overlay's keys merged into the draft as they are (one created over
	// the newest revision and the live configuration when none), note
	// appended; from PromoteFromTested, the document of base's revision
	// (its label's; the newest's for none) with the overlay over it,
	// staged over the newest revision on that revision's release, with
	// note; a draft pending then is refused (CodePromoteDraft). again says
	// an earlier attempt of this promote, recorded as begun
	// (Candidate.Promoting), may have staged the draft before its record
	// failed: a draft pending then is this promote's own, answered as it
	// stands, neither refused nor merged again. It answers the draft and the
	// keys in which base's revision and the draft's base revision differ.
	Promote(ctx context.Context, app string, base Base, overlay domain.Overlay, from, note string, again bool) (PromoteResult, error)
}

// SessionSpec is what a replay is started with: the app, the arm's base
// and overlay, the case's intercepts, seed and scenario, the step cap
// behind its until (zero: none), and the run's marks (the labels
// quality.run, quality.case, quality.arm; a fork carries none). A fork names
// the live session and the position; a fresh open the partition, if any,
// and the root it talks to (the subject's: the first exposed, ""; a
// judge's grader; the simulated user's user).
type SessionSpec struct {
	App     string
	Base    Base
	Overlay domain.Overlay
	// Resolutions is the run's resolution of the arm's pointers at its
	// start (Run.Resolutions), by pointer: the replay pins it and never
	// resolves those pointers again.
	Resolutions domain.PromptResolutions
	Intercepts  []domain.Intercept
	Seed        *int64
	Scenario    string
	Until       domain.Until
	Labels      map[string]string
	Session     string
	At          int64
	Partition   string
	Root        string
}

// Replay is a started replay: its session and its point, the position its
// checks and its compare read from (a fork's an origin position, as
// check.SideOf reads one; an import's where the file's head stands in the
// replay's own positions; 0 for a fresh open).
type Started struct {
	Session string `json:"session"`
	Point   int64  `json:"point"`
}

// Fed is one look of a recorded feed: whether it posted an input, and
// whether the record is spent.
type Fed struct {
	Posted bool
	Done   bool
	// Stopped says why a replay could not match the origin's next input
	// (the fork holds no such call, or cannot take a join): the cell ends
	// with it (EndReplay). Advanced is how far the replay has advanced the
	// fork's clock and Timers how many of its messages that made due
	// (usecase.FeedReplay: the origin's time between its inputs spent on
	// the fork's timers): the cell records them.
	Stopped  string
	Advanced time.Duration
	Timers   int
}

// Reading is a replay read whole and whether it is at rest.
type Reading struct {
	Snapshot domain.SessionSnapshot
	AtRest   bool
}

// Closed says the replay's session is over (closed, or archived).
func (r Reading) Closed() bool {
	return r.Snapshot.Session.Status != "" && r.Snapshot.Session.Status != domain.SessionRunning && r.Snapshot.Session.Status != domain.SessionClosing
}

// Comparison is a compare's summary: the rows aligned, how many differ,
// the first that does (-1: none), the rows differing by slot (consumed,
// calls, sent, state, missing), against the baseline arm's replay.
type Comparison struct {
	Baseline        string         `json:"baseline"`
	Rows            int            `json:"rows"`
	Differ          int            `json:"differ"`
	FirstDifference int            `json:"first_difference"`
	Slots           map[string]int `json:"slots,omitempty"`
}

// Given is one item of a given feed, read from the case: a message's
// payload ({"text": …} for a text), its kind (user_msg, the default, or
// client_event), the root it goes to ("" the entry root) and the
// participant it is posted as (a subject or a participant id; "" the
// service).
type Given struct {
	Root        string          `json:"root,omitempty"`
	Participant string          `json:"participant,omitempty"`
	Kind        string          `json:"kind,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// ParseGiven reads a given feed item: a JSON string (a text) or an object
// {text | payload, kind?, root?, participant?}.
func ParseGiven(raw json.RawMessage) (Given, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return Given{}, domain.Invalid("a given item is a text or an object", domain.FieldDetail("", "format", err.Error()))
		}
		p, _ := json.Marshal(map[string]string{"text": text})
		return Given{Kind: string(domain.KindUserMsg), Payload: p}, nil
	}
	var body struct {
		Text        *string         `json:"text"`
		Payload     json.RawMessage `json:"payload"`
		Kind        string          `json:"kind"`
		Root        string          `json:"root"`
		Participant string          `json:"participant"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return Given{}, domain.Invalid("a given item is a text or an object {text | payload, kind?, root?, participant?}", domain.FieldDetail("", "format", err.Error()))
	}
	g := Given{Root: strings.TrimSpace(body.Root), Participant: strings.TrimSpace(body.Participant), Kind: body.Kind}
	switch {
	case body.Text != nil && len(body.Payload) > 0:
		return Given{}, domain.Invalid("a given item has a text or a payload, not both", domain.FieldDetail("payload", "one_of", "text or payload"))
	case body.Text != nil:
		g.Payload, _ = json.Marshal(map[string]string{"text": *body.Text})
	case len(body.Payload) > 0:
		cv, ok := compact(body.Payload)
		if !ok || cv[0] != '{' {
			return Given{}, domain.Invalid("a given item's payload is a JSON object", domain.FieldDetail("payload", "format.object", "a JSON object"))
		}
		g.Payload = cv
	default:
		return Given{}, domain.Invalid("a given item has a text or a payload", domain.FieldDetail("text", "required", "text or payload"))
	}
	switch g.Kind {
	case "":
		g.Kind = string(domain.KindUserMsg)
	case string(domain.KindUserMsg), string(domain.KindClientEvent):
	default:
		return Given{}, domain.Invalid("a given item is a user_msg or a client_event", domain.FieldDetail("kind", "enum", "user_msg | client_event"))
	}
	return g, nil
}

// noHost answers what needs a host on a node built without one.
func noHost() error {
	return domain.New(CodeRunUnavailable, "this node runs no evals: the module was built without a host")
}
