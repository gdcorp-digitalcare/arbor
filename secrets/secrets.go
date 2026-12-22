// Package secrets is the secret plane (docs/configuration-model.md §7):
// the store of secret records by scope (Store, with its memory, SQLite and
// Postgres implementations and the contract suite in secrets/storetest),
// the plane's operations over it (Plane), the node's resolver chain
// (Chain), the envelope cipher of the key hierarchy (Envelope), and the
// resolution of the settings values that name a credential rather than
// hold it (domain.IsSecretRef: "secret:<ref>", "${NAME}"), the last link
// of which is the node's own environment (Env, bounded by the operator's
// list): the one read of the process environment, kept out of domain (docs/2026-10-04-design-catalog.md 5d). It
// imports domain only.
package secrets

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Env is the node's environment as the last link of the chain: it resolves
// "secret:<ref>" as the process variable named ref, and a "${NAME}" the same
// way, only for a name Policy allows (docs/configuration-model.md §7: the
// operator's --env-refs less what the node keeps for itself). Lookup is the
// process's (os.LookupEnv, handed in by the root, as the clock is); the zero
// Env has none and so reads nothing. A refused name is refused before
// Lookup is called, and the answer is the same whether the process has the
// variable or not.
type Env struct {
	Policy domain.EnvRefPolicy
	Lookup func(name string) (string, bool)
}

var (
	_ domain.SecretResolver = Env{}
	_ EnvReader             = Env{}
)

// EnvReader is a resolver that also reads the variables a "${NAME}"
// reference names, under the node's list (Env, Chain). A resolver that is
// none cannot be asked for one: such a reference is refused.
type EnvReader interface {
	// ReadEnvRef is the variable's value: ok false when the process lacks
	// it, an error (req.invalid) when the policy refuses the name.
	ReadEnvRef(name string) (value string, ok bool, err error)
}

// ReadEnvRef implements EnvReader.
func (e Env) ReadEnvRef(name string) (string, bool, error) {
	if e.Lookup == nil || !e.Policy.Allows(name) {
		return "", false, envRefRefused(name)
	}
	v, ok := e.Lookup(name)
	return v, ok, nil
}

func envRefRefused(name string) error {
	return domain.Invalid("a reference names a process variable the node does not let an app read (the operator lists them with "+domain.EnvRefFlag+")", domain.EnvRefRefusal("env_refs", name))
}

// rootKeyRefused is the refusal of a reference to the root key: req.invalid,
// before the plane, the fallback or the environment is asked.
func rootKeyRefused() error {
	return domain.Invalid("a reference names the node's root key, which no reference reads", domain.RootKeyRefusal("secret"))
}

// Resolve implements domain.SecretResolver.
func (e Env) Resolve(_ context.Context, ref string) (string, error) {
	v, ok, err := e.ReadEnvRef(ref)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.NotFound("secret", ref)
	}
	return v, nil
}

// ResolveRootRef resolves the reference of a value the node itself reads
// before any app's setting exists (--master-key-ref): "secret:<ref>"
// through resolver (the composer's; nil reads lookup), "${NAME}" from
// lookup, anything else as written. It is a door of the node's own: no
// settings value reaches it, and the list (--env-refs) does not bound it.
func ResolveRootRef(ctx context.Context, resolver domain.SecretResolver, lookup func(string) (string, bool), value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if ref, ok := strings.CutPrefix(value, domain.SecretRefPrefix); ok {
		if resolver != nil {
			return resolver.Resolve(ctx, ref)
		}
		if v, ok := lookup(ref); ok {
			return v, nil
		}
		return "", domain.NotFound("secret", ref)
	}
	if !domain.IsSecretRef(value) {
		return value, nil
	}
	out, missing := domain.ExpandEnvRefs(value, lookup)
	if len(missing) > 0 {
		return "", domain.Unavailable("settings name an environment variable the node does not have: "+strings.Join(missing, ", "), nil)
	}
	return out, nil
}

// ResolveRef resolves one settings value at use: a "secret:<ref>" value
// through resolver (Env when nil) in the call's context in (the node's
// Chain walks it most specific first; a resolver that is no
// domain.SecretChain ignores it), a value carrying "${NAME}" by expanding
// every reference against the node's environment, and anything else (a
// literal, or empty) unchanged. Called where a model config's api_key,
// header, or base_url value is about to reach a provider client, never
// earlier: the config a session pins keeps the reference, not the value
// (docs/tasks.md §8a).
func ResolveRef(ctx context.Context, resolver domain.SecretResolver, in domain.SecretContext, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if ref, ok := strings.CutPrefix(value, domain.SecretRefPrefix); ok {
		// the one door every value reaches a provider, an endpoint, a
		// webhook or a workspace through: a name the node keeps for itself
		// is refused whatever resolver the node was given
		if err := domain.CheckSecretRefBody(ref); err != nil {
			return "", err
		}
		if resolver == nil {
			resolver = Env{} // reads nothing: a node's resolver is a Chain
		}
		if chain, ok := resolver.(domain.SecretChain); ok {
			return chain.ResolveIn(ctx, in, ref)
		}
		return resolver.Resolve(ctx, ref)
	}
	if !domain.IsSecretRef(value) {
		return value, nil
	}
	reader, _ := resolver.(EnvReader)
	var refused error
	out, missing := domain.ExpandEnvRefs(value, func(name string) (string, bool) {
		if reader == nil {
			refused = cmpErr(refused, envRefRefused(name))
			return "", false
		}
		v, ok, err := reader.ReadEnvRef(name)
		if err != nil {
			refused = cmpErr(refused, err)
			return "", false
		}
		return v, ok
	})
	if refused != nil {
		return "", refused
	}
	if len(missing) > 0 {
		return "", domain.Unavailable("settings name an environment variable the node does not have: "+strings.Join(missing, ", "), nil)
	}
	return out, nil
}

// cmpErr keeps the first refusal.
func cmpErr(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

// ResolveTemplate resolves one header value for a call: its references
// through ResolveRef (in the call's context), its {app} and {partition}
// placeholders substituted into the literal text alone, afterwards and
// never scanned again (domain.ResolveTemplate). A consumer that substitutes
// placeholders calls this and never expands before ResolveRef.
func ResolveTemplate(ctx context.Context, resolver domain.SecretResolver, in domain.SecretContext, value string) (string, error) {
	return domain.ResolveTemplate(value, in, func(ref string) (string, error) {
		return ResolveRef(ctx, resolver, in, ref)
	})
}

// ResolveTemplateParts is ResolveTemplate's pieces (domain.ResolveTemplateParts):
// the references resolved and the placeholders substituted, a
// "${credential:<name>}" left as a credential part for the request path and
// never handed to the resolver.
func ResolveTemplateParts(ctx context.Context, resolver domain.SecretResolver, in domain.SecretContext, value string) ([]domain.TemplatePart, error) {
	return domain.ResolveTemplateParts(value, in, func(ref string) (string, error) {
		return ResolveRef(ctx, resolver, in, ref)
	})
}
