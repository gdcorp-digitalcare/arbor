package domain

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// A model endpoint's header value may name the call it is sent for
// (docs/model.md §3.2 "Providers"): {app}, the calling app's name, and
// {partition}, the session's partition key ("" outside one), as the route
// table writes a path variable. They are substituted per call before the
// value's references resolve (an "${NAME}" beside them still resolves),
// so x-loa-app: {app} lets an endpoint that meters tenants attribute each
// call to its app. Both values are validated names (an app's, a partition
// key's, neither of which can hold "$", "{" or "}"), so a substitution can
// never write a reference. A "secret:<ref>" value takes none: the secret
// plane already resolves a reference in the call's own scope (the app's,
// the partition's), and a name built from the call could reach another
// app's secret.
const (
	HeaderPlaceholderApp       = "app"
	HeaderPlaceholderPartition = "partition"
)

// headerPlaceholderRE is a placeholder's shape: a lower-case word in
// braces. Braces around anything else ({"a":1}) are a literal.
var headerPlaceholderRE = regexp.MustCompile(`\{([a-z][a-z_]*)\}`)

// nestedReferenceRE is an environment reference whose name holds a
// placeholder ("${{partition}}", "${NA{app}ME}"): not a reference as
// written, and one if a substitution were scanned again.
var nestedReferenceRE = regexp.MustCompile(`\$\{[A-Za-z0-9_]*(\{[a-z][a-z_]*\}[A-Za-z0-9_]*)+\}`)

// badCredentialRef reports a "${credential:" that is not a whole, valid
// ${credential:<name>} reference: its name may hold no placeholder.
func badCredentialRef(value string) bool {
	return strings.Count(value, "${credential:") != len(credentialRef.FindAllString(value, -1))
}

// headerPlaceholders are value's placeholders' names, in order; one
// preceded by "$" is an environment reference's, not a placeholder.
func headerPlaceholders(value string) []string {
	var out []string
	for _, m := range headerPlaceholderRE.FindAllStringSubmatchIndex(value, -1) {
		if m[0] > 0 && value[m[0]-1] == '$' {
			continue
		}
		out = append(out, value[m[2]:m[3]])
	}
	return out
}

// HeaderPlaceholderDetails refuses what headers' values may not hold: an
// unknown placeholder, and any placeholder in a secret reference. Each
// detail names its key (<field>.headers.<name>, or headers.<name> when
// field is "").
func HeaderPlaceholderDetails(field string, headers map[string]string) []Detail {
	prefix := "headers."
	if field != "" {
		prefix = field + ".headers."
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var ds []Detail
	for _, k := range names {
		v := headers[k]
		if !strings.HasPrefix(v, SecretRefPrefix) && nestedReferenceRE.MatchString(v) {
			ds = append(ds, FieldDetail(prefix+k, "placeholder", "a reference's name may not contain a placeholder: no app or partition chooses what a reference names"))
			continue
		}
		if badCredentialRef(v) {
			ds = append(ds, FieldDetail(prefix+k, "placeholder", "a credential reference is ${credential:<name>}, the name a lower-case letter then up to 31 of a-z, 0-9, '_' or '-': it takes no placeholder"))
			continue
		}
		found := headerPlaceholders(v)
		if len(found) == 0 {
			continue
		}
		if strings.HasPrefix(v, SecretRefPrefix) {
			ds = append(ds, FieldDetail(prefix+k, "placeholder", "a secret: reference's name takes no placeholder: the secret is resolved in the call's own scope already"))
			continue
		}
		for _, name := range found {
			if name != HeaderPlaceholderApp && name != HeaderPlaceholderPartition {
				ds = append(ds, FieldDetail(prefix+k, "placeholder", fmt.Sprintf("unknown placeholder {%s}: a header value may name {app} or {partition}", name)))
			}
		}
	}
	return ds
}

// ResolveTemplate is a header value made for one call: its references
// resolved, its placeholders ({app}, {partition}) substituted, in that order.
//
// The value is cut once, as written, into literal text and references (the
// whole-value "secret:<ref>", and each "${NAME}", the resolver's own two
// forms: SplitReferences). Each reference is handed to resolve; the
// placeholders are substituted into the literal text alone; the pieces are
// joined. A substituted value, and a resolved one, is data from then on and
// is never scanned again, so nothing an app or a partition spells (both a
// caller's or an end user's to choose) is ever resolved, however it is
// shaped: "${" + {partition} + "}" is the text "${HOME}", not a read of
// HOME, and a secret whose text holds "{app}" keeps it. The call's context
// picks the scope a reference resolves in (resolve's own); it never picks the
// reference's name, and a name holding a placeholder is refused where the
// value is written (HeaderPlaceholderDetails). An app or a partition that
// is not a valid one is substituted as "".
func ResolveTemplate(value string, in SecretContext, resolve func(ref string) (string, error)) (string, error) {
	parts, err := ResolveTemplateParts(value, in, resolve)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String(), nil
}

// ResolveTemplateParts is ResolveTemplate's pieces: the literal text (its
// placeholders substituted) and each resolved reference as literal text, in
// order, and each "${credential:<name>}" left as a credential part: it is never
// handed to resolve (the environment's resolver), and its token is filled
// per request by the transport that sends the header
// (docs/2026-12-20-design-credential-sources.md). A caller that has no source joins
// the texts and sends the reference as written.
func ResolveTemplateParts(value string, in SecretContext, resolve func(ref string) (string, error)) ([]TemplatePart, error) {
	var out []TemplatePart
	for _, p := range SplitReferences(value) {
		switch {
		case p.Credential != "":
			out = append(out, p)
		case !p.Ref:
			out = append(out, TemplatePart{Text: substitutePlaceholders(p.Text, in)})
		default:
			v, err := resolve(p.Text)
			if err != nil {
				return nil, err
			}
			out = append(out, TemplatePart{Text: v})
		}
	}
	return out, nil
}

func substitutePlaceholders(value string, in SecretContext) string {
	app, partition := in.App, in.Partition
	if k := AppScope(app); !k.Valid() || k.Kind() != ScopeApp {
		app = ""
	}
	if !ValidPartition(partition) {
		partition = ""
	}
	var b strings.Builder
	last := 0
	for _, m := range headerPlaceholderRE.FindAllStringSubmatchIndex(value, -1) {
		if m[0] > 0 && value[m[0]-1] == '$' {
			continue // an environment reference's braces
		}
		var with string
		switch value[m[2]:m[3]] {
		case HeaderPlaceholderApp:
			with = app
		case HeaderPlaceholderPartition:
			with = partition
		default:
			continue
		}
		b.WriteString(value[last:m[0]])
		b.WriteString(with)
		last = m[1]
	}
	b.WriteString(value[last:])
	return b.String()
}
