package quality

import (
	"context"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// MaxKeptTranscript bounds the transcript a replay's row and a case keep
// (64 KiB): past it, KeepTranscript cuts the head.
const MaxKeptTranscript = 64 << 10

// KeepTranscript is text bounded to MaxKeptTranscript bytes: whole when it
// fits; else its first line (what the ledger is), a line saying how much
// was cut, and as much of its end as fits, from a line's start. The end
// is what is kept because the window, the part graded, closes the
// transcript.
func KeepTranscript(text string) string {
	if len(text) <= MaxKeptTranscript {
		return text
	}
	head, _, _ := strings.Cut(text, "\n")
	head += "\n"
	if len(head) > MaxKeptTranscript/4 {
		head = ""
	}
	// the cut's own line is at most this long
	const noteRoom = 96
	room := MaxKeptTranscript - len(head) - noteRoom
	tail := text[len(text)-room:]
	if i := strings.IndexByte(tail, '\n'); i >= 0 && i+1 < len(tail) {
		tail = tail[i+1:]
	}
	cut := len(text) - len(head) - len(tail)
	return head + fmt.Sprintf("(… %d bytes of earlier steps are cut: a kept transcript is at most %d bytes)\n", cut, MaxKeptTranscript) + tail
}

// windowTranscript renders snap past its point as a judge reads a slice
// (match.Transcript): every step, the window from the first row past the
// point (in the session's own positions; a fork's copied rows are its
// prefix) to the last, the whole session's; bounded by KeepTranscript.
func windowTranscript(snap domain.SessionSnapshot, point int64) string {
	past := domain.PastPoint(point, snap.Session.ForkedFrom != nil)
	var last int64
	from := int64(-1)
	for _, e := range snap.Entries {
		last = max(last, e.Pos)
		if past(e) && (from < 0 || e.Pos < from) {
			from = e.Pos
		}
	}
	if from < 0 {
		from = last + 1
	}
	s := match.Slice{From: from, To: max(last, from), Fork: point, Partial: snap.Session.Status != domain.SessionClosed}
	return KeepTranscript(match.Transcript(snap.Agents, snap.Entries, snap.Outside, s, match.Context{}))
}

// originalTranscript is a case's original as its cut reads it: its slice
// when it has one, else everything past its point; "" when the node holds
// no host or the session is not found.
func (m *Module) originalTranscript(ctx context.Context, app string, c Case) (string, error) {
	if m.d.Host == nil || c.Origin.Session == "" {
		return "", nil
	}
	rd, err := m.d.Host.Snapshot(ctx, c.Origin.Session)
	switch {
	case domain.HasCode(err, "not_found"):
		return "", nil
	case err != nil:
		return "", err
	case rd.Snapshot.Session.App != app:
		return "", domain.NotFound("session", c.Origin.Session)
	}
	snap := rd.Snapshot
	if c.Slice != nil {
		return KeepTranscript(match.Transcript(snap.Agents, snap.Entries, snap.Outside, *c.Slice, match.Context{})), nil
	}
	return windowTranscript(snap, c.Origin.At), nil
}
