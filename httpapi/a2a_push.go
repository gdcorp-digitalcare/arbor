package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
)

// Push notifications (docs/2026-11-07-design-a2a.md §5a): a client's config is an
// outbound target of the task instance, registered while the session runs
// and delivered by the outbound module (its formatter for the a2a kind,
// handed by the root, turns the task's a2a.status and a2a.artifact entries
// into the protocol's stream responses), one POST per event, at least
// once, Authorization from the config's authentication, its token as
// X-A2A-Notification-Token; the target ends with the task.

// PushTarget is a run-time target of one actor's stream, as the edge
// registers it (the outbound module's run-time cursor).
type PushTarget struct {
	Session, Key       string // the target's key: unique in the session
	App, Ingress, Root string
	Actor              string // the actor whose stream it follows
	URL                string
	Headers            map[string]string // literals, sent as they are
	From               int64             // the stream position it is delivered after
	Format             string            // the formatter its bodies are made by
	Done               bool
}

// PushTargets registers, lists and removes run-time targets (the root's
// adapter over the outbound module); nil = the push configs answer
// PushNotificationNotSupported.
type PushTargets interface {
	Add(ctx context.Context, t PushTarget) error
	Remove(ctx context.Context, session, key string) (bool, error)
	List(ctx context.Context, session string) ([]PushTarget, error)
}

// The push headers (A2A 1.0 §4.3.3; the reference SDK's token header).
const (
	a2aTokenHeader = "X-A2A-Notification-Token"
	a2aPushFormat  = "a2a"
)

// pushKey is a config's target key: the ingress, the task and the config's id.
func (x *rpcCall) pushKey(taskID, id string) string { return x.ing + "#" + taskID + "#" + id }

// configOf is a target as the protocol's config.
func configOf(t PushTarget) a2a.TaskPushNotificationConfig {
	cfg := a2a.TaskPushNotificationConfig{TaskID: t.Actor, URL: t.URL, Token: t.Headers[a2aTokenHeader]}
	if parts := strings.SplitN(t.Key, "#", 3); len(parts) == 3 {
		cfg.ID = parts[2]
	}
	if auth := t.Headers["Authorization"]; auth != "" {
		scheme, cred, _ := strings.Cut(auth, " ")
		cfg.Authentication = &a2a.AuthenticationInfo{Scheme: scheme, Credentials: cred}
	}
	return cfg
}

// addPush registers cfg as a target of task t from the session's ledger
// head at t's read (streamStart's position): every row of the task's
// stream is at a position of the session's ledger, so the receiver is
// pushed the task's events after the read and never a row at or below it
// (its history, or a row whose pump failed that the sweeper repumps
// later), whatever the stream's cache holds at the registration (gone
// after a single node's restart or an expiry).
func (x *rpcCall) addPush(ctx context.Context, t taskRef, cfg a2a.TaskPushNotificationConfig) (a2a.TaskPushNotificationConfig, error) {
	if x.s.deps.PushTargets == nil {
		return cfg, a2a.Errorf(a2a.CodePushNotificationNotSupported, "this node delivers no push notifications")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return cfg, a2a.Errorf(a2a.CodeInvalidParams, "a push config's url is an http(s) URL")
	}
	if cfg.ID == "" {
		sum := sha256.Sum256([]byte(t.actor.ID + "\x00" + cfg.URL))
		cfg.ID = "p-" + hex.EncodeToString(sum[:8])
	}
	if strings.Contains(cfg.ID, "#") || len(cfg.ID) > 128 {
		return cfg, a2a.Errorf(a2a.CodeInvalidParams, "a push config's id is at most 128 characters, no #")
	}
	cfg.TaskID = t.actor.ID
	headers := map[string]string{}
	if cfg.Token != "" {
		headers[a2aTokenHeader] = cfg.Token
	}
	if a := cfg.Authentication; a != nil && a.Scheme != "" {
		headers["Authorization"] = strings.TrimSpace(a.Scheme + " " + a.Credentials)
	}
	err = x.s.deps.PushTargets.Add(ctx, PushTarget{Session: t.actor.SessionID, Key: x.pushKey(t.actor.ID, cfg.ID), App: x.app, Ingress: x.ing,
		Root: x.agent.Task, Actor: t.actor.ID, URL: cfg.URL, Headers: headers, From: t.head, Format: a2aPushFormat})
	return cfg, err
}

// pushConfig answers the four push config operations.
func (x *rpcCall) pushConfig(method string, raw json.RawMessage) error {
	ctx := x.r.Context()
	if x.s.deps.PushTargets == nil {
		return x.rpcError(a2a.Errorf(a2a.CodePushNotificationNotSupported, "this node delivers no push notifications"))
	}
	var taskID, id string
	var cfg a2a.TaskPushNotificationConfig
	switch method {
	case a2a.MethodCreateTaskPushNotificationConfig:
		p, perr := params[a2a.TaskPushNotificationConfig](raw)
		if perr != nil {
			return x.rpcError(perr)
		}
		cfg, taskID = p, p.TaskID
	case a2a.MethodListTaskPushNotificationConfigs:
		p, perr := params[a2a.ListTaskPushNotificationConfigsRequest](raw)
		if perr != nil {
			return x.rpcError(perr)
		}
		taskID = p.TaskID
	default:
		p, perr := params[a2a.GetTaskPushNotificationConfigRequest](raw)
		if perr != nil {
			return x.rpcError(perr)
		}
		taskID, id = p.TaskID, p.ID
	}
	if method != a2a.MethodListTaskPushNotificationConfigs && method != a2a.MethodGetTaskPushNotificationConfig {
		if err := x.need(domain.ScopeSessionsWrite); err != nil {
			return err
		}
	}
	t, err := x.readTask(ctx, taskID, "")
	if err != nil {
		return x.fail(err)
	}
	if method == a2a.MethodCreateTaskPushNotificationConfig {
		if stateOf(t).Terminal() {
			return x.rpcError(a2a.Errorf(a2a.CodeUnsupportedOperation, fmt.Sprintf("task %s is %s: nothing more will be pushed", t.actor.ID, t.record.State)))
		}
		out, err := x.addPush(ctx, t, cfg)
		if err != nil {
			return x.fail(err)
		}
		return x.ok(out)
	}
	all, err := x.s.deps.PushTargets.List(ctx, t.actor.SessionID)
	if err != nil {
		return x.fail(err)
	}
	var mine []a2a.TaskPushNotificationConfig
	for _, pt := range all {
		if pt.Actor == t.actor.ID && strings.HasPrefix(pt.Key, x.ing+"#") {
			mine = append(mine, configOf(pt))
		}
	}
	switch method {
	case a2a.MethodListTaskPushNotificationConfigs:
		if mine == nil {
			mine = []a2a.TaskPushNotificationConfig{}
		}
		return x.ok(a2a.ListTaskPushNotificationConfigsResponse{Configs: mine})
	case a2a.MethodGetTaskPushNotificationConfig:
		for _, c := range mine {
			if c.ID == id {
				return x.ok(c)
			}
		}
		return x.rpcError(a2a.Errorf(a2a.CodeInvalidParams, fmt.Sprintf("task %s has no push config %q", t.actor.ID, id)))
	}
	removed, err := x.s.deps.PushTargets.Remove(ctx, t.actor.SessionID, x.pushKey(t.actor.ID, id))
	if err != nil {
		return x.fail(err)
	}
	if !removed {
		return x.rpcError(a2a.Errorf(a2a.CodeInvalidParams, fmt.Sprintf("task %s has no push config %q", t.actor.ID, id)))
	}
	return x.ok(struct{}{})
}
