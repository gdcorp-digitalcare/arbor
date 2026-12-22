package loop

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Described calls (live RPG rerun N1, session 852f742f pos 947, 1002, 1009,
// 1032): a model that writes a tool call as prose instead of making it.
// The narrator wrote
//
//	**player_roll**
//	Call: `player_roll` with stat "tough", reason "forcing the door"
//
// and the reply went to the players; no call was made, so no roll was
// asked. The detector is conservative: a line is a described call only
// when it names one of the agent's declared tools by a name that is
// unmistakably an identifier (it holds `_` or `.`: player_roll,
// artifact_patch, billing.charge; read, search, roll, recall or remember
// never count on their own), standing where a call would:
//
//   - the line is the name alone: bare, in backticks or bold, a trailing
//     colon allowed;
//   - the line opens with the name and its arguments in parentheses
//     (`player_roll(stat="tough")`; empty parentheses are prose);
//   - the name follows "Call:" (or "call:", "Calling:", bold or not);
//   - the name is followed by "call:", or by "with" and arguments (a
//     quoted value, key=value, key: value, or a JSON object).
//
// Never looked at: a code fence (Markdown's, fenceOpener: its opening line,
// content and closing line, as the block stage read them), a quoted line (`>`), a heading, a
// table row, and a name inside a double-quoted span on its line. The whole
// line is the leaked block, and with it the argument lines that follow it
// (argLine).
//
// A call described as a heading and its arguments (live RPG third run N7,
// session 63b984e8 pos 1364, which reached both players:
//
//	**player_roll** for Wren:
//	- **stat**: sharp
//	- **reason**: *to snatch the ledger*
//
// or the same as YAML, `player_roll:` or `tool: player_roll` over indented
// `stat: sharp` lines) is a leak when the heading names a declared
// identifier tool and at least one line after it names one of that tool's
// parameters (argHeading, argLine): a line that opens with the name (bold
// or in backticks) and ends with a colon, or a `name:`, `tool:` or
// `function:` line naming it. A heading with no argument line after it is
// prose. The block is the heading and every argument line after it, up to
// the first line that is none (a blank line, prose, a fence).

// identTools is the declared tools whose names are identifiers, longest
// first (so a longer name wins at a position).
func (n leakNames) identTools() []string {
	var out []string
	for t := range n.tools {
		if strings.ContainsAny(t, "_.") {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// findDescribedCalls finds the lines of text that describe a call, in
// order; each block is its line and its newline. A line starting inside one
// of fences (the code fences the block stage read, in order) is not looked
// at.
func findDescribedCalls(text string, n leakNames, fences []span) []leakedCall {
	idents := n.identTools()
	if len(idents) == 0 {
		return nil
	}
	type line struct{ start, end, next int }
	var lines []line
	for start := 0; start < len(text); {
		end := strings.IndexByte(text[start:], '\n')
		next := len(text)
		if end < 0 {
			end = len(text)
		} else {
			end += start
			next = end + 1
		}
		lines = append(lines, line{start, end, next})
		start = next
	}
	// fenced says a line starting at p starts inside one of fences
	fenced := func(p int) bool {
		k := sort.Search(len(fences), func(k int) bool { return fences[k].end >= p })
		return k < len(fences) && fences[k].start <= p
	}
	var out []leakedCall
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if fenced(l.start) {
			continue
		}
		s := text[l.start:l.end]
		name, ok := describedLine(s, idents)
		heading := false
		if !ok {
			name, ok = argHeading(s, idents)
			heading = ok
		}
		if !ok {
			continue
		}
		end, named, j := l.next, false, i+1
		for ; j < len(lines) && !fenced(lines[j].start); j++ {
			arg, param := argLine(text[lines[j].start:lines[j].end], n.params[name])
			if !arg {
				break
			}
			named = named || param
			end = lines[j].next
		}
		if heading && !named {
			continue // a heading over no argument: prose
		}
		out = append(out, leakedCall{Start: l.start, End: end, Name: name, Described: true, Kind: leakCall})
		i = j - 1
	}
	return out
}

// headingRE is a YAML-shaped call's first line: `name:`, `tool:` or
// `function:` and the tool's name (bare, quoted or in backticks).
var headingRE = regexp.MustCompile("^(?:name|tool|function)\\s*:\\s*[`\"']?([A-Za-z_][\\w.]*)[`\"']?$")

// argHeading reports whether line (without its newline) may head a call
// described with its arguments, and which of idents it names: it opens
// with the name (bold or in backticks) and ends with a colon, or it is a
// `name:`, `tool:` or `function:` line naming it (headingRE). It is a leak
// only when an argument line follows it (findDescribedCalls).
func argHeading(line string, idents []string) (string, bool) {
	t := strings.TrimSpace(line)
	if t == "" || t[0] == '#' || t[0] == '|' || t[0] == '>' {
		return "", false
	}
	if m := headingRE.FindStringSubmatch(t); m != nil {
		for _, id := range idents {
			if m[1] == id {
				return id, true
			}
		}
		return "", false
	}
	if !strings.HasSuffix(strings.TrimRight(t, "*` \t"), ":") {
		return "", false
	}
	lead := strings.TrimLeft(t, "*`")
	for _, id := range idents {
		if strings.HasPrefix(lead, id) && identAt(lead, 0, len(id)) {
			return id, true
		}
	}
	return "", false
}

// argLine reports whether line (without its newline) is an argument line of
// a call to a tool with params: past its indentation and a list marker
// (`-`, `*`, `+`), a key, bold or in backticks or quoted, then a colon.
// param says the key is one of params; a wrapper line (`arguments:`,
// `parameters:` or `args:` with nothing after it) is an argument line that
// names none. A tool with no parameters has no argument line.
func argLine(line string, params map[string]bool) (arg, param bool) {
	if len(params) == 0 {
		return false, false
	}
	t := strings.TrimLeft(line, " \t")
	if t == "" || t[0] == '>' || t[0] == '#' || t[0] == '|' {
		return false, false
	}
	for _, m := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(t, m) {
			t = strings.TrimLeft(t[len(m):], " \t")
			break
		}
	}
	k := strings.IndexByte(t, ':')
	if k <= 0 {
		return false, false
	}
	key := strings.Trim(t[:k], "*`\"' \t")
	rest := strings.TrimSpace(strings.TrimLeft(t[k+1:], "*`"))
	switch {
	case params[key]:
		return true, true
	case (key == "arguments" || key == "parameters" || key == "args") && rest == "":
		return true, false
	}
	return false, false
}

// describedLine reports whether line (without its newline) describes a
// call of one of idents, and which. It reads the line once per identifier,
// whatever the number of times the name occurs on it.
func describedLine(line string, idents []string) (string, bool) {
	t := strings.TrimSpace(line)
	if t == "" || t[0] == '#' || t[0] == '|' || t[0] == '>' {
		return "", false
	}
	if core := unwrap(strings.TrimSuffix(unwrap(t), ":")); core != "" {
		for _, id := range idents {
			if core == id {
				return id, true
			}
		}
	}
	lead := len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
	closeAt := strings.LastIndexByte(line, ')')
	argMark := -1 // the last argument mark (= : " ') before the last `)`
	if closeAt >= 0 {
		argMark = strings.LastIndexAny(line[:closeAt], `=:"'`)
	}
	for _, id := range idents {
		quotes, counted := 0, 0 // the `"` in line[:counted]
		for from := 0; ; {
			k := strings.Index(line[from:], id)
			if k < 0 {
				break
			}
			s := from + k
			e := s + len(id)
			from = s + 1
			if !identAt(line, s, e) {
				continue
			}
			ws, we := s, e
			for ws > 0 && (line[ws-1] == '`' || line[ws-1] == '*') {
				ws--
			}
			for we < len(line) && (line[we] == '`' || line[we] == '*') {
				we++
			}
			if ws > counted {
				quotes += strings.Count(line[counted:ws], `"`)
				counted = ws
			}
			if quotes%2 == 1 {
				continue // inside a quotation
			}
			prefix := ""
			if pe := len(strings.TrimRightFunc(line[:ws], unicode.IsSpace)); pe > lead {
				prefix = line[lead:pe]
			}
			if parenArgs(line, e, closeAt, argMark) && (prefix == "" || callLabel(prefix)) {
				return id, true
			}
			if callLabel(prefix) {
				return id, true
			}
			rest := strings.TrimLeft(line[we:], " \t")
			if hasPrefixFoldASCII(rest, "call:") || withArgsRE.MatchString(rest[:min(len(rest), 256)]) {
				return id, true
			}
		}
	}
	return "", false
}

// unwrap is s without the backticks and bold around it.
func unwrap(s string) string {
	for {
		t := strings.TrimSpace(s)
		switch {
		case len(t) >= 4 && strings.HasPrefix(t, "**") && strings.HasSuffix(t, "**"):
			s = t[2 : len(t)-2]
		case len(t) >= 2 && t[0] == '`' && t[len(t)-1] == '`':
			s = t[1 : len(t)-1]
		default:
			return t
		}
	}
}

// identAt reports whether line[s:e] stands alone: not part of a longer
// identifier on either side (a sentence's full stop after it is fine).
func identAt(line string, s, e int) bool {
	if s > 0 {
		c := line[s-1]
		if isNameByte(c) || c == '.' || c == '-' {
			return false
		}
	}
	if e < len(line) {
		c := line[e]
		if isNameByte(c) || c == '-' {
			return false
		}
		if c == '.' && e+1 < len(line) && isNameByte(line[e+1]) {
			return false
		}
	}
	return true
}

// callLabel reports whether prefix, the text before a name, ends with a
// call label: "Call:", "call:", "Calling:", bold or not.
func callLabel(prefix string) bool {
	p := strings.TrimRight(prefix, "*` \t")
	return hasSuffixFoldASCII(p, "call:") || hasSuffixFoldASCII(p, "calling:")
}

// hasSuffixFoldASCII reports whether s ends with suffix in ASCII case.
func hasSuffixFoldASCII(s, suffix string) bool {
	return len(s) >= len(suffix) && equalFoldASCII(s[len(s)-len(suffix):], suffix)
}

// parenArgs reports whether the name ending at e in line is followed by
// parentheses holding arguments: a key=value, a key: value, a quoted value
// or a JSON object. closeAt is the line's last `)`, argMark the last
// argument mark before it (read once per line).
func parenArgs(line string, e, closeAt, argMark int) bool {
	for e < len(line) && (line[e] == '`' || line[e] == '*') {
		e++
	}
	if e >= len(line) || line[e] != '(' || closeAt <= e {
		return false
	}
	inner := strings.TrimLeftFunc(line[e+1:closeAt], unicode.IsSpace)
	return inner != "" && (argMark > e || inner[0] == '{')
}

// withArgsRE is "with" and arguments: a JSON object, a quoted value, or a
// name followed by =, :, a quoted value or a number.
var withArgsRE = regexp.MustCompile(`^[:,-]?\s*with\s+(?:\{|"|'|[A-Za-z_][\w-]*\s*(?:[:=]\s*\S|"|'|\d))`)
