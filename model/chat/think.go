package chat

import "strings"

// thinkFilter strips <think>...</think> spans from a token stream, routing
// their contents to reasoning. Qwen-family templates served by llama.cpp
// emit the tags inline even when thinking is disabled; without this they
// would leak into deltas and replies. Text inside an unclosed tag is held
// back until the tag resolves.
type thinkFilter struct {
	inside bool
	pend   string // possible partial tag at the end of the last chunk
}

const (
	thinkOpen  = "<think>"
	thinkClose = "</think>"
)

// feed returns the visible text and the reasoning text contributed by chunk.
func (f *thinkFilter) feed(chunk string) (visible, reasoning string) {
	s := f.pend + chunk
	f.pend = ""
	var vis, rsn strings.Builder
	for s != "" {
		if f.inside {
			if i := strings.Index(s, thinkClose); i >= 0 {
				rsn.WriteString(s[:i])
				s = s[i+len(thinkClose):]
				f.inside = false
				continue
			}
			keep := partialSuffix(s, thinkClose)
			rsn.WriteString(s[:len(s)-keep])
			f.pend = s[len(s)-keep:]
			break
		}
		if i := strings.Index(s, thinkOpen); i >= 0 {
			vis.WriteString(s[:i])
			s = s[i+len(thinkOpen):]
			f.inside = true
			continue
		}
		keep := partialSuffix(s, thinkOpen)
		vis.WriteString(s[:len(s)-keep])
		f.pend = s[len(s)-keep:]
		break
	}
	return vis.String(), rsn.String()
}

// flush returns anything still held back (an unterminated partial tag is
// returned as visible text).
func (f *thinkFilter) flush() (visible, reasoning string) {
	p := f.pend
	f.pend = ""
	if f.inside {
		return "", p
	}
	return p, ""
}

// partialSuffix returns the length of the longest suffix of s that is a
// proper prefix of tag.
func partialSuffix(s, tag string) int {
	for n := len(tag) - 1; n > 0; n-- {
		if n <= len(s) && strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}
