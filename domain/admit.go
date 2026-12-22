package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// attrKey is the format of an identity attribute key (the directory's
// invite attributes, an outside issuer's mapped claims, which roles admit
// by).
var attrKey = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// ValidAttributeKey reports whether k is a well-formed identity attribute
// key, ^[a-z][a-z0-9_.-]{0,63}$: the directory's invite attributes, an
// admit's and an outside issuer's attributes (auth/oidc) all hold it.
func ValidAttributeKey(k string) bool { return attrKey.MatchString(k) }

// MaxDisplayName is the most characters (runes) a display name may have
// (Identity.Name; the directory's MaxIdentityName).
const MaxDisplayName = 64

// ValidDisplayName reports whether name is a display name a caller may
// carry: at most MaxDisplayName characters and no control characters. The
// directory refuses a name that fails (ValidateIdentityName); an outside
// issuer's name that fails is dropped.
func ValidDisplayName(name string) bool {
	return utf8.RuneCountInString(name) <= MaxDisplayName && !strings.ContainsFunc(name, unicode.IsControl)
}

// Admit is one entry of a role's admission list (the configuration's role
// map, AppSettings.Roles; model.md §4 "Audiences are the authenticator's
// vocabulary; roles are the app's"): an audience, the attributes the
// authenticator exposed about the caller (Identity.Attributes) with the
// value each must carry, or both. An entry matches when its audience (if
// any) matches and every attribute matches; a role's list matches when any
// entry does (OR across the list, AND within one). On the wire an entry of
// an audience alone is a bare string, any other an object:
//
//	roles: { dm: [{attrs: {groups: rpg-dm}}], player: [anonymous, {audience: player, attrs: {tier: gold}}] }
//
// At least one of Audience and Attrs is set (admitDetails). The mapping is
// data, not an expression: nothing to parse but the list.
type Admit struct {
	Audience Audience
	Attrs    map[string]string
}

// MaxAdmitValue is the longest attribute value an admit may name, in bytes
// (the directory's MaxAttributeValue).
const MaxAdmitValue = 256

// AdmitAudience is an Admit of one audience.
func AdmitAudience(a Audience) Admit { return Admit{Audience: a} }

// AdmitAttr is an Admit of one attribute value, of any audience.
func AdmitAttr(attr, value string) Admit { return Admit{Attrs: map[string]string{attr: value}} }

// IsAttr reports whether the entry asks any attribute (an object entry).
func (a Admit) IsAttr() bool { return len(a.Attrs) > 0 }

// String is the entry as an operator reads it: the audience, then each
// attribute as attr=value, joined by " & ".
func (a Admit) String() string {
	var parts []string
	if a.Audience != "" {
		parts = append(parts, string(a.Audience))
	}
	for _, k := range sortedKeys(a.Attrs) {
		parts = append(parts, k+"="+a.Attrs[k])
	}
	return strings.Join(parts, " & ")
}

// Equal reports whether two entries are the same rule.
func (a Admit) Equal(b Admit) bool { return a.Audience == b.Audience && maps.Equal(a.Attrs, b.Attrs) }

// Matches reports whether the entry admits the identity: its audience, when
// it names one, is the identity's (the reserved anonymous matching a caller
// with no credentials, the reserved authenticated any caller who is not
// anonymous), and every attribute it names the identity carries, the
// value among the attribute's values, compared whole. An entry naming
// neither matches nobody.
func (a Admit) Matches(id Identity) bool {
	if a.Audience == "" && len(a.Attrs) == 0 {
		return false
	}
	switch a.Audience {
	case "":
	case AudienceAnonymous:
		if !id.IsAnonymous() {
			return false
		}
	case AudienceAuthenticated:
		if id.IsAnonymous() {
			return false
		}
	default:
		if id.Audience != a.Audience {
			return false
		}
	}
	for k, v := range a.Attrs {
		if !slices.Contains(id.Attributes[k], v) {
			return false
		}
	}
	return true
}

// AttributeValues splits a managed identity's stored attribute value into
// its values: the directory keeps one string a key, several values separated
// by spaces or commas ("rpg-dm, players"); empty members are dropped. The
// directory's conversion to an Identity is its one caller.
func AttributeValues(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}

// AdmitsIdentity reports whether any entry of the list admits id.
func AdmitsIdentity(list []Admit, id Identity) bool {
	return slices.ContainsFunc(list, func(a Admit) bool { return a.Matches(id) })
}

// AdmitsAnonymousIn reports whether any entry of the list admits a caller
// with no credentials.
func AdmitsAnonymousIn(list []Admit) bool {
	return AdmitsIdentity(list, Anonymous())
}

// AdmittedAudiences is the audiences a list admits outright (an entry of an
// audience alone; the reserved authenticated aside, which names no
// audience an invitee could be given), in order.
func AdmittedAudiences(list []Admit) []Audience {
	var out []Audience
	for _, a := range list {
		if a.Audience != "" && a.Audience != AudienceAuthenticated && len(a.Attrs) == 0 {
			out = append(out, a.Audience)
		}
	}
	return out
}

type admitJSON struct {
	Audience Audience          `json:"audience,omitempty"`
	Attrs    map[string]string `json:"attrs,omitempty"`
}

// MarshalJSON writes an audience alone as a bare string and any other entry
// as {"audience"?, "attrs"?}.
func (a Admit) MarshalJSON() ([]byte, error) {
	if len(a.Attrs) == 0 {
		return json.Marshal(string(a.Audience))
	}
	return json.Marshal(admitJSON{Audience: a.Audience, Attrs: a.Attrs})
}

// UnmarshalJSON reads either form.
func (a *Admit) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*a = Admit{Audience: Audience(s)}
		return nil
	}
	var o admitJSON
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil {
		return fmt.Errorf("a role admits an audience (a string) or {audience?, attrs?}: %w", err)
	}
	if o.Audience == "" && len(o.Attrs) == 0 {
		return fmt.Errorf("a role's admit names an audience, attributes, or both")
	}
	*a = Admit{Audience: o.Audience, Attrs: o.Attrs}
	return nil
}

// admitDetails validates one admission entry at field: at least one of an
// audience and attributes; the audience, when named, well formed; each
// attribute key in the invite attribute format, with one non-empty value
// holding no separator; no attributes asked of anonymous, who carries none.
func admitDetails(field string, a Admit) []Detail {
	if a.Audience == "" && len(a.Attrs) == 0 {
		return []Detail{FieldDetail(field, "required", "an admit names an audience, attributes, or both")}
	}
	var out []Detail
	if a.Audience != "" {
		f := field
		if len(a.Attrs) > 0 {
			f = field + ".audience"
		}
		if d := AudienceDetail(f, a.Audience); d != nil {
			out = append(out, *d)
		}
	}
	if a.Audience == AudienceAnonymous && len(a.Attrs) > 0 {
		out = append(out, FieldDetail(field+".attrs", "not_allowed", "a caller with no credentials carries no attributes"))
	}
	for _, k := range sortedKeys(a.Attrs) {
		v := a.Attrs[k]
		if !ValidAttributeKey(k) {
			out = append(out, FieldDetail(field+".attrs."+k, "format", "keys are ^[a-z][a-z0-9_.-]{0,63}$"))
		}
		switch {
		case v == "":
			out = append(out, FieldDetail(field+".attrs."+k, "required", "an attribute needs the value to match"))
		case len(v) > MaxAdmitValue:
			out = append(out, FieldDetail(field+".attrs."+k, "format", fmt.Sprintf("at most %d bytes", MaxAdmitValue)))
		case strings.ContainsFunc(v, unicode.IsControl):
			out = append(out, FieldDetail(field+".attrs."+k, "format", "no control characters (a space or a comma is part of the value)"))
		}
	}
	return out
}
