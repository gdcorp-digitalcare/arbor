package domain

import "encoding/json"

// NoteClosed is the note a store writes on the step row of a commit that
// closed actors by a terminate: the ids of the actors the commit moved to
// closing, as a JSON array of strings, in the order the commit closed them
// (docs/bugs.md K-11). The set is known only inside the commit: the targets
// of the step's terminate sends, each followed by its live descendants (the
// subtree walk, parents before children, level by level, oldest first); then,
// for an actor that was closing already, the children it spawned in the
// step; then the live descendants of the actor's own close. The step's own
// row would otherwise name none of them (the kernel's terminate rows are
// each from the actor to itself). A commit that closes nothing carries no
// such note. The runtime never writes it: a store appends it to the notes
// the step brought, last. A fork or an import re-keys it (RekeyNotes).
const NoteClosed = "arbor.closed"

// ClosedNote is the NoteClosed note of ids (none for no ids).
func ClosedNote(ids []string) (Note, bool) {
	if len(ids) == 0 {
		return Note{}, false
	}
	body, _ := json.Marshal(ids)
	return Note{Type: NoteClosed, Body: body}, true
}

// WithClosed is notes with the NoteClosed note of ids appended; notes when
// ids is empty.
func WithClosed(notes []Note, ids []string) []Note {
	n, ok := ClosedNote(ids)
	if !ok {
		return notes
	}
	out := make([]Note, 0, len(notes)+1)
	out = append(out, notes...)
	return append(out, n)
}

// ClosedOf is the actors a step's notes record it closed (nil when none).
func ClosedOf(notes []Note) []string {
	for _, n := range notes {
		if n.Type != NoteClosed {
			continue
		}
		var ids []string
		if json.Unmarshal(n.Body, &ids) == nil && len(ids) > 0 {
			return ids
		}
	}
	return nil
}
