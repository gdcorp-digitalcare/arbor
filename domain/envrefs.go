package domain

import (
	"regexp"
	"strings"
)

// The node's environment is the node's: an app's reference ("${NAME}", or
// "secret:NAME" that no plane record answers) reads a process variable only
// when the operator listed it (--env-refs), and never one the node keeps for
// itself (NodeEnvNames). This file is the one decision, for both forms; the
// read itself, with the process's lookup handed in, is the secrets package's
// (secrets.Env).

// NodeEnvNames are the process variables no app reference can read, whatever
// the operator listed: the node's own settings (ARBOR_*: its token secret,
// its database URLs), the variable --master-key-ref names (masterKeyVar,
// from MasterKeyEnvVar; empty for none) and the cloud credential families
// (AWS_*, GOOGLE_*, GCP_*, AZURE_*). An entry that ends in "*" is a prefix;
// any other is a name. A function, so no caller changes the set.
func NodeEnvNames(masterKeyVar string) []string {
	out := []string{"ARBOR_*", "AWS_*", "GOOGLE_*", "GCP_*", "AZURE_*"}
	if masterKeyVar != "" {
		out = append(out, masterKeyVar)
	}
	return out
}

// MasterKeyEnvVar is the process variable a --master-key-ref value reads:
// the name of its "${NAME}" reference, or of its bare "secret:NAME" (which
// falls through to the environment when the plane holds none). Empty for a
// reference that names none ("secret:env/root", a literal, nothing).
func MasterKeyEnvVar(ref string) string {
	ref = strings.TrimSpace(ref)
	if m := envRef.FindStringSubmatch(ref); m != nil {
		return m[1]
	}
	if body, ok := strings.CutPrefix(ref, SecretRefPrefix); ok {
		body = strings.TrimSpace(body)
		// the pinned spelling, secret:env/X, reads the same variable
		if len(body) > 4 && strings.EqualFold(body[:4], "env/") {
			body = body[4:]
		}
		if validEnvName(body) {
			return body
		}
	}
	return ""
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidEnvName reports whether s is a process variable's name.
func ValidEnvName(s string) bool { return validEnvName(s) }

func validEnvName(s string) bool { return envNameRE.MatchString(s) }

// EnvRefPolicy says which process variables an app's reference may read:
// the operator's list (exact names and "PREFIX_*" patterns), less what the
// node keeps for itself. The zero value allows none.
type EnvRefPolicy struct {
	allow     []string
	masterVar string
	masterRef string // --master-key-ref as given: the root key's reference (NamesRootKey)
}

// NewEnvRefPolicy reads the --env-refs list (comma-separated names and
// patterns) beside the node's --master-key-ref. A malformed entry, and an
// entry that names or would cover a reserved variable (NodeEnvNames), is
// refused (req.invalid), never ignored.
func NewEnvRefPolicy(list, masterKeyRef string) (EnvRefPolicy, error) {
	// with no --master-key-ref the node reads the convention, which is then
	// the root key no app reference may name
	root := masterKeyRef
	if strings.TrimSpace(root) == "" {
		root = RootKeyConvention
	}
	p := EnvRefPolicy{masterVar: MasterKeyEnvVar(root), masterRef: root}
	var details []Detail
	for _, e := range strings.Split(list, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		stem, _ := strings.CutSuffix(e, "*")
		if (stem != "" && !validEnvName(stem)) || strings.Contains(stem, "*") || (stem == "" && e != "*") {
			details = append(details, FieldDetail("env_refs", "format", "\""+e+"\" is not a variable name or a PREFIX_* pattern"))
			continue
		}
		if r, bad := p.overlap(e); bad {
			details = append(details, FieldDetail("env_refs", "reserved", "\""+e+"\" names or covers "+r+", which the node reserves: no reference reads it"))
			continue
		}
		p.allow = append(p.allow, e)
	}
	if len(details) > 0 {
		return EnvRefPolicy{}, Invalid("--env-refs lists a name that is malformed or reserved", details...)
	}
	return p, nil
}

func splitPattern(e string) (stem string, prefix bool) {
	if s, ok := strings.CutSuffix(e, "*"); ok {
		return strings.ToUpper(s), true
	}
	return strings.ToUpper(e), false
}

// overlap reports a reserved entry the list entry e names or covers.
func (p EnvRefPolicy) overlap(e string) (string, bool) {
	a, aPre := splitPattern(e)
	for _, r := range NodeEnvNames(p.masterVar) {
		b, bPre := splitPattern(r)
		switch {
		case aPre && bPre:
			if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
				return r, true
			}
		case aPre:
			if strings.HasPrefix(b, a) {
				return r, true
			}
		case bPre:
			if strings.HasPrefix(a, b) {
				return r, true
			}
		default:
			if a == b {
				return r, true
			}
		}
	}
	return "", false
}

// Reserved reports whether name is one the node keeps for itself, the
// match ignoring case and surrounding white space.
func (p EnvRefPolicy) Reserved(name string) bool {
	// a padded name ("ARBOR_SECRET ") is what a resolver that trims would read
	name = strings.TrimSpace(name)
	if !validEnvName(name) {
		return false
	}
	if p.NamesRootKey(name) {
		return true // the root key's own variable, however --master-key-ref spells it
	}
	_, bad := p.overlap(name)
	return bad
}

// Allows reports whether an app's reference may read the process variable
// name: listed, and not reserved.
func (p EnvRefPolicy) Allows(name string) bool {
	if p.Reserved(name) || name != strings.TrimSpace(name) {
		return false
	}
	for _, e := range p.allow {
		if s, ok := strings.CutSuffix(e, "*"); ok {
			if strings.HasPrefix(name, s) {
				return true
			}
		} else if name == e {
			return true
		}
	}
	return false
}

// RootKeyFlag is the flag whose reference no app reference may name.
const RootKeyFlag = "--master-key-ref"

// NamesRootKey reports whether ref, a reference as an app writes it (a bare
// body, "secret:<body>", "${NAME}", or text carrying "${NAME}"), names the
// reference --master-key-ref gave (masterKeyRef), in any spelling: with or
// without "secret:" or "${}", a scope pin ("env/<name>"), surrounding white
// space, repeated slashes or a leading or trailing slash, and in any letter case (a
// conservative match: an environment's names are case-sensitive, but a
// variant that differs only in case is refused too). An empty masterKeyRef
// names nothing. The root key decrypts the whole secret plane: it is read
// by the node alone (secrets.ResolveRootRef) and no app reference reads it,
// whichever resolver the node was given. It is identity, not a model of how a
// resolver aliases names: a resolver that reaches the same secret under
// another name (a version suffix, a parent path) must not be given the root
// key (WithSecretResolver's doc).
func NamesRootKey(ref, masterKeyRef string) bool {
	root := rootKeyForm(masterKeyRef)
	if root == "" {
		return false
	}
	if rootKeyForm(ref) == root {
		return true
	}
	for _, m := range envRef.FindAllStringSubmatch(ref, -1) {
		if rootKeyForm(m[1]) == root {
			return true
		}
	}
	return false
}

// rootKeyForm is a reference's identity for the comparison: the body, with
// its wrapper, white space and pin taken off, repeated slashes collapsed and
// a leading and a trailing slash dropped (the fixed normalisation), lower case.
func rootKeyForm(ref string) string {
	ref = strings.TrimSpace(ref)
	if m := envRef.FindStringSubmatch(ref); m != nil && m[0] == ref {
		ref = m[1]
	}
	for {
		next := strings.TrimSpace(strings.TrimPrefix(ref, SecretRefPrefix))
		if next == ref {
			break
		}
		ref = next
	}
	ref = strings.ToLower(ref)
	if ref == "" {
		return ""
	}
	for strings.Contains(ref, "//") {
		ref = strings.ReplaceAll(ref, "//", "/")
	}
	ref = strings.TrimSuffix(strings.TrimPrefix(ref, "/"), "/")
	if first, rest, ok := strings.Cut(ref, "/"); ok && rest != "" {
		for _, k := range SecretRefPins() {
			if first == string(k) {
				return rest
			}
		}
	}
	return ref
}

// RootKeyConvention is the root key's reference when --master-key-ref names
// none: the node reads it (secrets.ResolveRootRef) and no app reference names it.
const RootKeyConvention = SecretRefPrefix + "env/root"

// UnsafeSecretRefBody reports whether a secret reference's body holds a
// control character (NUL, a newline, DEL and their like), which no
// reference's name holds and which would make the identity comparison of
// NamesRootKey unsound (a resolver that drops or stops at one reads a name
// the node did not compare). Any other character is the embedder's to give a
// meaning to. The chain refuses such a body before any resolver is asked.
func UnsafeSecretRefBody(body string) bool {
	for _, r := range body {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// UnsafeSecretRefRefusal is the detail of such a reference, at its field.
func UnsafeSecretRefRefusal(field string) Detail {
	return FieldDetail(field, "format", "a secret reference holds a control character")
}

// RootKeyRefusal is the detail of a reference to the root key, at the field
// it was written. It names the flag, never the reference's value.
func RootKeyRefusal(field string) Detail {
	return FieldDetail(field, "root_key", "a reference to the node's root key ("+RootKeyFlag+") is refused: it decrypts the secret plane and only the node reads it")
}

// NamesRootKey is NamesRootKey against this policy's --master-key-ref.
func (p EnvRefPolicy) NamesRootKey(ref string) bool { return NamesRootKey(ref, p.masterRef) }

// EnvRefFlag is the flag whose list an unlisted name is refused for.
const EnvRefFlag = "--env-refs"

// EnvRefRefusal is the detail of a reference to a variable the node does
// not let an app read, at the field it was written (or "env_refs" at use).
// It names the variable and the flag, never a value, and says nothing of
// whether the node has the variable.
func EnvRefRefusal(field, name string) Detail {
	return FieldDetail(field, "env_ref", "a reference to the process variable "+name+" is refused: the node reads only the variables its operator lists with "+EnvRefFlag+" (env ARBOR_ENV_REFS), or the value goes in the secret plane (arbor admin secret set env/<name>); the node's own variables are never readable")
}

// EnvRefDetails is the details of every "${NAME}" in value that the policy
// refuses; none for a value that passes. A "secret:<ref>" value passes: it
// may name a plane record, and a name no record holds is refused at use.
func EnvRefDetails(p EnvRefPolicy, path, value string) []Detail {
	var out []Detail
	for _, part := range SplitReferences(value) {
		if !part.Ref {
			continue
		}
		if p.NamesRootKey(part.Text) {
			out = append(out, RootKeyRefusal(path))
			continue
		}
		if body, ok := strings.CutPrefix(part.Text, SecretRefPrefix); ok {
			if UnsafeSecretRefBody(strings.TrimSpace(body)) {
				out = append(out, UnsafeSecretRefRefusal(path))
			}
			continue
		}
		name := part.Text[2 : len(part.Text)-1]
		if !p.Allows(name) {
			out = append(out, EnvRefRefusal(path, name))
		}
	}
	return out
}
