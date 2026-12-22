package loop

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Leaked calls (model.md §6 "Tool guardrails", tasks 29c): a model that
// prints a tool call as text instead of making it. Found by the live RPG
// evening on qwen3-30b (session 181f76f6, pos 1643–1650): a whisper ended
// with `<secrets>{"key": "secrets", "text": "…"}</secrets>` instead of a
// note_write call; on the shared table line the same shape would have read
// a narrator's secret to every player. The detector is conservative: it
// names a block a leak only when it names something the agent could have
// called.
//
//   - a tag: `<name …>` wrapping a JSON object (braces balanced), closed by
//     `</name>` or running to the end of the reply, where name is a declared
//     tool, a declared note key, or tool_call / function_call;
//   - a JSON object, bare or alone in a code fence, that names a declared
//     tool with its arguments: {name|tool, arguments|parameters}, or
//     {function: {name, arguments}};
//   - a code fence (Markdown's: opened by ``` or ~~~ at a line's start,
//     fenceOpener) is a code sample unless its whole content is one of the
//     above naming a declared tool or note key; nothing inside a sample is
//     looked at. Backticks elsewhere in a line are inline code spans
//     (codeSpans), not fences.
//
//   - a tag wrapping text, closed by the `</name>` that matches it (a
//     same-name tag inside it nests: `<ask>a <ask>b</ask> c</ask>` is one
//     block), where name is a declared note key, its singular or plural
//     (secrets, secret), or the generic ask, secret or secrets (the live
//     runs: `<secret>…</secret>`, `<ask>…</ask>`), and not ordinary markup
//     (an HTML element, thinking); not inside inline code; a secret one
//     within maxTextTag;
//   - a call described in prose (described.go): a line naming a declared
//     tool whose name is unmistakably an identifier, where a call would be,
//     with the argument lines after it; or a heading naming one over lines
//     naming its parameters;
//   - a call template's tag standing alone (strayTag): `<tools>`,
//     `</tool_call>`, wrapping no call, removed (never retried).
//
// Plain prose with braces, a tag that names nothing declared, markup, a
// tool's tag wrapping prose, an unclosed text tag, JSON the user asked for
// and a code sample naming a tool the agent does not have all pass
// untouched.
//
// A reply is screened in the stages the stream holds it back in
// (leakguard.go), so both keep the same text (screenLeaks): the prose
// blocks are unwrapped first, then the tags and objects are found in what
// that leaves (a secret or a call inside an ask, or one an ask's closing
// tag cuts across, is screened as the reply's own), then the described
// calls in what is left. Every scan reads the reply once, forward: the
// brackets are paired by one pass each (reading), so a reply of unclosed
// braces or tags is not read once per brace.

// leakNames is what a leaked call may be named by: the agent's tools and
// its declared note keys.
type leakNames struct {
	tools map[string]bool
	keys  map[string]bool
	// params are each tool's parameter names (its schema's properties):
	// what a call described in prose lists as its arguments (described.go)
	params map[string]map[string]bool
}

// paramNames is the property names of a tool's JSON Schema parameters.
func paramNames(schema json.RawMessage) map[string]bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil || len(s.Properties) == 0 {
		return nil
	}
	out := make(map[string]bool, len(s.Properties))
	for k := range s.Properties {
		out[k] = true
	}
	return out
}

// key reports whether name is a declared note key, its singular or its
// plural (secrets, secret), in any case.
func (n leakNames) key(name string) bool {
	if n.keys[name] {
		return true
	}
	l := strings.ToLower(name)
	for k := range n.keys {
		k = strings.ToLower(k)
		if l == k || l == k+"s" || (len(k) > 1 && strings.HasSuffix(k, "s") && l == k[:len(k)-1]) {
			return true
		}
	}
	return false
}

// jsonTag reports whether a tag of this name wrapping a JSON object is a
// leaked call: a tool, a note key, or tool_call / function_call.
func (n leakNames) jsonTag(name string) bool {
	return genericCallTags[strings.ToLower(name)] || n.tools[name] || n.key(name)
}

// textKind is the kind of a tag of this name wrapping text, ok false when
// it is no text tag: ordinary markup never is; a declared note key (its
// singular or plural) marks narrator-only material whatever it is called
// (a key named ask too); then the generic tags (textTagKinds).
func (n leakNames) textKind(name string) (leakKind, bool) {
	l := strings.ToLower(name)
	if markupTags[l] {
		return "", false
	}
	if n.key(name) {
		return leakSecret, true
	}
	k, ok := textTagKinds[l]
	return k, ok
}

// leakedCall is one leaked block: its byte range in the text its stage
// screened and the name it carried (the tag, or the tool the object or the
// prose names). Described says it is a call described in prose
// (described.go).
type leakedCall struct {
	Start, End int
	Name       string
	Described  bool
	Kind       leakKind
	// InStart and InEnd are a prose block's inner text (between its
	// opening and closing tags), kept when the block is unwrapped.
	InStart, InEnd int
}

// cuts are the byte ranges taking l out of the reply removes: a prose
// block's two tags (its text stays), any other block whole.
func (l leakedCall) cuts() []cut {
	if l.Kind == leakProse {
		return []cut{{l.Start, l.InStart, false}, {l.InEnd, l.End, false}}
	}
	return []cut{{l.Start, l.End, true}}
}

// cut is a byte range removed from a reply; gap says it removes a whole
// block (one space stays where it sat mid-line, not two).
type cut struct {
	start, end int
	gap        bool
}

// leakKind is what a leaked block is, which decides what the guard does
// with it (live RPG third run N7: a retry never cured an `<ask>` block and
// doubled the turn's cost).
type leakKind string

const (
	// leakCall is a call the model should have made: retried once, then
	// stripped.
	leakCall leakKind = "call"
	// leakProse is a tag wrapping prose that is not secret (ask): the
	// tags go, the text stays (it is what the agent meant to say).
	leakProse leakKind = "prose"
	// leakSecret is a tag marking narrator-only material (secret,
	// secrets, a declared note key): removed whole.
	leakSecret leakKind = "secret"
	// leakStray is a call template's tag standing alone, wrapping no call
	// (live RPG third run N7: an interim reply ended in `<tools>`): the tag
	// goes, never retried.
	leakStray leakKind = "stray"
)

// genericCallTags are tag names models use for a call whatever its tool:
// the call tags, and tools, the tag a chat template lists the tools in.
var genericCallTags = map[string]bool{"tool_call": true, "function_call": true, "tools": true}

// strayTagRE is an opening or closing tag with a bare name.
var strayTagRE = regexp.MustCompile(`^</?([A-Za-z_]+)[ \t]*>`)

// strayTag reads a call template's tag at i standing alone (leakStray): an
// opening or closing tag of one of genericCallTags that is no part of a
// call block. An opening tag an object follows is not one (jsonTagLeak
// reads it, or it is prose); while what follows it is not known yet (a
// stream's held text, only spaces after it), it is not decided.
func strayTag(rd reading, i int) (leakedCall, bool) {
	text := rd.text
	m := strayTagRE.FindStringSubmatchIndex(text[i:])
	if m == nil {
		return leakedCall{}, false
	}
	name := text[i+m[2] : i+m[3]]
	if !genericCallTags[strings.ToLower(name)] {
		return leakedCall{}, false
	}
	end := i + m[1]
	if text[i+1] != '/' {
		rest := strings.TrimLeft(text[end:], " \t\r\n")
		if strings.HasPrefix(rest, "{") || (rest == "" && !rd.final) {
			return leakedCall{}, false
		}
	}
	return leakedCall{Start: i, End: end, Name: name, Kind: leakStray}, true
}

// mayBeStrayClosing reports whether held text b, a `</` and what follows,
// may still grow into a call template's closing tag.
func mayBeStrayClosing(b string) bool {
	if !strings.HasPrefix(b, "</") || len(b) > 32 {
		return false
	}
	c := strings.ToLower(b[2:])
	name := strings.TrimRight(c, " \t")
	if strings.ContainsAny(name, " \t") {
		return false
	}
	for g := range genericCallTags {
		if strings.HasPrefix(g, name) && (name == c || name == g) {
			return true
		}
	}
	return false
}

// textTagKinds are the tag names models wrap what they meant to keep or
// ask in, whatever the app declares (the live RPG runs), and their kind:
// ask wraps what the agent meant to say, secret and secrets narrator-only
// material.
var textTagKinds = map[string]leakKind{"ask": leakProse, "secret": leakSecret, "secrets": leakSecret}

// maxTextTag bounds a secret text tag's block (from its opening tag to the
// start of its closing tag): a longer one is not taken for a leak. It is
// also the most the stream holds back of an unclosed text tag or object
// (leakguard.go); a prose tag held that long streams its text.
const maxTextTag = 4096

// maxCallHold bounds what the stream holds back of a block that reads as
// a call (callShaped): a call tag around an object, an object opening with
// a call's key, a fence whose content does. A printed call that long is
// removed before any of it streams; a longer one streams, and the final
// screen still removes it (the limit, docs/model.md).
const maxCallHold = 64 << 10

// callObjectRE is the start of an object that reads as a call: its first
// key is one a call carries (namedCall: name, tool, function; type, as a
// function call's {"type": "function", ...} opens).
var callObjectRE = regexp.MustCompile(`^\{\s*"(?:name|tool|function|type)"\s*:`)

// callShaped reports whether s, held from a `{` or a `<`, reads as the
// start of a call: an object opening with a call's key, or a tag a leaked
// call may carry (jsonTag) followed by one or by nothing yet but an
// object's brace.
func (n leakNames) callShaped(s string) bool {
	if callObjectRE.MatchString(s) {
		return true
	}
	m := tagNameRE.FindStringSubmatchIndex(s)
	if m == nil || !n.jsonTag(s[m[2]:m[3]]) {
		return false
	}
	rest := strings.TrimLeft(s[m[1]:], " \t\r\n")
	return strings.HasPrefix(rest, "{")
}

// holdCap is how much of s, held from a `{` or a `<`, the stream may keep
// back: maxCallHold when it reads as a call, else maxTextTag.
func (n leakNames) holdCap(s string) int {
	if n.callShaped(s) {
		return maxCallHold
	}
	return maxTextTag
}

// markupTags are tag names that are ordinary markup: a note key named like
// one is never a text tag (an app's `title` note beside an HTML answer).
var markupTags = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields(`a abbr address article aside audio b blockquote body br button caption cite code col dd del
		details dfn dialog div dl dt em figcaption figure footer form h1 h2 h3 h4 h5 h6 head header hr html i img input ins kbd
		label legend li link main mark meta nav ol option p pre q s samp script section select small source span strong style
		sub summary sup table tbody td template textarea tfoot th thead time title tr u ul var video
		think thinking reasoning reflection`) {
		m[t] = true
	}
	return m
}()

var tagNameRE = regexp.MustCompile(`^<([A-Za-z_][A-Za-z0-9_.:-]*)([^<>]{0,200})>`)

// screenLeaks is text as it may go out and the leaked blocks found in it,
// in the order the stages found them: the prose blocks (unwrapped), then
// the tags and objects in what that leaves (cut), then the lines that
// describe a call in what is left (cut), outside the code fences the tags
// and objects were read with (a cut never makes or unmakes a fence: a
// leaked `<roll>…</roll>` and then ``` opens none). A block's offsets are in
// the text its stage screened (the guard reports a block's name, kind and
// size, never where it sat). With no leak, text is returned as it is.
func screenLeaks(text string, n leakNames) (string, []leakedCall) {
	blocks, fences := findLeakedBlocks(text, n, nil)
	var leaks []leakedCall
	var breaks []span // where the prose blocks' tags were
	for _, l := range blocks {
		if l.Kind == leakProse {
			leaks = append(leaks, l)
			breaks = append(breaks, span{l.Start, l.Start}, span{l.InEnd, l.InEnd})
		}
	}
	out := text
	if len(leaks) > 0 {
		out = cutLeaks(out, leaks, breaks...)
		at := make([]int, len(breaks))
		for k, b := range breaks {
			at[k] = b.start
		}
		sort.Ints(at)
		blocks, fences = findLeakedBlocks(out, n, at)
	}
	leaks = append(leaks, blocks...)
	out = cutLeaks(out, blocks, fences...)
	described := findDescribedCalls(out, n, fences)
	leaks = append(leaks, described...)
	if len(leaks) == 0 {
		return text, nil
	}
	out = cutLeaks(out, described)
	return strings.TrimSpace(blankRuns.ReplaceAllString(out, "\n\n")), leaks
}

// findLeakedCalls finds the leaked calls in text, as screenLeaks does.
func findLeakedCalls(text string, n leakNames) []leakedCall {
	_, leaks := screenLeaks(text, n)
	return leaks
}

// findLeakedBlocks finds the leaked tags and objects in text, in order,
// and the code fences that are samples (from their opening line's start to
// their closing line's end, or to text's end). A prose block's text is the
// reply's own: the scan goes on inside it (and steps over its closing tag),
// so what it holds is found too. Where a line starts is read as the next
// stage reads it, without the prose blocks' tags (a fence opening right
// after `<ask>` at a line's start opens there). breaks are where the
// prose blocks' tags were cut from text (ascending): a backtick run ends
// at one, as it ends at the tag while the stream reads it.
func findLeakedBlocks(text string, n leakNames, breaks []int) (out []leakedCall, fences []span) {
	rd := newReading(text)
	code := inlineCode{breaks: breaks}
	var closers []cut // prose blocks' closing tags ahead, the nearest last
	// vis is where the scan last stepped over a prose block's tag and lead
	// what led its line there (indentAt)
	vis, lead := 0, 0
	indentAt := func(k int) int { return indentBefore(text, k, vis, lead) }
	for i := 0; i < len(text); {
		if k := len(closers) - 1; k >= 0 && closers[k].start <= i {
			if i < closers[k].end {
				vis, lead = closers[k].end, indentAt(closers[k].start)
			}
			i = max(i, closers[k].end)
			closers = closers[:k]
			continue
		}
		switch c := text[i]; {
		case c == '`' || c == '~':
			if in := indentAt(i); in >= 0 && in <= 3 {
				line := text[i:]
				if nl := strings.IndexByte(line, '\n'); nl >= 0 {
					line = line[:nl]
				}
				for len(breaks) > 0 && breaks[0] <= i {
					breaks = breaks[1:]
				}
				brk := len(line)
				if len(breaks) > 0 && breaks[0]-i < brk {
					brk = breaks[0] - i
				}
				if ch, run, ok := fenceOpener(line, brk); ok {
					skip := make([]cut, len(closers)) // nearest last: ascending reversed
					for k, c := range closers {
						skip[len(closers)-1-k] = c
					}
					end, content, ok := fence(text, i, ch, run, true, skip...)
					if !ok {
						// an unclosed fence runs to the end: a sample
						return out, append(fences, span{i - in, len(text)})
					}
					if l, ok := wholeLeak(content, n, true); ok {
						out = append(out, leakedCall{Start: i, End: end, Name: l, Kind: leakCall})
					} else {
						fences = append(fences, span{i - in, end})
					}
					i = end
					continue
				}
			}
			for i++; i < len(text) && text[i] == c; i++ {
			} // a run in a line: inline code (codeSpans) or text
		case c == '<':
			l, ok := tagLeak(rd, i, n, false, !code.inside(text, i))
			if !ok {
				i++
				continue
			}
			out = append(out, l)
			i = l.End
			if l.Kind == leakProse {
				closers = append(closers, cut{start: l.InEnd, end: l.End})
				vis, lead = l.InStart, indentAt(l.Start)
				i = l.InStart
			}
		case c == '{':
			end, ok := rd.object(i)
			if !ok {
				i++
				continue
			}
			if name, ok := namedCall(text[i:end], n); ok {
				out = append(out, leakedCall{Start: i, End: end, Name: name, Kind: leakCall})
			}
			i = end
		default:
			next := len(text)
			if k := strings.IndexAny(text[i+1:], "<{`~"); k >= 0 {
				next = i + 1 + k
			}
			if k := len(closers) - 1; k >= 0 && closers[k].start < next {
				next = max(closers[k].start, i+1)
			}
			i = next
		}
	}
	return out, fences
}

// span is a byte range of a text: a code fence that is a sample.
type span struct{ start, end int }

// indentBefore is the indentation before k in text: the spaces between the
// start of k's line and k, -1 when anything else stands there (four or more
// spaces are not counted past). At vis, where the scan stepped over a prose
// block's tag, the line is led by lead (-1: not by spaces alone).
func indentBefore(text string, k, vis, lead int) int {
	j := k
	for j > 0 && j != vis && text[j-1] == ' ' && k-j < 4 {
		j--
	}
	switch {
	case k-j >= 4:
		return -1
	case j == vis:
		if lead < 0 {
			return -1
		}
		return lead + k - j
	case j == 0 || text[j-1] == '\n':
		return k - j
	}
	return -1
}

// Code fences are Markdown's (CommonMark, fenced code blocks), read the same
// way by every stage, final and streaming:
//
//   - a fence opens only on a line that, after at most three spaces of
//     indentation, begins with three or more backticks or three or more
//     tildes; the rest of the line is the info string, and a backtick
//     fence's may hold no backtick (a line "```x```" opens no fence: it
//     begins with an inline code span);
//   - it closes only on a line that, after at most three spaces, holds at
//     least as many of the same character as opened it and nothing else but
//     trailing spaces or tabs;
//   - backticks anywhere else in a line are inline code spans (codeSpans);
//     a tilde elsewhere is text;
//   - an unclosed fence runs to the end of the reply: a code sample, not
//     screened. A fence whose whole content is a leaked call naming a
//     declared tool or note key is a leak (wholeLeak).

// fenceOpener reads line (from the first fence character, without its
// newline; its indentation already counted) as a fence's opening line: the
// fence character and the length of its run, which ends at brk at the
// latest (where a prose block's tag was).
func fenceOpener(line string, brk int) (ch byte, run int, ok bool) {
	if line == "" || (line[0] != '`' && line[0] != '~') {
		return 0, 0, false
	}
	ch = line[0]
	for run < len(line) && run < brk && line[run] == ch {
		run++
	}
	if run < 3 || (ch == '`' && strings.IndexByte(line[run:], '`') >= 0) {
		return 0, 0, false
	}
	return ch, run, true
}

// fenceCloser follows a line inside a fence, fed forward in pieces, for
// whether it closes the fence: at most three spaces, a run of the fence's
// character, then only spaces or tabs.
type fenceCloser struct {
	lead, run int
	phase     int8 // 0: leading spaces; 1: the run; 2: trailing spaces; 3: not a closing line
}

func (c *fenceCloser) feed(s string, ch byte) {
	for i := 0; i < len(s) && c.phase != 3; i++ {
		b := s[i]
		switch c.phase {
		case 0:
			switch {
			case b == ' ' && c.lead < 3:
				c.lead++
			case b == ch:
				c.phase, c.run = 1, 1
			default:
				c.phase = 3
			}
		case 1:
			switch {
			case b == ch:
				c.run++
			case b == ' ' || b == '\t' || b == '\r':
				c.phase = 2
			default:
				c.phase = 3
			}
		case 2:
			if b != ' ' && b != '\t' && b != '\r' {
				c.phase = 3
			}
		}
	}
}

// closes reports whether the line fed so far closes a fence opened by a run
// of run.
func (c *fenceCloser) closes(run int) bool { return (c.phase == 1 || c.phase == 2) && c.run >= run }

// fence reads the fence whose opening line starts at i, opened by a run of
// run ch: where it ends (the end of its closing line, before the newline)
// and its content (between its opening and closing lines); ok is false when
// it is not closed (final false: not yet, its last line may still grow).
// skip are ranges (ascending) a closing line is read without: the closing
// tags of the prose blocks the fence sits in, which the next stage never
// sees (`</ask>```` closes a fence there).
func fence(text string, i int, ch byte, run int, final bool, skip ...cut) (end int, content string, ok bool) {
	nl := strings.IndexByte(text[i:], '\n')
	if nl < 0 {
		return 0, "", false
	}
	body := i + nl + 1
	for at := body; at < len(text); {
		lineEnd := len(text)
		e := strings.IndexByte(text[at:], '\n')
		if e >= 0 {
			lineEnd = at + e
		} else if !final {
			return 0, "", false
		}
		var c fenceCloser
		from := at
		for len(skip) > 0 && skip[0].start < lineEnd {
			if skip[0].end > from {
				c.feed(text[from:max(from, skip[0].start)], ch)
				from = skip[0].end
			}
			skip = skip[1:]
		}
		if c.feed(text[from:lineEnd], ch); c.closes(run) {
			return lineEnd, text[body:at], true
		}
		at = lineEnd + 1
	}
	return 0, "", false
}

// wholeLeak reports whether content, trimmed, is entirely one leaked call;
// declared says the name must be declared (a fence's content: a generic
// tool_call tag counts only when the object it wraps names a declared
// tool).
func wholeLeak(content string, n leakNames, declared bool) (string, bool) {
	c := strings.TrimSpace(content)
	if c == "" {
		return "", false
	}
	rd := newReading(c)
	if c[0] == '{' {
		end, ok := rd.object(0)
		if !ok || strings.TrimSpace(c[end:]) != "" {
			return "", false
		}
		return namedCall(c, n)
	}
	if c[0] == '<' {
		l, ok := tagLeak(rd, 0, n, declared, false)
		if !ok || strings.TrimSpace(c[l.End:]) != "" {
			return "", false
		}
		return l.Name, true
	}
	return "", false
}

// tagLeak reads a tag at i: a leak when its name is a candidate and it
// wraps a JSON object, closed by its closing tag or running to the end; or,
// with texts, when its name is a text tag's and it wraps text, closed.
func tagLeak(rd reading, i int, n leakNames, declared, texts bool) (leakedCall, bool) {
	text := rd.text
	m := tagNameRE.FindStringSubmatchIndex(text[i:])
	if m == nil {
		if texts {
			return strayTag(rd, i) // a closing tag standing alone
		}
		return leakedCall{}, false
	}
	name := text[i+m[2] : i+m[3]]
	if l, ok := jsonTagLeak(rd, i, i+m[1], name, n, declared); ok {
		return l, true
	}
	if !texts {
		return leakedCall{}, false
	}
	if l, ok := strayTag(rd, i); ok {
		return l, true
	}
	kind, ok := n.textKind(name)
	if !ok {
		return leakedCall{}, false
	}
	return textTagLeak(rd, i, i+m[1], name, kind)
}

// jsonTagLeak is a tag named name, its opening ending at j, wrapping a
// JSON object.
func jsonTagLeak(rd reading, i, j int, name string, n leakNames, declared bool) (leakedCall, bool) {
	text := rd.text
	generic := genericCallTags[strings.ToLower(name)]
	if !n.jsonTag(name) {
		return leakedCall{}, false
	}
	for j < len(text) && isSpace(text[j]) {
		j++
	}
	if j >= len(text) || text[j] != '{' {
		return leakedCall{}, false
	}
	objEnd, ok := rd.object(j)
	if !ok {
		return leakedCall{}, false
	}
	if generic && declared {
		if _, named := namedCall(text[j:objEnd], n); !named {
			return leakedCall{}, false
		}
	}
	k := objEnd
	for k < len(text) && isSpace(text[k]) {
		k++
	}
	end := len(text) // unclosed: it runs to the end of the reply
	if closing := "</" + name + ">"; len(text)-k >= len(closing) && equalFoldASCII(text[k:k+len(closing)], closing) {
		end = k + len(closing)
	} else if k < len(text) {
		return leakedCall{}, false
	}
	return leakedCall{Start: i, End: end, Name: name, Kind: leakCall}, true
}

// textTagLeak is a text tag named name, its opening at i ending at j:
// closed by the closing tag that matches it, wrapping something; a secret
// one's closing tag starts within maxTextTag.
func textTagLeak(rd reading, i, j int, name string, kind leakKind) (leakedCall, bool) {
	if !opensTag(rd.text[i:], name) {
		return leakedCall{}, false // `<ask/>`, `<ask"…">`: not an opening tag that nests
	}
	c, ok, _ := rd.closing(i, name)
	if !ok || (kind == leakSecret && c-i > maxTextTag) || strings.TrimSpace(rd.text[j:c]) == "" {
		return leakedCall{}, false
	}
	return leakedCall{Start: i, End: c + len(name) + 3, Name: name, Kind: kind, InStart: j, InEnd: c}, true
}

// tagAt reads s (at a `<`) as name's closing tag or as an opening tag of
// name (opensTag), in any case (tag names are ASCII: tagNameRE).
func tagAt(s, name string) (closing, opening bool) {
	n := len(name)
	if len(s) >= n+3 && s[1] == '/' && s[n+2] == '>' && equalFoldASCII(s[2:n+2], name) {
		return true, false
	}
	return false, opensTag(s, name)
}

// opensTag reports whether s (at a `<`) opens a tag named name: `<name`
// and a space or `>`.
func opensTag(s, name string) bool {
	n := len(name)
	return len(s) >= n+2 && equalFoldASCII(s[1:n+1], name) && (s[n+1] == '>' || isSpace(s[n+1]))
}

// equalFoldASCII reports whether a and b are equal in ASCII case.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		if lowerASCII(a[i]) != lowerASCII(b[i]) {
			return false
		}
	}
	return true
}

// hasPrefixFoldASCII reports whether s begins with prefix in ASCII case.
func hasPrefixFoldASCII(s, prefix string) bool {
	return len(s) >= len(prefix) && equalFoldASCII(s[:len(prefix)], prefix)
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// reading is a text being screened: the whole reply, or (streaming) what
// is held of it, which starts at offset base of the text pushed so far and
// may still grow unless final. Its indexes pair the brackets in one
// forward pass each, shared by every question asked of the same text.
type reading struct {
	text  string
	base  int
	final bool
	ix    *indexes
}

func newReading(text string) reading { return reading{text: text, final: true, ix: &indexes{}} }

// indexes are a reading's bracket indexes; they hold offsets into the
// text, so a change to the text other than a longer tail or a shorter
// head starts them afresh.
type indexes struct {
	braces braceIndex
	tags   map[string]*tagIndex // by name, in lower case
}

// object is where the object opening at i (a `{`) ends (exclusive); ok is
// false while it does not close.
func (rd reading) object(i int) (int, bool) {
	end, ok := rd.ix.braces.object(rd.text, rd.base, rd.base+i, rd.final)
	return end - rd.base, ok
}

// closing is where the closing tag matching the text tag named name that
// opens at i starts; ok is false while there is none. scanned is how far
// the text was read for one: a closing tag found later starts there or
// after.
func (rd reading) closing(i int, name string) (at int, ok bool, scanned int) {
	l := strings.ToLower(name)
	x := rd.ix.tags[l]
	if x == nil {
		if rd.ix.tags == nil {
			rd.ix.tags = map[string]*tagIndex{}
		}
		x = &tagIndex{name: l}
		rd.ix.tags[l] = x
	}
	at, ok = x.closing(rd.text, rd.base, rd.base+i, rd.final)
	return at - rd.base, ok, x.pos - rd.base
}

// braceIndex pairs braces (strings and escapes respected, as JSON reads
// them) in one forward pass for every `{` the pass meets outside a string,
// so a reply full of unclosed braces is read once, not once per brace. A
// `{` the pass met inside a string (or never met) starts a pass of its
// own. Offsets are a reading's (with its base).
type braceIndex struct {
	ends       map[int]int // a `{` -> the end of its object; -1: it never closes
	live       bool        // a pass is under way
	from, pos  int         // the pass began at from and has read up to pos
	open       []int       // the `{` it has not seen closed, outermost first
	inStr, esc bool
}

// object is where the object opening at offset i ends, ok false while it
// does not close within text (at offset base; final: no more will come).
func (x *braceIndex) object(text string, base, i int, final bool) (int, bool) {
	if end, ok := x.ends[i]; ok {
		return end, end >= 0
	}
	if !x.live || x.pos < base || i < x.from || i >= x.pos || !isOpen(x.open, i) {
		if x.ends == nil {
			x.ends = map[int]int{}
		}
		x.live, x.from, x.pos, x.open, x.inStr, x.esc = true, i, i+1, append(x.open[:0], i), false, false
	}
	for end := base + len(text); x.pos < end; {
		c := text[x.pos-base]
		x.pos++
		switch {
		case x.esc:
			x.esc = false
		case x.inStr:
			x.esc = c == '\\'
			x.inStr = c != '"'
		case c == '"':
			x.inStr = true
		case c == '{':
			x.open = append(x.open, x.pos-1)
		case c == '}':
			o := x.open[len(x.open)-1]
			x.open = x.open[:len(x.open)-1]
			x.ends[o] = x.pos
			if len(x.open) == 0 {
				x.live = false
			}
			if o == i {
				return x.pos, true
			}
		}
	}
	if final {
		for _, o := range x.open {
			x.ends[o] = -1
		}
		x.live = false
	}
	return 0, false
}

// tagIndex pairs a text tag's opening tags with their closing tags in one
// forward pass, nesting counted (an opening tag of the same name inside
// raises the depth; the closing tag that brings it back to zero is the
// match), so a reply of unclosed tags is read once, not once per tag.
type tagIndex struct {
	name      string      // lower case
	ends      map[int]int // an opening tag's `<` -> its closing tag's `<`; -1: never closed
	live      bool
	from, pos int
	open      []int
}

// closing is where the closing tag of the opening tag at offset i starts,
// ok false while there is none within text.
func (x *tagIndex) closing(text string, base, i int, final bool) (int, bool) {
	if at, ok := x.ends[i]; ok {
		return at, at >= 0
	}
	if !x.live || x.pos < base || i < x.from || i >= x.pos || !isOpen(x.open, i) {
		if x.ends == nil {
			x.ends = map[int]int{}
		}
		x.live, x.from, x.pos, x.open = true, i, i+1, append(x.open[:0], i)
	}
	n, end := len(x.name), base+len(text)
	for x.pos < end {
		k := strings.IndexByte(text[x.pos-base:], '<')
		if k < 0 {
			x.pos = end
			break
		}
		p := x.pos + k
		s := text[p-base:]
		if len(s) < n+3 && !final {
			x.pos = p // too little of it to tell yet
			break
		}
		x.pos = p + 1
		switch closing, opening := tagAt(s, x.name); {
		case opening:
			x.open = append(x.open, p)
		case closing:
			o := x.open[len(x.open)-1]
			x.open = x.open[:len(x.open)-1]
			x.ends[o] = p
			x.pos = p + n + 3
			if len(x.open) == 0 {
				x.live = false
			}
			if o == i {
				return p, true
			}
		}
	}
	if final {
		for _, o := range x.open {
			x.ends[o] = -1
		}
		x.live = false
	}
	return 0, false
}

// isOpen reports whether i is in open (ascending).
func isOpen(open []int, i int) bool {
	k := sort.SearchInts(open, i)
	return k < len(open) && open[k] == i
}

// inlineCode follows a text's inline code spans (codeSpans) for the final
// screen: whether a position sits inside one, for positions asked in
// increasing order, none of them a backtick.
type inlineCode struct {
	spans  codeSpans
	read   bool  // spans holds a line
	breaks []int // findLeakedBlocks' breaks
}

func (c *inlineCode) inside(text string, i int) bool {
	if !c.read || i > c.spans.end {
		from := 0
		if c.read {
			from = c.spans.end
		}
		start := from + strings.LastIndexByte(text[from:i], '\n') + 1
		for len(c.breaks) > 0 && c.breaks[0] < start {
			c.breaks = c.breaks[1:]
		}
		c.spans, c.read = codeSpans{start: start, scanned: start, breaks: c.breaks}, true
		c.spans.read(text, 0, true)
	}
	in, _ := c.spans.inside(i)
	return in
}

// codeSpans follows one line's inline code spans (CommonMark): a run of N
// backticks opens a span that the next run of exactly N on the line closes
// (the backticks between are code); a run with no such run after it on the
// line is literal text. It is fed the line forward, as far as it is known
// (read), and asked whether positions, in increasing order, sit inside a
// span (inside). Each byte is read once and each run decided once: a line
// of backticks is not rescanned per backtick.
type codeSpans struct {
	start   int         // the line's first byte (an offset of the text read)
	scanned int         // read up to here
	end     int         // the line's newline (or the text's end), once ended
	ended   bool        // the line's end has been read: every run is known
	runs    []tickRun   // the runs read, in order
	last    map[int]int // a run length -> the index of the last run of it
	open    int         // the length of the run read up to scanned (0: none)
	breaks  []int       // where a prose block's tag was cut (a run ends there), ascending
	ptr     int         // the first run not yet decided
}

// tickRun is a run of backticks at at, n long; next is the index of the
// next run of the same length on the line (-1: none read yet), prev of the
// one before.
type tickRun struct{ at, n, next, prev int }

// read reads text (at offset base of the text read; final: no more will
// come) from where the line was read up to, to the line's end or text's.
func (c *codeSpans) read(text string, base int, final bool) {
	if c.ended {
		return
	}
	if c.scanned < base { // dropped unread (a prose block's tag): a run ends there
		c.closeRun()
		c.scanned = base
	}
	for end := base + len(text); c.scanned < end; c.scanned++ {
		for len(c.breaks) > 0 && c.breaks[0] <= c.scanned {
			if c.breaks[0] == c.scanned {
				c.closeRun()
			}
			c.breaks = c.breaks[1:]
		}
		b := text[c.scanned-base]
		if b == '`' {
			c.open++
			continue
		}
		c.closeRun()
		if b == '\n' {
			c.end, c.ended = c.scanned, true
			return
		}
	}
	if final {
		c.closeRun()
		c.end, c.ended = c.scanned, true
	}
}

// closeRun records the run read up to scanned, if any.
func (c *codeSpans) closeRun() {
	if c.open == 0 {
		return
	}
	n := c.open
	c.open = 0
	if c.last == nil {
		c.last = map[int]int{}
	}
	r := tickRun{at: c.scanned - n, n: n, next: -1, prev: -1}
	if p, ok := c.last[n]; ok {
		r.prev = p
		c.runs[p].next = len(c.runs)
	}
	c.last[n] = len(c.runs)
	c.runs = append(c.runs, r)
}

// cut forgets what was read from at on: the text there changes (a prose
// block's tag at at goes, unwrapped or dropped). Where the tag was, a run
// ends: backticks either side of it are two runs, as the final screen reads
// them (findLeakedBlocks' breaks).
func (c *codeSpans) cut(at int) {
	for k := len(c.runs) - 1; k >= 0 && c.runs[k].at >= at; k-- {
		r := c.runs[k]
		if r.prev >= 0 {
			c.runs[r.prev].next = -1
			c.last[r.n] = r.prev
		} else {
			delete(c.last, r.n)
		}
		c.runs = c.runs[:k]
	}
	c.ptr = min(c.ptr, len(c.runs))
	if c.open > 0 {
		if start := c.scanned - c.open; start < at {
			c.open = min(c.open, at-start)
			c.scanned = start + c.open
			c.closeRun()
		} else {
			c.open = 0
		}
	}
	c.scanned = min(c.scanned, at)
	if c.ended && c.end >= at {
		c.ended = false
	}
}

// inside reports whether pos (not a backtick) sits inside a span; decided
// is false while a run before it may still be closed by one not yet read.
func (c *codeSpans) inside(pos int) (in, decided bool) {
	for c.ptr < len(c.runs) && c.runs[c.ptr].at < pos {
		r := c.runs[c.ptr]
		switch {
		case r.next >= 0:
			if pos < c.runs[r.next].at {
				return true, true
			}
			c.ptr = r.next + 1
		case c.ended:
			c.ptr++ // closed by none: literal text
		default:
			return false, false
		}
	}
	return false, true
}

// namedCall reports whether obj is a JSON object naming a declared tool
// with its arguments, and which tool.
func namedCall(obj string, n leakNames) (string, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(obj), &m) != nil {
		return "", false
	}
	if fn, ok := m["function"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(fn, &inner) == nil {
			if name, ok := callShape(inner, n); ok {
				return name, true
			}
		}
	}
	return callShape(m, n)
}

// callShape is {name|tool: <declared tool>, arguments|parameters: object or
// string}.
func callShape(m map[string]json.RawMessage, n leakNames) (string, bool) {
	var name string
	for _, k := range []string{"name", "tool"} {
		if raw, ok := m[k]; ok && json.Unmarshal(raw, &name) == nil && n.tools[name] {
			break
		}
		name = ""
	}
	if name == "" {
		return "", false
	}
	for _, k := range []string{"arguments", "parameters"} {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var v any
		if json.Unmarshal(raw, &v) != nil {
			continue
		}
		switch v.(type) {
		case map[string]any, string:
			return name, true
		}
	}
	return "", false
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

var blankRuns = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)

// cutLeaks is text without the leaked blocks (a prose block without its
// tags, its text kept); one space stays where a block sat mid-line. Each of
// keep (ranges no block overlaps) is moved to where its text is in the
// result.
func cutLeaks(text string, leaks []leakedCall, keep ...span) string {
	if len(leaks) == 0 {
		return text
	}
	var cuts []cut
	for _, l := range leaks {
		cuts = append(cuts, l.cuts()...)
	}
	sort.SliceStable(cuts, func(i, j int) bool { return cuts[i].start < cuts[j].start })
	var b strings.Builder
	at := 0
	moved := []span{{0, 0}} // a text offset and where it is in the result, at each cut's end
	for _, c := range cuts {
		if c.end <= at {
			continue // inside a cut already made
		}
		start := max(c.start, at)
		b.WriteString(text[at:start])
		at = c.end
		// one space where a block sat mid-line, not two
		if c.gap && strings.HasSuffix(b.String(), " ") && at < len(text) && text[at] == ' ' {
			at++
		}
		moved = append(moved, span{at, b.Len()})
	}
	b.WriteString(text[at:])
	move := func(p int) int {
		k := sort.Search(len(moved), func(k int) bool { return moved[k].start > p }) - 1
		return moved[k].end + p - moved[k].start
	}
	for k := range keep {
		keep[k] = span{move(keep[k].start), move(keep[k].end)}
	}
	return b.String()
}
