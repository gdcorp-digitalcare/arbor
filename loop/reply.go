package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
	"github.com/loaapp/arbor/model"
)

// The typed final reply (domain.ReplyDecl, model.md §3.3 "A typed final
// reply"). An agent that declares its reply's JSON Schema has every model
// call of the turn ask for it (request: FormatSchema, the provider native
// or prompted per candidate), and no call streams: a fragment of JSON is of
// no use to a client, and a reply that fails the check would have to be
// retracted. The client gets the reply as one entry when its step commits;
// interruption and redirect still cancel the call through its context.
//
// A final reply (a response with no calls; the closing call's; the
// exhausted budget's one call's; a resumed turn's journaled reply) is read
// as JSON: the whole text, or failing that the one fenced block, or the
// outermost object in it. It is held to the schema with the checker a
// tool's output uses (jsonschema). A reply that passes is the reply
// (Reply its JSON as extracted, ReplyValue the value) and is not screened
// as a leaked call; one that is not JSON is screened first, so a leaked
// call gets the guard's own retry. One that breaks the schema costs one of
// the declaration's retries: it stays journaled as it came, the next call's
// window carries ReplyInvalidNote naming every problem (never the value),
// and the model is asked again; each is audited (reply.invalid) and the
// turn's span counts them. Past the retries the turn fails with
// domain.CodeInvalidReply, not retryable. An interim reply (text beside
// calls) stays text, never checked.

// ReplyInvalidNote opens the note a retry's window carries; the problems
// follow it.
const ReplyInvalidNote = "Your last reply does not match the JSON Schema your reply must follow."

// replyTurn is the typed reply's state for one turn.
type replyTurn struct {
	failed   int      // replies that broke the schema this activation
	problems []string // the last one's, for the next call's note; nil: no note
	// owed says the next model call is a typed reply's retry: the
	// exhausted budget's one call may be followed by it.
	owed bool
}

// typed reports whether the agent declares a typed reply.
func (r *run) typed() bool { return r.req.Reply != nil }

// replySchema is what a typed agent's every model call asks for.
func (r *run) replySchema() *model.Schema {
	return &model.Schema{Name: schemaName(domain.DefinitionName(r.agent)), Schema: r.req.Reply.Schema}
}

// schemaName is a definition's name as the APIs take a schema's: 1-64 of
// a-z, A-Z, 0-9, '_' and '-', others as '_'; "reply" when nothing is left.
func schemaName(def string) string {
	var b strings.Builder
	for _, c := range def {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
		if b.Len() == 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "reply"
	}
	return b.String()
}

// replyCheck is what a final reply's check decided.
type replyCheck int

const (
	replyPassed  replyCheck = iota // the reply and its value stand
	replyRetry                     // ask the model again (a leaked call's retry, or one of the declaration's)
	replyExhaust                   // out of retries: the turn fails
)

// checkTyped holds a final reply to the agent's schema. mayLeakRetry is
// the leaked-call guard's (only the turn's ordinary calls are retried for
// a leak). On replyPassed text and value are the reply; on replyExhaust
// err is the turn's failure.
func (r *run) checkTyped(ctx context.Context, raw string, mayLeakRetry bool) (text string, value json.RawMessage, verdict replyCheck, err error) {
	value, ok := asObject(raw)
	if !ok {
		// not JSON as a whole: a leaked call is the guard's to retry, and
		// the JSON is read from what the guard leaves (a fence, an object
		// in prose)
		screened, retry := r.screenReply(ctx, strings.TrimSpace(raw), mayLeakRetry)
		if retry {
			return "", nil, replyRetry, nil
		}
		value, ok = extractJSON(screened)
	}
	problems := r.replyProblems(value, ok)
	if len(problems) == 0 {
		r.typedReply.problems = nil
		return string(value), value, replyPassed, nil
	}
	r.typedReply.failed++
	msgs := make([]string, len(problems))
	details := make([]domain.Detail, len(problems))
	for i, p := range problems {
		msgs[i] = p.Message
		details[i] = domain.FieldDetail(p.Field, p.Code, p.Message)
	}
	r.b.audit(map[string]any{"event": "reply.invalid", "attempt": r.typedReply.failed, "problems": len(problems)})
	trace.SpanFromContext(ctx).SetAttributes(attribute.Int("reply.invalid", r.typedReply.failed))
	r.log.WarnContext(ctx, "the model's reply breaks the agent's reply schema", slog.Int("attempt", r.typedReply.failed), slog.Int("problems", len(problems)))
	if r.typedReply.failed > r.req.Reply.RetriesOrDefault() {
		return "", nil, replyExhaust, domain.New(domain.CodeInvalidReply,
			fmt.Sprintf("the model's reply broke the agent's reply schema %d times, past its %d retries (%s)", r.typedReply.failed, r.req.Reply.RetriesOrDefault(), strings.Join(msgs, "; "))).
			WithDetails(details...).WithRetryable(false)
	}
	r.typedReply.problems, r.typedReply.owed = msgs, true
	return "", nil, replyRetry, nil
}

// replyProblems is what the schema finds wrong with a reply read as value
// (ok false: it is not one JSON object); none when it passes.
func (r *run) replyProblems(value json.RawMessage, ok bool) []jsonschema.Problem {
	if !ok {
		return []jsonschema.Problem{{Code: "format.json", Message: "the reply is not one JSON object"}}
	}
	return jsonschema.Validate(r.req.Reply.Schema, value)
}

// noteRefusedReply stages the reply_invalid note of a response the typed
// check will refuse (defect pass P4), so it commits with the response's own
// checkpoint: the check runs after that commit (checkTyped), this reads the
// same reply the same way and decides nothing. A typed agent's response
// with no calls, or its closing call's, is a final reply; a leaked call the
// guard asks again for is not a refusal.
func (r *run) noteRefusedReply(resp *model.Response) {
	closing := r.end.final != nil
	if !r.typed() || resp == nil || (!closing && len(resp.Calls()) > 0) {
		return
	}
	raw := resp.Text()
	value, ok := asObject(raw)
	if !ok {
		screened, _, retry := r.leakVerdict(strings.TrimSpace(raw), !closing)
		if retry {
			return
		}
		value, ok = extractJSON(screened)
	}
	problems := r.replyProblems(value, ok)
	if len(problems) == 0 {
		return
	}
	msgs := make([]string, len(problems))
	for i, p := range problems {
		msgs[i] = p.Message
	}
	r.b.stageEvent(domain.LedgerEventReplyInvalid, domain.ReplyInvalidPayload{AgentID: r.agent.ID, Attempt: r.typedReply.failed + 1, Problems: msgs})
}

// extractJSON reads a reply as one JSON object: the whole text, else the
// one fenced block, else the outermost object (the first balanced one);
// compacted. False when none of them is an object.
func extractJSON(text string) (json.RawMessage, bool) {
	text = strings.TrimSpace(text)
	if v, ok := asObject(text); ok {
		return v, true
	}
	if body, ok := oneFence(text); ok {
		if v, ok := asObject(body); ok {
			return v, true
		}
	}
	if obj, ok := outermostObject(text); ok {
		return asObject(obj)
	}
	return nil, false
}

// asObject is s compacted when it is one JSON object.
func asObject(s string) (json.RawMessage, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !json.Valid([]byte(s)) {
		return nil, false
	}
	var b bytes.Buffer
	if json.Compact(&b, []byte(s)) != nil {
		return nil, false
	}
	return b.Bytes(), true
}

// oneFence is the body of the text's code fence (``` or ~~~, an info
// string such as json allowed) when it has exactly one.
func oneFence(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	var bodies []string
	open, fence := -1, ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		switch {
		case open < 0 && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")):
			open, fence = i, t[:3]
		case open >= 0 && t == fence:
			bodies = append(bodies, strings.Join(lines[open+1:i], "\n"))
			open = -1
		}
	}
	if len(bodies) != 1 {
		return "", false
	}
	return bodies[0], true
}

// outermostObject is the first balanced {...} of text, strings read as
// strings (a brace inside one does not count).
func outermostObject(text string) (string, bool) {
	start := strings.IndexByte(text, '{')
	if start < 0 {
		return "", false
	}
	depth, inString, escaped := 0, false, false
	for i := start; i < len(text); i++ {
		c := text[i]
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return text[start : i+1], true
			}
		}
	}
	return "", false
}

// finishTyped ends the turn on a typed reply: its JSON text and its value.
func (r *run) finishTyped(exit, text string, value json.RawMessage) domain.LoopResult {
	res := r.finish(exit, text)
	res.ReplyValue = value
	return res
}

// replyNoteSpent clears the typed reply's note and its owed retry once the
// call that carried them has its reply (an after-reply stage).
func replyNoteSpent(_ context.Context, r *run, _ *reply) decision {
	r.typedReply.problems, r.typedReply.owed = nil, false
	return decision{}
}

// windowReplyNote carries the typed reply's retry note: every problem the
// checker found, never the value (a window source).
func windowReplyNote(_ context.Context, r *run, w *window) {
	if len(r.typedReply.problems) == 0 {
		return
	}
	w.items = append(w.items, domain.SystemText(ReplyInvalidNote+" "+strings.Join(r.typedReply.problems, "; ")+
		". Reply again with one JSON object that matches it, with nothing before or after it."))
}
