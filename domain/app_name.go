package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// AppNameRule is the one rule every app's name follows (docs/2026-11-11-design-identity.md
// §1), in plain words: the reason of every refusal of a name.
const AppNameRule = "an app's name is 3 to 30 characters of lower-case letters, digits and hyphens: a letter first, no hyphen last and no two hyphens together"

// appNameFormat is the rule's pattern; "no two hyphens together" is a second
// check beside it (RE2 has no lookahead).
var appNameFormat = regexp.MustCompile(`^[a-z]([a-z0-9-]{1,28}[a-z0-9])$`)

// ValidAppName reports whether name follows AppNameRule. Every place that
// creates an app under a name asks it (ParseManifest at publish, arbor init,
// a settings document or a draft written before the first release); a
// lookup of an app by name does not, and an unknown name stays not_found.
func ValidAppName(name string) bool {
	return appNameFormat.MatchString(name) && !strings.Contains(name, "--")
}

// AppNameDetail is the validation detail of an app's name at the field app,
// or nil when name follows the rule: code required when it is empty, format
// otherwise.
func AppNameDetail(name string) *Detail {
	if ValidAppName(name) {
		return nil
	}
	d := FieldDetail("app", "format", fmt.Sprintf("%q: %s", name, AppNameRule))
	if name == "" {
		d = FieldDetail("app", "required", "an app's name is required: "+AppNameRule)
	}
	return &d
}

// CheckAppName is the refusal of an app's name that breaks the rule
// (req.invalid, the reason AppNameRule, the detail AppNameDetail), nil when
// it follows it.
func CheckAppName(name string) error {
	if d := AppNameDetail(name); d != nil {
		return Invalid(AppNameRule, *d)
	}
	return nil
}
