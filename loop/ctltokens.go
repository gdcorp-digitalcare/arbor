package loop

import (
	"regexp"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// Control tokens: a chat template's own markers a model prints as text
// (`<|im_end|>`, `<end_of_turn|>`, Gemma's thinking channel `<|channel>`
// … `<channel|>`). Found live: a local Gemma replied `<channel|>` beside a
// ws_read call; the loop journaled it as the reply's text and the next
// request carried it back to the model as its own words.
//
// A token is `<` and `>` around a name of [a-z_][a-z0-9_]{0,31} with a
// pipe inside the brackets on at least one side: `<|name|>`, `<|name>`,
// `<name|>`. Prose with a pipe is never one (the name and the brackets
// decide), and nothing inside a code span or a code fence that is a sample
// (the leak screen's reading of code) is touched. A paired channel,
// `<|channel>` … `<channel|>`, is the model's thinking: the span between
// leaves the reply for the response's reasoning. Any other token, and a
// lone channel token, is only dropped.

var ctlTokenRE = regexp.MustCompile(`^<(\|)?([a-z_][a-z0-9_]{0,31})(\|)?>`)

// ctlPartialRE is the head of a token that has not come whole yet.
var ctlPartialRE = regexp.MustCompile(`^<\|?[a-z0-9_]{0,32}\|?$`)

const ctlChannel = "channel"

type ctlToken struct {
	start, end  int
	name        string
	open, close bool // `<|name>` and `<name|>`
}

// controlTokens are the tokens in text outside code, in order.
func controlTokens(text string) []ctlToken {
	if !strings.Contains(text, "|") {
		return nil
	}
	var out []ctlToken
	var fences []span
	var code inlineCode
	scanned := false
	for i := 0; i < len(text); {
		k := strings.IndexByte(text[i:], '<')
		if k < 0 {
			break
		}
		i += k
		m := ctlTokenRE.FindStringSubmatchIndex(text[i:])
		if m == nil || (m[2] < 0 && m[6] < 0) {
			i++
			continue
		}
		if !scanned {
			_, fences = findLeakedBlocks(text, leakNames{}, nil)
			scanned = true
		}
		t := ctlToken{start: i, end: i + m[1], name: text[i+m[4] : i+m[5]], open: m[2] >= 0 && m[6] < 0, close: m[2] < 0 && m[6] >= 0}
		i = t.end
		if inSpans(fences, t.start) || code.inside(text, t.start) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func inSpans(spans []span, at int) bool {
	for _, s := range spans {
		if at >= s.start && at < s.end {
			return true
		}
	}
	return false
}

// stripControlTokens is text without its control tokens and the thinking
// of its paired channels (trimmed, joined by a newline).
func stripControlTokens(text string) (clean, thoughts string) {
	toks := controlTokens(text)
	if len(toks) == 0 {
		return text, ""
	}
	var b strings.Builder
	var th []string
	at := 0
	for k, t := range toks {
		if t.start < at {
			continue
		}
		b.WriteString(text[at:t.start])
		at = t.end
		if t.name != ctlChannel || !t.open {
			continue
		}
		for _, c := range toks[k+1:] {
			if c.name == ctlChannel && c.close {
				if s := strings.TrimSpace(text[t.end:c.start]); s != "" {
					th = append(th, s)
				}
				at = c.end
				break
			}
		}
	}
	b.WriteString(text[at:])
	return b.String(), strings.Join(th, "\n")
}

// stripResponse takes the control tokens out of the response's assistant
// text before anything journals or sends it, and puts the thinking of a
// paired channel in a reasoning item ahead of the message (the shape a
// provider's own reasoning has). A message left empty goes; a response
// left with nothing says nothing (emptyCompletion).
func stripResponse(resp *model.Response) {
	if resp == nil {
		return
	}
	var out []domain.Item
	changed := false
	for _, it := range resp.Output {
		if it.Kind() != domain.ItemMessage || it.Role != domain.RoleAssistant {
			out = append(out, it)
			continue
		}
		var thoughts []string
		keep := false
		if it.Content.IsString {
			clean, th := stripControlTokens(it.Content.Text)
			if clean != it.Content.Text {
				it.Content = domain.Text(strings.TrimSpace(clean))
				thoughts = append(thoughts, th)
				changed = true
			}
			keep = strings.TrimSpace(it.Content.Text) != ""
		} else {
			parts := make([]domain.Part, 0, len(it.Content.Parts))
			for _, p := range it.Content.Parts {
				if p.Type == domain.PartOutputText {
					if clean, th := stripControlTokens(p.Text); clean != p.Text {
						p.Text = strings.TrimSpace(clean)
						thoughts = append(thoughts, th)
						changed = true
						if p.Text == "" {
							continue
						}
					}
				}
				parts = append(parts, p)
			}
			it.Content = domain.Parts(parts...)
			keep = len(parts) > 0
		}
		var rs []domain.Part
		for _, th := range thoughts {
			if th != "" {
				rs = append(rs, domain.Part{Type: domain.PartReasoningText, Text: th})
			}
		}
		if len(rs) > 0 {
			out = append(out, domain.Item{Type: domain.ItemReasoning, Content: domain.Parts(), RawContent: rs})
		}
		if keep {
			out = append(out, it)
		}
	}
	if changed {
		resp.Output = out
	}
}

// ctlFilter holds streamed text back where a control token may be, so a
// token never reaches the stream, nor half of one: it keeps what came, and
// gives out what the stripped text has past what it gave. It holds the
// head of a token not whole yet, a paired channel's opener until its
// closer (or the end), and a line with a backtick that a token sits on
// (the span may close later). A token has a pipe: until one has come the
// text goes as it is, less a tail that may become one.
type ctlFilter struct {
	acc  strings.Builder
	out  int  // bytes of the stripped text given out
	held bool // the last push held a tail back
	pipe bool // a pipe has come: a token may be in what came
}

func (f *ctlFilter) push(delta string) string {
	if delta == "" {
		return ""
	}
	f.acc.WriteString(delta)
	// nothing held and nothing in the delta that opens or closes a token:
	// it goes as it is
	if !f.held && !strings.ContainsAny(delta, "<|") {
		f.out += len(delta)
		return delta
	}
	f.pipe = f.pipe || strings.Contains(delta, "|")
	all := f.acc.String()
	h := f.holdPoint(all)
	f.held = h < len(all)
	return f.give(all[:h])
}

func (f *ctlFilter) flush() string {
	all := f.acc.String()
	s := f.give(all)
	f.reset()
	return s
}

func (f *ctlFilter) reset() { f.acc.Reset(); f.out, f.held, f.pipe = 0, false, false }

// give is what the stripped eval has past what went out.
func (f *ctlFilter) give(eval string) string {
	s := eval
	if f.pipe {
		s, _ = stripControlTokens(eval)
	}
	if len(s) <= f.out {
		return ""
	}
	d := s[f.out:]
	f.out = len(s)
	return d
}

// holdPoint is where the held tail of all starts (len(all): nothing held).
func (f *ctlFilter) holdPoint(all string) int {
	h := len(all)
	from := max(0, len(all)-36)
	if i := strings.LastIndexByte(all[from:], '<'); i >= 0 && ctlPartialRE.MatchString(all[from+i:]) {
		h = from + i
	}
	if !f.pipe {
		return h
	}
	toks := controlTokens(all[:h])
	line := strings.LastIndexByte(all[:h], '\n') + 1
	for k, t := range toks {
		if t.name == ctlChannel && t.open {
			paired := false
			for _, c := range toks[k+1:] {
				if c.name == ctlChannel && c.close {
					paired = true
					break
				}
			}
			if !paired {
				h = min(h, t.start)
				break
			}
		}
	}
	for _, t := range toks {
		if t.start >= line && t.start < h && strings.Contains(all[line:t.start], "`") {
			h = min(h, line)
			break
		}
	}
	return h
}
