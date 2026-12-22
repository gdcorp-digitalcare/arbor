package connections

import (
	"context"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Refresh is the holder's live token for the connection, refreshed first
// when it expires within RefreshWithin (the egress calls it before a use,
// N3): one node refreshes under a lease on the status row, the plane's
// record is rotated (a call in flight keeps the old token for the grace).
// A refresh the provider refuses marks the connection expired, so the next
// use holds again; a provider that does not answer leaves it as it was
// (CodeProvider, retryable). Not authorized, or expired:
// not_found.connection. Another node refreshing a token that already
// expired: CodeRefreshing, retryable.
func (m *Module) Refresh(ctx context.Context, h Holder, name string) (Token, error) {
	if err := h.Check(); err != nil {
		return Token{}, err
	}
	st, err := m.d.Store.GetStatus(ctx, h, name)
	if domain.HasCode(err, CodeStatusNotFound) {
		return Token{}, NotConnected(name, false)
	}
	if err != nil {
		return Token{}, err
	}
	if st.Expired {
		return Token{}, NotConnected(name, true)
	}
	tok, ok, err := m.readToken(ctx, h, name)
	if err != nil {
		return Token{}, err
	}
	if !ok {
		return Token{}, NotConnected(name, false)
	}
	now := m.d.Clock.Now().UTC()
	if !m.due(tok, now) {
		return tok, nil
	}
	if tok.Refresh == "" {
		if tok.live(now) {
			return tok, nil
		}
		return Token{}, m.expire(ctx, st, name)
	}
	// one refresh at a time on this node (the lease's owner is the node,
	// so two of its callers would both hold it), then the lease across nodes
	unlock := m.lockRefresh(h, name)
	defer unlock()
	won, err := m.d.Store.ClaimRefresh(ctx, h, name, m.d.Node, now.Add(m.d.LeaseTTL), now)
	if err != nil {
		return Token{}, err
	}
	if won {
		// another refresh may have finished since the read: its status is
		// the one the lease is released with (never the stale one read
		// before the claim, which would write the old token's times back),
		// and its token is answered, not a second refresh with a refresh
		// token the provider has rotated away
		fresh, err := m.d.Store.GetStatus(ctx, h, name)
		if err != nil {
			// not released with the stale status: the lease runs out
			return Token{}, err
		}
		st = fresh
		if st.Expired {
			m.release(ctx, st)
			return Token{}, NotConnected(name, true)
		}
		cur, ok, err := m.readToken(ctx, h, name)
		if err != nil {
			m.release(ctx, st)
			return Token{}, err
		}
		if ok && !m.due(cur, now) {
			m.release(ctx, st)
			return cur, nil
		}
		if ok {
			tok = cur
		}
	}
	if !won {
		// another node refreshes it: its token, while it lives
		if cur, ok, err := m.readToken(ctx, h, name); err == nil && ok && cur.live(now) {
			return cur, nil
		}
		return Token{}, domain.New(CodeRefreshing, "connection "+name+" is being refreshed by another node: try again").WithRetryable(true)
	}
	_, ep, secret, err := m.clientOf(ctx, h, st.Provider)
	if err != nil {
		m.release(ctx, st)
		return Token{}, err
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok.Refresh}}
	if ep.resource != "" {
		form.Set("resource", ep.resource)
	}
	next, err := m.exchange(ctx, ep, secret, form, "the provider refused the refresh")
	if err != nil {
		if domain.IsRetryable(err) {
			m.release(ctx, st)
			return Token{}, err
		}
		m.d.Logger.WarnContext(ctx, "connections: a refresh was refused; the connection is expired", slog.String("app", h.App),
			slog.String("holder", string(h.Kind)), slog.String("connection", name), slog.String("error", domain.CodeOf(err)))
		st.Expired, st.UpdatedAt = true, now
		if _, ferr := m.d.Store.FinishRefresh(ctx, st, m.d.Node); ferr != nil {
			return Token{}, ferr
		}
		return Token{}, NotConnected(name, true)
	}
	if next.Refresh == "" {
		next.Refresh = tok.Refresh // a provider that does not rotate it
	}
	if len(next.Scopes) == 0 {
		next.Scopes = tok.Scopes
	}
	next.ObtainedAt = now
	if err := m.writeToken(ctx, h, name, next); err != nil {
		m.release(ctx, st)
		return Token{}, err
	}
	if _, err := m.d.Store.FinishRefresh(ctx, statusOf(h, name, st.Provider, next, now), m.d.Node); err != nil {
		return Token{}, err
	}
	return next, nil
}

// lockRefresh holds this node's lock of (h, name) until the func it
// returns is called.
func (m *Module) lockRefresh(h Holder, name string) func() {
	v, _ := m.refreshing.LoadOrStore(h.App+"\x00"+string(h.Kind)+"\x00"+h.Key+"\x00"+name, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// due is whether tok expires within RefreshWithin of now.
func (m *Module) due(tok Token, now time.Time) bool {
	return !tok.ExpiresAt.IsZero() && !now.Add(m.d.RefreshWithin).Before(tok.ExpiresAt)
}

// release gives the lease back with the status as it was.
func (m *Module) release(ctx context.Context, st Status) {
	if _, err := m.d.Store.FinishRefresh(ctx, st, m.d.Node); err != nil {
		m.d.Logger.WarnContext(ctx, "connections: releasing a refresh lease failed", slog.String("connection", st.Name), slog.Any("error", err))
	}
}

// expire marks the status expired (a token past its expiry with nothing to
// refresh it) and is the not-connected error.
func (m *Module) expire(ctx context.Context, st Status, name string) error {
	st.Expired, st.UpdatedAt = true, m.d.Clock.Now().UTC()
	if err := m.d.Store.PutStatus(ctx, st); err != nil {
		return err
	}
	return NotConnected(name, true)
}

// Expire marks a holder's connection expired: what the egress does when
// the downstream refuses its token (a 401), so the next use holds again
// (N3). A connection with no status is not_found.connection.
func (m *Module) Expire(ctx context.Context, h Holder, name string) error {
	st, err := m.d.Store.GetStatus(ctx, h, name)
	if domain.HasCode(err, CodeStatusNotFound) {
		return NotConnected(name, false)
	}
	if err != nil {
		return err
	}
	err = m.expire(ctx, st, name)
	if domain.HasCode(err, CodeNotConnected) {
		return nil
	}
	return err
}

// Revoked is what a revoke did: whether the provider was told (the recipe
// has a revocation endpoint and it answered).
type Revoked struct {
	AtProvider bool `json:"at_provider"`
}

// Revoke ends a holder's connection: the provider's revocation endpoint
// told when the recipe has one (RFC 7009; the refresh token, else the
// access token), then the plane's record and the status removed whatever
// the provider answered. not_found.connection when there is neither.
func (m *Module) Revoke(ctx context.Context, h Holder, name string) (Revoked, error) {
	if err := h.Check(); err != nil {
		return Revoked{}, err
	}
	var out Revoked
	st, serr := m.d.Store.GetStatus(ctx, h, name)
	if serr != nil && !domain.HasCode(serr, CodeStatusNotFound) {
		return out, serr
	}
	tok, ok, err := m.readToken(ctx, h, name)
	if err != nil {
		return out, err
	}
	if !ok && serr != nil {
		return out, NotConnected(name, false)
	}
	if ok && serr == nil && st.Provider != "" {
		out.AtProvider = m.revokeAtProvider(ctx, h, name, st.Provider, tok)
	}
	if _, err := m.d.Secrets.Delete(ctx, h.Scope(), name); err != nil {
		return out, err
	}
	if _, err := m.d.Store.DeleteStatus(ctx, h, name); err != nil {
		return out, err
	}
	m.d.Logger.InfoContext(ctx, "connections: revoked", slog.String("app", h.App), slog.String("holder", string(h.Kind)), slog.String("connection", name),
		slog.Bool("at_provider", out.AtProvider))
	return out, nil
}

func (m *Module) revokeAtProvider(ctx context.Context, h Holder, name, provider string, tok Token) bool {
	_, ep, secret, err := m.clientOf(ctx, h, provider)
	if err != nil || ep.revoke == "" {
		return false
	}
	form := url.Values{"token": {tok.Access}, "token_type_hint": {"access_token"}}
	if tok.Refresh != "" {
		form = url.Values{"token": {tok.Refresh}, "token_type_hint": {"refresh_token"}}
	}
	status, _, err := m.post(ctx, ep.revoke, ep, secret, form)
	if err != nil || status/100 != 2 {
		m.d.Logger.WarnContext(ctx, "connections: the provider did not revoke; the record is removed all the same", slog.String("connection", name), slog.Int("status", status))
		return false
	}
	return true
}

// Status is the holder's connections the module knows, by name: what each
// was granted, when obtained and expiring, whether expired. Never a token.
func (m *Module) Status(ctx context.Context, h Holder) ([]Status, error) {
	if err := h.Check(); err != nil {
		return nil, err
	}
	return m.d.Store.ListStatus(ctx, h)
}
