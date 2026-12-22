package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// A model config's api_key and header values are settings-only credentials
// (docs/model.md §6). Rather than hold the secret itself, a value may name
// one by reference, resolved only when the config is used to build a
// provider client, never at storage: GET /v1/admin/apps/{app}/settings can
// then show it verbatim (it is not a secret) while a reader never sees a
// literal (docs/tasks.md §8a "Settings secrets by reference"). base_url
// takes the same "${VAR}" form (a gateway account id or route segment that
// lives in .env rather than the settings file, e.g. the Cloudflare AI
// Gateway's <account>/<gateway> path), resolved the same way; it is never a
// secret itself, so it is always shown verbatim, never redacted.

// SecretRefPrefix marks a "secret:<ref>" reference, resolved through a
// SecretResolver at use.
const SecretRefPrefix = "secret:"

// envRef matches ${NAME}: an environment variable reference. A settings
// value may carry one or more (ReadSettingsFile no longer expands them at
// load; secrets.ResolveRef does, at use, against the node's own environment).
var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// credentialRef matches ${credential:<name>}: a credential source's token,
// filled per request (docs/2026-12-20-design-credential-sources.md). Its name is
// a credential name (ValidCredentialName), and never an environment reference.
var credentialRef = regexp.MustCompile(`\$\{credential:([a-z][a-z0-9_-]{0,31})\}`)

// ExpandEnvRefs replaces every ${NAME} in text with lookup(NAME); a name
// that lookup does not know is reported in missing, in the order found,
// each at most once. Shared by the node's settings-file loading and
// secrets.ResolveRef's "${NAME}" form, so both read the same reference.
func ExpandEnvRefs(text string, lookup func(string) (string, bool)) (out string, missing []string) {
	seen := map[string]bool{}
	out = envRef.ReplaceAllStringFunc(text, func(ref string) string {
		name := ref[2 : len(ref)-1]
		v, ok := lookup(name)
		if !ok {
			if !seen[name] {
				seen[name] = true
				missing = append(missing, name)
			}
			return ref
		}
		return v
	})
	return out, missing
}

// IsSecretRef reports whether a model config's api_key/header value names a
// reference rather than holding the secret itself: "secret:<ref>" or
// something carrying a "${NAME}" environment reference. A reference is not
// a secret: GetAppSettings shows it verbatim, where a literal is redacted.
func IsSecretRef(v string) bool {
	return strings.HasPrefix(v, SecretRefPrefix) || envRef.MatchString(v)
}

// SecretResolver resolves a "secret:<ref>" settings value at use (a model
// config's api_key or a header value); another store (Vault, SSM,
// a secret manager, a test's fake) comes with WithSecretResolver. secrets.Env is the
// env-backed default. Reading the node's environment is not the model's:
// the lookup itself lives in package secrets (secrets.ResolveRef).
type SecretResolver interface {
	Resolve(ctx context.Context, ref string) (string, error)
}

// SecretContext is the call a reference resolves for
// (docs/configuration-model.md §7, "The resolution chain"): the app and
// partition from the session's row, the subject from the actor's
// principal. A reference resolves most specific first: participant (App,
// Subject), partition (App, Partition), app, environment. The zero value
// is the environment alone: a caller with no context.
type SecretContext struct {
	App       string
	Partition string
	Subject   string
}

// Scopes is the chain the context walks, most specific first: the
// participant's and the partition's when the context names them, the
// app's, the environment's.
func (c SecretContext) Scopes() []ScopeKey {
	var out []ScopeKey
	if c.App != "" && AppScope(c.App).Valid() {
		if c.Subject != "" {
			if k := ParticipantScope(c.App, c.Subject); k.Valid() {
				out = append(out, k)
			}
		}
		if c.Partition != "" {
			if k := PartitionScope(c.App, c.Partition); k.Valid() {
				out = append(out, k)
			}
		}
		out = append(out, AppScope(c.App))
	}
	return append(out, EnvScope())
}

// Pin is the one scope a pinned reference's kind names in this context
// (secret:env/<name>, secret:app/<name>, secret:partition/<name>,
// secret:participant/<name>); ok is false when the context does not name
// that scope (a participant's pin with no subject).
func (c SecretContext) Pin(kind ScopeKind) (ScopeKey, bool) {
	switch kind {
	case ScopeEnv:
		return EnvScope(), true
	case ScopeApp:
		k := AppScope(c.App)
		return k, c.App != "" && k.Valid()
	case ScopePartition:
		k := PartitionScope(c.App, c.Partition)
		return k, c.App != "" && c.Partition != "" && k.Valid()
	case ScopeParticipant:
		k := ParticipantScope(c.App, c.Subject)
		return k, c.App != "" && c.Subject != "" && k.Valid()
	}
	return "", false
}

// SecretChain is the node's resolver (secrets.Chain): a SecretResolver
// that also resolves in a call's context. Resolve is ResolveIn with the
// zero context, the environment's scope alone.
type SecretChain interface {
	SecretResolver
	ResolveIn(ctx context.Context, in SecretContext, ref string) (string, error)
}

// CodeSecretNotFound is a reference no scope of the chain holds and the
// node's environment does not know.
const CodeSecretNotFound = "not_found.secret"

// SecretNamePattern is a secret record's name: an environment variable's
// shape and a little more, so a record may shadow the variable a
// reference named before the plane had it.
const SecretNamePattern = `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`

var secretNameRE = regexp.MustCompile(SecretNamePattern)

// ValidSecretName reports whether name is a secret record's name.
func ValidSecretName(name string) bool { return secretNameRE.MatchString(name) }

// NodeSecretNames are the names the node keeps secrets under for itself in
// the plane (the fleet's private keys, fleet-key.<kid> and fleet-key.active;
// the coding host's key, coding-host-key). An entry that ends in "." is a
// prefix, a name starting with it is reserved; any other entry is a name,
// and it and the names under it ("coding-host-key.v2") are reserved. They
// are a record kind of their own, never a secret a reference reads: no
// reference names one and no secret is written under one, at any scope.
// A function, so no caller changes the set; a new reserved name is added
// here and nowhere else.
func NodeSecretNames() []string { return []string{"fleet-key.", "coding-host-key"} }

// NodeOwnedSecretName reports whether name is one the node keeps for
// itself (NodeSecretNames): a reference to it is refused, and no secret
// is written under it. The match ignores case: "Fleet-Key.x" is as much
// the node's as "fleet-key.x".
func NodeOwnedSecretName(name string) bool {
	for _, n := range NodeSecretNames() {
		if strings.HasSuffix(n, ".") {
			if len(name) >= len(n) && strings.EqualFold(name[:len(n)], n) {
				return true
			}
			continue
		}
		if strings.EqualFold(name, n) || (len(name) > len(n) && name[len(n)] == '.' && strings.EqualFold(name[:len(n)], n)) {
			return true
		}
	}
	return false
}

// nodeSecretDetail is the detail of a refusal on a node-owned name.
func nodeSecretDetail(field string) Detail {
	return FieldDetail(field, "node_owned", "the names "+strings.Join(NodeSecretNames(), ", ")+" are the node's own and no reference reads them")
}

// SecretRefPins are the scope kinds a reference may pin ("env/<name>"),
// the grammar ParseSecretRecordRef reads.
func SecretRefPins() []ScopeKind {
	return []ScopeKind{ScopeEnv, ScopeApp, ScopePartition, ScopeParticipant}
}

// ParseSecretRecordRef reads a reference's body (what follows "secret:")
// as the plane names a record: a bare name walks the chain; "<kind>/<name>"
// pins one scope of the context (env, app, partition, participant). It
// answers one of three things: a record (ok), a body that names no record
// (ok false, err nil: a path an external manager reads, "kv/data/x", which
// only the node's fallback resolves), or a name the node keeps for itself
// (NodeOwnedSecretName; ok false and err req.invalid), which is never
// "not a record": a caller that reads "not ok" as "hand it to the fallback"
// is told the refusal first.
func ParseSecretRecordRef(ref string) (pin ScopeKind, name string, ok bool, err error) {
	if err := CheckSecretRefBody(ref); err != nil {
		return "", "", false, err
	}
	pin, name, ok = parseSecretRecordRef(ref)
	return pin, name, ok, nil
}

func parseSecretRecordRef(ref string) (pin ScopeKind, name string, ok bool) {
	if ValidSecretName(ref) {
		return "", ref, true
	}
	kind, rest, found := strings.Cut(ref, "/")
	if !found || !ValidSecretName(rest) {
		return "", "", false
	}
	for _, k := range SecretRefPins() {
		if ScopeKind(kind) == k {
			return k, rest, true
		}
	}
	return "", "", false
}

// CheckSecretRefBody refuses a reference's body (what follows "secret:")
// that names a secret the node keeps for itself, with or without a scope
// pin: req.invalid, never not-found and never a pass to the fallback.
func CheckSecretRefBody(ref string) error {
	// the grammar's name, and the last path segment of any body, so a pin
	// the grammar does not know (a case variant) is refused too and never
	// falls through to the node's environment
	last := ref[strings.LastIndex(ref, "/")+1:]
	_, name, ok := parseSecretRecordRef(ref)
	if (ok && NodeOwnedSecretName(name)) || (ValidSecretName(last) && NodeOwnedSecretName(last)) {
		return Invalid("a reference names a secret the node keeps for itself",
			nodeSecretDetail("secret"))
	}
	return nil
}

// CheckNoNodeSecretRef is the one check every writer of a configuration
// value runs: a value that is a "secret:" reference to a secret the node
// keeps for itself is refused (req.invalid, a detail whose field is
// path, the key where it was written). Any other value passes.
func CheckNoNodeSecretRef(path, value string) error {
	body, ok := strings.CutPrefix(value, SecretRefPrefix)
	if !ok || CheckSecretRefBody(body) == nil {
		return nil
	}
	return Invalid("a reference names a secret the node keeps for itself",
		nodeSecretDetail(path))
}

// SecretRecord is a secret record as every read answers it: its scope,
// name and versions, never its value.
type SecretRecord struct {
	Scope     ScopeKey   `json:"scope"`
	Name      string     `json:"name"`
	Version   int        `json:"version"`
	CreatedAt time.Time  `json:"created_at"`
	CreatedBy string     `json:"created_by,omitempty"`
	RotatedAt *time.Time `json:"rotated_at,omitempty"`
	RotatedBy string     `json:"rotated_by,omitempty"`
	// PreviousVersion and PreviousUntil are a rotation's: the value it
	// replaced stays readable until then.
	PreviousVersion int        `json:"previous_version,omitempty"`
	PreviousUntil   *time.Time `json:"previous_until,omitempty"`
}

// NodeSecretRefDetails is CheckNoNodeSecretRef as the details a shape check
// collects: none for a value that passes.
func NodeSecretRefDetails(path, value string) []Detail {
	if err := CheckNoNodeSecretRef(path, value); err != nil {
		return As(err).Details
	}
	return nil
}

// settingsNodeSecretDetails walks every string of a configuration, the
// components' sections and the actors' overrides included, and refuses each
// that is a reference to a secret the node keeps for itself: whatever field
// carries it (a header, a credential, an api_key, an env value), the write
// is refused at the key it names, the dotted path to the value.
func settingsNodeSecretDetails(s AppSettings) []Detail {
	var out []Detail
	walkSettingsStrings(s, func(path, value string) {
		out = append(out, NodeSecretRefDetails(path, value)...)
	})
	return out
}

// walkSettingsStrings calls f with the dotted path and the value of every
// string of a configuration.
func walkSettingsStrings(s AppSettings, f func(path, value string)) {
	raw, err := json.Marshal(s)
	if err != nil {
		return
	}
	var tree any
	if json.Unmarshal(raw, &tree) != nil {
		return
	}
	walkJSONStrings("", tree, f)
}

// walkJSONStrings calls f with the dotted path (under prefix) and the value
// of every string of a decoded JSON tree.
func walkJSONStrings(prefix string, tree any, f func(path, value string)) {
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case string:
			f(path, x)
		case map[string]any:
			for _, k := range sortedKeys(x) {
				p := k
				if path != "" {
					p = path + "." + k
				}
				walk(p, x[k])
			}
		case []any:
			for i, e := range x {
				walk(fmt.Sprintf("%s[%d]", path, i), e)
			}
		}
	}
	walk(prefix, tree)
}

// TemplatePart is a piece of a value as the resolver reads it: a reference
// (Ref: the whole-value "secret:<ref>", or one "${NAME}") or the literal
// text between.
type TemplatePart struct {
	Ref  bool
	Text string
	// Credential is the name of a credential source when the part is a
	// "${credential:<name>}" reference: not a Ref, since it is never sent to
	// the secret resolver (the environment's) but left for the request path,
	// which asks the source (docs/2026-12-20-design-credential-sources.md).
	// Text is the reference as written.
	Credential string
}

// SplitReferences cuts value into its literal text and its references by the
// resolver's own grammar (secrets.ResolveRef): a value that starts with
// "secret:" is one reference, whole; otherwise each "${NAME}" (envRef, the
// matcher ExpandEnvRefs uses) is one, and each "${credential:<name>}"
// (credentialRef) is a credential part, never a Ref. Joining the texts gives
// value back.
func SplitReferences(value string) []TemplatePart {
	if value == "" {
		return nil
	}
	if strings.HasPrefix(value, SecretRefPrefix) {
		return []TemplatePart{{Ref: true, Text: value}}
	}
	type hit struct {
		at         [2]int
		credential string
	}
	var hits []hit
	for _, m := range envRef.FindAllStringIndex(value, -1) {
		hits = append(hits, hit{at: [2]int{m[0], m[1]}})
	}
	for _, m := range credentialRef.FindAllStringSubmatchIndex(value, -1) {
		hits = append(hits, hit{at: [2]int{m[0], m[1]}, credential: value[m[2]:m[3]]})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].at[0] < hits[j].at[0] })
	var out []TemplatePart
	last := 0
	for _, h := range hits {
		if h.at[0] > last {
			out = append(out, TemplatePart{Text: value[last:h.at[0]]})
		}
		out = append(out, TemplatePart{Ref: h.credential == "", Text: value[h.at[0]:h.at[1]], Credential: h.credential})
		last = h.at[1]
	}
	if last < len(value) {
		out = append(out, TemplatePart{Text: value[last:]})
	}
	return out
}
