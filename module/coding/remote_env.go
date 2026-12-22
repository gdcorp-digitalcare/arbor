package coding

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// coding.env on a host. A workspace's environment (literals and secret
// references) is the node's to resolve: the value of a reference is made on
// the node at each shell command, in the workspace's own app and partition,
// and sent with that command alone, in its _meta, to a daemon whose owner
// said it takes them (shell.caller_env; workspace-1 §3.7, §6.4). It is in no
// argument, row, fact, recorded call, error or log line: engine.CallEnv
// prints names alone, a refusal names the variable and never a value, and
// the reply and every error are redacted of the resolved references' values
// once more here, by Arbor's own label (secretLabel), beside the redaction
// the daemon makes of its output.

// envProbe is a value the open's check of a name uses: long enough that the
// daemon's refusal of a short value is not the one it reports.
const envProbe = "xxxxxxxx"

// remoteEnvCheck refuses, at the open, a coding.env the host's daemon would
// refuse at every command: a name it sets itself or may not take from a
// call (PATH, HOME, TMPDIR, *_PROXY, LD_*, GIT_*, BASH_*, ... the daemon's
// table, which the engine's own check applies), more variables than a call
// carries, and a literal of one to three bytes (a value shorter than the
// daemon redacts is refused, so that it never comes back in clear). It
// judges what it can know now; the value of a secret reference is judged at
// the command, which is refused with the variable's name. One detail per
// variable, in coding.env.<NAME>, and never a value.
func remoteEnvCheck(env map[string]string) []domain.Detail {
	if len(env) == 0 {
		return nil
	}
	var d []domain.Detail
	var zero engine.Engine // the check reads no engine state of its own: the rules are the package's
	for _, n := range slices.Sorted(maps.Keys(env)) {
		v := env[n]
		probe := v
		if domain.IsSecretRef(v) || v == "" {
			probe = envProbe
		}
		if err := zero.CheckCallEnv(engine.CallEnv{n: probe}); err != nil {
			d = append(d, domain.FieldDetail("coding.env."+n, "unsupported", envWhy(err)))
		}
	}
	if len(env) > engine.MaxCallEnvVars {
		d = append(d, domain.FieldDetail("coding.env", "too_many", "a command on a host carries at most 32 environment variables"))
	}
	return d
}

// envWhy is the engine's refusal of a name in its own words, with no value.
func envWhy(err error) string {
	if e := domain.As(err); e != nil {
		for _, d := range e.Details {
			if d.Message != "" {
				return e.Reason + " (" + d.Message + ")"
			}
		}
		return e.Reason
	}
	return "a host's daemon refuses it"
}

// callEnv is the environment of one shell command of w, resolved now: the
// values to send, and the values that are secrets (the references'), by
// name, for the redaction of what comes back. A reference that does not
// resolve refuses the command, naming the variable.
func (m *Module) callEnv(ctx context.Context, w Workspace) (env engine.CallEnv, secrets map[string]string, err error) {
	p := PolicyOf(w)
	if len(p.Env) == 0 {
		return nil, nil, nil
	}
	env, secrets = engine.CallEnv{}, map[string]string{}
	for _, n := range slices.Sorted(maps.Keys(p.Env)) {
		v := p.Env[n]
		if domain.IsSecretRef(v) {
			if m.d.Secrets == nil {
				return nil, nil, domain.New(engine.CodeEnvUnresolved, "the variable "+n+" is a reference to a secret and this node resolves none: the command was not run").WithRetryable(false)
			}
			got, rerr := m.d.Secrets(ctx, domain.SecretContext{App: w.App, Partition: w.Partition}, v)
			if rerr != nil {
				return nil, nil, domain.New(engine.CodeEnvUnresolved, "the secret for the variable "+n+" does not resolve ("+v+"): the command was not run").WithRetryable(false)
			}
			v = got
			if got != "" {
				secrets[n] = got
			}
		}
		env[n] = v
	}
	var zero engine.Engine
	if err := zero.CheckCallEnv(env); err != nil {
		// the names are judged at the open; a value is judged here: the engine's refusal
		// names the variable and says no value
		return nil, nil, err
	}
	return env, secrets, nil
}

// redactedWith is raw, a JSON document, with every string in it redacted of
// the secrets' values by Arbor's label, as a command's output is locally.
func redactedWith(raw json.RawMessage, secrets map[string]string) json.RawMessage {
	if len(raw) == 0 || len(secrets) == 0 {
		return raw
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	out, err := json.Marshal(redactWalk(v, secrets))
	if err != nil {
		return raw
	}
	return out
}

func redactWalk(v any, secrets map[string]string) any {
	switch x := v.(type) {
	case string:
		return engine.RedactAs(x, secrets, secretLabel)
	case []any:
		for i := range x {
			x[i] = redactWalk(x[i], secrets)
		}
	case map[string]any:
		for k := range x {
			x[k] = redactWalk(x[k], secrets)
		}
	}
	return v
}

// redactReply is r with the secrets' values taken out of everything it
// says: the result the agent reads, the fact and the facts (the state holds content hashes, not output).
func redactReply(r engine.Reply, secrets map[string]string) engine.Reply {
	if len(secrets) == 0 {
		return r
	}
	r.Result = redactedWith(r.Result, secrets)
	if r.Fact != nil {
		f := *r.Fact
		f.Body = redactedWith(f.Body, secrets)
		r.Fact = &f
	}
	for i := range r.Facts {
		r.Facts[i].Body = redactedWith(r.Facts[i].Body, secrets)
	}
	return r
}

// redactError is err with the secrets' values taken out of its reason and
// details.
func redactError(err error, secrets map[string]string) error {
	de := domain.As(err)
	if de == nil || len(secrets) == 0 {
		return err
	}
	sc := func(s string) string { return engine.RedactAs(s, secrets, secretLabel) }
	out := *de
	out.Reason = sc(de.Reason)
	out.Details = make([]domain.Detail, len(de.Details))
	for i, d := range de.Details {
		d.Message, d.Value = sc(d.Message), sc(d.Value)
		out.Details[i] = d
	}
	return &out
}
