package domain

import (
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// Error codes of archiving (docs/2026-10-04-design-archive.md).
const (
	// CodeArchiveStale refuses to archive a session whose ledger head moved
	// past the position its archive was read at (a fact appended after the
	// read): read it again and write a new archive.
	CodeArchiveStale = "conflict.archive_stale"
	// CodeSessionArchived refuses a write to an archived session: its rows
	// are in its archive file, and only its row is left to change (a purge).
	CodeSessionArchived = "conflict.session_archived"
)

// ArchiveStale is the refusal to archive sessionID at head when its head
// is now at.
func ArchiveStale(sessionID string, head, at int64) *Error {
	return New(CodeArchiveStale, fmt.Sprintf("session %q moved since its archive was read (read at %d, now at %d): read it again", sessionID, head, at))
}

// ErrSessionArchived is the refusal of a write to an archived session.
func ErrSessionArchived(sessionID string) *Error {
	return New(CodeSessionArchived, fmt.Sprintf("session %q is archived: it takes no more writes (purge it to remove it)", sessionID))
}

// SessionArchive is an archived session's record on its row
// (Session.Archive): where its archive file is in the session's home in
// the blob store (Ref, an ArtifactStore ref), its size, the ledger head it
// was read at, and when the session was archived.
type SessionArchive struct {
	Ref  string    `json:"ref"`
	Size int64     `json:"size"`
	Head int64     `json:"head"`
	At   time.Time `json:"at"`
	// Outcome is how the session ended (OutcomeOf its ledger at the
	// archive), kept on the row so a listing tells it without opening
	// the file; nil when the close wrote none.
	Outcome *Outcome `json:"outcome,omitempty"`
}

// ArchiveMime is the media type of an archive file in the blob store:
// gzip-compressed JSON Lines.
const ArchiveMime = "application/vnd.arbor.archive+gzip"

// Archive is a session as its archive file holds it (docs/2026-10-04-design-archive.md
// §2): the session row and the head it was read at, every actor as it
// ended, every binding, the whole ledger in position order, the session's
// exchange with the outside (the outbox read's rows, which the ledger's rows
// alone do not say: an emit's audience, which stream carried it), each
// actor's own ledger (Index: which rows each actor's steps wrote, at which
// index, which the ledger's rows alone do not say either; an import gives
// its actors their own ledgers from it), and what each module the app used
// kept for it.
type Archive struct {
	Version  int
	Session  Session
	Head     int64
	Actors   []Agent
	Bindings []Binding
	Entries  []LedgerEntry
	Index    []ActorIndexRow
	Outside  []OutsideEntry
	Modules  []ModuleExport
	// States are the state documents its steps name (StateHashesOf its
	// ledger), each once, in the order the steps first name them: what the
	// session's home in the blob store kept (StateDocument), so an import
	// restores a step's state with its rows.
	States []StateDoc
}

// StateDoc is one state document as an archive holds it: the hash its
// steps name and the document (StateDocument's bytes).
type StateDoc struct {
	SHA256   string          `json:"sha256"`
	Document json.RawMessage `json:"document"`
}

// StateHashesOf is the state hashes the step rows of entries name (each
// step's state and the state before it, StateChangeOf), each once, in the
// order they first appear.
func StateHashesOf(entries []LedgerEntry) []string {
	seen := map[string]bool{}
	var out []string
	add := func(h string) {
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	for _, e := range entries {
		if e.Step == nil {
			continue
		}
		if ch, ok := StateChangeOf(e.Step.Notes); ok {
			add(ch.Before)
			add(ch.SHA256)
		}
	}
	return out
}

// ModuleExport is what one module kept for a session, as it exports it.
type ModuleExport struct {
	Module string          `json:"module"`
	Data   json.RawMessage `json:"data"`
}

// ArchiveCodec writes and reads archive files (package archive): Encode
// streams a to w, Decode reads one back whole from r.
type ArchiveCodec interface {
	Encode(w io.Writer, a Archive) error
	Decode(r io.Reader) (Archive, error)
	// ActorIDs is the ids of the actors a stored file names, from any
	// version of the format (what a purge asks of a file Decode refuses as
	// another version).
	ActorIDs(r io.Reader) ([]string, error)
}

// ArchiveVersionError is a file of the archive format at another version than
// the node reads (archive.VersionError). The codec returns it, wrapped, in its
// refusal; a caller tells it by its type (errors.As) and never by its text.
type ArchiveVersionError struct {
	Found int // the version the file's header names
	Reads int // the version the node reads
}

func (e *ArchiveVersionError) Error() string {
	return fmt.Sprintf("version %d (this node reads version %d)", e.Found, e.Reads)
}
