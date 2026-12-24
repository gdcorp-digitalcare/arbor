package control_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/control/controltest"
)

const token = "wst_0123456789abcdef"

func hash(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

func spec() control.SetupSpec {
	return control.SetupSpec{
		Remote: "https://github.com/acme/app.git", Ref: "main", Branch: "arbor/s_12/api",
		Author:         control.Author{Name: "Arbor session s_12", Email: "s_12@sessions.example.test"},
		ExistingBranch: control.ExistingBranchOpen,
	}
}

func credential(ops ...string) *control.Credential {
	return &control.Credential{Remote: "https://github.com/acme/app.git", Token: "ghs_SECRETSECRET", Operations: ops,
		ExpiresAt: time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)}
}

func start(t *testing.T) (*controltest.Daemon, *control.Client) {
	t.Helper()
	d := controltest.New(hash(token))
	srv := d.Serve()
	t.Cleanup(srv.Close)
	c, err := control.New(control.Config{Endpoint: srv.URL, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	return d, c
}

func wantCode(t *testing.T, err error, code string, retryable bool) *domain.Error {
	t.Helper()
	e := domain.As(err)
	if e == nil || e.Code != code || e.Retryable != retryable {
		t.Fatalf("error = %v, want code %s retryable=%v", err, code, retryable)
	}
	return e
}

func TestSetupSendsTheSpecAsTheDocsSayAndIsIdempotent(t *testing.T) {
	d, c := start(t)
	ctx := context.Background()
	s := spec()
	s.Allow = []string{}
	s.TokenSHA256 = hash("wst_next")
	s.Credential = credential(control.OpFetch, control.OpPush)

	res, err := c.Setup(ctx, s)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if !res.Began || res.Status.State != control.StatePlacing || res.Status.Branch != "arbor/s_12/api" {
		t.Fatalf("result = %+v, want placing begun", res)
	}
	reqs := d.Requests()
	if len(reqs) != 1 || reqs[0].Method != "PUT" || reqs[0].Path != "/control/setup" || reqs[0].Query != "" || reqs[0].Bearer != token {
		t.Fatalf("request = %+v", reqs)
	}
	var wire map[string]any
	if err := json.Unmarshal(reqs[0].Body, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["version"] != float64(1) || wire["remote"] != s.Remote || wire["branch"] != s.Branch || wire["existing_branch"] != "open" || wire["token_sha256"] != s.TokenSHA256 {
		t.Fatalf("body = %v", wire)
	}
	if a, ok := wire["allow"].([]any); !ok || len(a) != 0 {
		t.Fatalf("allow = %v, want [] kept as a list", wire["allow"])
	}
	cred, _ := wire["credential"].(map[string]any)
	if cred["token"] != "ghs_SECRETSECRET" || cred["expires_at"] != "2026-12-16T10:00:00Z" || fmt.Sprint(cred["operations"]) != "[git_fetch git_push]" {
		t.Fatalf("credential = %v", cred)
	}

	// the token the daemon takes is now the next one
	rotated, err := control.New(control.Config{Endpoint: c.Endpoint(), Token: "wst_next"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := rotated.Setup(ctx, s)
	if err != nil || again.Began || again.Status.State != control.StatePlacing {
		t.Fatalf("the same spec again = %+v, %v, want 200 and nothing begun", again, err)
	}
	_, err = c.Status(ctx, 0)
	wantCode(t, err, control.CodeHostToken, false)
}

func TestSetupOmitsWhatItWasNotGiven(t *testing.T) {
	d, c := start(t)
	if _, err := c.Setup(context.Background(), spec()); err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	_ = json.Unmarshal(d.Requests()[0].Body, &wire)
	for _, k := range []string{"allow", "limits", "push", "save_branch", "token_sha256", "credential"} {
		if _, ok := wire[k]; ok {
			t.Errorf("%s is in the body though it was not given: %v", k, wire)
		}
	}
}

func TestSetupRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("a different spec after the first is conflict.setup_differs", func(t *testing.T) {
		_, c := start(t)
		if _, err := c.Setup(ctx, spec()); err != nil {
			t.Fatal(err)
		}
		other := spec()
		other.Branch = "arbor/s_13/other"
		_, err := c.Setup(ctx, other)
		e := wantCode(t, err, "conflict.setup_differs", false)
		if !strings.Contains(e.Reason, "one setup") {
			t.Fatalf("reason = %q, want the daemon's words", e.Reason)
		}
	})
	t.Run("the client refuses what cannot fit before it sends", func(t *testing.T) {
		d, c := start(t)
		for name, mutate := range map[string]func(*control.SetupSpec){
			"no remote":        func(s *control.SetupSpec) { s.Remote = "" },
			"no branch":        func(s *control.SetupSpec) { s.Branch = "" },
			"no author":        func(s *control.SetupSpec) { s.Author = control.Author{} },
			"a short hash":     func(s *control.SetupSpec) { s.TokenSHA256 = "abc" },
			"a bad existing":   func(s *control.SetupSpec) { s.ExistingBranch = "force" },
			"a bad push":       func(s *control.SetupSpec) { s.Push = "all" },
			"a credential too": func(s *control.SetupSpec) { s.Credential = &control.Credential{Remote: s.Remote} },
		} {
			s := spec()
			mutate(&s)
			_, err := c.Setup(ctx, s)
			if e := domain.As(err); e == nil || e.Code != domain.CodeInvalidParams || len(e.Details) == 0 || e.Details[0].Field == "" {
				t.Errorf("%s: error = %v, want req.invalid.params with a field", name, err)
			}
		}
		if n := len(d.Requests()); n != 0 {
			t.Fatalf("%d requests were sent for specs that cannot fit", n)
		}
	})
}

func TestStatusLongPollsUntilTheStateChanges(t *testing.T) {
	d, c := start(t)
	ctx := context.Background()
	st, err := c.Status(ctx, 0)
	if err != nil || st.State != control.StateUnplaced {
		t.Fatalf("status = %+v, %v, want unplaced", st, err)
	}
	if _, err := c.Setup(ctx, spec()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []control.State{control.StateProving, control.StateReady} {
		type answer struct {
			st  control.Status
			err error
		}
		got := make(chan answer, 1)
		go func() {
			st, err := c.Status(ctx, 25*time.Second)
			got <- answer{st, err}
		}()
		<-d.PollWaiting()
		d.Advance()
		a := <-got
		if a.err != nil || a.st.State != want {
			t.Fatalf("status = %+v, %v, want %s", a.st, a.err, want)
		}
	}
	reqs := d.Requests()
	last := reqs[len(reqs)-1]
	if last.Method != "GET" || last.Path != "/control/status" || last.Query != "wait=25s" || len(last.Body) != 0 {
		t.Fatalf("last request = %+v", last)
	}
	st, _ = c.Status(ctx, 25*time.Second)
	if st.State != control.StateReady || st.OpenedFrom != "ref" || st.Branch != "arbor/s_12/api" || st.Err() != nil {
		t.Fatalf("ready status = %+v", st)
	}
}

func TestAFailedPlacementCarriesTheDaemonsRefusal(t *testing.T) {
	d, c := start(t)
	ctx := context.Background()
	_, _ = c.Setup(ctx, spec())
	d.Fail("needs.credential", "the remote asked for a credential and none was given")
	st, err := c.Status(ctx, 25*time.Second)
	if err != nil || st.State != control.StateFailed || st.Refusal == nil {
		t.Fatalf("status = %+v, %v", st, err)
	}
	e := wantCode(t, st.Err(), "needs.credential", false)
	if e.Reason != "the remote asked for a credential and none was given" {
		t.Fatalf("reason = %q", e.Reason)
	}
}

func TestStatusRefusesAWaitPastTheDaemonsBound(t *testing.T) {
	d, c := start(t)
	_, err := c.Status(context.Background(), 26*time.Second)
	if e := domain.As(err); e == nil || e.Code != domain.CodeInvalidParams {
		t.Fatalf("error = %v", err)
	}
	if len(d.Requests()) != 0 {
		t.Fatal("a request was sent")
	}
}

func TestSave(t *testing.T) {
	ctx := context.Background()
	t.Run("before the workspace is ready the daemon's refusal is kept and retryable", func(t *testing.T) {
		_, c := start(t)
		_, err := c.Save(ctx, control.SaveRequest{Reason: "the host is stopping"})
		wantCode(t, err, "unavailable.workspace_not_ready", true)
	})
	t.Run("a result says what was saved and what was not", func(t *testing.T) {
		d, c := start(t)
		_, _ = c.Setup(ctx, spec())
		d.Advance()
		d.Advance()
		d.SaveLeavesOut(".husky/pre-commit")
		res, err := c.Save(ctx, control.SaveRequest{Reason: "the host is stopping", Credential: credential(control.OpPush)})
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
		if res.Saved || !res.BranchSaved || res.Head != "abc123" || res.Branch != "arbor/s_12/api" || !res.Pushed || !res.Checkpoint {
			t.Fatalf("result = %+v", res)
		}
		if len(res.LeftOut) != 1 || res.LeftOut[0].Path != ".husky/pre-commit" || res.LeftOutTotal != 1 || len(res.NotSaved) == 0 {
			t.Fatalf("left out = %+v", res)
		}
		last := d.Requests()[len(d.Requests())-1]
		var wire map[string]any
		_ = json.Unmarshal(last.Body, &wire)
		if last.Method != "POST" || last.Path != "/control/save" || wire["reason"] != "the host is stopping" || wire["credential"] == nil {
			t.Fatalf("request = %+v body %v", last, wire)
		}
	})
	t.Run("a refusal comes with what the save had done", func(t *testing.T) {
		d, c := start(t)
		_, _ = c.Setup(ctx, spec())
		d.Advance()
		d.Advance()
		d.SaveRefusesWith(409, map[string]any{"code": "conflict.git", "reason": "the remote's branch has commits this workspace lacks", "now": "kept", "next": "ask the owner", "retry": "no"},
			map[string]any{"saved": false, "branch_saved": false, "head": "abc123", "pushed": false, "checkpoint": true, "left_out": []any{}, "not_saved": []any{"the workspace's commits"}})
		res, err := c.Save(ctx, control.SaveRequest{})
		wantCode(t, err, "conflict.git", false)
		if res.Saved || res.BranchSaved || res.Head != "abc123" || !res.Checkpoint {
			t.Fatalf("result = %+v, want what the refused save had done", res)
		}
	})
	t.Run("a reason over the daemon's line is refused before it is sent", func(t *testing.T) {
		d, c := start(t)
		_, err := c.Save(ctx, control.SaveRequest{Reason: strings.Repeat("x", 201)})
		if e := domain.As(err); e == nil || e.Code != domain.CodeInvalidParams {
			t.Fatalf("error = %v", err)
		}
		_, err = c.Save(ctx, control.SaveRequest{Reason: "two\nlines"})
		if e := domain.As(err); e == nil || e.Code != domain.CodeInvalidParams {
			t.Fatalf("error = %v", err)
		}
		if len(d.Requests()) != 0 {
			t.Fatal("a request was sent")
		}
	})
}

func TestAHostThatCannotBeReachedIsUnavailable(t *testing.T) {
	ctx := context.Background()
	t.Run("connection refused", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		c, _ := control.New(control.Config{Endpoint: url, Token: token})
		_, err := c.Status(ctx, 0)
		wantCode(t, err, "unavailable.workspace_host", true)
	})
	t.Run("a done context", func(t *testing.T) {
		_, c := start(t)
		done, cancel := context.WithCancel(ctx)
		cancel()
		_, err := c.Status(done, 0)
		wantCode(t, err, "unavailable.workspace_host", true)
	})
	t.Run("a front door that answers 502 or 503 with no refusal in it", func(t *testing.T) {
		for _, status := range []int{502, 503, 504} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "bad gateway", status) }))
			c, _ := control.New(control.Config{Endpoint: srv.URL, Token: token})
			_, err := c.Status(ctx, 0)
			srv.Close()
			wantCode(t, err, "unavailable.workspace_host", true)
		}
	})
	t.Run("an answer that is not the daemon's", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) }))
		defer srv.Close()
		c, _ := control.New(control.Config{Endpoint: srv.URL, Token: token})
		_, err := c.Status(ctx, 0)
		wantCode(t, err, control.CodeHostResponse, false)
	})
	t.Run("the token refused is a fault of ours, not a host that is down", func(t *testing.T) {
		d := controltest.New(hash("another"))
		srv := d.Serve()
		defer srv.Close()
		c, _ := control.New(control.Config{Endpoint: srv.URL, Token: token})
		_, err := c.Status(ctx, 0)
		wantCode(t, err, control.CodeHostToken, false)
	})
}

func TestACredentialIsNeverSaidBack(t *testing.T) {
	ctx := context.Background()
	cred := credential(control.OpFetch)

	for _, s := range []string{cred.String(), fmt.Sprintf("%v %+v %#v %s", cred, cred, cred, cred), fmt.Sprint(*cred)} {
		if strings.Contains(s, "SECRET") {
			t.Fatalf("the credential prints its token: %q", s)
		}
	}
	var buf strings.Builder
	slog.New(slog.NewTextHandler(&buf, nil)).Info("setup", "credential", cred)
	if strings.Contains(buf.String(), "SECRET") {
		t.Fatalf("the credential logs its token: %s", buf.String())
	}

	// a daemon (or a proxy in front of one) that echoes it in a refusal
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = w.Write([]byte(`{"code":"needs.credential","reason":"git said ghs_SECRETSECRET was refused","now":"x ghs_SECRETSECRET","next":"y","retry":"no","details":{"field":"credential","note":"ghs_SECRETSECRET"}}`))
	}))
	defer srv.Close()
	c, _ := control.New(control.Config{Endpoint: srv.URL, Token: token})
	s := spec()
	s.Credential = cred
	_, err := c.Setup(ctx, s)
	e := wantCode(t, err, "needs.credential", false)
	all := fmt.Sprintf("%v|%s|%+v|%v", err, e.Reason, e.Details, e.Cause)
	if strings.Contains(all, "SECRET") {
		t.Fatalf("an error says the token: %s", all)
	}
}

func TestPlainHTTPOnlyToTheLoopback(t *testing.T) {
	for _, ep := range []string{"http://10.0.0.5:8000", "http://workspace.internal:8000", "ftp://127.0.0.1", "", "127.0.0.1:8000"} {
		if _, err := control.New(control.Config{Endpoint: ep, Token: token}); err == nil {
			t.Errorf("endpoint %q was accepted", ep)
		}
	}
	for _, ep := range []string{"http://127.0.0.1:8000", "http://localhost:8000/", "http://[::1]:8000", "https://workspace.internal:8443"} {
		if _, err := control.New(control.Config{Endpoint: ep, Token: token}); err != nil {
			t.Errorf("endpoint %q: %v", ep, err)
		}
	}
	if _, err := control.New(control.Config{Endpoint: "http://10.0.0.5:8000", Token: token, AllowPlainHTTP: true}); err != nil {
		t.Errorf("an operator who allows plain HTTP: %v", err)
	}
	if _, err := control.New(control.Config{Endpoint: "http://127.0.0.1:8000"}); err == nil {
		t.Error("a client with no token was made")
	}
}

// A platform in front of the daemon may own Authorization: the token then rides, as the whole
// value, in the header the host's transport names.
func TestTheTokenRidesInTheHeaderTheTransportNames(t *testing.T) {
	d := controltest.New(hash(token))
	d.TakesTokenIn("X-Workspace-Token")
	srv := d.Serve()
	t.Cleanup(srv.Close)

	c, err := control.New(control.Config{Endpoint: srv.URL, Token: token, TokenHeader: "X-Workspace-Token"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(context.Background(), 0); err != nil {
		t.Fatalf("status through the named header: %v", err)
	}
	// the same daemon refuses a client that sends the token the default way
	plain, err := control.New(control.Config{Endpoint: srv.URL, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	_, err = plain.Status(context.Background(), 0)
	wantCode(t, err, control.CodeHostToken, false)

	if _, err := control.New(control.Config{Endpoint: srv.URL, Token: token, TokenHeader: "X Bad\r\nHeader"}); !domain.HasCode(err, "req.invalid") {
		t.Fatalf("a token header that is not a header name = %v, want req.invalid", err)
	}
}

// A client handed in follows no redirect: a custom token header and a body that carries the git
// credential never go to wherever a host's front door points.
func TestAHandedInClientStillFollowsNoRedirect(t *testing.T) {
	var second int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { second++ }))
	defer other.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer front.Close()
	c, err := control.New(control.Config{Endpoint: front.URL, Token: token, TokenHeader: "X-Workspace-Token", HTTP: &http.Client{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, err = c.Status(ctx, 0)
	e := wantCode(t, err, control.CodeHostResponse, false)
	if !strings.Contains(e.Reason, "307") {
		t.Fatalf("reason = %q, want it to say 307", e.Reason)
	}
	_, err = c.Setup(ctx, spec())
	wantCode(t, err, control.CodeHostResponse, false)
	_, err = c.Save(ctx, control.SaveRequest{Reason: "x", Credential: credential(control.OpPush)})
	wantCode(t, err, control.CodeHostResponse, false)
	if second != 0 {
		t.Fatalf("the redirect's target got %d requests", second)
	}
}

// The policy of a spec is sent as the daemon takes it: each list sorted and
// made once, so the same policy in another order is the same setup, and the
// status says the counts and no name.
func TestSetupSendsTheOwnersPolicyAsTheSameSetupInAnyOrder(t *testing.T) {
	d, c := start(t)
	s := spec()
	s.DenyRead, s.Protect = []string{"secrets/**", "*.pem", "*.pem"}, []string{"deploy.yaml", ".release"}
	res, err := c.Setup(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Began {
		t.Fatal("the setup began")
	}
	if got := fmt.Sprint(d.Spec()["deny_read"], d.Spec()["protect"]); got != "[*.pem secrets/**] [.release deploy.yaml]" {
		t.Fatalf("the daemon holds %s", got)
	}
	st, err := c.Status(context.Background(), 0)
	if err != nil || st.Policy == nil || st.Policy.DenyRead.Spec != 2 || st.Policy.Protect.Spec != 2 {
		t.Fatalf("the status says %+v (%v)", st.Policy, err)
	}
	if b, _ := json.Marshal(st); strings.Contains(string(b), "secrets") || strings.Contains(string(b), "deploy") {
		t.Fatalf("the status names a pattern: %s", b)
	}
	s.DenyRead, s.Protect = []string{"*.pem", "secrets/**"}, []string{".release", "deploy.yaml"}
	if res, err = c.Setup(context.Background(), s); err != nil || res.Began {
		t.Fatalf("the same policy in another order is the same setup: began=%v err=%v", res.Began, err)
	}
	s.DenyRead = []string{"*.pem"}
	_, err = c.Setup(context.Background(), s)
	wantCode(t, err, "conflict.setup_differs", false)
}

func TestASetupWithABlankEntryOfThePolicyIsRefusedBeforeItIsSent(t *testing.T) {
	_, c := start(t)
	s := spec()
	s.DenyRead = []string{"ok", " "}
	_, err := c.Setup(context.Background(), s)
	wantCode(t, err, "req.invalid.params", false)
}

func TestSetupSendsTheSaveBranchAndRefusesOneThatIsTheBranch(t *testing.T) {
	ctx := context.Background()
	d, c := start(t)
	sp := spec()
	sp.SaveBranch = "arbor/save/s_12/api"
	if _, err := c.Setup(ctx, sp); err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	_ = json.Unmarshal(d.Requests()[0].Body, &wire)
	if wire["save_branch"] != "arbor/save/s_12/api" || d.SaveBranch() != "arbor/save/s_12/api" {
		t.Fatalf("save_branch = %v, daemon has %q", wire["save_branch"], d.SaveBranch())
	}
	again, err := c.Setup(ctx, sp)
	if err != nil || again.Began {
		t.Fatalf("the same spec again = %+v, %v", again, err)
	}
	other := sp
	other.SaveBranch = "arbor/save/s_12/other"
	_, err = c.Setup(ctx, other)
	wantCode(t, err, "conflict.setup_differs", false)

	bad := spec()
	bad.SaveBranch = bad.Branch
	e := domain.As(bad.Validate())
	if e == nil || e.Code != domain.CodeInvalidParams {
		t.Fatalf("a save branch that is the branch: %v", bad.Validate())
	}
}

func TestStatusSaysWhichRefARebuiltTreeBeganFrom(t *testing.T) {
	ctx := context.Background()
	d, c := start(t)
	sp := spec()
	sp.SaveBranch = "arbor/save/s_12/api"
	_, _ = c.Setup(ctx, sp)
	d.Advance()
	d.Advance()
	st, err := c.Status(ctx, 0)
	if err != nil || st.Restored != nil {
		t.Fatalf("status = %+v, %v: nothing was restored", st, err)
	}
	d.SetOpened("save_branch", "arbor/save/s_12/api", "abc123")
	st, err = c.Status(ctx, 0)
	if err != nil || st.OpenedFrom != "save_branch" || st.Restored == nil || st.Restored.From != "arbor/save/s_12/api" || st.Restored.At != "abc123" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestASaveResultSaysTheRefItWentTo(t *testing.T) {
	ctx := context.Background()
	d, c := start(t)
	_, _ = c.Setup(ctx, spec())
	d.Advance()
	d.Advance()
	d.SaveRefusesWith(409, map[string]any{"code": "conflict.git", "reason": "moved", "now": "kept", "next": "ask", "retry": "no"},
		map[string]any{"saved": false, "branch_saved": false, "branch": "arbor/s_12/api", "save_branch": "arbor/save/s_12/api", "head": "abc123", "checkpoint": true, "left_out": []any{}, "not_saved": []any{}})
	res, _ := c.Save(ctx, control.SaveRequest{})
	if res.SaveBranch != "arbor/save/s_12/api" || res.Branch != "arbor/s_12/api" {
		t.Fatalf("result = %+v", res)
	}
}
