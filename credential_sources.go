package arbor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"reflect"
	"sync"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/credentials"
	"github.com/loaapp/arbor/credentials/awsfed"
	credexec "github.com/loaapp/arbor/credentials/exec"
	"github.com/loaapp/arbor/domain"
)

// credentialSources is the node's domain.CredentialSources
// (docs/2026-12-20-design-credential-sources.md): the sources the operator's
// file defines (--credential-sources, YAML or JSON), read at boot and again on
// SIGHUP or Reload. They are the node's own configuration and never an app's
// setting: an app, or a draft written by a coding agent, must not choose where
// the node's identity is sent or what the node runs. An app's settings only
// name one, in a model header, and the source's apps list says which apps may.
//
// A source is built on first use as a credentials.Source over its kind's
// fetch and kept while its definition is unchanged. Each definition carries a
// generation (a counter bumped whenever a source is new or changed), part of
// the id the model registry keys its clients by, so a client built for a
// superseded definition is never served again.
type credentialSources struct {
	path      string
	clock     domain.Clock
	random    domain.Random
	log       *slog.Logger
	execDir   string
	envPolicy domain.EnvRefPolicy
	envLookup func(string) (string, bool)
	// tokens is the node's token source at the outside issuer (nil: none),
	// read at use since it is built after this.
	tokens func() domain.TokenSource
	// awsLoad and stsEndpoint are the aws_web_identity kind's seams (nil, "":
	// the node's default AWS credential chain and the Regional STS endpoint;
	// WithAWSFederation is the tests'). The AWS configuration is read when a
	// token is first asked for, never at boot.
	awsLoad     awsfed.Loader
	stsEndpoint string

	mu      sync.Mutex
	gen     uint64
	entries map[string]*credentialEntry
}

type credentialEntry struct {
	decl domain.CredentialDecl
	id   string

	mu  sync.Mutex
	src *credentials.Source
}

var (
	_ domain.CredentialSources = (*credentialSources)(nil)
	_ domain.CredentialRules   = (*credentialSources)(nil)
)

func newCredentialSources(c *credentialSources) *credentialSources {
	c.entries = map[string]*credentialEntry{}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	return c
}

// parseCredentialSources reads the file's text: a YAML or JSON object
// {"sources": {<name>: {...}}}, unknown fields refused. Its errors say where
// the file is wrong, never what it holds.
func parseCredentialSources(raw []byte) (map[string]domain.CredentialDecl, error) {
	var tree any
	if err := yaml.Unmarshal(raw, &tree); err != nil {
		return nil, domain.Invalid("the credential sources file is not YAML or JSON")
	}
	asJSON, err := json.Marshal(tree)
	if err != nil {
		return nil, domain.Invalid("the credential sources file is not YAML or JSON")
	}
	var f struct {
		Sources map[string]domain.CredentialDecl `json:"sources"`
	}
	dec := json.NewDecoder(bytes.NewReader(asJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, domain.Invalid("the credential sources file does not hold {sources: {<name>: {kind, hosts, apps, ...}}}: a field is unknown or has the wrong type")
	}
	return f.Sources, nil
}

// check validates the definitions with the domain's validators and what this
// node allows: the exec kind only under --credential-exec-dir, an exec
// source's environment names only from the node's --env-refs list.
func (c *credentialSources) check(decls map[string]domain.CredentialDecl) error {
	if err := domain.ValidateCredentialSources(decls); err != nil {
		return err
	}
	var ds []domain.Detail
	for name, d := range decls {
		if d.Kind != domain.CredentialKindExec {
			continue
		}
		if c.execDir == "" {
			ds = append(ds, domain.FieldDetail("sources."+name+".kind", "exec_disabled", "the exec kind runs a program on the node, and this node was not started with "+domain.CredentialExecFlag+" <dir>"))
		}
		for i, n := range d.Env {
			if !c.envPolicy.Allows(n) {
				ds = append(ds, domain.EnvRefRefusal(fmt.Sprintf("sources.%s.env[%d]", name, i), n))
			}
		}
	}
	if len(ds) > 0 {
		return domain.Invalid("invalid credential sources", ds...)
	}
	return nil
}

// Load reads the file and replaces the set with it; on any error the previous
// set stays. An empty path defines none.
func (c *credentialSources) Load() error {
	if c.path == "" {
		return nil
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return domain.Invalid("the credential sources file cannot be read: " + c.path)
	}
	decls, err := parseCredentialSources(raw)
	if err != nil {
		return err
	}
	if err := c.check(decls); err != nil {
		return err
	}
	c.mu.Lock()
	next := make(map[string]*credentialEntry, len(decls))
	for name, d := range decls {
		if old := c.entries[name]; old != nil && reflect.DeepEqual(old.decl, d) {
			next[name] = old
			continue
		}
		c.gen++
		next[name] = &credentialEntry{decl: d, id: fmt.Sprintf("%s#%d", name, c.gen)}
	}
	prev := c.entries
	c.entries = next
	c.mu.Unlock()
	for name, old := range prev {
		if next[name] != old {
			go old.close() // a changed or removed source: its fetches stop, off the caller's path
		}
	}
	return nil
}

// Reload is Load for a running node: a refused file keeps the set that was
// there and says why (the code and the keys, never a value).
func (c *credentialSources) Reload(ctx context.Context) error {
	err := c.Load()
	if err != nil {
		var keys []string
		if e := domain.As(err); e != nil {
			for _, d := range e.Details {
				keys = append(keys, d.Field+" "+d.Code)
			}
		}
		c.log.ErrorContext(ctx, "credential sources: the file was refused; the previous sources stay",
			slog.String("code", domain.CodeOf(err)), slog.Any("fields", keys))
		return err
	}
	c.log.InfoContext(ctx, "credential sources: reloaded")
	return nil
}

// watchHangup reloads the file on SIGHUP until ctx is done.
func (c *credentialSources) watchHangup(ctx context.Context) {
	if c.path == "" {
		return
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	go func() {
		defer signal.Stop(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				_ = c.Reload(ctx)
			}
		}
	}()
}

// CredentialApps is the apps a defined source admits (domain.CredentialRules),
// what the settings writers refuse a header by.
func (c *credentialSources) CredentialApps(name string) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[name]
	if e == nil {
		return nil, false
	}
	return e.decl.Apps, true
}

// Lookup is the source the node defines under name, for an app its apps list.
func (c *credentialSources) Lookup(ctx context.Context, app, name string) (domain.CredentialBinding, error) {
	c.mu.Lock()
	e := c.entries[name]
	c.mu.Unlock()
	if e == nil {
		return domain.CredentialBinding{}, domain.NotFound("credential_source", name)
	}
	if !e.decl.AllowsApp(app) {
		return domain.CredentialBinding{}, domain.New(domain.CodeCredentialApp, fmt.Sprintf("the credential source %q does not admit the app %q", name, app))
	}
	src, err := c.sourceOf(name, e)
	if err != nil {
		return domain.CredentialBinding{}, err
	}
	return domain.CredentialBinding{Source: src, Hosts: e.decl.Hosts, Apps: e.decl.Apps, ID: e.id}, nil
}

func (e *credentialEntry) close() {
	e.mu.Lock()
	src := e.src
	e.mu.Unlock()
	if src != nil {
		src.Close()
	}
}

// sourceOf builds the entry's source on first use.
func (c *credentialSources) sourceOf(name string, e *credentialEntry) (*credentials.Source, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.src != nil {
		return e.src, nil
	}
	fetch, err := c.fetchOf(name, e.decl)
	if err != nil {
		return nil, err
	}
	e.src = credentials.New(credentials.Config{Name: name, Fetch: fetch, PerApp: e.decl.PerApp,
		Clock: c.clock, Random: c.random, Logger: c.log})
	return e.src, nil
}

// fetchOf is the kind's fetch, or the refusal of a kind this node cannot run.
func (c *credentialSources) fetchOf(name string, d domain.CredentialDecl) (credentials.Fetch, error) {
	switch d.Kind {
	case domain.CredentialKindExec:
		if c.execDir == "" {
			return nil, domain.Forbidden("the credential source " + name + " is an exec source, and this node was not started with " + domain.CredentialExecFlag + " <dir>: no credential command is allowed")
		}
		cfg := credexec.Config{Command: d.Command, Env: d.Env, MaxOutput: d.MaxOutput, Dir: c.execDir, Clock: c.clock, Logger: c.log,
			LookupEnv: func(n string) (string, bool) {
				if !c.envPolicy.Allows(n) {
					return "", false
				}
				return c.envLookup(n)
			}}
		if d.Timeout != nil {
			cfg.Timeout = d.Timeout.D()
		}
		cmd, err := credexec.New(cfg)
		if err != nil {
			return nil, err
		}
		return cmd.Fetch, nil
	case domain.CredentialKindClientCredentials:
		var ts domain.TokenSource
		if c.tokens != nil {
			ts = c.tokens()
		}
		if ts == nil {
			return nil, domain.New(domain.CodeTokenSource, "the credential source "+name+" asks the node's identity issuer for a token, and this node has none: start it with --identity-issuer and an identity client")
		}
		return func(ctx context.Context, in domain.SecretContext) (domain.AccessToken, error) {
			req := domain.TokenRequest{Audience: d.Audience, Scope: d.Scope}
			if d.PerApp {
				req.App = in.App
			}
			return ts.Token(ctx, req)
		}, nil
	case domain.CredentialKindAWSWebIdentity:
		cfg := awsfed.Config{Audience: d.Audiences, SigningAlgorithm: d.SigningAlgorithm, Region: d.Region,
			AWS: c.awsLoad, BaseEndpoint: c.stsEndpoint, Logger: c.log}
		if d.Duration != nil {
			cfg.Duration = d.Duration.D()
		}
		src, err := awsfed.New(cfg)
		if err != nil {
			return nil, err
		}
		return src.Fetch, nil
	}
	return nil, domain.Invalid("the credential source "+name+" has a kind this node does not run", domain.FieldDetail("sources."+name+".kind", "enum", d.Kind))
}

// Close stops every source's fetches.
func (c *credentialSources) Close() {
	c.mu.Lock()
	entries := c.entries
	c.entries = map[string]*credentialEntry{}
	c.mu.Unlock()
	for _, e := range entries {
		e.close()
	}
}
