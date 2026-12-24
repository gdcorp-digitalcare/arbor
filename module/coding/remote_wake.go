package coding

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/remote"
)

// hostEmptiedReason is why a host was lost when its machine ended and a request made another, empty
// one: nothing of its tree survived, and the workspace is built again from the branch its last save
// pushed (the lost host's own rebuild, remote_life.go).
const hostEmptiedReason = "the host's machine ended while the workspace was open and came back empty"

// hostEmptiedWords is what a save says when it meets such a host: there was nothing to save.
const hostEmptiedWords = "the host's machine ended while the workspace was open and came back empty, so nothing of its tree was left to save: what the workspace had on the host since its last save is gone, and a new host is built from what that save left"

// daemonUnplaced says err is the answer of a daemon that holds no workspace, from either way a daemon says it: its
// MCP route's 503 naming the state "unplaced" (the details tools/mcp reads out of its body), or a control route's
// refusal unavailable.workspace_not_ready with the daemon's words "it is unplaced" (a save, a status).
func daemonUnplaced(err error) bool {
	e := domain.As(err)
	if e == nil {
		return false
	}
	if e.Code == "unavailable.workspace_not_ready" {
		return strings.HasSuffix(strings.TrimSpace(e.Reason), "it is unplaced")
	}
	if e.Code != provision.CodeUnavailable {
		return false
	}
	var status, state string
	for _, d := range e.Details {
		switch d.Field {
		case "status":
			status = d.Value
		case "state":
			state = d.Value
		}
	}
	return status == strconv.Itoa(503) && state == "unplaced"
}

// callNeverRan says err proves the call was not run: the daemon had no workspace to run it in. A record of
// the call (a changing call's generation, kept so that it is never run twice) is not owed to a refusal of this
// kind, and the call may be sent again to the host built next.
func callNeverRan(err error) bool { return daemonUnplaced(err) || errors.Is(err, errCallNeverRan) }

// callRanNowhere says that the host being found empty settles a call whose request failed with raw: it ran nowhere that
// outlives the host. By what is known of the request, not by what the failure looks like.
// (a) Not a byte of it was accepted: the daemon itself said it holds no workspace, or refused the token at its door; or the
// request was never fully written to a connection (a pooled connection that was already dead, a dial that failed, a write that
// broke, a signer that refused: the client's evidence, per request, tools/mcp's "sent" detail). It never ran, any operation:
// it is run again on the next host. The commonest sequence is the first operation after an idle end.
// (b) The request was written in full and no answer came (a reset, an EOF, a timeout), and the host is found empty. What it did
// on the host is gone with it, so a call whose effects are on the host alone (a write, an edit, a patch, a commit, a push of the
// host's branch) is run again on the next host; a command the user wrote may have called a service or sent something, so it
// is not run again: its record stays unanswered, and the retry is the agent's to decide, told what is known (callMayHaveRun).
func callRanNowhere(raw error, op string, args json.RawMessage) bool {
	if daemonUnplaced(raw) || tokenRefused(raw) || !requestSent(raw) {
		return true
	}
	return !remote.EffectsOutsideHost(op, args)
}

// detailSent is tools/mcp's detail on a failure with no answer: whether the request was fully written to a connection.
const detailSent = "sent"

// requestSent says raw carries the evidence that the call's request was fully written to a connection. An error with no
// such detail (the session could not be made, the dial failed, the signer refused) is one that sent nothing.
func requestSent(raw error) bool {
	e := domain.As(raw)
	if e == nil {
		return false
	}
	for _, d := range e.Details {
		if d.Field == detailSent {
			return d.Value == "true"
		}
	}
	return false
}

// errCallNeverRan is the outcome of a call on a host that was found empty: the daemon was not reached for it, but the machine it
// would have run on is gone with nothing on it, so the call did nothing.
var errCallNeverRan = errors.New("the call never ran: the host it was sent to was found empty")

func (m *Module) markEmptied(w Workspace) {
	m.emu.Lock()
	defer m.emu.Unlock()
	if m.emptied == nil {
		m.emptied = map[string]int{}
	}
	m.emptied[w.Actor] = w.Host.Generation
}

// emptiedGeneration is the generation of w's host this node found empty last, 0 for none.
func (m *Module) emptiedGeneration(actor string) int {
	m.emu.Lock()
	defer m.emu.Unlock()
	return m.emptied[actor]
}

// wasEmptied says w's host (its generation) was found empty by this node.
func (m *Module) wasEmptied(w Workspace) bool {
	m.emu.Lock()
	defer m.emu.Unlock()
	g, ok := m.emptied[w.Actor]
	return ok && g == w.Host.Generation
}

// emptiedHost is what the node does with the error of a host's daemon when the host is open on a backend that
// keeps no disk and the daemon says it holds no workspace: the backend ended the machine (an idle end, its lifetime,
// an unhealthy one) and a request made another, at the same address, with nothing on it. That is a lost host with
// its disk gone, wherever it is met (an agent's operation, the poll of a held wait, a save before an idle stop, a
// recycle or a close), so it takes the path every lost host takes: the dead host's session is ended, the row
// is lost with the reason, and, of a workspace that is still open, the next generation is built from the saved
// branch while the operation waits (CodeHostStarting: the actor keeps it until the notice), never answered with the
// daemon's refusal. Of a workspace that has ended nothing is built: its host is ended, and the close says there was
// nothing to save. A save that meets it is not counted as a failed save, and no "unsaved work sits on this host"
// is said of a host that holds nothing. rebuild says an operation is waiting for the host (an agent's call): only
// then is the next generation begun at once; a save, a poll or a recycle leaves the lost host for the next operation to
// build again. Anything else is the error it was.
func (m *Module) emptiedHost(ctx context.Context, w Workspace, err error, rebuild bool) error {
	if err == nil || w.Host.State != HostOpen || m.capsOf(w.Host.Backend).KeepsDisk {
		return err
	}
	prov := m.d.Provisioners[w.Host.Backend]
	if prov == nil || m.d.HostToken == nil {
		return err
	}
	// a host is not ended on one answer: the daemon is read again before anything is done (remote_bootstrap.go). The ways
	// a request to a replaced machine fails are three: the daemon says it holds no workspace, it refuses the host's token
	// (a machine made again starts from its runtime's bootstrap secret), or the node's own connection to it, made before, is
	// lost or refused (the daemon's 401 of a stream the client keeps open closes the client). Whichever it was, the answer is
	// found by asking the daemon, never taken from the failure.
	switch {
	case daemonUnplaced(err):
		// the daemon took the host's token and holds no workspace
		if !m.readUnplaced(ctx, w) {
			return err
		}
	case tokenRefused(err) || hostConnectionLost(err):
		if ctx.Err() != nil {
			return err
		}
		state, rerr := m.hostStatus(ctx, w)
		switch {
		case rerr == nil && state == control.StateUnplaced:
			if !m.readUnplaced(ctx, w) {
				return err
			}
		case rerr == nil:
			// the daemon is there and takes the host's token: it was the node's connection that went stale, and the next
			// call makes another
			m.dropDaemon(w)
			return err
		case tokenRefused(rerr):
			secret, ok, berr := m.bootstrapOf(ctx, w)
			if berr != nil || !ok {
				return err
			}
			switch m.readFresh(ctx, w, secret) {
			case freshEmpty:
			case freshForeign:
				if m.hostTokenAccepted(ctx, w) {
					return err // the daemon took the host's token after all: another pass pinned it between the reads
				}
				m.d.Logger.WarnContext(ctx, "coding: an open host's daemon refuses its token and the runtime's bootstrap secret alike",
					slog.String("workspace", w.Actor), slog.String("backend", w.Host.Backend))
				m.loseCurrent(ctx, w, hostBothRefusedReason)
				return domain.New(CodeRemote, hostBothRefusedReason).WithRetryable(false)
			case freshTaken:
				if m.hostTokenAccepted(ctx, w) {
					return err
				}
				m.d.Logger.WarnContext(ctx, "coding: an open host's daemon takes the runtime's bootstrap secret and holds a workspace: the session is not this node's",
					slog.String("workspace", w.Actor), slog.String("backend", w.Host.Backend))
				m.loseCurrent(ctx, w, hostTakenReason)
				return domain.New(CodeRemote, hostTakenReason).WithRetryable(false)
			default:
				return err
			}
		default:
			return err
		}
	default:
		return err
	}
	m.d.Logger.WarnContext(ctx, "coding: a workspace's host answered that it holds no workspace: its machine ended and came back empty",
		slog.String("workspace", w.Actor), slog.String("backend", w.Host.Backend), slog.Int("generation", w.Host.Generation))
	m.markEmptied(w)
	// the dead host is ended first, so that the provisioner says it is gone and the rebuild is not refused for the disk it never kept
	if derr := prov.Destroy(ctx, provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}); derr != nil {
		return derr
	}
	cur, gerr := m.d.Store.Get(ctx, w.Actor)
	if gerr != nil {
		return gerr
	}
	if cur.State != StateOpen && cur.State != StateForked {
		// the workspace has ended: no host is built for it. What the host held is gone, and said so: the work is not "on" it
		if cur.Host.State == HostOpen {
			if next, swapped, serr := m.setHost(ctx, cur, func(h *HostPlacement) { h.ActiveAt = time.Time{} }); serr == nil && swapped {
				cur = next
			}
			if eerr := m.endHost(ctx, cur); eerr != nil {
				return eerr
			}
		}
		return domain.New(CodeRemote, hostEmptiedWords).WithRetryable(false)
	}
	// the row this call read may be older than the row: the operation's own touch (revive) moves its version, and a swap on a
	// stale version is refused quietly. The row is read again and the loss made on it, a few times, until it is the loss's
	// or another node has moved the host on. A loss that could not be made is not an open host that is empty with a call
	// waiting for a notice that never comes: the call is refused, retryably, and the next operation (which meets the empty host
	// again) makes the loss.
	for try := 0; try < emptiedTries && cur.Host.State == HostOpen && cur.Host.Generation == w.Host.Generation; try++ {
		if lerr := m.loseNow(ctx, cur, hostEmptiedReason, false); lerr != nil {
			return lerr
		}
		if cur, gerr = m.d.Store.Get(ctx, w.Actor); gerr != nil {
			return gerr
		}
	}
	if cur.Host.State == HostOpen && cur.Host.Generation == w.Host.Generation {
		return provision.Unavailable("the workspace's host ended and came back empty, and its loss could not be recorded just now: send the operation again", nil).WithRetryable(true)
	}
	// the daemon's own refusal is never the answer of an operation on a host found empty: with an operation waiting the next
	// host is begun now, else the next operation begins it, and either way the caller is told so
	if !rebuild {
		return hostStarting(cur, "lost, its machine having ended: the next operation builds another")
	}
	if _, rerr := m.revive(ctx, cur); rerr != nil {
		return rerr
	}
	return hostStarting(cur, "being built again")
}

// hostConnectionLost says err is the node's connection to a host failing as a stale one does: lost, closed, refused or not
// reached, which a replaced machine behind the same address causes.
func hostConnectionLost(err error) bool {
	e := domain.As(err)
	if e == nil || !domain.HasCode(err, "unavailable.workspace_host") || domain.HasCode(err, CodeHostStarting) {
		return false
	}
	// an answer of the daemon (a 5xx, a 429) has its status in the details and says the connection is fine
	for _, d := range e.Details {
		if d.Field == "status" {
			return false
		}
	}
	return true
}

// emptiedTries is how many times the loss of an emptied host is made on the row as it is read again.
const emptiedTries = 4

// loseCurrent makes the loss of w's host on the row as it is now: the row the caller read may be a version behind (a call's own
// touch), and a swap on a stale version is refused quietly.
func (m *Module) loseCurrent(ctx context.Context, w Workspace, reason string) {
	for try := 0; try < emptiedTries; try++ {
		cur, err := m.d.Store.Get(ctx, w.Actor)
		if err != nil || cur.Host.State != HostOpen || cur.Host.Generation != w.Host.Generation {
			return
		}
		_ = m.loseNow(ctx, cur, reason, false)
	}
}
