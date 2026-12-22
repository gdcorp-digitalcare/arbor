package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/tools/mcp"
)

// The first contact of a host whose daemon starts from its runtime's bootstrap secret, end to end through the signed
// transport, the fake provisioner and the stand-in daemon in first_call's shape: the first setup carries the host's own
// token hash, and from then on the daemon takes that token alone.

func (w *acWorld) tokensSeen() (host, bootstrap int) {
	for _, r := range w.d.Control().Requests() {
		switch r.Bearer {
		case hostToken:
			host++
		case bootstrapSecret:
			bootstrap++
		}
	}
	return
}

// withBootstrap makes the node hold another secret for the runtime (another epoch than its environment's).
func (w *acWorld) withBootstrap(secret string) *coding.Module {
	*w.secret = secret
	return w.m
}

// openOnly opens the workspace and sweeps without making the daemon ready.
func (w *acWorld) openOnly(m *coding.Module, actor string) {
	w.begin(m, actor)
	w.sweep(m)
}

func TestAHostOfARuntimeIsPinnedByItsFirstSetupAndTakesOnlyItsOwnTokenAfter(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	row := w.up(w.m, "p.w1")
	require.Equal(t, coding.HostOpen, row.Host.State)

	assert.True(t, w.d.Control().Authorized(hostToken), "the daemon takes the host's token")
	assert.False(t, w.d.Control().Authorized(bootstrapSecret), "and the bootstrap secret no more")
	_, boot := w.tokensSeen()
	assert.Positive(t, boot, "the bootstrap secret was used for the first contact")

	r, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)

	// no later request is made with the bootstrap secret
	before, bootBefore := w.tokensSeen()
	_, err = w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	after, bootAfter := w.tokensSeen()
	assert.Equal(t, bootBefore, bootAfter, "a pinned daemon is never sent the bootstrap secret")
	_ = before
	_ = after

	assert.NotContains(t, w.logs.String(), bootstrapSecret, "the secret is in no log line")
	assert.NotContains(t, row.Host.Endpoint, bootstrapSecret)
	assert.NotContains(t, row.Host.Reason, bootstrapSecret)
}

// stop by the service, wake with the host token (401), probe with the bootstrap secret (unplaced), rebuild from the saved
// branch, operate.
func TestAWokenSessionOfARuntimeIsProbedWithTheBootstrapSecretAndBuiltAgain(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	first := w.row("p.w1").Host.ID

	w.fake.End(first)
	w.d.Fresh() // the service made another machine: it starts from the runtime's secret again
	require.True(t, w.d.Control().Authorized(bootstrapSecret))
	require.False(t, w.d.Control().Authorized(hostToken))

	r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostProvisioning, cur.Host.State)
	assert.Equal(t, 2, cur.Host.Generation)

	for i := 0; i < 8 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
		w.sweep(w.m)
		w.ready()
	}
	open := w.row("p.w1")
	require.Equal(t, coding.HostOpen, open.Host.State, "reason %q", open.Host.Reason)
	r, err = w.callAs(w.m, "p.w1", "sh", "shell", map[string]any{"command": "echo hi"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.True(t, w.d.Control().Authorized(hostToken))
	assert.False(t, w.d.Control().Authorized(bootstrapSecret))
}

// A wrong epoch: the node holds a secret the runtime's environment has no hash of, so the daemon refuses it as well.
func TestAHostWhoseDaemonRefusesTheBootstrapSecretIsLostNamingTheEpoch(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.m = w.withBootstrap("wst_another-epoch")
	w.d.Control().Fresh()
	w.openOnly(w.m, "p.w1")
	for i := 0; i < 4 && w.row("p.w1").Host.State != coding.HostLost; i++ {
		w.sweep(w.m)
	}
	cur := w.row("p.w1")
	require.Equal(t, coding.HostLost, cur.Host.State, "state %s", cur.Host.State)
	assert.Contains(t, cur.Host.Reason, "epoch")
	assert.NotContains(t, cur.Host.Reason, "wst_")
	assert.NotContains(t, w.logs.String(), "wst_another-epoch")
}

// A daemon that already holds a workspace and takes the bootstrap secret belongs to another session.
func TestAHostWhoseDaemonIsPinnedByAnotherTokenIsLostAndWarned(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.d.Control().Ready() // placed by someone else, still taking the bootstrap secret
	w.openOnly(w.m, "p.w1")
	for i := 0; i < 4 && w.row("p.w1").Host.State != coding.HostLost; i++ {
		w.sweep(w.m)
	}
	cur := w.row("p.w1")
	require.Equal(t, coding.HostLost, cur.Host.State, "state %s", cur.Host.State)
	assert.Contains(t, cur.Host.Reason, "taken by another")
	assert.Contains(t, w.logs.String(), "not this node's")
}

// Another node's pass pins the daemon between this node's read with the host's token and its read with the bootstrap
// secret: the second read is refused because the host is pinned to its own token, which is not a foreign runtime. The host's
// token is asked once more, and the host is neither lost nor said to have a wrong epoch.
func TestALostPinRaceIsNotReportedAsAnEpochMismatch(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	var once sync.Once
	w.via.before = func(r *http.Request) {
		if r.Header.Get("X-Workspace-Token") != bootstrapSecret || r.URL.Path != "/control/status" {
			return
		}
		once.Do(func() {
			// the other node's first contact: its setup, under the bootstrap secret, rotating the daemon to the host's token
			raw, err := json.Marshal(map[string]any{"version": control.SpecVersion, "remote": "https://git.example.test/app.git", "branch": w.row("p.w1").Branch,
				"author": map[string]string{"name": "A", "email": "a@example.test"}, "token_sha256": tokenHash(hostToken),
				"protect": []string{".arbor", "arbor.yaml"}})
			require.NoError(t, err)
			req, err := http.NewRequestWithContext(r.Context(), http.MethodPut, w.d.URL()+"/control/setup", bytes.NewReader(raw))
			require.NoError(t, err)
			req.Header.Set("X-Workspace-Token", bootstrapSecret)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			msg, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			require.Equal(t, http.StatusAccepted, res.StatusCode, string(msg))
		})
	}
	w.openOnly(w.m, "p.w1")
	cur := w.row("p.w1")
	assert.Equal(t, coding.HostProvisioning, cur.Host.State, "not lost: reason %q", cur.Host.Reason)
	assert.NotContains(t, w.logs.String(), "epoch")
	for i := 0; i < 8 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
		w.ready()
		w.sweep(w.m)
	}
	assert.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)
}

// What the live run met (2026-12-18): the service ended a session, and the node's connection to its host, made before,
// failed in the ways a stale one does (the connection lost, a refused dial). Whatever way it fails, the daemon's refusal is
// never what the operation's caller reads: the node reads the daemon again, finds the machine empty, and answers the
// operation with the host-starting refusal, the host built again from the base ref or the saved branch.
func TestAnOperationAfterTheServiceEndedTheSessionIsAnswerHostStartingHoweverTheConnectionFails(t *testing.T) {
	stale := domain.New(mcp.CodeHostUnavailable, "the connection to the workspace host was lost").WithRetryable(true).
		WithCause(errors.New(`connection closed: calling "tools/call": client is closing: sending "tools/call": Unauthorized`))
	refused := domain.New(mcp.CodeHostRefused, "the workspace host refused the node's token or the request (401)")
	for name, c := range map[string]struct{ call, dial error }{
		"a pooled client whose connection is lost":    {call: stale},
		"a pooled client the daemon refuses":          {call: refused},
		"a new connection refused at its first call":  {dial: refused},
		"a new connection that is lost as it is made": {dial: stale},
	} {
		w := newAgentCoreWorldWith(t, bootstrapSecret)
		w.up(w.m, "p.w1")
		_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a7.txt", "content": "x\n"})
		require.NoError(t, err, name)
		w.fake.End(w.row("p.w1").Host.ID)
		w.d.Fresh()
		w.fault.mu.Lock()
		w.fault.callErr, w.fault.dial = c.call, c.dial
		w.fault.mu.Unlock()
		if c.dial != nil {
			w.m.ForgetProcessMemory() // the node's pooled connection is gone: the next call makes another
		}

		r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
		require.NoError(t, err, "%s: the operation is answered, not failed: the turn must not crash", name)
		require.NotNil(t, r.Error, name)
		assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "%s: %+v", name, r.Error)
		cur := w.row("p.w1")
		assert.Equal(t, 2, cur.Host.Generation, name)
		assert.Equal(t, coding.HostProvisioning, cur.Host.State, name)
		assert.NotContains(t, w.logs.String(), "refused the node's token", name)
	}
}

// An operation that has no call id behind it (a pass of the module's own, a call recorded with none) never has the daemon's
// refusal as its answer either, and does not rebuild: it is told, readably, that the host ended and is built again by the
// next operation.
func TestAnOperationWithNoCallIDAfterTheServiceEndedTheSessionIsNotTheDaemonsRefusal(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	w.fake.End(w.row("p.w1").Host.ID)
	w.d.Fresh()
	r, err := w.callAs(w.m, "p.w1", "", "status", map[string]any{})
	if err == nil && r.Error != nil {
		err = domain.New(r.Error.Code, r.Error.Reason)
	}
	require.Error(t, err)
	assert.False(t, domain.HasCode(err, "auth.forbidden"), "the daemon's 401 is never the answer: %v", err)
	assert.NotContains(t, domain.As(err).Reason, "401")
	assert.True(t, domain.IsRetryable(err) || domain.HasCode(err, coding.CodeHostStarting), "the caller is told to try again: %v", err)
}

// F4: a host built again is set up with the policy current at the rebuild, as a new open is: an environment that allowed more
// hosts between the open and the rebuild gives the rebuilt host's daemon the new list.
func TestARebuiltHostIsSetUpWithThePolicyCurrentAtTheRebuild(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	assert.NotContains(t, w.setupBodies(), "index.crates.io", "the first host was set up without it")

	w.set.s.Network = &coding.Network{Allow: []string{"index.crates.io", "static.crates.io"}}
	w.fake.End(w.row("p.w1").Host.ID)
	w.d.Fresh()
	r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error, "the first operation after a quiet spell is answered host-starting, its own touch not hiding the loss")
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	assert.Equal(t, 2, w.row("p.w1").Host.Generation)
	for i := 0; i < 8 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
		w.sweep(w.m)
		w.ready()
	}
	require.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)
	assert.Contains(t, w.setupBodies(), "index.crates.io", "the rebuilt host was set up with the policy of the rebuild")
	assert.Contains(t, w.setupBodies(), "static.crates.io")
}

// setupBodies are the bodies of every setup the stand-in daemon was sent, joined.
func (w *acWorld) setupBodies() string {
	var b strings.Builder
	for _, r := range w.d.Control().Requests() {
		if r.Path == "/control/setup" {
			b.Write(r.Body)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// BLOCKER 1: a host lost for good because of what its daemon is (another epoch, another session's) is answered with a readable
// final refusal that names the cause, never the daemon's 401.
func TestAWokenHostThatIsLostForGoodIsAnsweredItsCauseNotTheDaemonsRefusal(t *testing.T) {
	for name, c := range map[string]struct {
		setup func(w *acWorld)
		want  string
	}{
		"another epoch":            {func(w *acWorld) { *w.secret = "wst_another-epoch"; w.d.Fresh() }, "epoch"},
		"another session's daemon": {func(w *acWorld) { w.d.Fresh(); w.d.Control().Ready() }, "taken by another"},
	} {
		w := newAgentCoreWorldWith(t, bootstrapSecret)
		w.up(w.m, "p.w1")
		_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a.txt", "content": "x\n"})
		require.NoError(t, err, name)
		w.fake.End(w.row("p.w1").Host.ID)
		c.setup(w)
		r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
		if err == nil && r.Error != nil {
			err = domain.New(r.Error.Code, r.Error.Reason)
		}
		require.Error(t, err, name)
		assert.False(t, domain.HasCode(err, "auth.forbidden"), "%s: the daemon's refusal reached the caller: %v", name, err)
		assert.Contains(t, domain.As(err).Reason, c.want, name)
		assert.False(t, domain.IsRetryable(err), "%s: the host is lost for good: %v", name, err)
		assert.Equal(t, coding.HostLost, w.row("p.w1").Host.State, name)
		assert.NotContains(t, domain.As(err).Reason, "wst_", name)
	}
}

// BLOCKER 4: a loss that cannot be made (the row moves under the call every time) leaves no empty open host with a call waiting
// for a notice that never comes: the call is refused, retryably, and the next operation makes the loss.
func TestALossThatCannotBeRecordedRefusesTheCallRetryablyAndTheNextOperationMakesIt(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	w.fake.End(w.row("p.w1").Host.ID)
	w.d.Fresh()
	w.quiet.Store(true)
	r, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	if err == nil && r.Error != nil {
		err = domain.New(r.Error.Code, r.Error.Reason)
	}
	require.Error(t, err)
	assert.True(t, domain.IsRetryable(err), "the caller is told to send it again: %v", err)
	assert.False(t, domain.HasCode(err, coding.CodeHostStarting), "no notice is promised: nothing was begun")
	assert.False(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	assert.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)

	w.quiet.Store(false)
	r, err = w.callAs(w.m, "p.w1", "st2", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code)
	assert.Equal(t, 2, w.row("p.w1").Host.Generation)
}

// A connection that went stale is dropped and made again; a healthy daemon's 5xx is not a stale connection and cuts nothing.
func TestOnlyAStaleConnectionIsDropped(t *testing.T) {
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	base := w.dials.Load()

	five := domain.New("unavailable.workspace_host", "the workspace host is not available (500)").WithRetryable(true).
		WithDetails(domain.Detail{Field: "status", Value: "500", Message: "the HTTP status the workspace host answered"})
	w.fault.mu.Lock()
	w.fault.callErr = five
	w.fault.mu.Unlock()
	_, _ = w.callAs(w.m, "p.w1", "five", "status", map[string]any{})
	w.fault.mu.Lock()
	w.fault.callErr = nil
	w.fault.mu.Unlock()
	_, err = w.callAs(w.m, "p.w1", "after5", "status", map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, base, w.dials.Load(), "a healthy daemon's 500 did not cut the connection")
	assert.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)

	stale := domain.New("unavailable.workspace_host", "the connection to the workspace host was lost").WithRetryable(true).
		WithCause(errors.New("client is closing"))
	w.fault.mu.Lock()
	w.fault.callErr = stale
	w.fault.mu.Unlock()
	_, _ = w.callAs(w.m, "p.w1", "lost", "status", map[string]any{})
	w.fault.mu.Lock()
	w.fault.callErr = nil
	w.fault.mu.Unlock()
	_, err = w.callAs(w.m, "p.w1", "afterlost", "status", map[string]any{})
	require.NoError(t, err)
	assert.Greater(t, w.dials.Load(), base, "a lost connection to a healthy daemon was made again")
	assert.Equal(t, coding.HostOpen, w.row("p.w1").Host.State, "the daemon was fine: the host is not lost")
}

// What the agent is told by the coding.host notice of a host built again, in the two cases: nothing was ever saved, and a save
// the new host's tree begins from.
func TestTheNoticeOfAHostBuiltAgainSaysWhatWasSavedAndWhatIsGone(t *testing.T) {
	open := func(w *acWorld) {
		for i := 0; i < 10 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
			w.sweep(w.m)
			w.ready()
		}
		require.Equal(t, coding.HostOpen, w.row("p.w1").Host.State)
	}

	// nothing saved
	w := newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	_, err := w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a.txt", "content": "x\n"})
	require.NoError(t, err)
	w.fake.End(w.row("p.w1").Host.ID)
	w.d.Fresh()
	_, err = w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	open(w)
	_, text := w.noticeText(w.m, w.row("p.w1"))
	assert.Contains(t, text, "the workspace's host was lost and a new one was built")
	assert.Contains(t, text, "had never been saved to its remote, so all its work on the lost host is gone")
	assert.Contains(t, text, "the tree begins at the repository's ")
	assert.NotContains(t, text, "as it was saved at")

	// a save, then the machine ends: the tree is the branch as saved, and what came after is gone
	w = newAgentCoreWorldWith(t, bootstrapSecret)
	w.up(w.m, "p.w1")
	_, err = w.callAs(w.m, "p.w1", "wr", "write", map[string]any{"path": "a.txt", "content": "saved\n"})
	require.NoError(t, err)
	w.idle(w.m) // saved and ended
	require.Equal(t, coding.HostStopped, w.row("p.w1").Host.State)
	save := coding.SaveBranchOf(w.row("p.w1").Session, w.row("p.w1").Name)
	head := strings.TrimSpace(w.d.RemoteGit("rev-parse", save))
	_, err = w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	open(w)
	w.fake.End(w.row("p.w1").Host.ID)
	w.d.Fresh()
	_, err = w.callAs(w.m, "p.w1", "st2", "status", map[string]any{})
	require.NoError(t, err)
	open(w)
	cur := w.row("p.w1")
	require.Equal(t, 3, cur.Host.Generation)
	_, text = w.noticeText(w.m, cur)
	assert.Contains(t, text, "its tree is the save "+save+" as it was saved at "+head[:7])
	assert.Regexp(t, `\(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ\)`, text, "and when")
	assert.Contains(t, text, "Anything changed after that save", "and that what came after is gone")
	assert.NotContains(t, text, "never been saved")
}

// A rebuild whose current policy cannot be honoured fails readably, as the open would have: the host is lost with the reason, and is
// not set up with the old policy in silence.
func TestARebuildWhoseCurrentPolicyCannotBeHonouredIsLostWithTheReason(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *acWorld)
		want   string
	}{
		"the repository alias is gone": {func(w *acWorld) { delete(w.set.s.Repos, "app") }, "no longer in the environment's coding.repo"},
		"push is no longer branch": {func(w *acWorld) {
			r := w.set.s.Repos["app"]
			r.Push = coding.PushNone
			w.set.s.Repos["app"] = r
		}, "must be branch"},
	} {
		w := newAgentCoreWorldWith(t, bootstrapSecret)
		w.up(w.m, "p.w1")
		w.fake.End(w.row("p.w1").Host.ID)
		w.d.Fresh()
		c.change(w)
		_, err := w.callAs(w.m, "p.w1", "st", "status", map[string]any{})
		require.NoError(t, err, name)
		for i := 0; i < 8 && w.row("p.w1").Host.State != coding.HostLost; i++ {
			w.sweep(w.m)
			w.ready()
		}
		cur := w.row("p.w1")
		require.Equal(t, coding.HostLost, cur.Host.State, "%s: %s", name, cur.Host.Reason)
		assert.Contains(t, cur.Host.Reason, c.want, name)
		assert.NotContains(t, w.setupBodies(), "\"push\":\"none\"", name)
	}
}

// A changing call whose request failed and whose host is then found empty. Two cases, by what the daemon said.
// (a) It refused at its door (the token) and the probe found it empty: not a byte of the call was accepted, so it never ran, any
// operation: its record is refused and the retry on the host built next runs once.
// (b) The request was sent and the connection was lost, and the machine was replaced meanwhile: what a write did on the
// host died with it, so the write runs again on the next host; a shell command may have had effects outside the host, so it is
// not run again, and the agent is told what happened.
func TestAChangingCallThatMetAnEmptyHostIsRunAgainOrNotByWhatTheDaemonSaid(t *testing.T) {
	// what the client says of a call: lost, and whether its request was fully written to a connection (the evidence, per
	// request, of tools/mcp)
	lost := func(sent bool) error {
		return domain.New("unavailable.workspace_host", "the connection to the workspace host was lost").WithRetryable(true).
			WithDetails(domain.Detail{Field: "sent", Value: strconv.FormatBool(sent), Message: "whether the request was fully written to a connection"}).
			WithCause(errors.New(`connection closed: calling "tools/call": client is closing: sending "tools/call": Unauthorized`))
	}
	stale, sentLost := lost(false), lost(true)
	refused := domain.New(mcp.CodeHostRefused, "the workspace host refused the node's token or the request (401)")
	writeArgs := map[string]any{"path": "once.txt", "content": "once\n"}
	shellArgs := map[string]any{"command": "echo ran >> runs.txt"}
	cases := []struct {
		name, id, method string
		args             map[string]any
		sent             bool  // (b): the request was sent and ran, then the machine was replaced
		fail             error // what the node's call came to
		reruns           bool  // the retry on the next host runs
	}{
		{"(a) a write refused at the door", "a-w", "write", writeArgs, false, refused, true},
		{"(a) a shell command refused at the door", "a-s", "shell", shellArgs, false, refused, true},
		// the first operation after an idle end: the pooled connection was dead before the call, and the request was never written
		{"(a) the first shell command after an idle end, on a connection that was already dead", "f3-s", "shell", shellArgs, false, stale, true},
		{"(a) the first write after an idle end, on a connection that was already dead", "f3-w", "write", writeArgs, false, stale, true},
		{"(b) a write whose request was written and whose reply was lost with the machine", "b-w", "write", writeArgs, true, sentLost, true},
		{"(b) a shell command whose request was written and whose reply was lost with the machine", "b-s", "shell", shellArgs, true, sentLost, false},
	}
	for _, c := range cases {
		w := newAgentCoreWorldWith(t, bootstrapSecret)
		w.up(w.m, "p.w1")
		if c.sent {
			w.fault.mu.Lock()
			w.fault.sentThen = func() { w.fake.End(w.row("p.w1").Host.ID); w.d.Fresh() }
			w.fault.mu.Unlock()
		} else {
			w.fake.End(w.row("p.w1").Host.ID)
			w.d.Fresh()
		}
		w.fault.mu.Lock()
		w.fault.callErr = c.fail
		w.fault.mu.Unlock()

		r, err := w.callAs(w.m, "p.w1", c.id, c.method, c.args)
		require.NoError(t, err, c.name)
		require.NotNil(t, r.Error, c.name)
		assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "%s: %+v", c.name, r.Error)

		w.fault.mu.Lock()
		w.fault.callErr, w.fault.sentThen = nil, nil
		w.fault.mu.Unlock()
		for i := 0; i < 8 && w.row("p.w1").Host.State != coding.HostOpen; i++ {
			w.sweep(w.m)
			w.ready()
		}
		require.Equal(t, coding.HostOpen, w.row("p.w1").Host.State, c.name)
		require.Equal(t, 2, w.row("p.w1").Host.Generation, c.name)

		// the same call, the same id, on the host built next
		r, err = w.callAs(w.m, "p.w1", c.id, c.method, c.args)
		require.NoError(t, err, c.name)
		if c.reruns {
			require.Nil(t, r.Error, "%s: the retry runs, it is not refused as one that may have run: %+v", c.name, r.Error)
		} else {
			require.NotNil(t, r.Error, "%s: the retry is the agent's to decide", c.name)
			assert.Equal(t, coding.CodeCallMayHaveRun, r.Error.Code, c.name)
			for _, want := range []string{"was sent to the workspace's host", "no answer came", "so it may have run", "gone with the machine", "anything it did outside the workspace may have happened", "is not run again"} {
				assert.Contains(t, r.Error.Reason, want, c.name)
			}
		}
		// what ran, seen from the stand-in, which keeps its request log across the machine's replacement
		ran := count(w.toolsCalled(), c.method)
		switch {
		case c.method == "shell" && c.sent:
			assert.Equal(t, 1, ran, "%s: the command ran where it was sent and not again", c.name)
		case c.method == "shell":
			assert.Equal(t, 1, ran, "%s: the command ran once, on the host built next", c.name)
		case c.sent:
			assert.Equal(t, 2, ran, "%s: the write ran where it was sent and again on the next host", c.name)
		default:
			assert.Equal(t, 1, ran, "%s: the write ran once, on the host built next", c.name)
		}
		if c.method == "write" && c.reruns {
			rd, err := w.callAs(w.m, "p.w1", "rd", "read", map[string]any{"path": "once.txt"})
			require.NoError(t, err, c.name)
			require.Nil(t, rd.Error, "%+v", rd.Error)
			assert.Contains(t, rd.text(t), "once", c.name)
		}
	}
}

// A host that was lost before it ever held work is not built again by an operation: the refusal an agent reads says why it was
// lost and what to do, not only that it was.
func TestTheRefusalOfAHostLostBeforeItWasOpenSaysWhatToDo(t *testing.T) {
	h := newHosts(t)
	m := h.node("node-a")
	h.begin(m, "p.w1")
	h.clock.Advance(coding.DefaultProvisionDeadline + time.Minute)
	require.NoError(t, m.Reconcile(context.Background()))
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)

	r, err := h.callAs(m, "p.w1", "st", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	for _, want := range []string{"the workspace's host was lost", "not ready by its deadline", "not built again by an operation",
		"put it right and open a new workspace", "coding.host notice"} {
		assert.Contains(t, r.Error.Reason, want)
	}
}
