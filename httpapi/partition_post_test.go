package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

type postPartitionFn func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error)

func (f postPartitionFn) Do(ctx context.Context, cmd usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
	return f(ctx, cmd)
}

type getPartitionFn func(context.Context, domain.Caller, string, string) (usecase.PartitionState, error)

func (f getPartitionFn) Do(ctx context.Context, c domain.Caller, app, partition string) (usecase.PartitionState, error) {
	return f(ctx, c, app, partition)
}

// partitionCallers resolves a partition route's caller as Callers.Partition
// would at its scope, noting what it was asked.
type partitionCallers struct {
	httpapi.Callers
	asked []string
}

func (c *partitionCallers) Partition(ctx context.Context, app, partition string) (domain.Caller, error) {
	c.asked = append(c.asked, app+"/"+partition)
	return domain.NewCaller(domain.IdentityFrom(ctx), domain.Scope{App: app, Partition: partition}, nil, nil, nil), nil
}

// The partition address (model.md §2.1), through an ingress at a root
// (docs/2026-11-06-design-exposure.md §3): POST
// /v1/apps/{app}/ingress/{ingress}/partitions/{key}/roots/{root}/messages
// posts a message (and, when it opens one, the open's inputs) and answers
// the session it reached: 201 when the post opened it, 202 when it reached
// the running one. The address is the path's: a body naming it is
// refused; the gateway's old path, and a path naming no root, are the
// API's 404 envelope.
func TestPostToPartitionRoute(t *testing.T) {
	e := newEnv(t)
	var got usecase.PostToPartitionCmd
	session := domain.Session{ID: "s1", EntryAgent: "a1", Status: domain.SessionRunning, Labels: map[string]string{domain.LabelIngress: "prod"},
		Definition:   domain.Definition{App: "care", Release: "1.0.0", Revision: 2, Partition: "acme", PartitionMode: domain.PartitionOne},
		Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "pat", Audience: "customer"}}}
	opened := true
	e.deps.PostToPartition = postPartitionFn(func(ctx context.Context, cmd usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		got = cmd
		assert.Equal(t, "pat", domain.IdentityFrom(ctx).Subject)
		res := usecase.PostToPartitionResult{Session: session, AgentID: "a1", Posted: usecase.PostMessageResult{MessageID: "m1", Seq: 7}}
		if opened {
			res.Opened = true
			res.Open = &usecase.CreateSessionResult{Session: session, Roots: map[string]string{"front": "a1"}}
		}
		return res, nil
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages",
		map[string]any{"payload": map[string]any{"text": "hello"}, "params": map[string]any{"tier": "gold"}, "labels": map[string]string{"k": "v"}},
		bearer(tok), header("X-Arbor-Contract", "c1"))
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, "care", got.App)
	assert.Equal(t, "acme", got.Partition)
	assert.JSONEq(t, `{"text":"hello"}`, string(got.Payload))
	assert.JSONEq(t, `{"tier":"gold"}`, string(got.Params))
	assert.Equal(t, map[string]string{"k": "v"}, got.Labels)
	assert.Equal(t, "prod", got.Ingress)
	assert.Equal(t, "front", got.Root)
	assert.Equal(t, "c1", got.Contract)
	assert.JSONEq(t, `{"session_id":"s1","opened":true,"app":"care","release":"1.0.0","revision":2,"ingress":"prod","partition":"acme","partition_mode":"one",
		"roots":{"front":"a1"},"participants":[{"id":"p1","role":"customer","subject":"pat","audience":"customer","joined_at":"0001-01-01T00:00:00Z"}],
		"message_id":"m1","seq":7,"agent_id":"a1"}`, rec.Body.String())

	opened = false
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/latest/partitions/acme/roots/desk/messages", map[string]any{"kind": "user_msg", "payload": map[string]any{"text": "again"}}, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, domain.MessageKind("user_msg"), got.Kind)
	assert.Equal(t, "latest", got.Ingress)
	assert.Equal(t, "desk", got.Root)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "s1", body["session_id"])
	assert.Equal(t, false, body["opened"])
	assert.NotContains(t, body, "roots", "a post that reached a running session opened nothing")

	// the path always names its root; the gateway's old path is no route
	got = usecase.PostToPartitionCmd{}
	for _, path := range []string{"/v1/apps/care/ingress/latest/partitions/acme/messages", "/v1/apps/care/ingress/latest/gateways/web/partitions/acme/messages"} {
		env := decodeErr(t, do(t, e.handler(), http.MethodPost, path, map[string]any{"payload": map[string]any{"text": "x"}}, bearer(tok)), http.StatusNotFound)
		assert.Equal(t, "not_found.route", env.Code, path)
	}
	assert.Empty(t, got.App, "no use case is called")

	// shape: the payload is required and an object; params an object
	for name, b := range map[string]any{
		"no payload":         map[string]any{},
		"payload not object": map[string]any{"payload": "hi"},
		"params not object":  map[string]any{"payload": map[string]any{"text": "x"}, "params": []int{1}},
		"a gateway":          map[string]any{"payload": map[string]any{"text": "x"}, "gateway": "web"},
		"a root":             map[string]any{"payload": map[string]any{"text": "x"}, "root": "front"},
		"an ingress":         map[string]any{"payload": map[string]any{"text": "x"}, "ingress": "prod"},
		"a revision":         map[string]any{"payload": map[string]any{"text": "x"}, "revision": 2},
	} {
		rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages", b, bearer(tok))
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
	}

	// the route needs sessions:create
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages", map[string]any{"payload": map[string]any{"text": "x"}},
		bearer(e.token(t, "pat", "customer", domain.ScopeSessionsWrite)))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	// a mode's refusal is a 409 naming the session
	e.deps.PostToPartition = postPartitionFn(func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		return usecase.PostToPartitionResult{}, domain.PartitionClosed("care", "acme", "s0")
	})
	rec = do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages", map[string]any{"payload": map[string]any{"text": "x"}}, bearer(tok))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Equal(t, domain.CodePartitionClosed, decode(t, rec)["code"])
	assert.Contains(t, rec.Body.String(), `"value":"s0"`)
}

// GET /v1/apps/{app}/partitions/{key}: the partition's state, to whom the
// use case allows, judged on the caller the edge resolved at the partition
// (Callers.Partition: its standing there), the one path.
func TestGetPartitionRoute(t *testing.T) {
	e := newEnv(t)
	callers := &partitionCallers{Callers: e.deps.Callers}
	e.deps.Callers = callers
	var judged domain.Caller
	e.deps.GetPartition = getPartitionFn(func(_ context.Context, c domain.Caller, app, p string) (usecase.PartitionState, error) {
		judged = c
		return usecase.PartitionState{App: app, Partition: p, Mode: domain.PartitionOnce, Running: "s1", Sessions: 3, Ended: 2}, nil
	})
	rec := do(t, e.handler(), http.MethodGet, "/v1/apps/care/partitions/acme", nil, bearer(e.token(t, "pat", "customer", domain.ScopeSessionsRead)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"care/acme"}, callers.asked, "the caller is resolved at the partition")
	assert.Equal(t, domain.Scope{App: "care", Partition: "acme"}, judged.Scope, "and handed to the use case")
	assert.Equal(t, "pat", judged.Identity.Subject)
	assert.JSONEq(t, `{"app":"care","partition":"acme","mode":"once","running_session":"s1","sessions":3,"ended":2}`, rec.Body.String())
	rec = do(t, e.handler(), http.MethodGet, "/v1/apps/care/partitions/acme", nil, bearer(e.token(t, "pat", "customer")))
	assert.Equal(t, http.StatusForbidden, rec.Code, "sessions:read is required")
}

// The Idempotency-Key reaches the partition post's use case, and a repeat
// the use case saw is the body's repeated; a bad key is refused before
// any use case runs.
func TestPostToPartitionRouteTakesTheIdempotencyKey(t *testing.T) {
	e := newEnv(t)
	var got usecase.PostToPartitionCmd
	calls := 0
	session := domain.Session{ID: "s1", Status: domain.SessionRunning, Definition: domain.Definition{App: "care", Partition: "acme"}}
	e.deps.PostToPartition = postPartitionFn(func(_ context.Context, cmd usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		got, calls = cmd, calls+1
		return usecase.PostToPartitionResult{Session: session, AgentID: "a1", Posted: usecase.PostMessageResult{MessageID: "key:1", Seq: 7, Repeated: cmd.Key == "k-2"}}, nil
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	const path = "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages"
	body := map[string]any{"payload": map[string]any{"text": "hello"}}

	rec := do(t, e.handler(), http.MethodPost, path, body, bearer(tok), header("Idempotency-Key", "k-1"))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, "k-1", got.Key)
	assert.NotContains(t, rec.Body.String(), "repeated")
	rec = do(t, e.handler(), http.MethodPost, path, body, bearer(tok), header("Idempotency-Key", "k-2"))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"repeated":true`)
	rec = do(t, e.handler(), http.MethodPost, path, body, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Empty(t, got.Key, "no header, no key")

	before := calls
	rec = do(t, e.handler(), http.MethodPost, path, body, bearer(tok), header("Idempotency-Key", "has a space"))
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"field":"Idempotency-Key"`)
	assert.Equal(t, before, calls, "refused at the edge")
}

// A post that seated the caller (K-42.1: no seat in the running session,
// the root's open rule admitted them) answers `joined`, the participant as
// the join route answers it; a caller already seated has none.
func TestPostToPartitionRouteAnswersJoined(t *testing.T) {
	e := newEnv(t)
	session := domain.Session{ID: "s1", EntryAgent: "a1", Status: domain.SessionRunning,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: 2, Partition: "acme", PartitionMode: domain.PartitionOne}}
	var joined *domain.Participant
	e.deps.PostToPartition = postPartitionFn(func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		return usecase.PostToPartitionResult{Session: session, AgentID: "a1", Posted: usecase.PostMessageResult{MessageID: "m1", Seq: 7}, Joined: joined}, nil
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	post := func() map[string]any {
		rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages", map[string]any{"payload": map[string]any{"text": "hi"}}, bearer(tok))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		return decode(t, rec)
	}
	assert.NotContains(t, post(), "joined", "a caller already there has none")

	joined = &domain.Participant{ID: "p2", Role: "member", Subject: "pat", Audience: "customer", Name: "Pat"}
	body := post()
	assert.Equal(t, false, body["opened"])
	assert.Equal(t, map[string]any{"id": "p2", "role": "member", "subject": "pat", "audience": "customer", "name": "Pat", "joined_at": "0001-01-01T00:00:00Z"}, body["joined"])
}

// A post that reached an instanced root's row answers `instance`, the key
// and whether this post made it (K-42.1's instance case); a singleton has
// none.
func TestPostToPartitionRouteAnswersInstance(t *testing.T) {
	e := newEnv(t)
	session := domain.Session{ID: "s1", EntryAgent: "a1", Status: domain.SessionRunning,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: 2, Partition: "acme", PartitionMode: domain.PartitionOne}}
	var inst *usecase.PartitionInstance
	e.deps.PostToPartition = postPartitionFn(func(context.Context, usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		return usecase.PostToPartitionResult{Session: session, AgentID: "a9", Posted: usecase.PostMessageResult{MessageID: "m1", Seq: 7}, Instance: inst}, nil
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	post := func() map[string]any {
		rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages", map[string]any{"payload": map[string]any{"text": "hi"}}, bearer(tok))
		require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
		return decode(t, rec)
	}
	assert.NotContains(t, post(), "instance", "a singleton root has none")

	inst = &usecase.PartitionInstance{Key: "p2", Created: true}
	body := post()
	assert.Equal(t, "a9", body["agent_id"])
	assert.Equal(t, map[string]any{"key": "p2", "created": true}, body["instance"])

	inst = &usecase.PartitionInstance{Key: "p2"}
	assert.Equal(t, map[string]any{"key": "p2", "created": false}, post()["instance"], "created is always given")
}

// `steps` in the body reaches the use case as the session open's does
// (K-77); a negative cap is refused at the edge's validation of it.
func TestPostToPartitionRouteTakesSteps(t *testing.T) {
	e := newEnv(t)
	var got usecase.PostToPartitionCmd
	session := domain.Session{ID: "s1", Status: domain.SessionRunning, Definition: domain.Definition{App: "care", Partition: "acme"}}
	e.deps.PostToPartition = postPartitionFn(func(_ context.Context, cmd usecase.PostToPartitionCmd) (usecase.PostToPartitionResult, error) {
		got = cmd
		return usecase.PostToPartitionResult{Session: session, AgentID: "a1", Posted: usecase.PostMessageResult{MessageID: "m1", Seq: 1}}, nil
	})
	tok := e.token(t, "pat", "customer", domain.ScopeSessionsCreate)
	rec := do(t, e.handler(), http.MethodPost, "/v1/apps/care/ingress/prod/partitions/acme/roots/front/messages",
		map[string]any{"payload": map[string]any{"text": "hi"}, "steps": map[string]any{"cap": 40, "grace": 3}}, bearer(tok))
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	assert.Equal(t, domain.StepsConfig{Cap: 40, Grace: 3}, got.Steps)
}
