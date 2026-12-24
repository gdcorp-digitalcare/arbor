package daemontest

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/enginetest"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/tool"
)

// What the stand-in models of the gated git tools: git_push, for real.
//
// The workspace's remote is a bare repository the stand-in owns (the one its
// tree was cloned from), served over HTTP on the test's own loopback listener
// by git's own backend, asking for a credential: the made-up token of
// Config.GitToken. The engine pushes to it through the gated path
// (engine.Remote), with the credential the call carries and no other, judged
// as the daemon judges it (daemon/caller.go at v0.12.0: the remote the
// credential names, the operation it lists, its end, how far off its end is,
// before any git runs; the token handed to git only when the remote asks).
//
// One difference, which the plain HTTP listener forces: the daemon compares the
// credential's remote with the remote of its configuration, which is the URL
// the setup named; here the engine's remote is the listener's URL, and the
// credential's remote is compared with the setup's, as the daemon would.
//
// git_fetch is not modelled: it stays loud, though the engine could do it.

// MadeUpGitToken is the token the stand-in's remote takes by default.
const MadeUpGitToken = enginetest.MadeUpToken

// maxCredentialLife is the longest a credential may have left (the daemon's
// default, daemon.DefaultCallerCredentialMaxLife).
const maxCredentialLife = 2 * time.Hour

// gatedRemote is the engine's remote for the workspace, nil where the stand-in
// does not model a push: no setup was sent (a workspace made by Ready) or the
// setup forbids pushing. (git-http-backend is needed by New: tooltest.)
func (d *Daemon) gatedRemote(g guard, spec map[string]any) *engine.Remote {
	named, _ := spec["remote"].(string)
	if named == "" {
		return nil
	}
	// the workspace tool says the remote the setup named, whether or not the
	// workspace may push to it
	d.mu.Lock()
	d.namedRemote = named
	d.mu.Unlock()
	if spec["push"] == "none" {
		return nil
	}
	token := d.cfg.GitToken
	if token == "" {
		token = MadeUpGitToken
	}
	srv := enginetest.ServeGit(g, d.fx.Remote, enginetest.GitServerOptions{Credential: enginetest.MadeUpUser + ":" + token})
	d.mu.Lock()
	d.gitServer, d.namedRemote = srv, named
	d.mu.Unlock()
	r := &engine.Remote{URL: srv.URL, Push: true, Caller: true, Loopback: true}
	r.Check = func(ctx context.Context) error { return d.beforeCaller(ctx, named) }
	r.Credential = func(ctx context.Context) (string, error) { return d.callerCredential(ctx, named) }
	return r
}

func callerRefusal(part, kind, reason, mustBe string) error {
	return fault.New(gitws.CodeCallerCredentialInvalid, reason).WithRetryable(false).
		WithDetails(fault.Detail{Field: tool.CredentialField + "." + part, Code: kind, Message: mustBe})
}

// checkCaller is the daemon's judgement of a credential the call carries
// (daemon/caller.go, checkCaller), against the remote the setup named.
func (d *Daemon) checkCaller(ctx context.Context, named string, cred tool.CallerCredential) error {
	op := gitws.OperationOf(ctx)
	switch {
	case cred.Remote != named:
		return callerRefusal("remote", "remote",
			"the credential on the call is for a remote other than this workspace's, and is not sent to it",
			"this workspace's remote is "+named)
	case !slices.Contains(cred.Operations, op):
		return callerRefusal("operations", "operation",
			fmt.Sprintf("the credential on the call does not list %s among its operations", op),
			"operations that include "+op)
	}
	now := d.cfg.Clock.Now()
	if !cred.ExpiresAt.After(now) {
		return fault.New(gitws.CodeCallerCredentialExpired,
			fmt.Sprintf("the credential on the call ended at %s, and it is now %s", cred.ExpiresAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))).
			WithRetryable(true).WithDetails(fault.Detail{Field: tool.CredentialField + ".expires_at", Code: "expired", Message: "an expires_at after " + now.UTC().Format(time.RFC3339)})
	}
	if cred.ExpiresAt.Sub(now) > maxCredentialLife {
		return callerRefusal("expires_at", "too_long",
			fmt.Sprintf("the credential on the call lasts until %s, and this workspace takes none that lasts more than 2h", cred.ExpiresAt.UTC().Format(time.RFC3339)),
			"an expires_at within 2h of now ("+now.UTC().Format(time.RFC3339)+")")
	}
	return nil
}

// beforeCaller is the check made before every gated operation: a credential
// the call carries is judged whether or not the remote would ask for it.
func (d *Daemon) beforeCaller(ctx context.Context, named string) error {
	cred, supplied := tool.CallOf(ctx).CallerCredential()
	if !supplied {
		return nil
	}
	return d.checkCaller(ctx, named, cred)
}

// callerCredential is the token the call carries, asked only when git asks.
func (d *Daemon) callerCredential(ctx context.Context, named string) (string, error) {
	cred, supplied := tool.CallOf(ctx).CallerCredential()
	if !supplied {
		return "", fault.New(gitws.CodeCallerCredentialMissing, "the remote asked for a credential, and the call carried none").WithRetryable(false)
	}
	if err := d.checkCaller(ctx, named, cred); err != nil {
		return "", err
	}
	return cred.Token, nil
}

// RemoteGit runs git in the bare repository the stand-in's workspace pushes
// to, for a test that reads what a push left there. It fails the test while no
// workspace was made.
func (d *Daemon) RemoteGit(args ...string) string {
	d.t.Helper()
	if _, _, err := d.workspace(); err != nil {
		d.t.Fatalf("daemontest: %v", err)
	}
	return enginetest.Git(d.t, d.fx.Remote, args...)
}

// GitServerSaw are the requests the remote's git server was sent, with the
// Authorization each carried as sent: a test asks that no token reached it
// without being asked for.
func (d *Daemon) GitServerSaw() []enginetest.GitRequest {
	d.mu.Lock()
	srv := d.gitServer
	d.mu.Unlock()
	if srv == nil {
		return nil
	}
	return srv.Sent()
}

// asConfigured is the workspace tool's answer as the daemon gives it: its
// repository's remote is the one its configuration names (the setup's), not
// the address the stand-in reaches its own repository at.
func (d *Daemon) asConfigured(out json.RawMessage) json.RawMessage {
	d.mu.Lock()
	named := d.namedRemote
	d.mu.Unlock()
	if named == "" {
		return out
	}
	var body map[string]json.RawMessage
	var repos []map[string]json.RawMessage
	if json.Unmarshal(out, &body) != nil || json.Unmarshal(body["repositories"], &repos) != nil || len(repos) == 0 {
		return out
	}
	repos[0]["remote"], _ = json.Marshal(named)
	body["repositories"], _ = json.Marshal(repos)
	changed, err := json.Marshal(body)
	if err != nil {
		return out
	}
	return changed
}
