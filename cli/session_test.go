package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// capture redirects os.Stdout for the duration of fn and returns what was
// written to it: the operator's commands that print the session id first
// (admin sheet, admin session purge) write straight to os.Stdout, as the rest of the
// operator's CLI already does.
func capture(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

// runSession runs `arbor session <args>` built on its own, against cfg's
// server, and returns stdout and stderr.
func runSession(t *testing.T, cfg *cliConfig, args ...string) (string, string, error) {
	t.Helper()
	c := newSessionCmd(cfg)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// lineSignal is an output that says when it holds n lines.
type lineSignal struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	n     int
	full  chan struct{}
	fired bool
}

func (l *lineSignal) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf.Write(p)
	if !l.fired && bytes.Count(l.buf.Bytes(), []byte("\n")) >= l.n {
		l.fired = true
		close(l.full)
	}
	return len(p), nil
}

func (l *lineSignal) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// runSessionUntilLines runs `arbor session <args>`, a command that follows
// a stream until its caller stops it, and stops it (as Ctrl-C would) once
// it has printed lines lines: a follow has no end of its own.
func runSessionUntilLines(t *testing.T, cfg *cliConfig, lines int, args ...string) (string, error) {
	t.Helper()
	c := newSessionCmd(cfg)
	out := &lineSignal{n: lines, full: make(chan struct{})}
	c.SetOut(out)
	c.SetErr(io.Discard)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.ExecuteContext(ctx) }()
	select {
	case <-out.full:
		cancel()
	case err := <-done:
		return out.String(), err
	case <-time.After(10 * time.Second):
		t.Fatalf("the command printed %q, not %d lines, within the hang guard", out.String(), lines)
	}
	select {
	case err := <-done:
		return out.String(), err
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not stop within the hang guard")
	}
	return "", nil
}

// runOperator runs `arbor admin <args>` against cfg's node, its stdout and
// stderr captured.
func runOperator(t *testing.T, cfg *cliConfig, args ...string) (string, string, error) {
	t.Helper()
	c := newAdminCmd(cfg)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

// `arbor session open --app <app> ...`: the session id alone on stdout,
// so SID=$(arbor session open) captures it; the roots and a session
// token go to stderr. It opens through --ingress (latest) in the path, at
// --root (in the body; the first exposed root without it); --revision is
// the explicit open, with no ingress. (Was `arbor client session`, folded
// into session.)
func TestSessionOpenFlagsAndOutput(t *testing.T) {
	var gotMethod, gotPath, gotHeader string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotHeader = r.Method, r.URL.Path, r.Header.Get("x-arbor-revision")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s1","app":"care","release":"1.0.0","roots":{"front":"a1"},"token":"tok","partition":"acme","partition_mode":"one"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, errOut, err := runSession(t, cfg, "open", "--app", "care", "--label", "channel=web", "--external-id", "ext-1", "--ingress", "prod", "--root", "web",
		"--input", "mood=calm", "--input", "level=3")
	require.NoError(t, err)
	assert.Equal(t, "POST", gotMethod)
	assert.Equal(t, "/v1/apps/care/ingress/prod/sessions", gotPath)
	assert.Equal(t, map[string]any{"channel": "web"}, gotBody["labels"])
	assert.Equal(t, map[string]any{"mood": "calm", "level": float64(3)}, gotBody["params"], "inputs are the params; a value that parses as JSON is JSON")
	assert.Equal(t, "ext-1", gotBody["external_id"])
	assert.Equal(t, "web", gotBody["root"], "the root the session talks to")
	for _, f := range []string{"ingress", "gateway", "revision"} {
		assert.NotContains(t, gotBody, f, "the address is the path's")
	}
	assert.Empty(t, gotHeader, "no header chooses a revision")
	assert.Equal(t, "s1\n", out, "the session id alone on stdout")
	assert.Contains(t, errOut, "front=a1")
	assert.Contains(t, errOut, "partition: acme (mode one)")
	assert.Contains(t, errOut, "tok")

	gotBody = nil
	out, _, err = runSession(t, cfg, "open", "--app", "care", "--json")
	require.NoError(t, err)
	assert.Equal(t, "/v1/apps/care/ingress/latest/sessions", gotPath, "latest by default")
	assert.NotContains(t, gotBody, "root", "no --root: the first exposed root")
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &body))
	assert.Equal(t, "s1", body["session_id"])
	assert.Equal(t, "tok", body["token"])

	// --gateway is gone
	gotPath = ""
	_, _, err = runSession(t, cfg, "open", "--app", "care", "--gateway", "web")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown flag: --gateway")
	assert.Empty(t, gotPath, "nothing sent")

	// the explicit open: an operator's, on a revision at a root of it
	_, _, err = runSession(t, cfg, "open", "--app", "care", "--revision", "4", "--root", "web")
	require.NoError(t, err)
	assert.Equal(t, "/v1/apps/care/sessions", gotPath)
	assert.Equal(t, float64(4), gotBody["revision"])
	assert.Equal(t, "web", gotBody["root"])
	_, _, err = runSession(t, cfg, "open", "--app", "care", "--revision", "4", "--ingress", "prod")
	assert.True(t, domain.HasCode(err, "req.invalid"), "an ingress or a revision: %v", err)
}

// Outside a project, --app is required.
func TestSessionOpenNeedsAnAppOutsideAProject(t *testing.T) {
	t.Chdir(t.TempDir())
	_, _, err := runSession(t, &cliConfig{Server: "http://unused"}, "open")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// `arbor session send --session s1 <text>` posts a user message to the
// session's entry root (read from the session), or to --root. (Was
// `arbor client send --agent`.)
func TestSessionSendToTheEntryOrARoot(t *testing.T) {
	var paths []string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"session":{"id":"s1","entry_agent":"a2","roots":{"front":"a1","back":"a2"}}}`))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		_, _ = w.Write([]byte(`{"message_id":"m1","seq":1}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, _, err := runSession(t, cfg, "send", "--session", "s1", "--app", "care", "hello", "there")
	require.NoError(t, err)
	assert.Equal(t, []string{"GET /v1/apps/care/sessions/s1", "POST /v1/apps/care/sessions/s1/roots/back/messages"}, paths)
	assert.Equal(t, map[string]any{"text": "hello there"}, gotBody["payload"])
	assert.Equal(t, "user_msg", gotBody["kind"])
	assert.Contains(t, out, "m1")

	paths = nil
	_, _, err = runSession(t, cfg, "send", "--session", "s1", "--app", "care", "--root", "front", "hi")
	require.NoError(t, err)
	assert.Equal(t, []string{"POST /v1/apps/care/sessions/s1/roots/front/messages"}, paths)

	_, _, err = runSession(t, cfg, "send", "hi")
	assert.Error(t, err, "--session is required")
	_, _, err = runSession(t, cfg, "send", "--session", "s1", "--app", "care")
	assert.Error(t, err, "the text is required")
}

// `arbor session send --partition <key> <text>` posts to the partition
// address (model.md §2.1): its running session, or one the post opens; the
// session id is printed, and whether the post opened it. --session and
// --partition are one or the other.
func TestSessionSendToAPartition(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	opened := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		if opened {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"s1","opened":true,"app":"care","release":"1.0.0","partition":"acme","partition_mode":"one","roots":{"front":"a1"},"message_id":"m1","seq":1,"agent_id":"a1"}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"session_id":"s1","opened":false,"app":"care","release":"1.0.0","partition":"acme","partition_mode":"one","message_id":"m2","seq":2,"agent_id":"a1"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, errOut, err := runSession(t, cfg, "send", "--app", "care", "--partition", "acme", "--root", "front", "--input", "tier=gold", "--artifact", "b1", "hello")
	require.NoError(t, err)
	assert.Equal(t, "POST /v1/apps/care/ingress/latest/partitions/acme/roots/front/messages", gotPath, "latest and the root named")
	assert.Equal(t, map[string]any{"text": "hello", "artifacts": []any{"b1"}}, gotBody["payload"])
	assert.Equal(t, map[string]any{"tier": "gold"}, gotBody["params"])
	assert.Equal(t, "user_msg", gotBody["kind"])
	assert.Equal(t, "s1\n", out, "the session id alone on stdout")
	assert.Contains(t, errOut, "opened session s1 in partition acme (mode one)")
	assert.Contains(t, errOut, "m1")

	opened = false
	out, errOut, err = runSession(t, cfg, "send", "--app", "care", "--partition", "acme", "--ingress", "prod", "--root", "desk", "again")
	require.NoError(t, err)
	assert.Equal(t, "POST /v1/apps/care/ingress/prod/partitions/acme/roots/desk/messages", gotPath)
	assert.NotContains(t, gotBody, "root", "the address is the path's")
	assert.Equal(t, "s1\n", out)
	assert.Contains(t, errOut, "sent to session s1 in partition acme (mode one)")

	gotPath = ""
	_, _, err = runSession(t, cfg, "send", "--app", "care", "--partition", "acme", "x")
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "the path always names its root: %v", err)
	assert.Equal(t, "root", domain.As(err).Details[0].Field)
	assert.Empty(t, gotPath, "nothing sent")
	_, _, err = runSession(t, cfg, "send", "--app", "care", "--partition", "acme", "--session", "s1", "x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "one or the other: %v", err)
	_, _, err = runSession(t, cfg, "send", "--app", "care", "x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "one of them: %v", err)
	_, _, err = runSession(t, cfg, "send", "--session", "s1", "--app", "care", "--input", "a=b", "x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "--input opens, and only a partition post opens: %v", err)
}

// `arbor session follow --session s1 --root front` reads that root's
// stream from a position (was `arbor client tail --agent`); without
// --root, the outbox.
func TestSessionFollowARootOrTheOutbox(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/apps/care/sessions/s1" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"session":{"id":"s1","entry_agent":"a1","roots":{"front":"a1"}}}`))
			return
		}
		queries = append(queries, r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if strings.HasSuffix(r.URL.Path, "/events") {
			_, _ = w.Write([]byte("event: delta\ndata: {\"text\":\"h\"}\n\nevent: reply\nid: 7-0\ndata: {\"text\":\"hi\"}\n\n"))
		} else {
			_, _ = w.Write([]byte("event: entry\nid: 7\ndata: {\"pos\":7,\"entry\":\"emitted\",\"agent\":\"a1\",\"kind\":\"reply\",\"payload\":{\"text\":\"hi\"},\"at\":\"2026-10-04T09:00:00Z\"}\n\n"))
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done() // the node never ends a follow: the caller does
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, err := runSessionUntilLines(t, cfg, 1, "follow", "--session", "s1", "--app", "care", "--root", "front", "--after", "5")
	require.NoError(t, err)
	assert.Equal(t, "7 [front] reply: hi\n", out, "live deltas are not lines; the entry is")
	out, err = runSessionUntilLines(t, cfg, 1, "follow", "--session", "s1", "--app", "care")
	require.NoError(t, err)
	assert.Equal(t, "7 2026-10-04T09:00:00Z [front] reply: hi\n", out)
	assert.Equal(t, []string{"/v1/apps/care/sessions/s1/roots/front/events?cursor=5-0", "/v1/apps/care/sessions/s1/outbox?follow=true&after=0"}, queries)

	_, _, err = runSession(t, cfg, "follow")
	assert.Error(t, err, "--session is required")
}

// `arbor session call list` lists what waits on the caller; `answer` posts the
// answer to the actor holding the call.
func TestSessionCallListAndAnswer(t *testing.T) {
	var posted string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"calls":[{"agent_id":"a1","call_id":"c1","tool":"roll","reason":"client_tool","arguments":{"sides":6}}]}`))
			return
		}
		posted = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = w.Write([]byte(`{"message_id":"m9","seq":2}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, _, err := runSession(t, cfg, "call", "list", "--session", "s1", "--app", "care", "--json")
	require.NoError(t, err)
	assert.Contains(t, out, `"roll"`)
	_, _, err = runSession(t, cfg, "call", "answer", "--session", "s1", "--app", "care", "--call", "c1", "--result", `{"total": 4}`)
	require.NoError(t, err)
	assert.Equal(t, "/v1/apps/care/sessions/s1/agents/a1/calls/c1", posted)
	assert.Equal(t, map[string]any{"total": float64(4)}, body["result"])

	_, _, err = runSession(t, cfg, "call", "answer", "--session", "s1", "--app", "care", "--call", "c1", "--result", "{nope")
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, _, err = runSession(t, cfg, "call", "answer", "--session", "s1", "--app", "care", "--call", "c1", "--result", "1", "--error", "x")
	assert.True(t, domain.HasCode(err, "req.invalid"), "one answer: %v", err)
	_, _, err = runSession(t, cfg, "call", "answer", "--session", "s1", "--app", "care", "--call", "c2", "--approve")
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// participantsFake answers the participants routes the way a node does:
// the caller is "me" (GET /v1/me), and each request is recorded.
type participantsFake struct {
	method, path, sessionToken string
	body                       map[string]any
}

func (f *participantsFake) server(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/me":
			_, _ = w.Write([]byte(`{"subject":"me","audience":"employee","scopes":[]}`))
			return
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/care/sessions/s1/participants":
			_, _ = w.Write([]byte(`{"participants":[` +
				`{"id":"p1","role":"customer","subject":"cust","audience":"customer","joined_at":"2026-10-28T00:00:00Z"},` +
				`{"id":"p2","role":"helper","subject":"me","audience":"employee","joined_at":"2026-10-28T00:00:00Z","left_at":"2026-10-28T00:01:00Z"},` +
				`{"id":"p3","role":"helper","subject":"me","audience":"employee","joined_at":"2026-10-28T00:02:00Z"}]}`))
			return
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/care/sessions/s2/participants":
			_, _ = w.Write([]byte(`{"participants":[]}`))
			return
		}
		f.method, f.path, f.sessionToken = r.Method, r.URL.Path, r.Header.Get("X-Arbor-Session-Token")
		f.body = nil
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &f.body)
		status := http.StatusOK
		if r.Method == http.MethodPost && r.URL.Path == "/v1/apps/care/sessions/s1/participants" {
			status = http.StatusCreated
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"participant":{"id":"p9","role":"helper","subject":"pat","audience":"employee","joined_at":"2026-10-28T00:00:00Z"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// `arbor session join`: POST /v1/apps/care/sessions/{id}/participants with the
// join's fields (field report finding 8); the participant's id alone on
// stdout, the route's body under --json.
func TestSessionJoin(t *testing.T) {
	f := &participantsFake{}
	cfg := &cliConfig{Server: f.server(t).URL}

	out, _, err := runSession(t, cfg, "join", "--session", "s1", "--app", "care", "--role", "helper")
	require.NoError(t, err)
	assert.Equal(t, "p9\n", out)
	assert.Equal(t, "POST /v1/apps/care/sessions/s1/participants", f.method+" "+f.path)
	assert.Equal(t, map[string]any{"role": "helper"}, f.body, "a self-join names its role alone")

	out, _, err = runSession(t, cfg, "join", "--session", "s1", "--app", "care", "--role", "customer", "--subject", "pat", "--audience", "customer", "--name", "Pat", "--json")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"role": "customer", "subject": "pat", "audience": "customer", "name": "Pat"}, f.body, "an invitation")
	var got map[string]map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	assert.Equal(t, "p9", got["participant"]["id"])

	_, _, err = runSession(t, cfg, "join", "--session", "s1", "--app", "care")
	assert.Error(t, err, "--role is required")
}

// `arbor session leave`: DELETE …/participants/{pid}; with no
// --participant, the caller's own present seat (GET /v1/me, then the
// participants); none is not_found.participant.
func TestSessionLeave(t *testing.T) {
	f := &participantsFake{}
	cfg := &cliConfig{Server: f.server(t).URL}

	out, _, err := runSession(t, cfg, "leave", "--session", "s1", "--app", "care")
	require.NoError(t, err)
	assert.Equal(t, "DELETE /v1/apps/care/sessions/s1/participants/p3", f.method+" "+f.path, "the caller's present seat, not the one it left")
	assert.Equal(t, "left p9\n", out)

	out, _, err = runSession(t, cfg, "leave", "--session", "s1", "--app", "care", "--participant", "p1", "--json")
	require.NoError(t, err)
	assert.Equal(t, "DELETE /v1/apps/care/sessions/s1/participants/p1", f.method+" "+f.path)
	assert.Contains(t, out, `"participant"`)

	f.path = ""
	_, _, err = runSession(t, cfg, "leave", "--session", "s2", "--app", "care")
	assert.Equal(t, "not_found.participant", domain.CodeOf(err), "%v", err)
	assert.Empty(t, f.path, "nothing is deleted")
}

const handoffAppTS = `import { actor, bundle } from '@arbor/sdk';
const desk = actor('desk', { state: {} }).wake('chat').receive(() => {});
export default bundle({ app: 'handoff', roots: [desk], session: { roles: { customer: { max: 1, principal: true }, helper: { max: 1 } }, exposed: [desk] } });
`

// join and leave on a node: a helper takes the second role of a session
// the customer opened, and leaves their own seat by default.
func TestSessionJoinAndLeaveOnANode(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(handoffAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"customer": {domain.AdmitAudience(domain.AudienceService)}, "helper": {domain.AdmitAudience(domain.AudienceEmployee)}}})
	sid := n.Open(app, nil).Session.ID
	cfg := &cliConfig{Server: n.URL(), Token: n.Identity("pat", domain.AudienceEmployee).Token}

	out, errOut, err := runSession(t, cfg, "join", "--session", sid, "--app", app, "--role", "helper")
	require.NoError(t, err, errOut)
	pid := strings.TrimSpace(out)
	require.NotEmpty(t, pid)
	again, errOut, err := runSession(t, cfg, "join", "--session", sid, "--app", app, "--role", "helper")
	require.NoError(t, err, errOut)
	assert.Equal(t, pid, strings.TrimSpace(again), "a join retried answers the seat the subject holds (K-63), no second one")

	out, errOut, err = runSession(t, cfg, "leave", "--session", sid, "--app", app, "--json")
	require.NoError(t, err, errOut)
	var left struct {
		Participant participantOut `json:"participant"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &left), out)
	assert.Equal(t, pid, left.Participant.ID)
	assert.NotNil(t, left.Participant.LeftAt)
}

// `arbor session identify`: POST …/participants/{pid}/identify, the
// subject and audience a grant holder names, or the caller themselves
// with the participant's session token in X-Arbor-Session-Token.
func TestSessionIdentify(t *testing.T) {
	f := &participantsFake{}
	cfg := &cliConfig{Server: f.server(t).URL}

	out, _, err := runSession(t, cfg, "identify", "--session", "s1", "--app", "care", "--participant", "p1", "--session-token", "tok-1")
	require.NoError(t, err)
	assert.Equal(t, "POST /v1/apps/care/sessions/s1/participants/p1/identify", f.method+" "+f.path)
	assert.Equal(t, "tok-1", f.sessionToken)
	assert.Equal(t, map[string]any{}, f.body)
	assert.Equal(t, "p9 is pat (employee)\n", out)

	out, _, err = runSession(t, cfg, "identify", "--session", "s1", "--app", "care", "--participant", "p1", "--subject", "pat", "--audience", "customer", "--json")
	require.NoError(t, err)
	assert.Empty(t, f.sessionToken)
	assert.Equal(t, map[string]any{"subject": "pat", "audience": "customer"}, f.body)
	assert.Contains(t, out, `"participant"`)

	_, _, err = runSession(t, cfg, "identify", "--session", "s1", "--app", "care", "--participant", "p1")
	assert.True(t, domain.HasCode(err, "req.invalid"), "neither a subject nor a session token: %v", err)
}

// `arbor admin session get --session`, `arbor session terminate --session` (a
// party's, DELETE /v1/apps/care/sessions/{id}: the creator's token) and `arbor admin
// session terminate --session` (the operator's, POST
// /v1/admin/sessions/{id}/terminate): the same flag style as the session
// commands, no positional session argument. The agent's permission recipe
// allows arbor session:* but asks before arbor session terminate, since
// ending a session is a live change (an ask rule wins over an allow rule).
func TestAdminSessionGetAndTerminateFlags(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET":
			_, _ = w.Write([]byte(`{"session":{"app":"care","release":1,"status":"running"},"agents":[]}`))
		default:
			_, _ = w.Write([]byte(`{"status":"closing"}`))
		}
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	_ = capture(t, func() {
		_, _, err := runOperator(t, cfg, "session", "get", "--session", "s1", "--app", "care")
		require.NoError(t, err)
	})
	stdout := capture(t, func() {
		_, _, err := runSession(t, cfg, "terminate", "--session", "s1", "--app", "care", "--yes")
		require.NoError(t, err)
	})
	assert.Contains(t, stdout, `"status": "closing"`)
	stdout = capture(t, func() {
		_, _, err := runOperator(t, cfg, "session", "terminate", "--session", "s1", "--yes")
		require.NoError(t, err)
	})
	assert.Contains(t, stdout, `"status": "closing"`)

	require.Len(t, paths, 3)
	assert.Equal(t, "GET /v1/apps/care/sessions/s1/ledger", paths[0])
	assert.Equal(t, "DELETE /v1/apps/care/sessions/s1", paths[1])
	assert.Equal(t, "POST /v1/admin/sessions/s1/terminate", paths[2])

	_, _, err := runSession(t, cfg, "terminate")
	assert.Error(t, err, "session terminate: --session is required")
	for _, args := range [][]string{{"session", "terminate"}, {"session", "get"}, {"terminate", "--session", "s1"}, {"forest", "--session", "s1"}} {
		_, _, err := runOperator(t, cfg, args...)
		assert.Error(t, err, "%v: --session is required, or the old name runs nothing", args)
	}
	assert.Contains(t, agentAsk(), "arbor session terminate", "the recipe asks before ending a session")
	assert.Len(t, paths, 3, "nothing more reached the node")
}

// `arbor session fork --session s1 --at 42 --intercept
// tool:lookup=stub:<json> ...`: the fork's session id first, then the rest. (Was `arbor
// admin session fork`: the operator's loop is session's, model.md §2.12.)
func TestSessionForkFlagsAndOutputOrder(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = nil
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session_id":"f1","forked_from":{"session":"s1","at":42},"agents":{"a1":"b1"}}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out, _, err := runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--intercept", `tool:lookup=stub:{"ok":true}`,
		"--intercept", "tool=live", "--intercept", `http:api.example.com=fault:{"kind":"timeout","after":2}`, "--intercept", `tool:roll=fuzz:{"invalid":true}`,
		"--intercept", "model=recorded", "--tolerate", "instructions,tools", "--through", "30", "--strict", "--seed", "0")
	require.NoError(t, err)
	assert.Equal(t, "POST", gotMethod)
	assert.Equal(t, "/v1/apps/care/sessions/s1/fork", gotPath)
	assert.Equal(t, float64(42), gotBody["at"])
	assert.Equal(t, []any{
		map[string]any{"cutpoint": "tool:lookup", "mode": "stub", "values": []any{map[string]any{"ok": true}}},
		map[string]any{"cutpoint": "tool", "mode": "live"},
		map[string]any{"cutpoint": "http:api.example.com", "mode": "fault", "fault": map[string]any{"kind": "timeout"}, "after": float64(2)},
		map[string]any{"cutpoint": "tool:roll", "mode": "fuzz", "invalid": true},
		map[string]any{"cutpoint": "model", "mode": "recorded", "tolerate": []any{"instructions", "tools"}, "through": float64(30), "strict": true},
	}, gotBody["intercepts"])
	assert.Equal(t, float64(0), gotBody["seed"], "a seed of 0 is a seed")
	for _, bad := range [][]string{{"--intercept", "tool:lookup"}, {"--intercept", "tool:lookup=stub:{nope"}, {"--intercept", "tool=live:{}"}, {"--strict"}} {
		_, _, err := runSession(t, cfg, append([]string{"fork", "--session", "s1", "--at", "42"}, bad...)...)
		assert.Error(t, err, "%v", bad)
	}
	out, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42")
	require.NoError(t, err)
	assert.Nil(t, gotBody["intercepts"], "no table: the tools recorded, the model live")
	assert.Nil(t, gotBody["seed"])
	lines := strings.SplitN(out, "\n", 2)
	assert.Equal(t, "f1", lines[0])
	var rest map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &rest))
	assert.Equal(t, map[string]any{"a1": "b1"}, rest["agents"])

	// --json prints the whole response
	out, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--json")
	require.NoError(t, err)
	var whole map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &whole))
	assert.Equal(t, "f1", whole["session_id"])
	_, hasTable := gotBody["intercepts"]
	assert.False(t, hasTable, "no --intercept: the node's defaults")
	_, hasReplay := gotBody["replay"]
	assert.False(t, hasReplay)

	// onto a revision or a label, as a replay
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--revision", "7", "--replay")
	require.NoError(t, err)
	assert.Equal(t, float64(7), gotBody["revision"])
	assert.Equal(t, true, gotBody["replay"])
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--label", "stable")
	require.NoError(t, err)
	assert.Equal(t, "stable", gotBody["label"])
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--label", "stable", "--revision", "3")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--stub", "lookup={nope")
	assert.Error(t, err)
}

// `arbor session fork --intercepts <file|->`: the table as the document
// gives it, from a file or stdin, each --intercept row after it, and
// --tolerate/--through/--strict on the document's model row; a document
// that is not an array of rows is refused before anything is sent.
func TestSessionForkInterceptsDocument(t *testing.T) {
	var gotBody map[string]any
	var posts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		raw, _ := io.ReadAll(r.Body)
		gotBody = nil
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session_id":"f1","forked_from":{"session":"s1","at":42},"agents":{}}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	doc := `[{"cutpoint":"model","mode":"recorded"},{"cutpoint":"tool:quote","mode":"fuzz","invalid":true}]`
	file := filepath.Join(t.TempDir(), "intercepts.json")
	require.NoError(t, os.WriteFile(file, []byte(doc), 0o600))

	_, _, err := runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--intercepts", file, "--intercept", "tool=live", "--tolerate", "instructions", "--seed", "9")
	require.NoError(t, err)
	assert.Equal(t, []any{
		map[string]any{"cutpoint": "model", "mode": "recorded", "tolerate": []any{"instructions"}},
		map[string]any{"cutpoint": "tool:quote", "mode": "fuzz", "invalid": true},
		map[string]any{"cutpoint": "tool", "mode": "live"},
	}, gotBody["intercepts"])
	assert.Equal(t, float64(9), gotBody["seed"])

	c := newSessionCmd(cfg)
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(io.Discard)
	c.SetIn(strings.NewReader(`[{"cutpoint":"tool:lookup","mode":"stub","values":[{"ok":true},{"ok":false}]}]`))
	c.SetArgs([]string{"fork", "--session", "s1", "--app", "care", "--at", "42", "--intercepts", "-"})
	c.SilenceUsage, c.SilenceErrors = true, true
	require.NoError(t, c.ExecuteContext(context.Background()))
	assert.Equal(t, []any{map[string]any{"cutpoint": "tool:lookup", "mode": "stub", "values": []any{map[string]any{"ok": true}, map[string]any{"ok": false}}}},
		gotBody["intercepts"], "from stdin")

	sent := posts
	require.NoError(t, os.WriteFile(file, []byte(`{"cutpoint":"model"}`), 0o600))
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--intercepts", file)
	assert.Error(t, err, "not an array of rows")
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--intercepts", filepath.Join(t.TempDir(), "missing.json"))
	assert.Error(t, err)
	assert.Equal(t, sent, posts, "nothing sent")
}

// `arbor session fork --overlay <file|-> --prompt id=<file> --until-steps
// N`: the overlay document as read, a --prompt's file text over its
// prompts part, the until as {steps}.
func TestSessionForkOverlayAndUntil(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = nil
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session_id":"f1"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	dir := t.TempDir()
	overlay := filepath.Join(dir, "overlay.json")
	require.NoError(t, os.WriteFile(overlay, []byte(`{"prompt.style":{"text":"from the file"},"actor.front.model.model":"m2"}`), 0o644))
	terse := filepath.Join(dir, "terse.md")
	require.NoError(t, os.WriteFile(terse, []byte("Be terse."), 0o644))

	_, _, err := runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--replay", "--overlay", overlay, "--prompt", "greeting="+terse, "--until-steps", "3")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"prompt.style": map[string]any{"text": "from the file"}, "prompt.greeting": map[string]any{"text": "Be terse."},
		"actor.front.model.model": "m2"}, gotBody["overlay"])
	assert.Equal(t, map[string]any{"steps": float64(3)}, gotBody["until"])

	// the sugar alone; neither flag: no overlay, no until
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--prompt", "style="+terse)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"prompt.style": map[string]any{"text": "Be terse."}}, gotBody["overlay"])
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42")
	require.NoError(t, err)
	assert.NotContains(t, gotBody, "overlay")
	assert.NotContains(t, gotBody, "until")

	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--prompt", "style")
	assert.Error(t, err, "a --prompt names id=<file>")
	require.NoError(t, os.WriteFile(overlay, []byte(`{nope`), 0o644))
	_, _, err = runSession(t, cfg, "fork", "--session", "s1", "--app", "care", "--at", "42", "--overlay", overlay)
	assert.Error(t, err, "an overlay is a JSON document")
}

// A fork at a position inside a write is refused; the command says which
// write ends are nearest, so the operator can fork at one of them.
func TestSessionForkRefusedNamesTheNearestWriteEnds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"req.invalid.params","reason":"position 42 is not the end of a write of session s1","details":[` +
			`{"field":"at","code":"fork_point","message":"fork at the end of a write"},` +
			`{"field":"at","code":"fork_point.before","message":"40"},{"field":"at","code":"fork_point.after","message":"45"}]}`))
	}))
	defer srv.Close()
	_, _, err := runSession(t, &cliConfig{Server: srv.URL}, "fork", "--session", "s1", "--app", "care", "--at", "42")
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "the refusal's code (and exit code) stand")
	assert.Contains(t, err.Error(), "--at 40 or --at 45")
}

// compareJSON is a compare answer whose second row differs in its calls.
const compareJSON = `{"a":{"session_id":"s1","revision":1,"steps":2,"spend":{"total_micros":900}},` +
	`"b":{"session_id":"f1","revision":2,"steps":2,"replay":true,"spend":{"total_micros":300}},"from":5,` +
	`"rows":[{"definition":"table","index":0,"a":{"step":1,"epoch":2,"pos":9},"b":{"step":1,"epoch":2,"pos":31},"differs":[]},` +
	`{"definition":"table","index":1,"a":{"step":1,"epoch":3,"pos":14},"b":{"step":1,"epoch":3,"pos":40},"differs":["calls","sent"]}],"first_difference":1}`

// `arbor session replay`: a replay fork with model recorded, fed until it
// rests or branches, then the branch point and the compare summary.
func TestSessionReplayFeedsUntilTheBranchAndPrintsTheCompare(t *testing.T) {
	var forkBody map[string]any
	var nexts int
	var comparePath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/apps/care/sessions/s1/fork":
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &forkBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"session_id":"f1","status":"running","forked_from":{"session":"s1","at":3},"agents":{}}`))
		case r.URL.Path == "/v1/apps/care/sessions/f1/replay/next":
			nexts++
			switch nexts {
			case 1:
				_, _ = w.Write([]byte(`{"session_id":"f1","status":"running","fed":{"pos":7,"agent":"a1","kind":"user_msg","payload":{"text":"hi"}},"left":1,"at_rest":false,"done":false,"branch":null}`))
			case 2:
				_, _ = w.Write([]byte(`{"session_id":"f1","status":"running","fed":null,"left":1,"at_rest":false,"done":false,"branch":null}`))
			default:
				_, _ = w.Write([]byte(`{"session_id":"f1","status":"running","fed":null,"left":1,"at_rest":true,"done":false,` +
					`"branch":{"agent":"b1","definition":"table","epoch":3,"call":1,"exchange":"art_9","diff":["instructions"],"item":-1,"pos":40,"step":1}}`))
			}
		case r.URL.Path == "/v1/admin/sessions/s1/compare":
			comparePath = r.URL.RequestURI()
			_, _ = w.Write([]byte(compareJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL, replayPoll: time.Millisecond}

	out, errOut, err := runSession(t, cfg, "replay", "--session", "s1", "--app", "care", "--revision", "2")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"at": float64(0), "revision": float64(2), "replay": true, "intercepts": []any{map[string]any{"cutpoint": "model", "mode": "recorded"}}},
		forkBody, "a replay replay from the start: the model recorded")
	assert.Equal(t, 3, nexts, "followed until at rest with a branch")
	assert.Equal(t, "/v1/admin/sessions/s1/compare?with=f1", comparePath)
	assert.Contains(t, errOut, "fed user_msg at 7 to a1 (1 left)")
	assert.Contains(t, out, "f1\n")
	assert.Contains(t, out, "branched at step 1 of table (b1, epoch 3, call 1): instructions differed from art_9")
	assert.Contains(t, out, "first difference: table #1 (a step 1 (epoch 3) at 14, b step 1 (epoch 3) at 40): calls, sent")
	assert.Contains(t, out, "b f1: r2, 2 steps, 300 micros")

	nexts = 0
	out, _, err = runSession(t, cfg, "replay", "--session", "s1", "--app", "care", "--strict", "--at", "3", "--intercept", "tool=live", "--json")
	require.NoError(t, err)
	assert.Equal(t, float64(3), forkBody["at"])
	assert.Equal(t, []any{map[string]any{"cutpoint": "tool", "mode": "live"}, map[string]any{"cutpoint": "model", "mode": "recorded", "strict": true}}, forkBody["intercepts"])
	var whole map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &whole))
	assert.Equal(t, "f1", whole["fork"])
	assert.NotNil(t, whole["compare"])
}

// `arbor session compare --session a --with b [--from]`: the summary, or
// the whole comparison with --json.
func TestSessionCompare(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.RequestURI()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(compareJSON))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	out, _, err := runSession(t, cfg, "compare", "--session", "s1", "--with", "f1")
	require.NoError(t, err)
	assert.Equal(t, "/v1/admin/sessions/s1/compare?with=f1", got)
	assert.Contains(t, out, "a s1: r1, 2 steps, 900 micros")
	assert.Contains(t, out, "first difference: table #1")
	out, _, err = runSession(t, cfg, "compare", "--session", "s1", "--with", "f1", "--from", "0", "--json")
	require.NoError(t, err)
	assert.Equal(t, "/v1/admin/sessions/s1/compare?with=f1&from=0", got, "--from 0 is a position, not the default")
	var whole map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &whole))
	assert.Equal(t, float64(1), whole["first_difference"])
}

// `arbor session outbox --session <id>`: what a participant reads of a
// session (GET /v1/apps/care/sessions/{id}/outbox), from the first entry, every page,
// one entry per line; --after resumes from a position. (Was `arbor client
// outbox`.)
func TestSessionOutboxReadsEveryPage(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/apps/care/sessions/s1/outbox", r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("after") == "0" {
			_, _ = w.Write([]byte(`{"entries":[{"pos":3,"entry":"posted","agent":"a1","kind":"user_msg","payload":{"text":"hi"},"at":"2026-10-04T09:00:00Z"}],"next":{"after":3},"more":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"entries":[{"pos":5,"entry":"emitted","agent":"a1","kind":"reply","payload":{"text":"hello"},"at":"2026-10-04T09:00:01Z"}],"next":{"after":5},"more":false}`))
	}))
	defer srv.Close()
	out, _, err := runSession(t, &cliConfig{Server: srv.URL}, "outbox", "--session", "s1", "--app", "care")
	require.NoError(t, err)
	assert.Equal(t, []string{"after=0", "after=3"}, queries, "from the first entry, page after page")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], `"kind":"user_msg"`)
	assert.Contains(t, lines[1], `"text":"hello"`)
}

// `arbor admin session archive --session <id>` archives a closed session
// (POST /v1/admin/sessions/{id}/archive) and `arbor admin session purge
// --session <id>` purges one (DELETE /v1/admin/sessions/{id}); each prints
// what the node answered; --session is required. There is no `delete`.
func TestAdminSessionArchiveAndPurge(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"session_id":"s1","archived":true,"archive":{"ref":"art_x","size":4,"head":9,"at":"2026-10-05T12:00:00Z"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"session_id":"s1","purged":true,"blobs":2,"keys":9}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	out := capture(t, func() {
		admin := newAdminCmd(cfg)
		admin.SetArgs([]string{"session", "archive", "--session", "s1"})
		require.NoError(t, admin.ExecuteContext(context.Background()))
	})
	assert.Contains(t, out, `"archived": true`)
	out = capture(t, func() {
		admin := newAdminCmd(cfg)
		admin.SetArgs([]string{"session", "purge", "--session", "s1", "--yes"})
		require.NoError(t, admin.ExecuteContext(context.Background()))
	})
	assert.Contains(t, out, `"purged": true`)
	assert.Equal(t, []string{"POST /v1/admin/sessions/s1/archive", "DELETE /v1/admin/sessions/s1"}, paths)

	for _, args := range [][]string{{"session", "archive"}, {"session", "purge"}, {"session", "delete", "--session", "s1"}} {
		admin := newAdminCmd(cfg)
		admin.SetArgs(args)
		admin.SetOut(io.Discard)
		admin.SetErr(io.Discard)
		assert.Error(t, admin.ExecuteContext(context.Background()), "%v", args)
	}
	assert.Len(t, paths, 2, "nothing more reached the node")
}

// --force on both asks the node to drop what a module is still owed
// (?force=true); without it neither asks.
func TestAdminSessionArchiveAndPurgeForce(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"session_id":"s1"}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}
	for _, args := range [][]string{
		{"session", "archive", "--session", "s1", "--force"},
		{"session", "purge", "--session", "s1", "--yes", "--force"},
		{"session", "purge", "--session", "s1", "--yes"},
	} {
		capture(t, func() {
			admin := newAdminCmd(cfg)
			admin.SetArgs(args)
			require.NoError(t, admin.ExecuteContext(context.Background()))
		})
	}
	assert.Equal(t, []string{"POST /v1/admin/sessions/s1/archive?force=true", "DELETE /v1/admin/sessions/s1?force=true", "DELETE /v1/admin/sessions/s1?"}, asked)
}

// `arbor session fork --overlay -` reads the overlay document from stdin
// and sends it as the body's overlay, as a file's would be; a document on
// stdin that is no JSON object is refused before anything is sent.
func TestSessionForkOverlayFromStdin(t *testing.T) {
	var gotBody map[string]any
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		raw, _ := io.ReadAll(r.Body)
		gotBody = nil
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"session_id":"f1"}`))
	}))
	defer srv.Close()
	fork := func(stdin string, args ...string) error {
		t.Helper()
		c := newSessionCmd(&cliConfig{Server: srv.URL})
		var out, errb bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&errb)
		c.SetIn(strings.NewReader(stdin))
		c.SetArgs(args)
		c.SilenceUsage, c.SilenceErrors = true, true
		return c.ExecuteContext(context.Background())
	}
	require.NoError(t, fork(`{"tools":{"lookup":{"description":"overlaid"}}}`, "fork", "--session", "s1", "--app", "care", "--at", "42", "--replay", "--overlay", "-", "--until-steps", "2"))
	assert.Equal(t, map[string]any{"tools": map[string]any{"lookup": map[string]any{"description": "overlaid"}}}, gotBody["overlay"])
	assert.Equal(t, map[string]any{"steps": float64(2)}, gotBody["until"])
	assert.Equal(t, true, gotBody["replay"])

	before := posts
	assert.Error(t, fork(`[1,2]`, "fork", "--session", "s1", "--app", "care", "--at", "42", "--overlay", "-"), "an overlay is a JSON object")
	assert.Equal(t, before, posts, "nothing sent")
}
