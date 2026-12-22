package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The one rule for every app's name (docs/2026-11-11-design-identity.md §1): 3 to 30
// characters of lower-case letters, digits and hyphens, a letter first, no
// hyphen last, no two hyphens together.
func TestAppNameRule(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
		code string
	}{
		{"abc", true, ""},
		{"a" + strings.Repeat("b", 29), true, ""},
		{"arbor-quality", true, ""},
		{"seed-team", true, ""},
		{"a1-b2-c3", true, ""},
		{"ab", false, "format"},
		{"a" + strings.Repeat("b", 30), false, "format"},
		{"1abc", false, "format"},
		{"-abc", false, "format"},
		{"abc-", false, "format"},
		{"ab--cd", false, "format"},
		{"ab.cd", false, "format"},
		{"ab_cd", false, "format"},
		{"Abcd", false, "format"},
		{"abCd", false, "format"},
		{"", false, "required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.ok, domain.ValidAppName(tc.name))
			d := domain.AppNameDetail(tc.name)
			err := domain.CheckAppName(tc.name)
			if tc.ok {
				assert.Nil(t, d)
				assert.NoError(t, err)
				return
			}
			require.NotNil(t, d)
			assert.Equal(t, "app", d.Field)
			assert.Equal(t, tc.code, d.Code)
			assert.Contains(t, d.Message, domain.AppNameRule)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			e := domain.As(err)
			assert.Equal(t, domain.AppNameRule, e.Reason)
			require.Len(t, e.Details, 1)
			assert.Equal(t, *d, e.Details[0])
		})
	}
	assert.Equal(t, "an app's name is 3 to 30 characters of lower-case letters, digits and hyphens: a letter first, no hyphen last and no two hyphens together", domain.AppNameRule)
}

// Publish refuses a bundle whose app's name breaks the rule.
func TestParseManifestRefusesABadAppName(t *testing.T) {
	for _, app := range []string{"x", "My-App", "a.b.c", "abc-", "ab--c"} {
		_, err := domain.ParseManifest([]byte(`{"app":"` + app + `","roots":["r"],"agents":{"r":{}},"session":{"exposed":[{"root":"r"}]}}`))
		require.Error(t, err, app)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		var found bool
		for _, d := range domain.As(err).Details {
			if d.Field == "app" {
				found = true
				assert.Equal(t, "format", d.Code)
				assert.Contains(t, d.Message, domain.AppNameRule)
			}
		}
		assert.True(t, found, "%s: %v", app, err)
	}
	_, err := domain.ParseManifest([]byte(`{"app":"","roots":["r"],"agents":{"r":{}},"session":{"exposed":[{"root":"r"}]}}`))
	require.Error(t, err)
	assert.Equal(t, "required", domain.As(err).Details[0].Code)
	_, err = domain.ParseManifest([]byte(`{"app":"abc","roots":["r"],"agents":{"r":{}},"session":{"exposed":[{"root":"r"}]}}`))
	assert.NoError(t, err)
}
