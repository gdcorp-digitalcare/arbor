package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The node keeps its own secrets in the plane under a reserved prefix; no
// reference reads one as a record.
func TestTheNodesOwnSecretNamesAreOneRule(t *testing.T) {
	assert.Equal(t, []string{"fleet-key.", "coding-host-key"}, domain.NodeSecretNames())
	// a caller's edit of the returned set changes nothing
	domain.NodeSecretNames()[0] = "x"
	assert.Equal(t, "fleet-key.", domain.NodeSecretNames()[0])
	for _, n := range []string{"fleet-key.active", "fleet-key.abc", "fleet-key.", "Fleet-Key.x", "FLEET-KEY.ACTIVE", "fLeEt-KeY.x",
		"coding-host-key", "Coding-Host-Key", "CODING-HOST-KEY.v2", "coding-host-key.a.b"} {
		assert.True(t, domain.NodeOwnedSecretName(n), n)
	}
	for _, n := range []string{"fleet-key", "my-fleet-key.x", "fleet_key.x", "fleet-key", "jira", "",
		"coding-host-keys", "coding-host-key2", "my-coding-host-key", "coding-host", "coding-host-ke"} {
		assert.False(t, domain.NodeOwnedSecretName(n), n)
	}
}

func TestAReferenceToANodeOwnedNameIsNotARecordReference(t *testing.T) {
	for _, body := range []string{"fleet-key.active", "env/fleet-key.kid", "app/fleet-key.kid", "partition/fleet-key.k", "participant/fleet-key.k"} {
		_, _, ok, perr := domain.ParseSecretRecordRef(body)
		assert.False(t, ok, body)
		assert.True(t, domain.HasCode(perr, "req.invalid"), "the parse of %q refuses, it never says 'not a record': %v", body, perr)
		err := domain.CheckSecretRefBody(body)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", body, err)
	}
	for _, body := range []string{"jira", "env/jira", "app/jira", "kv/data/x", "fleet-keys", ""} {
		assert.NoError(t, domain.CheckSecretRefBody(body), body)
	}
}

// One function every writer of a reference asks: a value that is a
// "secret:" reference naming a node-owned secret is refused with a field
// detail naming where it was written.
func TestNoSettingsValueReferencesANodeOwnedSecret(t *testing.T) {
	err := domain.CheckNoNodeSecretRef("endpoint.crm.headers.X-Key", "secret:fleet-key.active")
	if assert.Error(t, err) {
		assert.True(t, domain.HasCode(err, "req.invalid"))
		e := domain.As(err)
		if assert.NotNil(t, e) {
			assert.Equal(t, "endpoint.crm.headers.X-Key", e.Details[0].Field)
		}
	}
	assert.NoError(t, domain.CheckNoNodeSecretRef("a", "secret:jira"))
	assert.NoError(t, domain.CheckNoNodeSecretRef("a", "literal fleet-key.active"))
	assert.NoError(t, domain.CheckNoNodeSecretRef("a", "${HOME}"))
	assert.NoError(t, domain.CheckNoNodeSecretRef("a", ""))
}

// Every form of a reference the grammar reads, in every case of the prefix,
// is refused: the forms are made from the grammar (its pins, and none), so
// a new pin is covered at once. A look-alike outside ASCII is no name at
// all and parses as no record.
func TestEveryFormOfARefToANodeOwnedNameIsRefused(t *testing.T) {
	prefixes := []string{""}
	for _, k := range domain.SecretRefPins() {
		prefixes = append(prefixes, string(k)+"/", strings.ToUpper(string(k))+"/")
	}
	for _, pre := range prefixes {
		for _, name := range []string{"fleet-key.active", "Fleet-Key.Active", "FLEET-KEY.kid", "fleet-key.x"} {
			body := pre + name
			assert.Error(t, domain.CheckSecretRefBody(body), body)
			assert.Error(t, domain.CheckNoNodeSecretRef("p", domain.SecretRefPrefix+body), body)
			_, _, ok, perr := domain.ParseSecretRecordRef(body)
			assert.False(t, ok, body)
			assert.Error(t, perr, "a reserved form is never 'not a record ref': %q", body)
		}
	}
	for _, name := range []string{"fleet\u2011key.active", "fleet-key\u2024active", "\uFF46leet-key.active", "fleet-ke\u0443.active"} {
		_, _, ok, perr := domain.ParseSecretRecordRef(name)
		assert.False(t, ok, "%q parses as a record", name)
		assert.NoError(t, perr, "a look-alike is no reserved name, only no record: %q", name)
		assert.False(t, domain.ValidSecretName(name), "%q", name)
		assert.False(t, domain.NodeOwnedSecretName(name), "%q", name)
	}
}

// A body that names no record (an external manager's path) parses without an
// error, and a record's parse names its pin and name.
func TestParseSecretRecordRefSeparatesTheThreeAnswers(t *testing.T) {
	pin, name, ok, err := domain.ParseSecretRecordRef("app/jira")
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, domain.ScopeApp, pin)
	assert.Equal(t, "jira", name)
	_, _, ok, err = domain.ParseSecretRecordRef("kv/data/x")
	assert.NoError(t, err)
	assert.False(t, ok)
}
