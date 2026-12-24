package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// PostMessage delivers a client message to an agent (docs/model.md §7.2).
// It checks the post grant, rejects closing, closed or parked targets (a
// parked agent is not claimable, §7.2: conflict.parked, the park's reason in
// details; an answer to a call it holds also the detail actor_parked on
// call_id: parkedRefusal), checks an answer to a held call against the
// call waiting
// (conflict.no_pending_approval / no_pending_call otherwise, who may answer
// it: auth.forbidden; §7.3c), and inserts the message
// with the caller's trace context. A session whose budget is exhausted
// under onExhausted: refuse turns user messages away
// (conflict.budget_exhausted, §10.2), and an actor whose inbox control
// refuses the caller's role turns its user messages away
// (conflict.inbox_refused, §2.2 "The inbox control"). A user message's payload.artifacts
// names artifacts of the session by ref (§2.2 "A message that references
// artifacts"): each must be one the caller may read in the session's
// artifact store (not_found.artifact otherwise), and the message lands
// with the refs.
type PostMessage struct {
	Coord interface {
		domain.Actors
		domain.Inbox
		domain.Ledger
		domain.Participants
		// AppendEvents records a refusal at the door
		// (domain.LedgerEventRefusedAtDoor), outside any step
		AppendEvents(ctx context.Context, sessionID string, events []domain.LedgerEvent, now time.Time) error
	}
	// Artifacts is the session's artifact store the refs are checked
	// against; nil refuses a message that names any.
	Artifacts domain.ArtifactStore
	Clock     domain.Clock
	IDs       domain.IDGen
	// Dev is a development node's: an operator there posts anywhere, an
	// internal actor included (docs/2026-11-06-design-exposure.md D3).
	Dev bool
}

// Do runs the use case for the caller, resolved against the session (a
// delegated identity is judged and stamped as the person, the service that
// delegated recorded as posted_by: domain.Delegated).
func (u PostMessage) Do(ctx context.Context, c domain.Caller, cmd PostMessageCmd) (PostMessageResult, error) {
	session, err := callerSession(c)
	if err != nil {
		return PostMessageResult{}, err
	}
	// an operator on a development node posts anywhere (D3); anywhere, an
	// operator answers a held call as itself (Caller.MayAnswer, judged
	// below by CheckCallAnswer), which is no post to the actor
	answer := false
	if (c.Kind == domain.CallerOperator || cmd.AsParent != "") && cmd.Kind == domain.KindClientEvent {
		_, answer, _ = callAnswerInput(cmd.Payload)
	}
	allowed := c.Reaches(domain.ActionPost, domain.AgentByID(cmd.AgentID)) || (u.Dev && c.Kind == domain.CallerOperator) || answer
	var agent domain.Agent
	if !allowed {
		// A grant on an instanced root's definition covers the caller's
		// own instance (model.md §4 "Route modes"), and one on a relay's
		// definition every exposed child of it (§3 "The relay"): judged on
		// the row.
		if a, err := u.Coord.GetAgent(ctx, cmd.AgentID); err == nil && a.SessionID == session.ID && (a.InstanceKey != "" || a.ParentID != "") {
			allowed, agent = c.Reaches(domain.ActionPost, a), a
		}
	}
	if !allowed {
		return PostMessageResult{}, c.Refuse("no post grant on this session")
	}
	if session.Status == domain.SessionArchived {
		return PostMessageResult{}, domain.ErrSessionArchived(session.ID)
	}
	// A keyed post whose message was stored before this attempt is answered
	// as the first post was, ahead of every refusal below: the session
	// closing, the actor closed or parked, the budget spent, the inbox
	// control are judgments of a new message, and a repeat is none (K-63).
	// It writes nothing: no refusal record, no unpark. An archived session's
	// rows are gone from the kernel's tables: its refusal above stands.
	if res, found, err := u.keyedRepeat(ctx, c, session.ID, cmd); err != nil || found {
		return res, err
	}
	if session.Status != domain.SessionRunning {
		refused := domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("session %q is %s", session.ID, session.Status)).WithRetryable(false)
		if session.Successor != "" {
			// it continues as another (model.md §2.1 "The successor")
			refused = refused.WithDetails(domain.Detail{Field: "successor", Code: "continues_as", Message: "the session that continues it", Value: session.Successor})
		}
		return PostMessageResult{}, refused
	}

	if agent.ID == "" {
		if agent, err = u.Coord.GetAgent(ctx, cmd.AgentID); err != nil {
			return PostMessageResult{}, err
		}
	}
	if agent.SessionID != session.ID {
		// An agent in another session is invisible here, not merely forbidden.
		return PostMessageResult{}, domain.NotFound("agent", cmd.AgentID)
	}
	if !domain.IsExposed(agent) && !c.ReachesInternal(u.Dev) && !answer {
		// exposure is the only surface (docs/2026-11-06-design-exposure.md D3): nothing
		// from outside posts to an internal actor, whatever it holds
		return PostMessageResult{}, domain.As(c.Refuse(fmt.Sprintf("agent %q is internal: only Arbor's own machinery, or an operator on a development node, posts to it", agent.ID))).
			WithDetails(domain.Detail{Field: "agent", Code: "internal", Message: "the actor is not exposed", Value: agent.ID})
	}
	switch agent.Status {
	case domain.AgentClosing:
		return PostMessageResult{}, domain.Conflict(domain.CodeSessionClosing, fmt.Sprintf("agent %q is closing", agent.ID)).WithRetryable(false)
	case domain.AgentClosed:
		return PostMessageResult{}, domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", agent.ID)).WithRetryable(false)
	}
	// A parked agent is not claimable until it is terminated or unparked
	// (model.md §7.2): a message to it would wait forever, so it is refused
	// here. The status says it; the reason and the error are its park
	// event's. One exception (tasks 25d, 28c): an agent the model being out
	// of reach parked for good (its retry wakes spent, or a limit at the
	// edge: a spent budget, a rate limit that would not lift;
	// domain.Park.Resumable) is not at fault, so the next message brings it
	// back: an unpark lands ahead of it.
	var unpark *domain.UnparkPayload
	if agent.Status == domain.AgentParked {
		parks, err := lastParks(ctx, u.Coord, session.ID)
		if err != nil {
			return PostMessageResult{}, err
		}
		p := parks[agent.ID]
		if !p.Resumable() {
			return PostMessageResult{}, parkedRefusal(c, agent, p, cmd)
		}
		unpark = &domain.UnparkPayload{By: domain.UnparkByMessage, Reason: p.Reason}
	}

	kind := cmd.Kind
	if kind == "" {
		kind = domain.KindUserMsg
	}
	if kind != domain.KindUserMsg && kind != domain.KindClientEvent {
		return PostMessageResult{}, domain.Invalid("message kind may not be posted by a client",
			domain.FieldDetail("kind", "not_allowed", fmt.Sprintf("kind %q is reserved for the platform; post user_msg or client_event", kind)))
	}
	// A session whose cost cap refuses (its budget under onExhausted:
	// refuse, a session cap's refuse or stop, docs/2026-10-04-design-kernel.md §7)
	// takes no new user message (model.md §10.2): a turn would only spend
	// more. An approval answer or another client event still lands.
	if kind == domain.KindUserMsg {
		if domain.NewMeterView(domain.Agent{}, nil, session).Allows(domain.CounterCostMicros) != nil {
			return PostMessageResult{}, domain.Conflict(domain.CodeBudgetExhausted, "this session's budget is spent; it takes no new messages").WithRetryable(false)
		}
		// An actor whose inbox control refuses the caller's role takes no
		// user message from it while it stays open (model.md §2.2 "The
		// inbox control"): the fact is its own committed state. The role
		// is the speaker's the message would carry (domain.Caller.Poster);
		// a service and an operator are not roles and are never refused.
		// The door records the refusal for the actor to count in its next
		// step (domain.KindInboxRefused): its tally is a committed fact
		// of its own state, as the control is. At most one record waits
		// per actor (domain.InboxRefusalID): a refusal while one is
		// pending records nothing more.
		if role := inboxRole(c); domain.InboxOf(agent).Refuses(role) {
			now := u.Clock.Now()
			if _, _, err := u.Coord.InsertMessage(ctx, domain.InboxRefusalMessage(agent, role, now), now); err != nil {
				return PostMessageResult{}, err
			}
			// every refusal on the ledger, who and why, never the text:
			// view/activity tells it (the record above waits at most one
			// per actor)
			control := domain.InboxOf(agent)
			refused := domain.RefusedAtDoorPayload{Role: role, Reason: control.Reason, Message: control.Message, At: now}
			if sp := c.Poster().Speaker; sp != nil {
				refused.Participant = sp.Participant
			}
			raw, _ := json.Marshal(refused)
			if err := u.Coord.AppendEvents(ctx, session.ID, []domain.LedgerEvent{{AgentID: agent.ID, Kind: domain.LedgerEventRefusedAtDoor, Payload: raw}}, now); err != nil {
				return PostMessageResult{}, err
			}
			return PostMessageResult{}, domain.InboxRefusal(control, role)
		}
	}
	payload, err := jsonObject(cmd.Payload, "payload")
	if err != nil {
		return PostMessageResult{}, err
	}
	// The speaker is the authenticated identity, nothing else (model.md §4
	// "Participants"): a client never names one (nor posted_by), and every
	// kind a client posts is stamped alike (domain.Caller.Poster): speaker
	// from the participant the caller is judged as (absent for a caller who is
	// none), posted_by when a service delegated for them. An answer to a
	// held call carries the same stamp as by and posted_by
	// (domain.CheckCallAnswer).
	if payload, err = stampPoster(payload, c.Poster()); err != nil {
		return PostMessageResult{}, err
	}
	if kind == domain.KindUserMsg {
		if err := u.checkArtifactRefs(ctx, c, session.ID, payload); err != nil {
			return PostMessageResult{}, err
		}
	}
	// An answer to a held call (model.md §7.3c) must name a call that is
	// waiting, fit its reason, and come from one who may answer it; it
	// lands normalized, with the caller as the answerer.
	var answering *answerAtDoor
	if kind == domain.KindClientEvent {
		if in, ok, err := callAnswerInput(payload); err != nil {
			return PostMessageResult{}, err
		} else if ok {
			in.ByParent = cmd.AsParent
			res, done, ans, err := u.judgeAnswer(ctx, c, session.ID, agent, in)
			if err != nil || done {
				return res, err
			}
			answering = ans
			if payload, err = json.Marshal(ans.ans); err != nil {
				return PostMessageResult{}, domain.Internal("encode the answer", err)
			}
		}
	}
	traceContext := cmd.TraceContext
	if traceContext == "" {
		traceContext = domain.TraceContextFrom(ctx)
	}

	// The poster's participant row keeps the scopes the person carries
	// now (model.md §4.1 "The identity a turn runs as"): a turn this message
	// wakes runs with them. Refreshed before the message lands, in one
	// idempotent write, when the person posting (not a service posting for
	// them) carries another set than the row.
	if pt := c.Participant; pt != nil && pt.Subject == c.Identity.Subject && !c.Identity.IsDelegated() && !pt.SameScopes(c.Identity.Scopes) {
		if _, err := u.Coord.IdentifyParticipant(ctx, session.ID, pt.ID, pt.Subject, pt.Audience, c.Identity.Scopes, u.Clock.Now()); err != nil {
			return PostMessageResult{}, err
		}
	}
	if unpark != nil {
		if _, err := leaveUnpark(ctx, u.Coord, u.Clock, u.IDs, agent, *unpark, traceContext); err != nil {
			return PostMessageResult{}, err
		}
	}
	now := u.Clock.Now()
	id := cmd.MessageID
	if answering != nil {
		// one message per hold: the store's insert is idempotent on the
		// id, so a second answer lands nothing and is told apart below
		id = CallAnswerID(agent.ID, answering.call)
	}
	keyed := id == "" && cmd.Key != ""
	if keyed {
		id = KeyedMessageID(c, agent.ID, cmd.Key)
	}
	if id == "" {
		id = u.IDs.NewID()
	}
	msg := domain.Message{
		ID:           id,
		SessionID:    session.ID,
		ToAgent:      agent.ID,
		Kind:         kind,
		Payload:      payload,
		DeliverAt:    now,
		TraceContext: traceContext,
		CreatedAt:    now,
		// who spoke, on the field a turn's identity is read from: the one
		// place it is kept (stampPoster writes no copy)
		Speaker: domain.CloneSpeaker(c.Poster().Speaker),
	}
	var seq int64
	var inserted bool
	for try := 1; ; try++ {
		if answering != nil {
			// the insert is made on the head of the actor judged above
			// (domain.Message.IfLedgerHead): a step committed since, a
			// timeout's decision among them, refuses it (H5)
			head := agent.LedgerHead
			msg.IfLedgerHead = &head
		}
		var err error
		seq, inserted, err = u.Coord.InsertMessage(ctx, msg, now)
		if err == nil {
			break
		}
		if answering == nil || !domain.HasCode(err, domain.CodeActorMoved) || try >= answerInsertTries {
			// after the last try the caller gets the retryable
			// conflict.actor_moved, never a 202
			return PostMessageResult{}, err
		}
		// the actor committed since it was read: read it and the steps
		// again; a call decided meanwhile is refused as one decided before
		if agent, err = u.Coord.GetAgent(ctx, agent.ID); err != nil {
			return PostMessageResult{}, err
		}
		res, done, ans, err := u.judgeAnswer(ctx, c, session.ID, agent, answering.in)
		if err != nil || done {
			return res, err
		}
		answering = ans
		if msg.Payload, err = json.Marshal(ans.ans); err != nil {
			return PostMessageResult{}, domain.Internal("encode the answer", err)
		}
	}
	if answering != nil && !inserted {
		// The insert answers the stored message's seq when an answer to
		// this hold landed first: the stored one is the answer, and this
		// one is its repeat or is refused. An answer this insert stored
		// is this one: nothing to read back.
		stored, found, err := u.storedAnswer(ctx, session.ID, seq)
		if err != nil {
			return PostMessageResult{}, err
		}
		if !found {
			// found stored under the answer's id: the row is an answer
			return PostMessageResult{}, domain.Internal(fmt.Sprintf("the answer stored at %d is not on the ledger", seq), nil)
		}
		if !sameAnswer(stored, answering.ans) {
			return PostMessageResult{}, answeredRefusal(c, answering.in, answering.ans, stored, msg.ID)
		}
	}
	if keyed && !inserted {
		return u.repeated(ctx, session.ID, msg, seq)
	}
	return PostMessageResult{MessageID: msg.ID, Seq: seq}, nil
}

// answerInsertTries bounds how often the door reads an actor again and
// inserts an answer, each time the actor's head moved under it
// (conflict.actor_moved). Every commit of the actor moves the head, so a busy
// actor could refuse forever; after the last try the caller is told, with
// the retryable conflict.
const answerInsertTries = 3

// judgeAnswer judges an answer to a held call against agent as the door
// read it: done is true when the answer is settled here (res and err are
// the post's answer: a repeat, or a refusal), else ans is the answer to
// insert. The committed state holds the call until the answering turn's
// final step; its decision commits first, with the turn's first step
// (docs/held-calls.md H5), and a park after it leaves the state as it was
// (H26). The steps since the call was held say whether it is decided; a
// call decided takes nothing new, and a repeat of the answer that decided
// it is told so (answerDecided).
func (u PostMessage) judgeAnswer(ctx context.Context, c domain.Caller, sessionID string, agent domain.Agent, in domain.AnswerInput) (res PostMessageResult, done bool, ans *answerAtDoor, err error) {
	answer, err := domain.CheckCallAnswer(agent, c, in)
	if err != nil {
		if domain.HasCode(err, domain.CodeNoPendingCall) || domain.HasCode(err, domain.CodeNoPendingApproval) {
			// the call is not in the state: a turn may have settled it
			// with this very answer (a retry of one that landed)
			res, err = u.answerSettled(ctx, c, sessionID, agent, in, err)
			return res, true, nil, err
		}
		return PostMessageResult{}, true, nil, err
	}
	held, _ := domain.HeldOf(agent.State)
	call, _ := held.Find(answer.CallID)
	steps, err := domain.StepsSinceHeld(ctx, domain.NewLedgerReader(u.Coord, sessionID, agent.ID), agent.ID, held)
	if err != nil {
		return PostMessageResult{}, true, nil, err
	}
	if domain.DecidedCalls(steps)[answer.CallID] {
		res, err = u.answerDecided(ctx, c, sessionID, agent, call, steps, answer, in)
		return res, true, nil, err
	}
	return PostMessageResult{}, false, &answerAtDoor{call: call, ans: answer, in: in}, nil
}

// keyedRepeat reads the message a keyed post's id names, before any refusal:
// found is true when it was stored already, and then res is the first post's
// answer (Repeated, its id and seq) when kind and payload are the same, else
// err is the key's refusal (domain.CodeIdempotencyKey). Nothing is written.
// A post that is not keyed, an answer to a held call (its id is the hold's),
// and one whose kind or payload the later checks refuse are not looked up:
// they take the road a first post takes.
func (u PostMessage) keyedRepeat(ctx context.Context, c domain.Caller, sessionID string, cmd PostMessageCmd) (res PostMessageResult, found bool, err error) {
	if cmd.MessageID != "" || cmd.Key == "" {
		return PostMessageResult{}, false, nil
	}
	kind := cmd.Kind
	if kind == "" {
		kind = domain.KindUserMsg
	}
	if kind != domain.KindUserMsg && kind != domain.KindClientEvent {
		return PostMessageResult{}, false, nil
	}
	payload, perr := jsonObject(cmd.Payload, "payload")
	if perr != nil {
		return PostMessageResult{}, false, nil
	}
	if kind == domain.KindClientEvent {
		if _, ok, aerr := callAnswerInput(payload); aerr != nil || ok {
			return PostMessageResult{}, false, nil
		}
	}
	if payload, perr = stampPoster(payload, c.Poster()); perr != nil {
		return PostMessageResult{}, false, nil
	}
	id := KeyedMessageID(c, cmd.AgentID, cmd.Key)
	stored, ok, err := u.Coord.MessageByID(ctx, sessionID, id)
	if err != nil || !ok {
		return PostMessageResult{}, false, err
	}
	if stored.Kind != kind || !sameJSON(stored.Payload, payload) {
		return PostMessageResult{}, true, domain.ErrIdempotencyKey()
	}
	return PostMessageResult{MessageID: stored.ID, Seq: stored.Seq, Repeated: true}, true, nil
}

// repeated answers a keyed post whose message was stored before this
// attempt (the insert answered stored false: the id was held): the
// stored message is read back from the ledger (an arrival row stays
// whether a turn consumed it or not), and the post is the first one's
// repeat when its kind and payload are the same, else its key is refused
// (domain.CodeIdempotencyKey). The insert stored nothing, so nothing is
// counted, woken or recorded a second time.
func (u PostMessage) repeated(ctx context.Context, sessionID string, msg domain.Message, seq int64) (PostMessageResult, error) {
	rows, err := u.Coord.LedgerSince(ctx, sessionID, seq-1, 1)
	if err != nil {
		return PostMessageResult{}, err
	}
	if len(rows) != 1 || rows[0].Entry != "message" || rows[0].Seq != seq {
		return PostMessageResult{}, domain.Internal(fmt.Sprintf("the message stored at %d is not on the ledger", seq), nil)
	}
	if rows[0].Kind != string(msg.Kind) || !sameJSON(rows[0].Payload, msg.Payload) {
		return PostMessageResult{}, domain.ErrIdempotencyKey()
	}
	return PostMessageResult{MessageID: msg.ID, Seq: seq, Repeated: true}, nil
}

// answerAtDoor is an answer the door took: the held call it answers, the
// answer as it lands and as it was given.
type answerAtDoor struct {
	call domain.HeldCall
	ans  domain.CallAnswer
	in   domain.AnswerInput
}

// storedAnswer is the answer stored at seq (the session's ledger row at
// that position, a message's payload); found is false when the row there
// is no call answer (another message a step consumed). err is the store's
// failure alone.
func (u PostMessage) storedAnswer(ctx context.Context, sessionID string, seq int64) (domain.CallAnswer, bool, error) {
	return storedAnswerAt(ctx, u.Coord, sessionID, seq)
}

// storedAnswerAt is the call answer stored at seq in the session's ledger,
// and whether the message there is one: what the door and the replay's
// feed read back after an insert under a call's answer id.
func storedAnswerAt(ctx context.Context, led domain.Ledger, sessionID string, seq int64) (domain.CallAnswer, bool, error) {
	rows, err := led.LedgerSince(ctx, sessionID, seq-1, 1)
	if err != nil {
		return domain.CallAnswer{}, false, err
	}
	if len(rows) == 1 && rows[0].Entry == "message" && rows[0].Seq == seq {
		if a, ok := domain.IsCallAnswer(domain.Message{Kind: domain.MessageKind(rows[0].Kind), Payload: rows[0].Payload}); ok {
			return a, true, nil
		}
	}
	return domain.CallAnswer{}, false, nil
}

// answerDecided answers an answer to a call the steps since its hold
// decided (the answering turn's first commit, its final step not yet
// committed): the answer that decided it, consumed by one of those steps
// (or recorded by a pass before), is found on the ledger; this one is its
// repeat (the stored message) or is refused. A call decided by its
// timeout, or by an answer the ledger does not show, refuses every answer.
func (u PostMessage) answerDecided(ctx context.Context, c domain.Caller, sessionID string, agent domain.Agent, call domain.HeldCall, steps []domain.TurnStep, ans domain.CallAnswer, in domain.AnswerInput) (PostMessageResult, error) {
	for _, st := range steps {
		for _, seq := range st.Processed {
			stored, found, err := u.storedAnswer(ctx, sessionID, seq)
			if err != nil {
				return PostMessageResult{}, err // the store's failure, never a refusal
			}
			if !found || stored.CallID != call.CallID {
				continue
			}
			if sameAnswer(stored, ans) {
				return PostMessageResult{MessageID: CallAnswerID(agent.ID, call), Seq: seq}, nil
			}
			return PostMessageResult{}, answeredRefusal(c, in, ans, stored, CallAnswerID(agent.ID, call))
		}
	}
	return PostMessageResult{}, domain.CallDecidedRefusal(in)
}

// settledScan bounds how many entries of an actor's own ledger, newest
// first, the door reads for an answer to a call the state no longer holds.
const settledScan = 1000

// answerSettled answers an answer to a call the state does not hold
// (refused is the door's refusal): when a turn took an answer to that call
// and settled it, the answer is in the actor's own ledger as a message it
// consumed (K-63). The same answer from the same answerer is the repeat
// (the stored message's seq; its id is not on the ledger, so the result
// carries none), another is refused as answered (answeredRefusal), and no
// answer found is the door's refusal as it was. The read runs only on this
// refusal path, newest entry first and bounded by settledScan.
func (u PostMessage) answerSettled(ctx context.Context, c domain.Caller, sessionID string, agent domain.Agent, in domain.AnswerInput, refused error) (PostMessageResult, error) {
	it := domain.NewLedgerReader(u.Coord, sessionID, agent.ID).Back(ctx, 0)
	for n := 0; n < settledScan; n++ {
		e, ok, err := it.Next(ctx)
		if err != nil {
			return PostMessageResult{}, err // the store's failure, never a refusal
		}
		if !ok {
			break
		}
		if e.Kind != domain.ActorReceived || e.Type != string(domain.KindClientEvent) {
			continue
		}
		stored, isAnswer := domain.IsCallAnswer(domain.Message{Kind: domain.KindClientEvent, Payload: e.Body})
		if !isAnswer || stored.CallID != in.CallID {
			continue
		}
		cand := answerOf(c, in)
		if sameAnswer(stored, cand) {
			return PostMessageResult{Seq: e.Seq}, nil
		}
		return PostMessageResult{}, answeredRefusal(c, in, cand, stored, "")
	}
	return PostMessageResult{}, refused
}

// answerOf is the answer in as the door would have normalised it for c, for
// a call it no longer holds, so that its reason is not known: a result is a
// result or a completion alike (sameKind).
func answerOf(c domain.Caller, in domain.AnswerInput) domain.CallAnswer {
	p := c.Poster()
	out := domain.CallAnswer{Subtype: domain.ClientEventCallAnswer, CallID: in.CallID, Note: strings.TrimSpace(in.Note), By: p.By, PostedBy: p.PostedBy}
	switch {
	case in.Approved != nil && in.Result == nil && in.Error == nil:
		out.Kind = domain.AnswerDeny
		if *in.Approved {
			out.Kind = domain.AnswerApprove
		}
	case in.Error != nil:
		out.Kind = domain.AnswerFail
		if e := strings.TrimSpace(*in.Error); e != "" {
			out.Note = e
		} else {
			out.Note = "failed"
		}
	default:
		out.Kind = domain.AnswerResult
		out.Result = in.Result
	}
	return out
}

// sameAnswerer says a and b are by the same answerer: the answer's By,
// the identity the door judged it as and stamped (domain.Caller.Poster:
// the participant a delegated service acts for, else the caller itself),
// which the decision journals. PostedBy, who carried it for them, does not
// make another answerer.
func sameAnswerer(a, b domain.CallAnswer) bool { return a.By == b.By }

// sameAnswer says b is a's repeat: the same answerer (sameAnswerer) giving
// the same answer as the door normalises it (CheckCallAnswer: its kind,
// its note, its result as a JSON value, so neither key order nor spacing
// nor a number's spelling tells two apart).
func sameAnswer(a, b domain.CallAnswer) bool {
	return a.CallID == b.CallID && sameKind(a.Kind, b.Kind) && a.Note == b.Note && sameAnswerer(a, b) && sameJSON(a.Result, b.Result)
}

// sameKind says two answer kinds are one: a result and an external call's
// completion are the same answer given for calls of different reasons,
// which the door told apart by the hold and answerSettled, with no hold,
// cannot.
func sameKind(a, b domain.CallAnswerKind) bool {
	if a == b {
		return true
	}
	return (a == domain.AnswerResult || a == domain.AnswerComplete) && (b == domain.AnswerResult || b == domain.AnswerComplete)
}

// sameJSON says a and b are the same JSON value (absent and null alike).
// Numbers are compared as float64, so two integers past 2^53 that differ
// can compare equal: only the same answerer's different answer can then
// read as a repeat, and the first answer stands either way.
func sameJSON(a, b json.RawMessage) bool {
	var va, vb any
	if !jsonPresentRaw(a) || !jsonPresentRaw(b) {
		return !jsonPresentRaw(a) && !jsonPresentRaw(b)
	}
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// answeredRefusal is the refusal of answer, given for in, to a call
// winner (stored as storedID) took first, in words true for the caller:
// the same answerer (sameAnswerer) is told it answered already and its
// first answer stands, with its own stored message's id; another answerer
// who reads the ledger is told who answered (the call_answered decision
// says it there); anyone else, that someone else did.
func answeredRefusal(c domain.Caller, in domain.AnswerInput, answer, winner domain.CallAnswer, storedID string) *domain.Error {
	refused := domain.CallDecidedRefusal(in)
	switch {
	case sameAnswerer(answer, winner):
		refused.Reason = fmt.Sprintf("you already answered tool call %q; your first answer stands, and the call takes no other", in.CallID)
		return refused.WithDetails(domain.Detail{Field: "message_id", Code: "your_answer", Message: "your answer that stands", Value: storedID})
	case c.ReadsLedger():
		who := winner.By
		if winner.PostedBy != "" && winner.PostedBy != winner.By {
			who += " (posted by " + winner.PostedBy + ")"
		}
		refused.Reason = fmt.Sprintf("tool call %q is already answered by %s; it takes no other answer", in.CallID, who)
		return refused.WithDetails(domain.Detail{Field: "by", Code: "answered_by", Message: "who answered the call", Value: winner.By})
	}
	refused.Reason = fmt.Sprintf("tool call %q is already answered by someone else; it takes no other answer", in.CallID)
	return refused
}

// parkedRefusal is the refusal of a post to an actor parked for a fault
// (conflict.parked). A participant reads that the agent is unavailable,
// never why (the park's error can be a provider's body); a ledger reader
// reads the park's reason and error, its reason in a detail. An answer to a
// call the actor holds says, besides, that the answer waits for an unpark:
// a park is a state that passes, so the waiting-calls listing (ListCalls)
// still shows the call, and this detail (field call_id, code actor_parked)
// is what a client branches on. It reveals no more than the code does.
func parkedRefusal(c domain.Caller, agent domain.Agent, p domain.Park, cmd PostMessageCmd) *domain.Error {
	callID := ""
	if cmd.Kind == domain.KindClientEvent {
		// a malformed answer is refused here as any post is: the park is
		// the first refusal, as before
		if in, ok, err := callAnswerInput(cmd.Payload); err == nil && ok {
			held, _ := domain.HeldOf(agent.State)
			if _, holds := held.Find(in.CallID); holds {
				callID = in.CallID
			}
		}
	}
	var refused *domain.Error
	if !c.ReadsLedger() {
		reason := "agent is unavailable"
		if callID != "" {
			reason += "; the call can be answered once it is available again"
		}
		refused = domain.New(domain.CodeParked, reason)
	} else {
		reason := fmt.Sprintf("agent is parked: %s: %s", p.Reason, p.Error)
		if callID != "" {
			reason += "; unpark it before this call can be answered"
		}
		refused = domain.New(domain.CodeParked, reason).
			WithDetails(domain.Detail{Field: "reason", Code: p.Reason, Message: p.Error})
	}
	if callID != "" {
		refused = refused.WithDetails(domain.Detail{Field: "call_id", Code: "actor_parked", Message: "the call's actor is parked; it is unparked before the call can be answered", Value: callID})
	}
	return refused
}

// inboxRole is the role an inbox control judges a post by: the speaker's
// the message would carry; none for a service or an operator, who hold
// no role however they joined.
func inboxRole(c domain.Caller) string {
	if c.Kind == domain.CallerOperator || c.Kind == domain.CallerService {
		return ""
	}
	if sp := c.Poster().Speaker; sp != nil {
		return sp.Role
	}
	return ""
}

// maxMessageArtifacts is how many artifacts one user message may name.
const maxMessageArtifacts = 32

// checkArtifactRefs checks a user message's payload.artifacts: absent or
// null is none; otherwise a list of refs, each one of the session's
// artifacts the caller may read (domain.Caller.ReadsBlob). A ref that is
// not there, or not the caller's to read, is not_found.artifact: a caller
// learns nothing of a blob it may not read.
func (u PostMessage) checkArtifactRefs(ctx context.Context, c domain.Caller, sessionID string, payload json.RawMessage) error {
	var body struct {
		Artifacts json.RawMessage `json:"artifacts"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return domain.Invalid("payload must be a JSON object", domain.FieldDetail("payload", "format.object", err.Error()))
	}
	if !jsonPresentRaw(body.Artifacts) {
		return nil
	}
	var refs []string
	if err := json.Unmarshal(body.Artifacts, &refs); err != nil {
		return domain.Invalid("payload.artifacts is a list of artifact refs", domain.FieldDetail("payload.artifacts", "type.array", "a list of refs (strings) of the session's artifacts"))
	}
	if len(refs) > maxMessageArtifacts {
		return domain.Invalid("too many artifacts on one message", domain.FieldDetail("payload.artifacts", "max_items", fmt.Sprintf("at most %d", maxMessageArtifacts)))
	}
	if len(refs) == 0 {
		return nil
	}
	if u.Artifacts == nil {
		return domain.Invalid("this node keeps no artifacts", domain.FieldDetail("payload.artifacts", "not_supported", "no artifact store"))
	}
	for i, ref := range refs {
		if ref == "" {
			return domain.Invalid("an artifact ref is empty", domain.FieldDetail(fmt.Sprintf("payload.artifacts[%d]", i), "required", "a ref the session's artifact store returned"))
		}
		art, err := u.Artifacts.Stat(ctx, sessionID, ref)
		if err != nil {
			if domain.HasCode(err, "not_found") {
				return domain.NotFound("artifact", ref)
			}
			return err
		}
		if !c.ReadsBlob(art) {
			return domain.NotFound("artifact", ref)
		}
	}
	return nil
}

// jsonPresentRaw is false for an absent or null value.
func jsonPresentRaw(raw json.RawMessage) bool {
	t := strings.TrimSpace(string(raw))
	return t != "" && t != "null"
}

// callAnswerInput reads a client event's payload as an answer to a held
// call: subtype call_answer, or the older approval. ok is false for any
// other client event.
func callAnswerInput(payload json.RawMessage) (domain.AnswerInput, bool, error) {
	var head struct {
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(payload, &head) != nil || (head.Subtype != domain.ClientEventCallAnswer && head.Subtype != domain.ClientEventApproval) {
		return domain.AnswerInput{}, false, nil
	}
	var in domain.AnswerInput
	if err := json.Unmarshal(payload, &in); err != nil {
		return domain.AnswerInput{}, false, domain.Invalid("malformed answer", domain.FieldDetail("payload", "format.json", err.Error()))
	}
	if head.Subtype == domain.ClientEventApproval && in.Approved == nil {
		return domain.AnswerInput{}, false, domain.Invalid("an approval needs call_id and approved",
			domain.FieldDetail("approved", "required", "true to run the call, false to refuse it"))
	}
	return in, true, nil
}

// speakerKey is the payload field a client may not write (the speaker is
// the message's field); postedByKey names who actually posted it when that
// is not the speaker (a service that delegated, domain.Identity.Actor).
const (
	speakerKey  = "speaker"
	postedByKey = "posted_by"
)

// stampPoster refuses a client-supplied speaker or posted_by and sets
// posted_by when someone posted for the speaker. The speaker is the
// message's field (domain.Message.Speaker) alone, what a behavior reads and
// what decides whom a turn runs as: the payload keeps no copy (defect pass
// P5).
func stampPoster(payload json.RawMessage, p domain.Poster) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, domain.Invalid("payload must be a JSON object", domain.FieldDetail("payload", "format.object", err.Error()))
	}
	if _, ok := fields[speakerKey]; ok {
		return nil, domain.Invalid("a client may not name the speaker",
			domain.FieldDetail("payload.speaker", "not_allowed", "the speaker is the authenticated caller; the platform sets it"))
	}
	if _, ok := fields[postedByKey]; ok {
		return nil, domain.Invalid("a client may not name who posted",
			domain.FieldDetail("payload.posted_by", "not_allowed", "posted_by is set by the platform"))
	}
	if p.PostedBy == "" {
		return payload, nil
	}
	{
		raw, err := json.Marshal(p.PostedBy)
		if err != nil {
			return nil, domain.Internal("encode posted_by", err)
		}
		fields[postedByKey] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode the payload", err)
	}
	return out, nil
}
