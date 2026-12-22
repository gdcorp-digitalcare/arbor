package a2a

import (
	"encoding/json"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ShownKey is the key of a task actor's projection the SDK's task
// behavior shows the task under (sdk/src/a2a.ts TASK_STATE_KEY).
const ShownKey = "arbor.a2a.task"

// The task behavior's outbox kinds (sdk/src/a2a.ts).
const (
	KindStatus        = "a2a.status"
	KindArtifact      = "a2a.artifact"
	KindCancelRefused = "a2a.cancel_refused"
	// MessageIDKey is the post's payload key the caller's messageId rides
	// under, for the behavior's dedupe.
	MessageIDKey = "a2a.messageId"
)

// Record is the task as the behavior shows it.
type Record struct {
	State           string           `json:"state"`
	Message         *RecordMessage   `json:"message,omitempty"`
	Artifacts       []RecordArtifact `json:"artifacts"`
	CancelRequested bool             `json:"cancelRequested,omitempty"`
}

// RecordPart is one part as the behavior writes it.
type RecordPart struct {
	Text      *string         `json:"text,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	URL       *string         `json:"url,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

// RecordMessage is what the task says with a transition.
type RecordMessage struct {
	Parts []RecordPart `json:"parts"`
	Call  *RecordCall  `json:"call,omitempty"`
}

// RecordCall is the held call a question is; a connection's (the task
// auth-required) names the connection and the URL its holder opens.
type RecordCall struct {
	CallID     string          `json:"callId"`
	Tool       string          `json:"tool"`
	Reason     string          `json:"reason"`
	Params     json.RawMessage `json:"params,omitempty"`
	Connection string          `json:"connection,omitempty"`
	URL        string          `json:"url,omitempty"`
}

// RecordArtifact is one artifact as the behavior writes it.
type RecordArtifact struct {
	ArtifactID string       `json:"artifactId"`
	Name       string       `json:"name,omitempty"`
	Kind       string       `json:"kind,omitempty"`
	Ref        string       `json:"ref,omitempty"`
	Parts      []RecordPart `json:"parts"`
}

// RecordOf is the task an actor's projection shows, false for none (an
// actor that is no task).
func RecordOf(projection json.RawMessage) (Record, bool) {
	raw, ok := domain.ShownValue(projection, ShownKey)
	if !ok {
		return Record{}, false
	}
	var r Record
	if json.Unmarshal(raw, &r) != nil || r.State == "" {
		return Record{}, false
	}
	return r, true
}

// StateOf is the protocol's state for the behavior's.
func StateOf(s string) TaskState {
	switch s {
	case "submitted":
		return StateSubmitted
	case "working":
		return StateWorking
	case "input-required":
		return StateInputRequired
	case "auth-required":
		return StateAuthRequired
	case "completed":
		return StateCompleted
	case "failed":
		return StateFailed
	case "rejected":
		return StateRejected
	case "canceled":
		return StateCanceled
	}
	return ""
}

// HistoryItem is one message of a task's history: what the caller posted
// (User) or the task said (a reply).
type HistoryItem struct {
	ID   string
	User bool
	Text string
	Data json.RawMessage
}

// TaskInput is what a task is derived from: the task actor's row as the
// caller reads it, its session, and its history oldest first.
type TaskInput struct {
	Actor   domain.Agent
	Context string
	History []HistoryItem
	// HistoryLength cuts the history to its newest n (nil: all; 0: none).
	HistoryLength *int
}

// TaskOf is the protocol's task of a task actor (docs/2026-11-07-design-a2a.md §4),
// derived from its declared state alone: the state the behavior shows,
// and the kernel's own end where the behavior could not say one (a parked
// actor is failed; a closed actor whose task is live is canceled after a
// cancel, else failed). ok is false for an actor that shows no task.
func TaskOf(in TaskInput) (Task, bool) {
	r, ok := RecordOf(in.Actor.Projection)
	if !ok {
		return Task{}, false
	}
	st := StateOf(r.State)
	var msg *Message
	if r.Message != nil {
		msg = &Message{MessageID: in.Actor.ID + ":status", ContextID: in.Context, TaskID: in.Actor.ID, Role: RoleAgent, Parts: partsOf(r.Message.Parts)}
		if r.Message.Call != nil {
			msg.Metadata, _ = json.Marshal(map[string]any{"arbor.call": r.Message.Call})
		}
	}
	if !st.Terminal() {
		switch in.Actor.Status {
		case domain.AgentParked:
			st, msg = StateFailed, agentMessage(in, "the task's actor is parked: it cannot go on until an operator returns it to service")
		case domain.AgentClosing, domain.AgentClosed:
			if r.CancelRequested {
				st, msg = StateCanceled, nil
			} else {
				st, msg = StateFailed, agentMessage(in, "the task ended before it finished")
			}
		}
	}
	t := Task{ID: in.Actor.ID, ContextID: in.Context, Status: TaskStatus{State: st, Message: msg, Timestamp: stamp(in.Actor)}}
	for _, a := range r.Artifacts {
		art := Artifact{ArtifactID: a.ArtifactID, Name: a.Name, Parts: partsOf(a.Parts)}
		if a.Kind != "" || a.Ref != "" {
			art.Metadata, _ = json.Marshal(map[string]string{"arbor.kind": a.Kind, "arbor.ref": a.Ref})
		}
		t.Artifacts = append(t.Artifacts, art)
	}
	hist := in.History
	if in.HistoryLength != nil && *in.HistoryLength >= 0 && len(hist) > *in.HistoryLength {
		hist = hist[len(hist)-*in.HistoryLength:]
	}
	for _, h := range hist {
		m := Message{MessageID: h.ID, ContextID: in.Context, TaskID: in.Actor.ID, Role: RoleAgent}
		if h.User {
			m.Role = RoleUser
		}
		if h.Text != "" {
			m.Parts = append(m.Parts, TextPart(h.Text))
		}
		if len(h.Data) > 0 {
			m.Parts = append(m.Parts, DataPart(h.Data))
		}
		if m.Parts == nil {
			m.Parts = []Part{}
		}
		t.History = append(t.History, m)
	}
	return t, true
}

func agentMessage(in TaskInput, text string) *Message {
	return &Message{MessageID: in.Actor.ID + ":status", ContextID: in.Context, TaskID: in.Actor.ID, Role: RoleAgent, Parts: []Part{TextPart(text)}}
}

// stamp is when the task last moved: the actor's last turn, else its creation.
func stamp(a domain.Agent) string {
	at := a.CreatedAt
	if a.LastTurnAt != nil {
		at = *a.LastTurnAt
	}
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}

// partsOf is the behavior's parts on the wire.
func partsOf(ps []RecordPart) []Part {
	out := make([]Part, 0, len(ps))
	for _, p := range ps {
		w := Part{MediaType: p.MediaType}
		switch {
		case p.Text != nil:
			w.Text = p.Text
		case len(p.Data) > 0:
			w.Data = p.Data
			if w.MediaType == "" {
				w.MediaType = "application/json"
			}
		case p.URL != nil:
			w.URL = p.URL
		default:
			continue
		}
		out = append(out, w)
	}
	return out
}
