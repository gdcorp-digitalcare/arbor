package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// Artifact is a blob stored once per session and referenced by Ref from
// transcript placeholders, messages, and outbox events. Bytes never enter
// Postgres, Redis, or telemetry.
type Artifact struct {
	Ref         string // "art_" + sha256 hex of the bytes
	SessionID   string
	Mime        string
	Bytes       int64
	Description string // cached model-generated description (vision resolver)
	CreatedBy   string // agent id or client subject
	CreatedAt   time.Time
}

// ArtifactRef computes the content-addressed ref for data.
func ArtifactRef(data []byte) string {
	sum := sha256.Sum256(data)
	return "art_" + hex.EncodeToString(sum[:])
}

// ArtifactStore is the third and last abstraction: blob storage with a
// different lifecycle from the coordinator and the ephemeral edge. Artifacts
// belong to a session and are deleted with it. Same bytes in the same session
// dedupe to one artifact; sessions never share. Where a method takes a
// sessionID it takes a home as well: the artifacts module keeps a named
// artifact shared across a partition or the app under a home of its own
// (artifacts.Home), which no session id can be and no session's deletion
// touches; DeleteSession on that home is its delete path.
type ArtifactStore interface {
	// Put stores data and returns the artifact. Re-putting identical bytes in
	// the same session returns the existing artifact unchanged.
	Put(ctx context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (Artifact, error)
	Get(ctx context.Context, sessionID, ref string) (Artifact, []byte, error)
	Stat(ctx context.Context, sessionID, ref string) (Artifact, error)
	SetDescription(ctx context.Context, sessionID, ref, description string) error
	List(ctx context.Context, sessionID string) ([]Artifact, error)
	// Delete removes one artifact of a session (an archive file no session
	// row points to); deleted is false, with no error, when there is none.
	Delete(ctx context.Context, sessionID, ref string) (deleted bool, err error)
	// Copy copies one artifact, bytes and record (mime, description,
	// creator, creation time), from one home to another under the same ref,
	// inside the store (no bytes pass through the caller, and nothing is read
	// first: an S3 store makes two requests). Idempotent: the ref is content
	// addressed, so copying one the destination holds leaves the destination
	// the source's copy. A source that holds none is not_found.artifact; a
	// failure leaves no artifact under the destination (the record is written
	// last, as a Put's is); a done context is refused as unavailable. A fork
	// copies the documents its steps name with it, so it owns them past its
	// origin's purge.
	Copy(ctx context.Context, fromSessionID, toSessionID, ref string) error
	// DeleteSession removes every artifact of a session and returns how many.
	DeleteSession(ctx context.Context, sessionID string) (int, error)
}

// ValidateArtifactCopy is the semantic validation of a Copy's homes, shared
// by every implementation.
func ValidateArtifactCopy(from, to string) error {
	var details []Detail
	if from == "" {
		details = append(details, FieldDetail("from", "required", "the source home is required"))
	}
	if to == "" {
		details = append(details, FieldDetail("to", "required", "the destination home is required"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact copy", details...)
	}
	return nil
}

// ValidateArtifactPut is the semantic validation shared by every
// implementation; the edge only checks shape.
func ValidateArtifactPut(sessionID, mime string, data []byte) error {
	var details []Detail
	if sessionID == "" {
		details = append(details, FieldDetail("session_id", "required", "session id is required"))
	}
	if mime == "" {
		details = append(details, FieldDetail("mime", "required", "mime type is required"))
	}
	if len(data) == 0 {
		details = append(details, FieldDetail("data", "required", "artifact is empty"))
	}
	if len(details) > 0 {
		return Invalid("invalid artifact", details...)
	}
	return nil
}
