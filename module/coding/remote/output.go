package remote

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// The daemon pages a process's output by byte, 30,000 a call; the actor's
// tools page it by line. The translation reads bytes and cuts lines, and
// reads no more than ScanBytes of one process's output in a call: past that it
// refuses, saying to name a range that ends sooner.
const (
	// ScanBytes is the most of a process's output one operation reads.
	ScanBytes = 1 << 20
	// outputPage is the daemon's page of process_output.
	outputPage = 30_000
	// DefaultOutputLines is how many lines process output shows when it is
	// asked for no more (the actor's tool says 100).
	DefaultOutputLines = 100
	// CodeOutputScan is an output past ScanBytes that the range asked for
	// cannot be read out of.
	CodeOutputScan = "req.too_large.process_output"
)

// keptOutput is what was read of a process's output from its start.
type keptOutput struct {
	state    string
	dropped  int64
	total    int64
	lines    []string // whole lines (the unfinished last one included when the output is complete)
	complete bool     // every kept byte was read
}

// readKept reads a process's kept output from its start, until the output
// ends, or stopLines whole lines are in hand (0: all of it), or ScanBytes
// were read (then complete is false: what was read is a prefix).
func (r *run) readKept(process string, stopLines int) (keptOutput, error) {
	var out keptOutput
	var buf strings.Builder
	var off int64
	for {
		res, err := r.invoke("process_output", map[string]any{"process": process, "offset": off, "limit": outputPage}, false, false)
		if err != nil {
			return out, err
		}
		var d processOutputResult
		if err := into("process_output", res, nil, &d); err != nil {
			return out, err
		}
		out.state, out.dropped, out.total = d.State, d.DroppedBytes, d.TotalBytes
		buf.WriteString(d.Output)
		if !d.Cut {
			out.complete = true
			break
		}
		if stopLines > 0 && strings.Count(buf.String(), "\n") >= stopLines {
			break
		}
		if buf.Len() >= ScanBytes {
			break
		}
		off = d.NextOffset
	}
	text := buf.String()
	if !out.complete {
		// a prefix: only the lines it holds whole; one that holds none is a
		// single line longer than what is read, kept as the line it begins
		// (shown cut, with the marker of a long line)
		if i := strings.LastIndexByte(text, '\n'); i >= 0 {
			text = text[:i+1]
		}
	}
	if text != "" {
		out.lines = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	return out, nil
}

// numbered is lines from..to (1-based, at most limit) as a read shows them,
// `N: text`, with the notice a read ends on when more follows.
func numbered(ls []string, from, limit int) (text string, first, last int) {
	const byteCap = 64 << 10
	end := min(from-1+limit, len(ls))
	w := len(strconv.Itoa(end))
	var b strings.Builder
	n, size := 0, 0
	for i := from - 1; i < end; i++ {
		l := cutLine(ls[i])
		ln := w + 2 + len(l) + 1
		if size+ln > byteCap && n > 0 {
			break
		}
		fmt.Fprintf(&b, "%*d: %s\n", w, i+1, l)
		size += ln
		n++
	}
	return b.String(), from, from + n - 1
}

// lineChars is how long a line is shown: past it a line is cut with a marker,
// as the engine cuts one (its read, its process output): the rule matched is
// files.cutLine of the engine, 2,000 characters and " … [line cut at 2000
// characters]".
const lineChars = 2000

func cutLine(l string) string {
	if len(l) <= lineChars || utf8.RuneCountInString(l) <= lineChars {
		return l
	}
	n := 0
	for i := range l {
		if n == lineChars {
			return l[:i] + fmt.Sprintf(" … [line cut at %d characters]", lineChars)
		}
		n++
	}
	return l
}

// tailKept reads the last want lines of a process's output without reading
// the output that comes before them: the host's own tail (process_output with
// no offset is the last 30,000 bytes) and, when those hold fewer lines, the
// bytes before, a page at a time, up to ScanBytes. complete says the lines
// begin at the first kept byte, so they can be numbered; else they are the
// last lines of an output that goes on before them. A tail with no newline in
// it is one line, the end of a longer one.
func (r *run) tailKept(process string, want int) (keptOutput, error) {
	var out keptOutput
	var text string
	args := map[string]any{"process": process, "limit": outputPage}
	read := 0
	atStart := false
	for {
		res, err := r.invoke("process_output", args, false, false)
		if err != nil {
			return out, err
		}
		var d processOutputResult
		if err := into("process_output", res, nil, &d); err != nil {
			return out, err
		}
		out.state, out.dropped, out.total = d.State, d.DroppedBytes, d.TotalBytes
		text = d.Output + text
		read += len(d.Output)
		atStart = d.Offset <= d.DroppedBytes
		need := want
		if !atStart {
			need++ // the first line of a window that starts inside one is not whole
		}
		if atStart || strings.Count(text, "\n") >= need || read >= ScanBytes || len(d.Output) == 0 {
			break
		}
		next := max(d.DroppedBytes, d.Offset-outputPage)
		args = map[string]any{"process": process, "offset": next, "limit": d.Offset - next}
	}
	if text == "" {
		out.complete = atStart
		return out, nil
	}
	ls := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if !atStart && len(ls) > 1 {
		ls = ls[1:]
	}
	if len(ls) > want && !atStart {
		ls = ls[len(ls)-want:]
	}
	out.lines, out.complete = ls, atStart
	return out, nil
}

// scanRefusal is the refusal for a range that reaches past what one call reads.
func scanRefusal(what string) error {
	return domain.New(CodeOutputScan, fmt.Sprintf("%s lies past the first %d bytes of the output, more than one call reads. "+
		"Name a range that ends sooner (offset and limit from the start), or read the output through the command: shell with tail or grep on a file it wrote.", what, ScanBytes)).WithRetryable(false)
}

// ---- one-shot check of a process's output for a pattern -----------------------------------------

// OutputCheck is the answer of CheckOutput.
type OutputCheck struct {
	// Matched says a whole line after the cursor matches: Line is the first
	// such line and LineOffset the byte where it begins; Cursor is the byte
	// after it (look from there for the next).
	Matched    bool
	Line       string
	LineOffset int64
	// Cursor is where the next check begins: after the matched line, or after
	// the last whole line read when none matched (a line not yet ended is
	// looked at again once it has).
	Cursor int64
	// State and Exit are the process as it is now; Exit is nil while it runs.
	State string
	Exit  *int
	// Reason is why it was killed or lost.
	Reason string
}

// CheckOutput asks, at once, whether the process has printed a line matching
// pattern (RE2) since byte cursor: it never waits. It is the one-shot check the
// module's polling calls for a wait on a pattern, since the daemon's own wait
// blocks inside the call and takes no timeout. Reads are bounded by ScanBytes.
func (c *Client) CheckOutput(ctx context.Context, process, pattern string, cursor int64) (OutputCheck, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return OutputCheck{}, domain.Invalid("the pattern does not compile (RE2 syntax): "+err.Error(), domain.FieldDetail("pattern", "format.regexp", err.Error()))
	}
	r := &run{c: c, ctx: ctx}
	var chk OutputCheck
	chk.Cursor = cursor
	off := cursor
	var scanned int
	var carry string // the unfinished last line of the page before
	carryAt := off
	for {
		res, err := r.invoke("process_output", map[string]any{"process": process, "offset": off, "limit": outputPage}, false, false)
		if err != nil {
			return OutputCheck{}, err
		}
		var d processOutputResult
		if err := into("process_output", res, nil, &d); err != nil {
			return OutputCheck{}, err
		}
		chk.State = d.State
		if d.Exit != nil {
			chk.Exit = d.Exit
		}
		chk.Reason = d.Reason
		if carry == "" {
			carryAt = d.Offset // output dropped from the start begins later than the cursor
		}
		text := carry + d.Output
		pos := carryAt
		for {
			i := strings.IndexByte(text, '\n')
			if i < 0 {
				break
			}
			line := text[:i]
			if re.MatchString(line) {
				chk.Matched, chk.Line, chk.LineOffset, chk.Cursor = true, line, pos, pos+int64(i)+1
				return chk, nil
			}
			pos += int64(i) + 1
			text = text[i+1:]
		}
		chk.Cursor = pos
		carry, carryAt = text, pos
		scanned += len(d.Output)
		if !d.Cut {
			// the last line with no newline is never matched, as a local engine
			// matches whole lines only (what a process printed before it ended
			// with no newline is not a line the engine's wait sees): the cursor stays
			// at its start
			return chk, nil
		}
		if scanned >= ScanBytes {
			break // what follows is looked at by the next check, from the cursor
		}
		off = d.NextOffset
	}
	return chk, nil
}
