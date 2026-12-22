package domain

import (
	"fmt"
	"strings"
)

// ParseDefinitionURN is the inverse of DefinitionURN: it splits
// "app:name:version" into its parts. App and name may not be empty; version
// is the release's version as DefinitionURN wrote it ("" for a session
// pinned to no release): letters, digits, '.', '+' and '-', not starting
// with '-'.
func ParseDefinitionURN(urn string) (app, name string, version string, err error) {
	parts := strings.Split(urn, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", "", "", Invalid("malformed definition urn", FieldDetail("definition_urn", "format", fmt.Sprintf("%q is not app:name:version", urn)))
	}
	if !urnVersion(parts[2]) {
		return "", "", "", Invalid("malformed definition urn", FieldDetail("definition_urn", "format", fmt.Sprintf("version %q is not a release version", parts[2])))
	}
	return parts[0], parts[1], parts[2], nil
}

func urnVersion(v string) bool {
	if strings.HasPrefix(v, "-") {
		return false
	}
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '.', r == '+', r == '-':
		default:
			return false
		}
	}
	return true
}

// DefinitionName is the definition an agent was built from (an instance's
// is its root's: whisper for whisper[p2]), "" when the urn is malformed.
func DefinitionName(a Agent) string {
	_, name, _, err := ParseDefinitionURN(a.DefinitionURN)
	if err != nil {
		return ""
	}
	return name
}

// AppOf is the app of an agent, from its definition urn ("" when malformed).
func AppOf(a Agent) string {
	app, _, _, err := ParseDefinitionURN(a.DefinitionURN)
	if err != nil {
		return ""
	}
	return app
}
