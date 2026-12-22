package outbound

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/egress"
)

// Body is what a webhook receives for one entry: the session, the ingress
// and the app it came through, the entry's position (its stream id
// {pos}-0, what Idempotency-Key ends in) and the entry as the outbox read
// returns it.
type Body struct {
	Session string    `json:"session"`
	Ingress string    `json:"ingress"`
	App     string    `json:"app"`
	Pos     int64     `json:"pos"`
	Entry   BodyEntry `json:"entry"`
}

// BodyEntry is the entry: its kind, the actor that emitted it to the
// stream, its payload (JSON), its audience ("" for all; a participant
// or a role the receiver routes by) and when it was written.
type BodyEntry struct {
	Kind    string          `json:"kind"`
	Agent   string          `json:"agent"`
	Payload json.RawMessage `json:"payload"`
	For     string          `json:"for,omitempty"`
	At      *time.Time      `json:"at,omitempty"`
}

// Signature is X-Arbor-Signature's value for body under key: "sha256=" and
// the hex HMAC-SHA256 of the body.
func Signature(key string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// attempt is how one request went.
type attempt struct {
	status int
	err    error
	dead   bool // not to be tried again
}

// Pass delivers, for every cursor this node holds (or takes over), what
// its root's stream carries past it, in position order, and returns
// the reads the loop waits on and when the next retry is due (zero: none
// pending). A failure stops that cursor (a later entry must not overtake
// it); the others go on.
func (m *Module) Pass(ctx context.Context) ([]domain.StreamRead, time.Time) {
	m.passMu.Lock()
	defer m.passMu.Unlock()
	cursors, err := m.d.Store.Cursors(ctx, CursorQuery{})
	if err != nil {
		m.d.Logger.WarnContext(ctx, "outbound: list the cursors failed; the next pass retries", slog.Any("error", err))
		return nil, m.d.Clock.Now().Add(m.d.Poll)
	}
	var reads []domain.StreamRead
	var due time.Time
	// the quiet cursors caught up from the ledger in this pass: at most a
	// batch of them, so a node starting with many open cursors spreads the
	// reads over its passes
	quiet := readBatch
	soonest := func(t time.Time) {
		if !t.IsZero() && (due.IsZero() || t.Before(due)) {
			due = t
		}
	}
	for _, c := range cursors {
		if ctx.Err() != nil {
			break
		}
		read, next := m.cursor(ctx, c, &quiet)
		if read != nil {
			reads = append(reads, *read)
		}
		soonest(next)
	}
	return reads, due
}

// cursor runs one cursor's pass: the read to wait on when it is caught
// up, or when its next attempt is due.
func (m *Module) cursor(ctx context.Context, c Cursor, quiet *int) (*domain.StreamRead, time.Time) {
	now := m.d.Clock.Now()
	k := cursorKey(c.Session, c.Ingress)
	log := m.d.Logger.With(slog.String("session.id", c.Session), slog.String("outbound.ingress", c.Ingress))
	m.mu.Lock()
	held := m.hold[k]
	m.mu.Unlock()
	if now.Before(held) {
		return nil, held
	}
	ok, err := m.d.Store.Claim(ctx, c.Session, c.Ingress, m.d.Node, now.Add(m.d.LeaseTTL), now)
	if err != nil {
		return m.holdBack(ctx, k, now, log, "claim the cursor", err)
	}
	if !ok {
		return nil, c.LeaseUntil // another node's until its lease runs out
	}
	if now.Before(c.NextAt) {
		return nil, c.NextAt
	}
	key := domain.OutboxStreamKey(c.Session, c.Actor)
	after := domain.StreamEntryID(c.Position)
	batches, err := m.d.Streams.ReadStreams(ctx, []domain.StreamRead{{Key: key, After: after}}, readBatch, false, now)
	if err != nil {
		return m.holdBack(ctx, k, now, log, "read the root's stream", err)
	}
	var entries []domain.Entry
	for _, b := range batches {
		entries = append(entries, b.Entries...)
	}
	if len(entries) > 0 {
		m.mu.Lock()
		m.recent[c.Session] = now
		m.mu.Unlock()
	}
	// A quiet cursor not caught up at this position since the module
	// started reads the ledger once: entries pumped but not delivered when
	// a node stopped may be gone from the stream with it (a flushed store,
	// a stream trimmed or expired past them), and on a session that writes
	// nothing more no new entry comes to start the catch-up (K-15).
	ask := false
	if len(entries) == 0 && !c.Closing && m.d.Ledger != nil {
		m.mu.Lock()
		at, seen := m.checked[k]
		m.mu.Unlock()
		if !seen || at != c.Position {
			if *quiet == 0 {
				// this pass's catch-ups are spent: the next pass comes at once
				return &domain.StreamRead{Key: key, After: after}, now
			}
			*quiet--
			ask = true
		}
	}
	lost, err := m.lost(ctx, c, key, len(entries) > 0, ask)
	if ask && domain.HasCode(err, "not_found") {
		if c.Position > 0 {
			// the cursor delivered entries of a session that is gone (a
			// purge whose SessionDeleted never reached this module): nothing
			// more is owed, and its cursors are dropped so a quiet pass does
			// not read a missing ledger for ever
			log.InfoContext(ctx, "outbound: the session is gone; its cursors are dropped", slog.Int64("position", c.Position))
			if err := m.d.Store.DeleteSession(ctx, c.Session); err != nil {
				return m.holdBack(ctx, k, now, log, "drop the cursors", err)
			}
			m.forgetSession(c.Session)
			return nil, time.Time{}
		}
		// the cursor was opened before the kernel wrote its session
		// (module.SessionOpener): nothing is owed yet, and nothing is held
		// back; the position is checked again on the next quiet pass, and a
		// session never written is dropped by the orphan check (idle,
		// OrphanAge), so the reads are bounded
		lost, err, ask = nil, nil, false
	}
	if err != nil {
		return m.holdBack(ctx, k, now, log, "catch up from the ledger", err)
	}
	if ask {
		m.mu.Lock()
		m.checked[k] = c.Position
		m.mu.Unlock()
	}
	if len(lost) > 0 {
		// the stream no longer holds the cursor's next entries: the
		// ledger's go first, and the stream is followed once it is reached
		log.InfoContext(ctx, "outbound: the stream trimmed entries past the cursor; they are delivered from the ledger", slog.Int64("after", c.Position), slog.Int("entries", len(lost)))
		entries = lost
	}
	if len(entries) == 0 {
		return m.idle(ctx, c, key, log)
	}
	skipped := int64(0) // the last position not wanted, not yet cursored
	for _, e := range entries {
		pos := e.ID.Major
		kind := e.Fields[domain.StreamFieldKind]
		if domain.EntryFor(e.Fields[domain.StreamFieldFor]) == domain.ForNone || !c.Target.Wants(kind) {
			skipped = pos
			continue
		}
		body, final, ok := m.bodyFor(c, e)
		if !ok {
			skipped = pos
			continue
		}
		skipped = 0 // the delivery's advance moves past them too
		a := m.send(ctx, c, e, body)
		now = m.d.Clock.Now()
		switch {
		case a.err == nil:
			if err := m.d.Store.Advance(ctx, c.Session, c.Ingress, pos, 1, now); err != nil {
				// delivered, not cursored: it goes again, with the same key
				return m.holdBack(ctx, k, now, log, "advance the cursor", err)
			}
			c.Position, c.Attempts = pos, 0
			if final && c.Runtime {
				// the receiver takes nothing after it: the target ends
				if err := m.d.Store.Finish(ctx, c.Session, c.Ingress, now); err != nil {
					return m.holdBack(ctx, k, now, log, "finish the cursor", err)
				}
				m.forget(k)
				return nil, time.Time{}
			}
		case a.dead:
			log.WarnContext(ctx, "outbound: the receiver refused an entry; it is dead-lettered", slog.Int64("pos", pos), slog.Int("status", a.status), slog.Any("error", a.err))
			if err := m.d.Store.Fail(ctx, Attempt{Session: c.Session, Ingress: c.Ingress, Pos: pos, At: now, Status: a.status, Error: a.err.Error(), Dead: true}, time.Time{}); err != nil {
				return m.holdBack(ctx, k, now, log, "dead-letter the entry", err)
			}
			c.Position, c.Attempts = pos, 0
		default:
			next := now.Add(m.backoff(c.Attempts + 1))
			log.InfoContext(ctx, "outbound: an attempt failed; it is retried", slog.Int64("pos", pos), slog.Int("status", a.status),
				slog.Int("attempts", c.Attempts+1), slog.Time("next", next), slog.Any("error", a.err))
			if err := m.d.Store.Fail(ctx, Attempt{Session: c.Session, Ingress: c.Ingress, Pos: pos, At: now, Status: a.status, Error: a.err.Error()}, next); err != nil {
				return m.holdBack(ctx, k, now, log, "record the attempt", err)
			}
			return nil, next
		}
	}
	if skipped > 0 {
		if err := m.d.Store.Advance(ctx, c.Session, c.Ingress, skipped, 0, now); err != nil {
			return m.holdBack(ctx, k, now, log, "advance the cursor", err)
		}
		c.Position = skipped
	}
	if len(entries) >= readBatch || len(lost) > 0 {
		return nil, now // more to read: due now
	}
	return &domain.StreamRead{Key: key, After: domain.StreamEntryID(c.Position)}, time.Time{}
}

// lost is what the root's ledger holds past cursor c that its stream no
// longer does, oldest first: the entries between the cursor and the
// stream's first entry when the stream starts past the cursor (MaxLen
// trimmed it under a slow receiver), or every entry past the cursor when
// the stream is gone (its TTL, a flushed store) and the cursor closes;
// nothing without a Ledger or when the stream still holds the cursor's
// entry. read says the stream's read returned entries; quiet that it
// returned none and the cursor is caught up from the ledger at its
// position whatever the stream holds (every entry past the cursor is
// owed, and the read showed the stream holds none of them).
func (m *Module) lost(ctx context.Context, c Cursor, key domain.Key, read, quiet bool) ([]domain.Entry, error) {
	if m.d.Ledger == nil || (!read && !c.Closing && !quiet) {
		return nil, nil
	}
	if quiet {
		return m.d.Ledger.Since(ctx, c.Session, c.Actor, c.Position, readBatch)
	}
	info, err := m.d.Streams.StreamInfo(ctx, key, m.d.Clock.Now())
	if err != nil {
		return nil, err
	}
	var bound int64 // the stream's first position; 0: no stream, take all
	if info.Length > 0 {
		if info.First.Major <= c.Position {
			return nil, nil // the stream holds the cursor's entry: nothing trimmed past it
		}
		bound = info.First.Major
	}
	got, err := m.d.Ledger.Since(ctx, c.Session, c.Actor, c.Position, readBatch)
	if err != nil {
		return nil, err
	}
	out := got[:0:0]
	for _, e := range got {
		if bound > 0 && e.ID.Major >= bound {
			break
		}
		out = append(out, e)
	}
	return out, nil
}

// idle is a cursor its stream has nothing past: a closing one is done once
// the kernel owes the ingress nothing more; one that has delivered
// nothing for a while is dropped when its session does not exist.
func (m *Module) idle(ctx context.Context, c Cursor, key domain.Key, log *slog.Logger) (*domain.StreamRead, time.Time) {
	now := m.d.Clock.Now()
	k := cursorKey(c.Session, c.Ingress)
	read := &domain.StreamRead{Key: key, After: domain.StreamEntryID(c.Position)}
	if c.Closing {
		pending := false
		if m.d.Backlog != nil {
			var err error
			if pending, err = m.d.Backlog.Pending(ctx, c.Session, c.Actor); err != nil {
				return m.holdBack(ctx, k, now, log, "read the ingress's backlog", err)
			}
		}
		if pending {
			return read, now.Add(m.d.Poll) // the pump owes it entries: they come
		}
		if err := m.d.Store.Finish(ctx, c.Session, c.Ingress, now); err != nil {
			return m.holdBack(ctx, k, now, log, "finish the cursor", err)
		}
		m.forget(k)
		return nil, time.Time{}
	}
	if m.d.Session != nil && c.Position == 0 && now.Sub(c.CreatedAt) >= m.d.OrphanAge {
		m.mu.Lock()
		known := m.alive[c.Session]
		m.mu.Unlock()
		if !known {
			_, err := m.d.Session.GetSession(ctx, c.Session)
			switch {
			case domain.HasCode(err, "not_found"):
				log.InfoContext(ctx, "outbound: the session was never created; its cursors are dropped")
				if err := m.d.Store.DeleteSession(ctx, c.Session); err != nil {
					return m.holdBack(ctx, k, now, log, "drop the cursors", err)
				}
				m.forgetSession(c.Session)
				return nil, time.Time{}
			case err == nil:
				m.mu.Lock()
				m.alive[c.Session] = true
				m.mu.Unlock()
			}
		}
	}
	return read, time.Time{}
}

// forget drops what the module remembers of a cursor that is done (K-15's
// catch-up mark), so a long-lived node keeps nothing for a session it
// served once.
func (m *Module) forget(k string) {
	m.mu.Lock()
	delete(m.checked, k)
	if session, _, ok := strings.Cut(k, "/"); ok {
		delete(m.recent, session)
	}
	m.mu.Unlock()
}

// forgetSession is forget for every cursor of session.
func (m *Module) forgetSession(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.recent, session)
	for k := range m.checked {
		if strings.HasPrefix(k, session+"/") {
			delete(m.checked, k)
		}
	}
}

// holdBack keeps a cursor a store or stream failure stopped out of the
// passes for one poll, so a store that is down is not hammered.
func (m *Module) holdBack(ctx context.Context, k string, now time.Time, log *slog.Logger, what string, err error) (*domain.StreamRead, time.Time) {
	until := now.Add(m.d.Poll)
	log.WarnContext(ctx, "outbound: "+what+" failed; the cursor waits", slog.Any("error", err), slog.Time("until", until))
	m.mu.Lock()
	m.hold[k] = until
	m.mu.Unlock()
	return nil, until
}

// bodyFor is entry e's request body for cursor c: its formatter's, or the
// module's own Body; ok false for an entry the formatter skips. A
// formatter the module was not handed makes a body that is nil, which the
// attempt refuses.
func (m *Module) bodyFor(c Cursor, e domain.Entry) (body []byte, final, ok bool) {
	if c.Format == "" {
		raw, err := json.Marshal(bodyOf(c, e))
		if err != nil {
			return nil, false, true
		}
		return raw, false, true
	}
	f, have := m.d.Formats[c.Format]
	if !have {
		return nil, false, true
	}
	body, deliver, final := f(c, e)
	return body, final, deliver
}

// send makes one attempt to deliver entry e of cursor c, its body made.
func (m *Module) send(ctx context.Context, c Cursor, e domain.Entry, body []byte) attempt {
	pos := e.ID.Major
	ctx, end := m.d.Observer.Deliver(ctx, Delivery{Session: c.Session, Ingress: c.Ingress, App: c.App, Pos: pos, TraceContext: e.Fields[domain.StreamFieldTraceContext]})
	a := m.post(ctx, c, e, body)
	outcome := OutcomeDelivered
	switch {
	case a.err != nil && a.dead:
		outcome = OutcomeDeadLetter
	case a.err != nil:
		outcome = OutcomeRetry
	}
	end(outcome, a.err)
	return a
}

// post builds and sends the request.
func (m *Module) post(ctx context.Context, c Cursor, e domain.Entry, body []byte) attempt {
	t := c.Target
	if !t.Built() {
		return attempt{err: domain.New(domain.CodeOutboundKind, fmt.Sprintf("this node does not deliver to a %s target (only webhook)", t.Kind))}
	}
	if body == nil {
		return attempt{err: domain.Internal(fmt.Sprintf("outbound: no body for the entry (format %q)", c.Format), nil)}
	}
	raw, err := m.value(ctx, c, t.URL)
	if err != nil {
		return attempt{err: domain.Unavailable("outbound: the webhook's URL does not resolve: "+err.Error(), nil)}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return attempt{err: domain.Invalid("outbound: the webhook's URL is not an http(s) URL")}
	}
	if _, err := m.d.Guard.Check(ctx, u, m.d.Resolver); err != nil {
		return attempt{err: guardError(err)}
	}
	var credential string
	if t.Credential != "" {
		if credential, err = m.value(ctx, c, t.Credential); err != nil {
			return attempt{err: domain.Unavailable("outbound: the webhook's credential does not resolve: "+err.Error(), nil)}
		}
	}
	rctx, cancel := m.d.WithTimeout(ctx, m.timeoutFor(t))
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return attempt{err: domain.Invalid("outbound: build the request: " + err.Error())}
	}
	for k, v := range t.Headers {
		if v, err = m.value(ctx, c, v); err != nil {
			return attempt{err: domain.Unavailable("outbound: a header of the webhook does not resolve: "+err.Error(), nil)}
		}
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", m.d.UserAgent)
	req.Header.Set(domain.HeaderIdempotencyKey, domain.OutboundIdempotencyKey(c.Session, c.Ingress, e.ID.Major))
	if credential != "" {
		if t.AuthOf() == domain.OutboundAuthBearer {
			req.Header.Set("Authorization", "Bearer "+credential)
		} else {
			req.Header.Set(domain.HeaderArborSignature, Signature(credential, body))
		}
	}
	m.d.Observer.Inject(ctx, req.Header)
	resp, err := m.client.Do(req)
	if err != nil {
		var refused *egress.Refused
		if errors.As(err, &refused) {
			return attempt{err: guardError(refused)}
		}
		if rctx.Err() != nil {
			return attempt{err: domain.Unavailable("outbound: the receiver did not answer within the timeout", nil)}
		}
		return attempt{err: domain.Unavailable("outbound: the receiver could not be reached: "+transportReason(err), nil)}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch s := resp.StatusCode; {
	case s >= 200 && s < 300:
		return attempt{status: s}
	case s == http.StatusTooManyRequests || s >= 500 || s < 400:
		return attempt{status: s, err: domain.Unavailable("outbound: the receiver answered "+strconv.Itoa(s), nil)}
	default:
		return attempt{status: s, err: domain.New("conflict.outbound_refused", "outbound: the receiver refused the entry with "+strconv.Itoa(s)), dead: true}
	}
}

// bodyOf is the request body for entry e of cursor c.
func bodyOf(c Cursor, e domain.Entry) Body {
	payload := e.Fields[domain.StreamFieldPayload]
	if payload == "" || !json.Valid([]byte(payload)) {
		payload = "null"
	}
	kind := e.Fields[domain.StreamFieldKind]
	if kind == "" {
		kind = "message"
	}
	b := Body{Session: c.Session, Ingress: c.Ingress, App: c.App, Pos: e.ID.Major,
		Entry: BodyEntry{Kind: kind, Agent: c.Agent, Payload: json.RawMessage(payload), For: e.Fields[domain.StreamFieldFor]}}
	if at, err := time.Parse(time.RFC3339Nano, e.Fields[domain.StreamFieldAt]); err == nil {
		b.Entry.At = &at
	}
	return b
}

// guardError is the guard's refusal as an attempt's failure.
func guardError(err error) error {
	var (
		refused    *egress.Refused
		unresolved *egress.Unresolved
		bad        *egress.BadTarget
	)
	switch {
	case errors.As(err, &refused):
		return domain.New("auth.forbidden.outbound_host", "outbound: "+refused.Reason)
	case errors.As(err, &unresolved):
		return domain.Unavailable("outbound: "+unresolved.Error(), nil)
	case errors.As(err, &bad):
		return domain.Invalid("outbound: " + bad.Reason)
	}
	return domain.Unavailable("outbound: "+err.Error(), nil)
}

// transportReason is a transport error's text without the URL (a
// reference may have put a secret in its query).
func transportReason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

// Run is the delivery loop: a pass, then a wait until an append lands on a
// stream a caught-up cursor reads, a retry is due, a session opens or
// closes (Kick), or Poll passes; until ctx ends.
func (m *Module) Run(ctx context.Context) {
	for ctx.Err() == nil {
		reads, due := m.Pass(ctx)
		wait := m.d.Poll
		if !due.IsZero() {
			wait = min(wait, max(due.Sub(m.d.Clock.Now()), 0))
		}
		m.wait(ctx, reads, wait)
	}
}

// wait blocks until an append on one of reads, a Kick, wait, or ctx.
func (m *Module) wait(ctx context.Context, reads []domain.StreamRead, wait time.Duration) {
	if wait <= 0 {
		return
	}
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := m.d.Tick(wait)
	go func() {
		select {
		case <-wctx.Done():
		case <-m.wake:
		case <-timer:
		}
		cancel()
	}()
	if len(reads) == 0 {
		<-wctx.Done()
		return
	}
	m.mu.Lock()
	apart := m.apart
	m.mu.Unlock()
	var err error
	if !apart {
		_, err = m.d.Streams.ReadStreams(wctx, reads, 1, true, m.d.Clock.Now())
		if crossSlot(err) {
			// a Redis cluster: a blocked read serves one slot, and a session's
			// keys share one; each session is waited on apart from now on
			m.d.Logger.InfoContext(ctx, "outbound: the stream store waits on one session a read; the loop waits on each apart", slog.Int("bound", m.d.WaitSessions))
			m.mu.Lock()
			m.apart = true
			m.mu.Unlock()
			err = m.waitApart(wctx, cancel, reads)
		}
	} else {
		err = m.waitApart(wctx, cancel, reads)
	}
	if err != nil && wctx.Err() == nil {
		m.d.Logger.WarnContext(ctx, "outbound: the stream wait failed", slog.Any("error", err))
		<-wctx.Done()
	}
}

// waitApart waits on each session's reads with a read of its own, at most
// WaitSessions of them (the ones with the most recent entries first), until
// one returns: the first answer ends them all.
func (m *Module) waitApart(wctx context.Context, cancel context.CancelFunc, reads []domain.StreamRead) error {
	groups := m.waitSet(reads)
	errs := make(chan error, len(groups))
	for _, g := range groups {
		go func() {
			_, err := m.d.Streams.ReadStreams(wctx, g, 1, true, m.d.Clock.Now())
			errs <- err
			cancel()
		}()
	}
	var first error
	for range groups {
		if err := <-errs; err != nil && first == nil && wctx.Err() == nil {
			first = err
		}
	}
	return first
}

// waitSet is reads by session, the sessions with the most recent entries
// first (then by id), at most WaitSessions of them.
func (m *Module) waitSet(reads []domain.StreamRead) [][]domain.StreamRead {
	by := map[string][]domain.StreamRead{}
	var sessions []string
	for _, r := range reads {
		if _, ok := by[r.Key.Session]; !ok {
			sessions = append(sessions, r.Key.Session)
		}
		by[r.Key.Session] = append(by[r.Key.Session], r)
	}
	m.mu.Lock()
	recent := make(map[string]time.Time, len(sessions))
	for _, s := range sessions {
		recent[s] = m.recent[s]
	}
	m.mu.Unlock()
	sort.Slice(sessions, func(i, j int) bool {
		a, b := recent[sessions[i]], recent[sessions[j]]
		if !a.Equal(b) {
			return a.After(b)
		}
		return sessions[i] < sessions[j]
	})
	if len(sessions) > m.d.WaitSessions {
		sessions = sessions[:m.d.WaitSessions]
	}
	out := make([][]domain.StreamRead, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, by[s])
	}
	return out
}

// crossSlot says err is the stream store's refusal of a read whose keys
// are in more than one slot (a Redis cluster's CROSSSLOT, as the stores
// report it: internal.store with the reply's word in the details).
func crossSlot(err error) bool {
	e := domain.As(err)
	if e == nil || !domain.HasCode(err, "internal.store") {
		return false
	}
	for _, d := range e.Details {
		if d.Field == "reply" && d.Code == "crossslot" {
			return true
		}
	}
	return false
}
