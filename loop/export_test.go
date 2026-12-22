package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// ChildrenTail renders the children block for the request's agent as an
// activation that has consumed the request's due messages would: it loads
// history first, exactly as Run does, so a child's report from an earlier
// epoch (not just this turn's own batch) is seen.
func (e *Engine) ChildrenTail(ctx context.Context, req domain.LoopRequest) string {
	tc := req.Turn
	tc.Meter = nil // the loop's own view over the rows
	r := &run{e: e, req: req, agent: req.Turn.Agent, tools: newTable(), b: newStepBuilder(tc), log: e.cfg.Logger}
	if err := r.loadHistory(ctx); err != nil {
		panic(err) // test helper only
	}
	r.noteConsumed(req.Turn.Batch)
	return r.childrenTail(ctx)
}

// LeakedCall is a leaked call's range and name, for the detector's tests.
type LeakedCall = leakedCall

// LeakNames builds the names a leaked call may carry.
func LeakNames(tools, keys []string) leakNames {
	n := leakNames{tools: map[string]bool{}, keys: map[string]bool{}}
	for _, t := range tools {
		n.tools[t] = true
	}
	for _, k := range keys {
		n.keys[k] = true
	}
	return n
}

// WithParams is n with the tools' parameter names, as the guard reads them
// from each tool's schema.
func WithParams(n leakNames, params map[string][]string) leakNames {
	n.params = map[string]map[string]bool{}
	for tool, ps := range params {
		n.tools[tool] = true
		n.params[tool] = map[string]bool{}
		for _, p := range ps {
			n.params[tool][p] = true
		}
	}
	return n
}

// KindOf is a leaked block's kind: call, prose or secret.
func KindOf(l leakedCall) string { return string(l.Kind) }

// FindLeakedCalls is findLeakedCalls.
func FindLeakedCalls(text string, n leakNames) []leakedCall { return findLeakedCalls(text, n) }

// StripLeakedCalls is the final screen's reply: text as it may go out.
func StripLeakedCalls(text string, n leakNames) string {
	out, _ := screenLeaks(text, n)
	return out
}

// MaxHold is the most the streaming hold-back keeps of an unclosed object
// or text tag.
const MaxHold = maxTextTag

// MaxCallHold is the most it keeps of a block that reads as a call.
const MaxCallHold = maxCallHold

// Chunks splits text into deltas of size bytes.
func Chunks(text string, size int) []string {
	var out []string
	for i := 0; i < len(text); i += size {
		out = append(out, text[i:min(i+size, len(text))])
	}
	return out
}

// StreamThroughLeakFilter streams text through the leaked-call hold-back
// in chunks of size bytes and returns what reached the client.
func StreamThroughLeakFilter(text string, n leakNames, size int) string {
	f := newLeakFilter(n)
	var out strings.Builder
	for _, c := range Chunks(text, size) {
		out.WriteString(f.push(c))
	}
	return out.String() + f.flush()
}

// StreamBeforeFlush is what of text the hold-back streamed before the
// response ended.
func StreamBeforeFlush(text string, n leakNames, size int) string {
	f := newLeakFilter(n)
	var out strings.Builder
	for _, c := range Chunks(text, size) {
		out.WriteString(f.push(c))
	}
	return out.String()
}

// ReplayDiff is what a replay's matcher finds different between a request
// the fork would send and a recorded one (both rendered as the record
// renders them): the parts and the first item that differ.
func ReplayDiff(fork, recorded model.Request, forkPurpose, recordedPurpose string) ([]string, int) {
	a := canonicalRequest(forkPurpose, requestView(fork, 0))
	b := canonicalRequest(recordedPurpose, requestView(recorded, 0))
	return a.diff(b)
}

// InlineImages is inlineImages, for the tests.
func InlineImages(ctx context.Context, arts domain.ArtifactStore, items []domain.Item) []domain.Item {
	return inlineImages(ctx, arts, items)
}

// RequestView is requestView, which marshals each item itself: the
// reference the turn's memo of items' JSON is held to.
func RequestView(req model.Request, limit int) json.RawMessage { return requestView(req, limit) }

// ContextHashOf is a request's context hash as digestOf computes it, every
// item marshalled by itself.
func ContextHashOf(req model.Request) string {
	h := sha256.New()
	h.Write([]byte(req.Instructions))
	for _, it := range req.Items {
		h.Write([]byte{0})
		h.Write(mustJSON(it))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// ItemWire is the turn's memo of the request's items' JSON.
type ItemWire struct{ w itemWire }

func (i *ItemWire) Marshal(items []domain.Item) []json.RawMessage { return i.w.marshal(items) }
func (i *ItemWire) Lookup(items []domain.Item) []json.RawMessage  { return i.w.lookup(items) }

// StripControlTokens is text without a chat template's control tokens, the
// paired channel's thoughts apart.
func StripControlTokens(text string) (clean, thoughts string) { return stripControlTokens(text) }

// ControlFilter is the stream's hold-back for control tokens.
type ControlFilter struct{ f ctlFilter }

func (c *ControlFilter) Push(delta string) string { return c.f.push(delta) }
func (c *ControlFilter) Flush() string            { return c.f.flush() }
