package a2a

import (
	"encoding/json"
	"time"
)

// EventOf is a task actor's outbox entry as the protocol's stream event
// (a stream's, and a push's): an a2a.status entry is a status update, an
// a2a.artifact entry an artifact update; final says the status is terminal
// (the stream closes after it). ok is false for any other entry, which
// the protocol's stream does not carry. at is the entry's time ("" none).
func EventOf(kind string, payload json.RawMessage, taskID, contextID string, at time.Time) (ev StreamResponse, final, ok bool) {
	switch kind {
	case KindStatus:
		var p struct {
			State   string         `json:"state"`
			Message *RecordMessage `json:"message"`
		}
		if json.Unmarshal(payload, &p) != nil || StateOf(p.State) == "" {
			return StreamResponse{}, false, false
		}
		st := TaskStatus{State: StateOf(p.State)}
		if !at.IsZero() {
			st.Timestamp = at.UTC().Format(time.RFC3339Nano)
		}
		if p.Message != nil {
			st.Message = &Message{MessageID: taskID + ":status", ContextID: contextID, TaskID: taskID, Role: RoleAgent, Parts: partsOf(p.Message.Parts)}
			if p.Message.Call != nil {
				st.Message.Metadata, _ = json.Marshal(map[string]any{"arbor.call": p.Message.Call})
			}
		}
		return StreamResponse{StatusUpdate: &TaskStatusUpdateEvent{TaskID: taskID, ContextID: contextID, Status: st}}, st.State.Terminal(), true
	case KindArtifact:
		var p struct {
			Artifact  RecordArtifact `json:"artifact"`
			Append    bool           `json:"append"`
			LastChunk bool           `json:"lastChunk"`
		}
		if json.Unmarshal(payload, &p) != nil || p.Artifact.ArtifactID == "" {
			return StreamResponse{}, false, false
		}
		art := Artifact{ArtifactID: p.Artifact.ArtifactID, Name: p.Artifact.Name, Parts: partsOf(p.Artifact.Parts)}
		if p.Artifact.Kind != "" || p.Artifact.Ref != "" {
			art.Metadata, _ = json.Marshal(map[string]string{"arbor.kind": p.Artifact.Kind, "arbor.ref": p.Artifact.Ref})
		}
		return StreamResponse{ArtifactUpdate: &TaskArtifactUpdateEvent{TaskID: taskID, ContextID: contextID, Artifact: art, Append: p.Append, LastChunk: p.LastChunk}}, false, true
	}
	return StreamResponse{}, false, false
}
