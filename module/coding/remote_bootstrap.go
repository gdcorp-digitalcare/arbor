package coding

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
)

// The first contact with a host whose daemon started from a bootstrap secret (Deps.Bootstrap): a managed runtime has one
// environment for every session, so a session's daemon cannot start knowing its own host's token. It starts with the
// hash of the runtime's bootstrap secret and no placement, as a daemon in first_call mode does, and the first setup,
// authenticated by that secret, carries the hash of the host's own token (token_sha256): the daemon takes only that token
// from then on, and the bootstrap secret is refused. So the bootstrap secret is sent only to a daemon that has not accepted
// the host's token, once for the setup and in the reads that tell a fresh daemon from a foreign one, and never to a daemon
// that is known to be pinned.

const (
	// hostBothRefusedReason is why a host was lost when its daemon refused the host's token and the runtime's bootstrap
	// secret alike.
	hostBothRefusedReason = "the host's daemon refused both the host's token and the runtime's bootstrap secret: the epoch this node uses for the runtime is not the one its environment holds the hash of (the likely cause), or the session is not one this node made"
	// hostTakenReason is why a host was lost when a daemon that took the bootstrap secret already held a workspace.
	hostTakenReason = "the host's daemon already holds a workspace and takes the runtime's bootstrap secret: the session was taken by another, or its id was reused, so it is not this node's host"
)

// tokenRefused says err is a daemon refusing the token it was given (a 401), from the MCP route or a control route.
func tokenRefused(err error) bool {
	return domain.HasCode(err, "auth.forbidden.workspace_host") || domain.HasCode(err, control.CodeHostToken)
}

// bootstrapOf is the bootstrap secret of w's host, ok false for a host that starts holding its own token's hash.
func (m *Module) bootstrapOf(ctx context.Context, w Workspace) (string, bool, error) {
	if m.d.Bootstrap == nil || w.Host.ID == "" {
		return "", false, nil
	}
	return m.d.Bootstrap(ctx, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID})
}

// firstContact is what a pass does when w's host refused its token while the host is being made: a fresh daemon of a
// backend with a bootstrap secret is sent the setup under that secret, carrying the host's token hash; a daemon that
// refuses the bootstrap secret too, or holds a workspace already, is not this node's host and is lost with the reason. It
// is handled when the host's backend has a bootstrap secret, whatever the answer; otherwise the caller deals with the refusal.
func (m *Module) firstContact(ctx context.Context, w Workspace, hostErr error) (handled bool, err error) {
	if !tokenRefused(hostErr) {
		return false, nil
	}
	secret, ok, err := m.bootstrapOf(ctx, w)
	if err != nil || !ok {
		return false, err
	}
	ctl, err := m.controlOf(ctx, w, secret)
	if err != nil {
		return true, err
	}
	st, err := ctl.Status(ctx, 0)
	if err != nil {
		if tokenRefused(err) {
			// another node may have pinned the daemon between the two reads (a lost race, not a foreign runtime): the host's
			// own token is asked once more before anything is concluded
			if m.hostTokenAccepted(ctx, w) {
				return true, nil
			}
			return true, m.lose(ctx, w, hostBothRefusedReason, !restarting(w))
		}
		return true, m.refusedBy(ctx, w, err, true)
	}
	if st.State != control.StateUnplaced && m.hostTokenAccepted(ctx, w) {
		return true, nil // pinned by another node's pass, to this host's own token, since the first read
	}
	if st.State != control.StateUnplaced {
		m.d.Logger.WarnContext(ctx, "coding: a host's daemon takes the runtime's bootstrap secret and already holds a workspace: the session is not this node's",
			slog.String("workspace", w.Actor), slog.String("backend", w.Host.Backend), slog.String("state", string(st.State)))
		return true, m.lose(ctx, w, hostTakenReason, !restarting(w))
	}
	spec, err := m.setupSpec(ctx, w)
	if domain.HasCode(err, CodePolicy) {
		return true, m.lose(ctx, w, domain.As(err).Reason, !restarting(w))
	}
	if err != nil {
		return true, err
	}
	spec.TokenSHA256 = w.Host.TokenSHA256 // the daemon takes only this host's token from the answer on
	if _, err := ctl.Setup(ctx, spec); err != nil {
		return true, m.refusedBy(ctx, w, err, true)
	}
	return true, nil
}

// freshness is what a read of a host's daemon under the bootstrap secret says of it.
type freshness int

const (
	freshNot     freshness = iota // not fresh, or not known
	freshEmpty                    // it takes the bootstrap secret and holds no workspace: a machine made again
	freshForeign                  // it refuses the bootstrap secret too
	freshTaken                    // it takes the bootstrap secret and holds a workspace
)

// readFresh reads the daemon's status under the bootstrap secret, twice: a host is not ended on one read.
func (m *Module) readFresh(ctx context.Context, w Workspace, secret string) freshness {
	ctl, err := m.controlOf(ctx, w, secret)
	if err != nil {
		return freshNot
	}
	var first freshness
	for i := 0; i < 2; i++ {
		st, err := ctl.Status(ctx, 0)
		var got freshness
		switch {
		case err != nil && tokenRefused(err):
			got = freshForeign
		case err != nil:
			return freshNot
		case st.State == control.StateUnplaced:
			got = freshEmpty
		default:
			got = freshTaken
		}
		if i == 0 {
			first = got
		} else if got != first {
			return freshNot
		}
	}
	return first
}

// hostStatus is the state of w's daemon under the host's own token.
func (m *Module) hostStatus(ctx context.Context, w Workspace) (control.State, error) {
	token, _, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return "", err
	}
	ctl, err := m.controlOf(ctx, w, token)
	if err != nil {
		return "", err
	}
	st, err := ctl.Status(ctx, 0)
	if err != nil {
		return "", err
	}
	return st.State, nil
}

// readUnplaced reads the daemon's status under the host's own token, twice, and says it was unplaced both times.
func (m *Module) readUnplaced(ctx context.Context, w Workspace) bool {
	token, _, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return false
	}
	ctl, err := m.controlOf(ctx, w, token)
	if err != nil {
		return false
	}
	for i := 0; i < 2; i++ {
		st, err := ctl.Status(ctx, 0)
		if err != nil || st.State != control.StateUnplaced {
			return false
		}
	}
	return true
}

// hostTokenAccepted says the daemon takes the host's own token now: whoever pinned it, a pass of this workspace's own, whether
// another node's or this one's, gave it that token, so nothing is foreign and nothing is lost. One read.
func (m *Module) hostTokenAccepted(ctx context.Context, w Workspace) bool {
	token, _, err := m.hostToken(ctx, w.Actor, w.Host.Generation)
	if err != nil {
		return false
	}
	ctl, err := m.controlOf(ctx, w, token)
	if err != nil {
		return false
	}
	_, err = ctl.Status(ctx, 0)
	return err == nil
}
