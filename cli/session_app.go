package cli

import (
	"context"
	"fmt"
	"net/url"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// appSource is where a session command's app came from.
type appSource int

const (
	appFromFlag    appSource = iota // --app
	appFromProject                  // the project's app (arbor.yaml)
	appFromLookup                   // the operator's listing, by the session's id
)

// sessionRef is a session command's session: its id and the app its routes
// are under (a session is a child of its app: /v1/apps/{app}/sessions/{id}/…),
// and where the app came from.
type sessionRef struct {
	App, ID string
	from    appSource
}

// path is the session's route rest ("" is the session itself, "/outbox" its
// outbox, …) under its app.
func (s sessionRef) path(rest string) string {
	return "/v1/apps/" + url.PathEscape(s.App) + "/sessions/" + url.PathEscape(s.ID) + rest
}

// sessionPath is a session route of id under app, for a command that knows
// both (a session it just opened, a fork it just made).
func sessionPath(app, id, rest string) string {
	return sessionRef{App: app, ID: id}.path(rest)
}

// errAppRequired is the refusal of a command that names no app and has none
// to fall back on: the catalog nouns' (catalogClient) and the session
// commands' alike.
func errAppRequired() error {
	return domain.Invalid("--app is required outside a project", domain.FieldDetail("app", "required", "the app (inside a project: the project's)"))
}

// resolveSession is the app a session command's routes are under, in one
// order for every session command: --app when given; else the project's
// app (the working directory's arbor.yaml); else, for an operator's
// credentials, the app the operator's listing names for the session
// (GET /v1/sessions?id=); else the refusal that says to pass --app. The
// client it returns is cl, its not_found.session answers worded for where
// the app came from (sessionRef.notFound).
func resolveSession(ctx context.Context, cl *client, app, id string) (sessionRef, *client, error) {
	ref := sessionRef{App: app, ID: id}
	if id == "" {
		return ref, cl, domain.Invalid("--session is required", domain.FieldDetail("session", "required", "the session's id"))
	}
	switch {
	case app != "":
		ref.from = appFromFlag
	default:
		p, err := optionalProject()
		if err != nil {
			return ref, cl, err
		}
		if p != nil {
			ref.App, ref.from = p.Name, appFromProject
			break
		}
		app, err := lookupSessionApp(ctx, cl, id)
		if err != nil {
			return ref, cl, err
		}
		ref.App, ref.from = app, appFromLookup
	}
	return ref, cl.forSession(ref), nil
}

// resolveSessionCmd is resolveSession with the command's --app (addAppFlag).
func resolveSessionCmd(cmd *cobra.Command, cl *client, app, id string) (sessionRef, *client, error) {
	return resolveSession(cmd.Context(), cl, app, id)
}

// lookupSessionApp reads the session's app off the operator's listing
// (GET /v1/sessions?id=, every kind and status): a caller the listing
// refuses (no operator's scope) is told to pass --app; an id the listing
// does not hold is no such session.
func lookupSessionApp(ctx context.Context, cl *client, id string) (string, error) {
	var page struct {
		Sessions []struct {
			ID  string `json:"id"`
			App string `json:"app"`
		} `json:"sessions"`
	}
	q := url.Values{"id": {id}, "kind": {"any"}}
	if err := cl.do(ctx, "GET", "/v1/sessions?"+q.Encode(), nil, &page); err != nil {
		if domain.HasCode(err, "auth") {
			return "", errAppRequired()
		}
		return "", err
	}
	for _, s := range page.Sessions {
		if s.ID == id {
			return s.App, nil
		}
	}
	return "", domain.NotFound("session", id)
}

// notFound is the node's not_found.session for a call on s, worded for where
// the app came from: from the project or the lookup, the command says what
// it can truthfully say, that there is no such session in that app and that
// another app's session needs --app (the node's answer never says whether
// it exists elsewhere); from --app, the node's answer as it is.
func (s sessionRef) notFound(e *domain.Error) *domain.Error {
	if s.from == appFromFlag || e.Code != "not_found.session" {
		return e
	}
	return domain.New("not_found.session", fmt.Sprintf("no session %q in app %q", s.ID, s.App)).
		WithDetails(domain.FieldDetail("app", "other_app", "a session of another app needs --app <its app>"))
}
