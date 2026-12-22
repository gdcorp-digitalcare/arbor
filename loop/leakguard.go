package loop

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"unsafe"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The leaked-call guard (model.md §6 "Tool guardrails", tasks 29c): the
// final reply is screened for tool calls printed as text (leaked.go)
// before it goes to the outbox. guardrails.leaked_calls decides:
//
//   - retry (the default): a reply holding a call the model should have
//     made (leakCall: a tag or object carrying a tool's arguments, a call
//     described in prose) is discarded (the journal keeps it: it is what
//     the model said), the next request carries LeakedCallNote (and, for a
//     call described in prose, "You described a call to <tool> in text;
//     make the call."), and the model is asked once more; that call counts
//     against the turn's steps. A retry that leaks again is stripped.
//   - strip: never retried; the reply goes out without the leaked calls (a
//     described call's whole line).
//   - off: the reply goes out as written.
//
// Whatever the mode (but off), a block that is not a call is never retried
// (live RPG third run N7: 10 of 10 retries of an `<ask>` block leaked
// again, each turn two model calls): a prose tag (leakProse: ask) is
// unwrapped, its text kept, a secret tag (leakSecret: secret, secrets,
// a declared note key) is removed whole, and a call template's tag
// standing alone (leakStray: `<tools>`) is removed.
//
// Each leaked block is a guardrail_leaked_call ledger event naming its tag
// (or tool), its size and what was done (retried, stripped, unwrapped),
// never its content. While
// streaming, a segment that begins like a tag or a JSON object, and a line
// that may describe a call, is held back until it is classified
// (leakFilter), so a leaked block never reaches the delta stream; when a discarded reply had streamed text, a
// `retract` outbox event {chars, reason: leaked_call, epoch} withdraws it
// (without its text, which would repeat the reply on the outbox). The
// closing call (max_steps, a cycle stop) and a resumed reply are stripped,
// never retried.

// LeakedCallNote is what the model is told on the retry.
const LeakedCallNote = "Your last reply printed a tool call as text instead of calling the tool. Call the tool, or answer without it; never write a tool call, its JSON or its tags in your reply."

// leakedCallNote is the retry's note: LeakedCallNote, and for each tool
// whose call the reply described in prose, "You described a call to <tool>
// in text; make the call."
func leakedCallNote(described []string) string {
	note := LeakedCallNote
	for _, name := range described {
		note += " You described a call to " + name + " in text; make the call."
	}
	return note
}

// ReasonLeakedCall is the retract reason of a reply discarded for a
// leaked call.
const ReasonLeakedCall = "leaked_call"

// leakState is the guard's state for one turn.
type leakState struct {
	retried   bool     // the turn has spent its one retry
	note      bool     // the next request carries LeakedCallNote
	described []string // the tools the retried reply described calls of, for the note
	streamed  int      // bytes the current model call streamed to the client
}

// leakMode is the agent's guardrails.leaked_calls, retry when unset.
func (r *run) leakMode() string {
	if r.tools == nil || r.tools.rails == nil {
		return domain.LeakedCallsRetry
	}
	return r.tools.rails.cfg.LeakedCallsMode()
}

// leakNames is what a leaked call of this agent may be named by: every
// tool on its table, and the note keys they write under.
func (r *run) leakNames() leakNames {
	n := leakNames{tools: map[string]bool{}, keys: map[string]bool{}, params: map[string]map[string]bool{}}
	if r.tools != nil {
		for _, t := range r.tools.list() {
			n.tools[t.Name] = true
			if ps := paramNames(t.Parameters); ps != nil {
				n.params[t.Name] = ps
			}
			for _, k := range t.Keys {
				n.keys[k] = true
			}
		}
	}
	return n
}

// screenReply is the final reply as it may go out: unchanged, stripped of
// leaked calls, or (retry true) discarded for one more model call, which
// mayRetry allows only on the turn's ordinary calls.
func (r *run) screenReply(ctx context.Context, text string, mayRetry bool) (reply string, retry bool) {
	out, leaks, retry := r.leakVerdict(text, mayRetry)
	if len(leaks) == 0 {
		return text, false
	}
	var actions []string
	for _, l := range leaks {
		action := leakAction(l, retry)
		if !slices.Contains(actions, action) {
			actions = append(actions, action)
		}
		r.b.stageEvent(domain.LedgerEventGuardrailLeakedCall, domain.GuardrailLeakedCallPayload{AgentID: r.agent.ID, Tag: l.Name, Bytes: l.End - l.Start, Action: action})
	}
	r.b.audit(map[string]any{"event": "guardrail.leaked_call", "blocks": len(leaks), "actions": actions})
	r.log.WarnContext(ctx, "the leaked-call guard changed a reply", slog.Int("blocks", len(leaks)), slog.String("actions", strings.Join(actions, ",")))
	if retry {
		r.leak.retried, r.leak.note = true, true
		r.leak.described = nil
		for _, l := range leaks {
			if l.Described && !slices.Contains(r.leak.described, l.Name) {
				r.leak.described = append(r.leak.described, l.Name)
			}
		}
		if r.leak.streamed > 0 && r.req.Turn.Deltas != nil && r.cfg.exposure.ExposesRetract() {
			r.b.emit("retract", map[string]any{"chars": r.leak.streamed, "reason": ReasonLeakedCall, "epoch": r.agent.Epoch})
		}
		return "", true
	}
	return out, false
}

// leakVerdict is what the guard would do with a reply, deciding nothing:
// the reply as screened, the leaked blocks, and whether it is asked again.
func (r *run) leakVerdict(text string, mayRetry bool) (out string, leaks []leakedCall, retry bool) {
	mode := r.leakMode()
	if mode == domain.LeakedCallsOff || text == "" {
		return text, nil, false
	}
	out, leaks = screenLeaks(text, r.leakNames())
	if len(leaks) == 0 {
		return text, nil, false
	}
	// only a call the model should have made is worth another model call
	retry = mode == domain.LeakedCallsRetry && mayRetry && !r.leak.retried &&
		slices.ContainsFunc(leaks, func(l leakedCall) bool { return l.Kind == leakCall })
	return out, leaks, retry
}

// leakAction is what the guard did with one leaked block: the whole reply
// retried, or the block unwrapped (a prose tag) or stripped.
func leakAction(l leakedCall, retry bool) string {
	switch {
	case retry:
		return domain.LeakedCallRetried
	case l.Kind == leakProse:
		return domain.LeakedCallUnwrapped
	default:
		return domain.LeakedCallStripped
	}
}

// leakFilter is the call's streaming hold-back, or nil when the call does
// not stream. It starts the call's streamed count. The control tokens are
// always held back (ctlFilter); the leaked-call stages only when the guard
// is on.
func (r *run) leakFilter(req model.Request) *leakFilter {
	r.leak.streamed = 0
	if !req.Stream || r.req.Turn.Deltas == nil {
		return nil
	}
	if r.leakMode() == domain.LeakedCallsOff {
		return &leakFilter{}
	}
	return newLeakFilter(r.leakNames())
}

// leakFilter holds streamed text back until it is classified, in three
// stages: the control tokens of a chat template (ctlFilter), then blocks (a
// character that may open a leaked tag or object: `<`, `{`, a code fence's
// opening line) and then lines (a line that may describe a call, outside
// the fences the blocks stage read). A leaked block or line is dropped,
// anything else is forwarded as it was. The final reply is screened again
// whole (screenReply); this only keeps the bytes off the stream. A filter
// of the control tokens alone (guard off) has no blocks and lines stage.
type leakFilter struct {
	ctl    ctlFilter
	guard  bool
	blocks blockFilter
	lines  lineFilter
}

func newLeakFilter(n leakNames) *leakFilter {
	f := &leakFilter{guard: true, blocks: blockFilter{n: n}, lines: lineFilter{idents: n.identTools(), params: n.params}}
	f.lines.fences = &f.blocks.fences
	return f
}

// push takes a delta and returns what may be streamed now.
func (f *leakFilter) push(delta string) string {
	s := f.ctl.push(delta)
	if !f.guard {
		return s
	}
	return f.lines.push(f.blocks.push(s), false)
}

// flush returns what is still held at the end of the response, less any
// leaked block or line.
func (f *leakFilter) flush() string {
	tail := f.ctl.flush()
	if !f.guard {
		return tail
	}
	return f.lines.push(f.blocks.push(tail)+f.blocks.flush(), true)
}

// reset drops what is held (the provider retracted the stream).
func (f *leakFilter) reset() {
	f.ctl.reset()
	if !f.guard {
		return
	}
	f.blocks.reset()
	f.lines = lineFilter{idents: f.lines.idents, params: f.lines.params, fences: f.lines.fences}
}

// blockFilter holds streamed text back from a character that may open a
// leaked tag or object until the segment is classified. It screens in the
// final screen's stages (screenLeaks): a closed prose block is unwrapped in
// place and its text, with what follows it, classified in turn.
type blockFilter struct {
	n    leakNames
	buf  string
	base int              // the offset of buf in the text the indexes read
	ix   indexes          // buf's bracket indexes (reading)
	back *strings.Builder // where buf grows in place (appendHeld)
	// fenceCh and fenceRun are the code fence (fenceOpener) the head is
	// inside, a sample forwarded as it comes; fenceCh is 0 outside one.
	// closer follows the fence's current line.
	fenceCh  byte
	fenceRun int
	closer   fenceCloser
	// fences are the code fences that are samples, by where they are in
	// what was forwarded (out bytes so far): the line stage leaves them
	// alone, as the final screen's described stage does. One still open
	// ends at -1.
	fences []span
	out    int
	// lead is the indentation before the head on its line (indentBefore):
	// its spaces, -1 once anything else went (a prose block's tags, dropped
	// unread, do not count, as the final screen's next stage never sees
	// them). spans are the inline code spans of the head's line; breaks
	// are where a prose block unwrapped in place had its closing tag, ahead
	// of the head (ascending): a backtick run ends there, as the final
	// screen reads it (findLeakedBlocks' breaks).
	lead   int
	spans  codeSpans
	breaks []int
	// asks are the prose blocks streamed past maxTextTag before they
	// closed, by name (lower case), innermost last: their opening tags were
	// dropped, their closing tags are dropped when they come. Each counts
	// the same-name tags opened inside it since and not closed.
	asks map[string][]int
}

// push takes a delta and returns what may be streamed now.
func (f *blockFilter) push(delta string) string {
	f.buf = appendHeld(&f.back, f.buf, delta)
	return f.drain(false)
}

// appendHeld is buf with delta appended. buf grows in place in *back
// while it is what *back holds past what went from its head, so a text
// held across n deltas is copied once in all, not once per delta (`buf +=
// delta` copied the whole held text on every delta: an open tool tag held
// to maxCallHold and streamed a byte at a time cost deltas times held
// bytes). *back starts afresh when buf is not its tail (a held text
// rewritten, a prose block unwrapped) or when more of it went from the
// head than is held, so what went is copied at most once more.
func appendHeld(back **strings.Builder, buf, delta string) string {
	if buf == "" {
		*back = nil
		return delta // nothing held: delta stands alone, uncopied
	}
	b := *back
	if b != nil {
		s := b.String()
		gone := len(s) - len(buf)
		if gone < 0 || gone > len(buf) || unsafe.StringData(s[gone:]) != unsafe.StringData(buf) {
			b = nil
		}
	}
	if b == nil {
		b = &strings.Builder{}
		b.Grow(2 * (len(buf) + len(delta)))
		b.WriteString(buf)
		*back = b
	}
	b.WriteString(delta)
	s := b.String()
	return s[len(s)-len(buf)-len(delta):]
}

// flush returns what is still held at the end of the response, less any
// leaked block.
func (f *blockFilter) flush() string { return f.drain(true) }

// reset drops what is held (the provider retracted the stream).
func (f *blockFilter) reset() { *f = blockFilter{n: f.n} }

// reading is what is held, for the detector.
func (f *blockFilter) reading(end bool) reading {
	return reading{text: f.buf, base: f.base, final: end, ix: &f.ix}
}

// consume takes n bytes off the head (forwarded or dropped), counting the
// tags they hold for the open asks.
func (f *blockFilter) consume(n int) {
	if len(f.asks) > 0 {
		f.count(n)
	}
	f.follow(n)
	f.buf, f.base = f.buf[n:], f.base+n
	for len(f.breaks) > 0 && f.breaks[0] < f.base {
		f.breaks = f.breaks[1:]
	}
}

// follow reads the head's n bytes, about to go, for the line the head is
// on: its indentation and its inline code spans.
func (f *blockFilter) follow(n int) {
	s := f.buf[:n]
	if k := strings.LastIndexByte(s, '\n'); k >= 0 {
		s, f.lead = s[k+1:], 0
	}
	if f.lead >= 0 {
		if strings.TrimLeft(s, " ") == "" {
			f.lead += len(s)
		} else {
			f.lead = -1
		}
	}
	for to := f.base + n; ; {
		f.spans.read(f.buf[:n], f.base, false)
		if !f.spans.ended || f.spans.end >= to {
			return
		}
		next := f.spans.end + 1 // its newline goes: the next line's spans
		f.spans = codeSpans{start: next, scanned: next, breaks: f.breaks}
	}
}

// unwrapped follows the prose block l at the head, unwrapped in place, for
// the runs ahead: they are read again, and its closing tag's place is a
// break (the breaks after its tags move back with the text).
func (f *blockFilter) unwrapped(l leakedCall) {
	bs := append(f.breaks, f.base+l.InEnd-l.InStart)
	for k, b := range f.breaks {
		switch r := b - f.base; {
		case r >= l.End:
			bs[k] = b - (l.End - l.InEnd + l.InStart)
		case r >= l.InStart:
			bs[k] = b - l.InStart
		}
	}
	slices.Sort(bs)
	f.breaks = slices.Compact(bs)
	f.cut()
}

// cut has the spans read again from the head (the text ahead changed).
func (f *blockFilter) cut() {
	f.spans.cut(f.base)
	f.spans.breaks = f.breaks
}

// inlineAt reports whether the head sits inside an inline code span;
// decided is false while a run before it on its line may still be closed.
// The line is read ahead of the head only when what went before does not
// tell.
func (f *blockFilter) inlineAt(end bool) (in, decided bool) {
	if f.spans.open == 0 {
		if in, ok := f.spans.inside(f.base); ok {
			return in, true
		}
	}
	f.spans.read(f.buf, f.base, end)
	return f.spans.inside(f.base)
}

// drop takes n bytes off the head unread: a prose block's tag, which the
// final screen's next stage never sees.
func (f *blockFilter) drop(n int) {
	f.cut()
	f.buf, f.base = f.buf[n:], f.base+n
}

// count follows the head's n bytes for the open asks: an opening tag of an
// open ask's name raises the innermost one's depth, a closing tag lowers
// it, or, at depth zero, closes it (its closing tag went out inside a
// forwarded or dropped segment).
func (f *blockFilter) count(n int) {
	for p := 0; p < n; p++ {
		k := strings.IndexByte(f.buf[p:n], '<')
		if k < 0 {
			return
		}
		p += k
		for name, depths := range f.asks {
			top := len(depths) - 1
			switch closing, opening := tagAt(f.buf[p:], name); {
			case opening:
				depths[top]++
			case closing && depths[top] > 0:
				depths[top]--
			case closing:
				f.closed(name)
			}
		}
	}
}

// closed ends the innermost open ask of name.
func (f *blockFilter) closed(name string) {
	if d := f.asks[name]; len(d) > 1 {
		f.asks[name] = d[:len(d)-1]
	} else {
		delete(f.asks, name)
	}
}

func (f *blockFilter) drain(end bool) string {
	var out strings.Builder
	forward := func(n int) {
		out.WriteString(f.buf[:n])
		f.out += n
		f.consume(n)
	}
	for f.buf != "" {
		if f.fenceCh != 0 {
			// a sample streams as it comes; each line ended is read for
			// whether it closed the fence
			nl := strings.IndexByte(f.buf, '\n')
			if nl < 0 {
				f.closer.feed(f.buf, f.fenceCh)
				forward(len(f.buf))
				break
			}
			if f.closer.feed(f.buf[:nl], f.fenceCh); f.closer.closes(f.fenceRun) {
				f.fenceCh = 0
				f.fences[len(f.fences)-1].end = f.out + nl // the sample, still open, is the last
			}
			f.closer = fenceCloser{}
			forward(nl + 1)
			continue
		}
		i := strings.IndexAny(f.buf, "<{`~")
		if i < 0 {
			forward(len(f.buf))
			break
		}
		forward(i)
		n, decided := f.classify(end)
		if !decided {
			break
		}
		switch {
		case n > 0:
			forward(n)
		case n < 0:
			f.consume(-n) // a leaked block: dropped
		} // n == 0: buf changed at its head (a prose block unwrapped), classified next
	}
	return out.String()
}

// classify decides the held segment at the head of buf: n > 0 forwards n
// bytes (not a leak), n < 0 drops -n bytes (a leak), n == 0 (decided) has
// changed the head (a prose block unwrapped: its tags gone, its text to be
// classified in turn); decided is false while more text is needed (never
// at the end).
func (f *blockFilter) classify(end bool) (n int, decided bool) {
	b := f.buf
	switch b[0] {
	case '`', '~':
		return f.classifyRun(end)
	case '<':
		if n, decided, ok := f.closeAsk(end); ok {
			return n, decided
		}
		inline, known := f.inlineAt(end)
		if l, held, ok := f.innerProse(end); ok && !(known && inline) {
			if held || (!known && len(b) <= maxTextTag) {
				return 0, false // held until it closes, and its line tells whether it is code
			}
			if known {
				// the final screen unwraps every prose block before it reads
				// the tags: a call tag around one is read without it
				// (screenLeaks)
				f.unwrapInner(l)
				return 0, true
			}
		}
		if !known && len(b) <= maxTextTag {
			if m := tagNameRE.FindStringSubmatchIndex(b); m != nil {
				if _, text := f.n.textKind(b[m[2]:m[3]]); text && opensTag(b, b[m[2]:m[3]]) {
					return 0, false // a text tag: held until its line tells whether it is code
				}
			}
			if s := strayTagRE.FindStringSubmatch(b); s != nil && genericCallTags[strings.ToLower(s[1])] {
				return 0, false // a call template's tag: held until its line tells whether it is code
			}
		}
		rd := f.reading(end)
		if l, ok := tagLeak(rd, 0, f.n, false, !inline); ok && (end || l.End < len(b) || l.Kind == leakStray || closedTag(b[:l.End], l.Name)) {
			if l.Kind == leakProse {
				// the held text changes: the indexes and what was read
				// ahead of the head start afresh
				f.buf, f.ix = b[l.InStart:l.InEnd]+b[l.End:], indexes{}
				f.unwrapped(l)
				return 0, true
			}
			return -l.End, true
		}
		if end {
			return 1, true
		}
		switch f.mayBecomeTag(rd, inline) {
		case tagHeld:
			return 0, false
		case tagStreams:
			// a prose block held to the cap: its opening tag goes, its text
			// streams, its closing tag goes when it comes
			m := tagNameRE.FindStringSubmatchIndex(b)
			if f.asks == nil {
				f.asks = map[string][]int{}
			}
			name := strings.ToLower(b[m[2]:m[3]])
			f.asks[name] = append(f.asks[name], 0)
			f.drop(m[1])
			return 0, true
		}
		return 1, true
	default: // '{'
		objEnd, ok := f.reading(end).object(0)
		if !ok {
			if end || len(b) > f.n.holdCap(b) {
				return 1, true // held to the cap: prose, or a call too long to hold (the limit)
			}
			return 0, false
		}
		if _, leak := namedCall(b[:objEnd], f.n); leak {
			return -objEnd, true
		}
		return objEnd, true
	}
}

// innerProse finds a prose block (`<ask>…</ask>`) opening right inside a
// call tag at the head (`<roll><ask>{…}</ask></roll>`; a tool's, a note
// key's that is no text tag, tool_call): the final screen unwraps every
// prose block first and reads the call tag around what is left, so the
// stream must too before it decides the head. ok says there is one (held:
// it has not closed yet, within maxTextTag); l is the closed block, its
// offsets in buf.
func (f *blockFilter) innerProse(end bool) (l leakedCall, held, ok bool) {
	b := f.buf
	m := tagNameRE.FindStringSubmatchIndex(b)
	if m == nil {
		return leakedCall{}, false, false
	}
	name := b[m[2]:m[3]]
	if _, text := f.n.textKind(name); text || !f.n.jsonTag(name) {
		return leakedCall{}, false, false
	}
	rest := strings.TrimLeft(b[m[1]:], " \t\r\n")
	at := len(b) - len(rest)
	im := tagNameRE.FindStringSubmatchIndex(rest)
	if im == nil {
		// a tag still being written right inside it: held until it tells
		if !end && strings.HasPrefix(rest, "<") && len(rest) < 256 && !strings.ContainsAny(rest[1:], "<>\n") {
			return leakedCall{}, true, true
		}
		return leakedCall{}, false, false
	}
	inner := rest[im[2]:im[3]]
	if kind, text := f.n.textKind(inner); !text || kind != leakProse || !opensTag(rest, inner) {
		return leakedCall{}, false, false
	}
	rd := f.reading(end)
	if l, ok := tagLeak(rd, at, f.n, false, true); ok {
		// read as the final screen reads it: a tag that is a call too (a
		// tool named ask) is a call, which the stream finds in its turn
		return l, false, l.Kind == leakProse
	}
	if _, closed, scanned := rd.closing(at, inner); !end && !closed && scanned-at <= maxTextTag {
		return leakedCall{}, true, true
	}
	return leakedCall{}, false, false
}

// unwrapInner unwraps the prose block l inside the head (innerProse): its
// tags go, its text stays where it was, and its tags' places are breaks
// (a backtick run ends there, as the final screen reads it).
func (f *blockFilter) unwrapInner(l leakedCall) {
	open, closing := l.InStart-l.Start, l.End-l.InEnd
	bs := append([]int(nil), f.breaks...)
	for k, b := range bs {
		switch r := b - f.base; {
		case r >= l.End:
			bs[k] = b - open - closing
		case r >= l.InStart:
			bs[k] = b - open
		case r > l.Start:
			bs[k] = f.base + l.Start
		}
	}
	bs = append(bs, f.base+l.Start, f.base+l.Start+(l.InEnd-l.InStart))
	slices.Sort(bs)
	f.breaks = slices.Compact(bs)
	f.buf, f.ix = f.buf[:l.Start]+f.buf[l.InStart:l.InEnd]+f.buf[l.End:], indexes{}
	f.cut()
}

// closeAsk drops an open ask's closing tag at the head of buf (ok true;
// decided false while it may still be one).
func (f *blockFilter) closeAsk(end bool) (n int, decided, ok bool) {
	b := f.buf
	for name, depths := range f.asks {
		if depths[len(depths)-1] > 0 {
			continue // only the innermost of a name may close, at depth zero
		}
		closing := "</" + name + ">"
		if hasPrefixFoldASCII(b, closing) {
			f.closed(name)
			f.drop(len(closing))
			return 0, true, true
		}
		if !end && len(b) < len(closing) && hasPrefixFoldASCII(closing, b) {
			return 0, false, true
		}
	}
	return 0, false, false
}

// classifyRun decides a run of backticks or tildes at the head: a code
// fence's opening line (fenceOpener) when it starts a line, past at most
// three spaces, decided on the whole line; otherwise it is forwarded (a
// backtick run is inline code, codeSpans, or text).
func (f *blockFilter) classifyRun(end bool) (n int, decided bool) {
	b := f.buf
	ch := b[0]
	brk := len(b) // a run ends where an unwrapped tag was
	for _, at := range f.breaks {
		if at > f.base {
			brk = min(brk, at-f.base)
			break
		}
	}
	run := 1
	for run < brk && b[run] == ch {
		run++
	}
	if f.lead < 0 || f.lead > 3 {
		return run, true // in a line
	}
	if run < 3 {
		if run == len(b) && !end {
			return 0, false // it may still grow into a fence
		}
		return run, true
	}
	nl := strings.IndexByte(b, '\n')
	line := b
	if nl >= 0 {
		line = b[:nl]
	}
	if ch == '`' && strings.IndexByte(line[run:], '`') >= 0 {
		return run, true // the line opens with an inline code span
	}
	if nl < 0 {
		switch {
		case end:
			f.sample(ch, run) // an unclosed fence: a sample
			return len(b), true
		case len(b) > maxTextTag:
			// too long to hold: a sample; the rest of its opening line
			// closes nothing
			f.sample(ch, run)
			f.closer.phase = 3
			return len(b), true
		}
		return 0, false
	}
	rest := strings.TrimLeft(b[nl+1:], " \t\r\n")
	if rest == "" && !end {
		return 0, false
	}
	if rest == "" || (rest[0] != '{' && rest[0] != '<') {
		f.sample(ch, run)
		return nl + 1, true // a code sample: it streams as it comes
	}
	fenceEnd, content, ok := fence(b, 0, ch, run, end)
	if !ok {
		if end {
			f.sample(ch, run)
			return len(b), true
		}
		if len(b) > f.n.holdCap(rest) {
			f.sample(ch, run) // too long to hold: a sample
			return nl + 1, true
		}
		return 0, false
	}
	if _, leak := wholeLeak(content, f.n, true); leak {
		return -fenceEnd, true
	}
	f.fences = append(f.fences, span{f.out - f.lead, f.out + fenceEnd})
	return fenceEnd, true
}

// sample opens a code fence that is a sample at the head (its opening
// line's indentation already forwarded): it streams as it comes, to the
// line that closes it.
func (f *blockFilter) sample(ch byte, run int) {
	f.fenceCh, f.fenceRun, f.closer = ch, run, fenceCloser{}
	f.fences = append(f.fences, span{f.out - f.lead, -1})
}

// closedTag reports whether block ends with name's closing tag.
func closedTag(block, name string) bool {
	closing := "</" + name + ">"
	return len(block) >= len(closing) && equalFoldASCII(block[len(block)-len(closing):], closing)
}

// tagHold is what the stream does with a `<` that is not a leak yet.
type tagHold int

const (
	tagForwarded tagHold = iota // it is not one: forwarded
	tagHeld                     // it may still become one: held
	tagStreams                  // a prose block held to the cap: its text streams
)

// mayBecomeTag decides the head of the held text, which is no leak yet: it
// could still grow into a leaked tag (a candidate name or the start of one,
// then nothing yet, an object not closed within the cap, or an object and
// the start of its closing tag; or a text tag whose closing tag may still
// come within the cap), or it is a prose tag held to the cap. inline says
// the head sits in an inline code span, where no text tag is.
func (f *blockFilter) mayBecomeTag(rd reading, inline bool) tagHold {
	b := rd.text
	m := tagNameRE.FindStringSubmatchIndex(b)
	if m == nil {
		// no complete opening tag yet: a name still being written
		j := 1
		for j < len(b) && (isNameByte(b[j]) || (j > 1 && (b[j] == '.' || b[j] == ':' || b[j] == '-'))) {
			j++
		}
		if j == 1 && len(b) > 1 {
			if !inline && mayBeStrayClosing(b) {
				return tagHeld // a call template's closing tag, still being written
			}
			return tagForwarded // `<` and no name: prose
		}
		if j < len(b) && b[j] != ' ' && b[j] != '>' && b[j] != '\t' {
			return tagForwarded
		}
		if len(b) < 256 && !strings.ContainsAny(b[1:], "<\n") {
			return tagHeld
		}
		return tagForwarded
	}
	name := b[m[2]:m[3]]
	kind, texts := f.n.textKind(name)
	texts = texts && !inline && opensTag(b, name)
	json := f.n.jsonTag(name)
	if !json && !texts {
		return tagForwarded
	}
	if texts {
		if _, closed, scanned := rd.closing(0, name); !closed {
			if scanned <= maxTextTag {
				return tagHeld // its closing tag may still come within the cap
			}
			if kind == leakProse {
				return tagStreams
			}
		}
	}
	if !json {
		return tagForwarded
	}
	rest := strings.TrimLeft(b[m[1]:], " \t\r\n")
	if rest == "" {
		if len(b) > maxTextTag {
			return tagForwarded
		}
		return tagHeld
	}
	if rest[0] != '{' {
		return tagForwarded
	}
	at := len(b) - len(rest)
	objEnd, ok := rd.object(at)
	if !ok {
		if len(b)-at > maxCallHold {
			return tagForwarded // held to the cap: it streams (the limit)
		}
		return tagHeld
	}
	tail := strings.TrimLeft(b[objEnd:], " \t\r\n")
	closing := "</" + name + ">"
	if len(tail) < len(closing) && hasPrefixFoldASCII(closing, tail) {
		return tagHeld
	}
	return tagForwarded
}

// lineFilter holds a line back while it may describe a call (described.go):
// a line whose first word (past bold and backticks) may be "Call" or a
// declared identifier from its start, and from a declared identifier
// mid-line to the line's end (the start of such a line has streamed); a
// described line is dropped (from where it was held), anything else
// forwarded. Code fences (fenceOpener, as the final screen reads them) and
// quoted lines pass as they come. After a described line, and after a line
// that may head a call described with its arguments (argHeading), each
// line is held whole while it is an argument line (argLine): dropped after
// a described line; after a heading, held until a line that is none, then
// dropped with the heading when one of them named a parameter, forwarded
// otherwise (findDescribedCalls' block).
type lineFilter struct {
	idents  []string
	params  map[string]map[string]bool
	buf     string // held
	line    []byte // what was forwarded of the current line
	holding bool   // buf holds a line from where it may describe a call
	// fences are the block stage's code fences that are samples (by where
	// they are in its output, a still open one ending at -1); pos is where
	// buf starts there, and fenced says the current line starts inside one
	fences *[]span
	pos    int
	fenced bool
	// block is the call described with its arguments being read, nil when
	// none is
	block *argBlock
}

// argBlock is a described call's argument lines being read: the tool, and
// for a heading (a leak only once an argument names a parameter) what is
// held of it and whether one did.
type argBlock struct {
	id      string
	heading bool
	held    strings.Builder
	named   bool
}

// maxLineHold bounds a held line: a longer one is forwarded (the final
// screen still sees it).
const maxLineHold = 2048

func (f *lineFilter) push(s string, end bool) string {
	f.buf += s
	if len(f.idents) == 0 {
		out := f.buf
		f.buf, f.pos = "", f.pos+len(out)
		f.inFence(f.pos) // the fences passed are let go
		return out
	}
	var out strings.Builder
	forward := func(s string) {
		out.WriteString(s)
		if i := strings.LastIndexByte(s, '\n'); i >= 0 {
			f.line = append(f.line[:0], s[i+1:]...)
		} else {
			f.line = append(f.line, s...)
		}
		// A line past maxLineHold is read again from its last words only:
		// a described call's line is never that long (a longer held line
		// is forwarded above), and reading the whole line for each
		// identifier held mid-line made one long line quadratic (a reply of
		// 8000 names on one line: the review's screen test under the race
		// detector). The final screen reads the reply whole in any case.
		if len(f.line) > maxLineHold {
			cut := len(f.line) - maxLineHold
			if k := bytes.IndexByte(f.line[cut:], ' '); k >= 0 {
				cut += k + 1
			}
			f.line = append(f.line[:0], f.line[cut:]...)
		}
	}
	// settle ends the block: a heading no argument line named a parameter
	// of goes out with what was held of it; anything else was a leak
	settle := func() {
		if b := f.block; b != nil && b.heading && !b.named {
			forward(b.held.String())
		}
		f.block = nil
	}
	for f.buf != "" {
		if f.holding {
			nl := strings.IndexByte(f.buf, '\n')
			if nl < 0 && !end && len(f.buf) < maxLineHold {
				break
			}
			seg := f.buf
			if nl >= 0 {
				seg = f.buf[:nl+1]
			}
			f.buf, f.holding = f.buf[len(seg):], false
			f.pos += len(seg)
			full := string(f.line) + strings.TrimSuffix(seg, "\n")
			if b := f.block; b != nil {
				// a line after a described call or a heading, held whole
				if arg, param := argLine(full, f.params[b.id]); arg && (nl >= 0 || end) {
					if b.heading {
						b.held.WriteString(seg)
						b.named = b.named || param
						if !b.named && b.held.Len() > maxCallHold {
							settle() // too long to hold: it goes out (the final screen still reads it)
						}
					}
					continue
				}
				// not an argument line: the block ends, and the line is read
				// again from its start
				settle()
				f.buf, f.pos = seg+f.buf, f.pos-len(seg)
				continue
			}
			if name, leak := describedLine(full, f.idents); leak {
				if len(f.line) > 0 && nl >= 0 {
					forward("\n") // mid-line: the line's start was streamed, its end stays
				} else {
					f.line = f.line[:0]
				}
				if nl >= 0 {
					f.block = &argBlock{id: name} // its argument lines go with it
				}
				continue
			}
			if len(f.line) == 0 && nl >= 0 {
				if name, ok := argHeading(full, f.idents); ok {
					f.block = &argBlock{id: name, heading: true}
					f.block.held.WriteString(seg)
					continue
				}
			}
			forward(seg)
			continue
		}
		if f.block != nil && len(f.line) == 0 {
			// a line after a described call or a heading is held whole,
			// unless it starts in a fence, which ends the block
			if f.fenced = f.inFence(f.pos); f.fenced {
				settle()
			} else {
				f.holding = true
				continue
			}
		}
		if len(f.line) == 0 {
			hold, decided := f.lineStart(end)
			if !decided {
				break
			}
			if hold {
				f.holding = true
				continue
			}
		}
		// forward up to a newline or a possible identifier
		i, wait := f.next(end)
		if i < 0 {
			forward(f.buf)
			f.buf, f.pos = "", f.pos+len(f.buf)
			break
		}
		forward(f.buf[:i])
		f.buf, f.pos = f.buf[i:], f.pos+i
		if wait {
			break
		}
		if f.buf[0] == '\n' {
			forward("\n")
			f.buf, f.pos = f.buf[1:], f.pos+1
			continue
		}
		f.holding = true // an identifier mid-line: held to the line's end
	}
	if end {
		settle()
	}
	return out.String()
}

// lineStart decides a line's opening (buf at a line start): hold it, or
// not; decided is false while too little of it is known.
func (f *lineFilter) lineStart(end bool) (hold, decided bool) {
	f.fenced = f.inFence(f.pos)
	// a line opening with maxLineHold bytes of spaces, bold and backticks
	// is forwarded as it comes (not read again on every delta)
	long := len(f.buf) >= maxLineHold
	t := strings.TrimLeft(f.buf, " \t")
	if t == "" {
		return false, end || long
	}
	if f.fenced || t[0] == '>' {
		return false, true
	}
	// past the bold and backticks around a first word: held only while it
	// may be a declared identifier or "Call" (a mid-line identifier is
	// held from where it starts: next)
	t = strings.TrimLeft(t, "*`")
	if t == "" {
		return false, end || long
	}
	if hasPrefixFoldASCII(t, "call") {
		return true, true
	}
	if !end && len(t) < len("call") && hasPrefixFoldASCII("call", t) {
		return false, false
	}
	// a YAML-shaped call's first line (argHeading's name:, tool:, function:)
	for _, w := range []string{"name", "tool", "function"} {
		if strings.HasPrefix(t, w) {
			return true, true
		}
		if !end && len(t) < len(w) && strings.HasPrefix(w, t) {
			return false, false
		}
	}
	for _, id := range f.idents {
		if strings.HasPrefix(t, id) {
			return true, true
		}
		if !end && strings.HasPrefix(id, t) {
			return false, false
		}
	}
	return false, true
}

// next is the index in buf of the next newline or the start of a declared
// identifier (outside a fence), -1 for none; wait says the text at that
// index may still grow into an identifier.
func (f *lineFilter) next(end bool) (int, bool) {
	for i := 0; i < len(f.buf); i++ {
		c := f.buf[i]
		if c == '\n' {
			return i, false
		}
		if f.fenced {
			continue
		}
		prev := byte(' ')
		if i > 0 {
			prev = f.buf[i-1]
		} else if len(f.line) > 0 {
			prev = f.line[len(f.line)-1]
		}
		if isNameByte(prev) || prev == '.' || prev == '-' {
			continue
		}
		rest := f.buf[i:]
		for _, id := range f.idents {
			if id[0] != c {
				continue
			}
			if strings.HasPrefix(rest, id) {
				if len(rest) == len(id) && !end {
					return i, true
				}
				return i, false
			}
			if !end && strings.HasPrefix(id, rest) {
				return i, true
			}
		}
	}
	return -1, false
}

// inFence reports whether the line starting at pos (in the block stage's
// output) starts inside one of its code fences.
func (f *lineFilter) inFence(pos int) bool {
	fs := *f.fences
	k := 0
	for k < len(fs) && fs[k].end >= 0 && fs[k].end < pos {
		k++
	}
	*f.fences = fs[k:]
	return k < len(fs) && fs[k].start <= pos
}

func isNameByte(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// replyLeakNote spends the leaked-call guard's corrective note: it is shown
// on its one retry (an after-reply stage).
func replyLeakNote(_ context.Context, r *run, _ *reply) decision {
	r.leak.note = false
	return decision{}
}

// replyFinal ends the turn on a reply without calls, through the
// leaked-call guard: a reply that prints a call as text is asked again once
// (the next model call), or stripped (an after-reply stage).
func replyFinal(ctx context.Context, r *run, rep *reply) decision {
	if len(rep.calls) > 0 {
		return decision{}
	}
	if r.typed() {
		text, value, verdict, err := r.checkTyped(ctx, rep.resp.Text(), true)
		switch verdict {
		case replyRetry:
			return decision{verdict: nextCall}
		case replyExhaust:
			return failed(err)
		}
		return ended(r.finishTyped(domain.ExitCompleted, text, value))
	}
	text, retry := r.screenReply(ctx, rep.resp.Text(), true)
	if retry {
		return decision{verdict: nextCall}
	}
	if rep.resp.Finish == model.FinishLength && text != "" {
		// a reply the output limit cut: delivered, as a truncated answer is
		// still one, and said to be cut on its step
		r.b.audit(map[string]any{"event": "reply.cut", "call": rep.call, "finish": string(rep.resp.Finish)})
		r.log.WarnContext(ctx, "the model's reply was cut at its output limit; delivered as it is", slog.Int("chars", len(text)))
	}
	return ended(r.finish(domain.ExitCompleted, text))
}

// windowLeakNote carries the leaked-call guard's retry note (a window
// source).
func windowLeakNote(_ context.Context, r *run, w *window) {
	if r.leak.note {
		w.items = append(w.items, domain.SystemText(leakedCallNote(r.leak.described)))
	}
}
