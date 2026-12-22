package domain_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestBudgetSpentMessage(t *testing.T) {
	resets := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, "This app's model budget is spent: The app's monthly budget is spent. An operator can raise it, or it resets at 2026-12-01T00:00:00Z.",
		domain.BudgetSpentMessage("The app's monthly budget is spent.", resets))
	assert.Equal(t, "This app's model budget is spent: balance is zero. An operator can raise it.",
		domain.BudgetSpentMessage("balance is zero", time.Time{}), "a balance does not reset")
	assert.Equal(t, "This app's model budget is spent. An operator can raise it.", domain.BudgetSpentMessage("", time.Time{}))
}

type limited struct{ l domain.ModelLimit }

func (e limited) Error() string                         { return "limited" }
func (e limited) ModelLimit() (domain.ModelLimit, bool) { return e.l, e.l.Code != "" }

func TestModelLimitOfReadsTheChain(t *testing.T) {
	err := fmt.Errorf("receive: %w", domain.Internal("loop", limited{domain.ModelLimit{Code: domain.CodeLimitBudget}}))
	l, ok := domain.ModelLimitOf(err)
	assert.True(t, ok)
	assert.True(t, l.Budget())
	_, ok = domain.ModelLimitOf(errors.New("boom"))
	assert.False(t, ok)
	now := time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, time.Minute, domain.ModelLimit{RetryAfter: time.Minute}.Wait(now))
	assert.Equal(t, 2*time.Minute, domain.ModelLimit{RetryAt: now.Add(2 * time.Minute)}.Wait(now))
	assert.Zero(t, domain.ModelLimit{RetryAt: now.Add(-time.Minute)}.Wait(now))
}

// A settings write refuses an unknown header placeholder, naming the key.
func TestASettingsWriteChecksHeaderPlaceholders(t *testing.T) {
	fields := func(err error) []string {
		var out []string
		if de := domain.As(err); de != nil {
			for _, d := range de.Details {
				out = append(out, d.Field)
			}
		}
		return out
	}
	ok := domain.AppSettings{App: "shop", Model: &domain.ModelConfig{Headers: map[string]string{"x-loa-app": "{app}"}}}
	assert.NotContains(t, fields(domain.ValidateSettingsShape(ok)), "app.model.headers.x-loa-app")
	bad := domain.AppSettings{App: "shop", Model: &domain.ModelConfig{Headers: map[string]string{"x-loa-app": "{tenant}"}}}
	err := domain.ValidateSettingsShape(bad)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, fields(err), "app.model.headers.x-loa-app")
}

// resolveTemplate is domain.ResolveTemplate with a resolver that answers
// "<ref>" for every reference it is asked, and says which it was asked.
func resolveTemplate(t *testing.T, value string, in domain.SecretContext) (string, []string) {
	t.Helper()
	var asked []string
	out, err := domain.ResolveTemplate(value, in, func(ref string) (string, error) {
		asked = append(asked, ref)
		return "<" + ref + ">", nil
	})
	require.NoError(t, err)
	return out, asked
}

func TestResolveTemplate(t *testing.T) {
	in := domain.SecretContext{App: "shop", Partition: "acme-1"}
	out, asked := resolveTemplate(t, "{app}/{partition}", in)
	assert.Equal(t, "shop/acme-1", out)
	assert.Empty(t, asked)
	out, asked = resolveTemplate(t, "secret:k_{app}", in)
	assert.Equal(t, "<secret:k_{app}>", out, "a whole reference is asked as written: a placeholder never joins its name")
	assert.Equal(t, []string{"secret:k_{app}"}, asked)
	out, asked = resolveTemplate(t, "${app}", in)
	assert.Equal(t, "<${app}>", out, "an environment reference is not a placeholder")
	assert.Equal(t, []string{"${app}"}, asked)
	out, _ = resolveTemplate(t, `{"a":1}`, in)
	assert.Equal(t, `{"a":1}`, out)
	out, _ = resolveTemplate(t, "{app}/{partition}", domain.SecretContext{App: "a/partition/x", Partition: "${X}"})
	assert.Equal(t, "/", out, "a value that is not a name is never substituted")
	out, asked = resolveTemplate(t, "pre-${A}-{app}-${B}-post", in)
	assert.Equal(t, "pre-<${A}>-shop-<${B}>-post", out)
	assert.Equal(t, []string{"${A}", "${B}"}, asked, "references in order, as written")
	out, asked = resolveTemplate(t, "", in)
	assert.Empty(t, out)
	assert.Empty(t, asked)
}

// A substituted value is data from the moment it is substituted: whatever the
// app or the partition (end-user input) spell, nothing of it is resolved. The
// call's context picks the scope a reference resolves in, never its name.
func TestASubstitutedValueIsNeverAReference(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		in          domain.SecretContext
		want        string
		asked       []string
	}{
		{"a braced reference assembled from a partition", "${{partition}}", domain.SecretContext{App: "a", Partition: "HOME"}, "${HOME}", nil},
		{"a braced reference assembled from an empty app", "${{app}NAME}", domain.SecretContext{}, "${NAME}", nil},
		{"a name completed by an app", "${NA{app}ME}", domain.SecretContext{App: "x"}, "${NAxME}", nil},
		{"an ordinary reference beside a partition", "${X}-{partition}", domain.SecretContext{Partition: "HOME"}, "<${X}>-HOME", []string{"${X}"}},
		{"a partition that is a whole secret reference", "{partition}", domain.SecretContext{Partition: "secret:x"}, "secret:x", nil},
		{"a partition that carries a secret reference after a prefix", "a-{partition}", domain.SecretContext{Partition: "secret:HOME"}, "a-secret:HOME", nil},
		{"a reference split across the template", "${" + "{partition}" + "}", domain.SecretContext{Partition: "HOME"}, "${HOME}", nil},
		{"an app named secret", "{app}:HOME", domain.SecretContext{App: "secret"}, "secret:HOME", nil},
		{"nested braces", "{{partition}}", domain.SecretContext{Partition: "p"}, "{p}", nil},
		{"a resolved value that holds a placeholder", "${X}", domain.SecretContext{App: "shop"}, "<${X}>", []string{"${X}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, asked := resolveTemplate(t, tc.value, tc.in)
			assert.Equal(t, tc.want, out)
			assert.Equal(t, tc.asked, asked)
		})
	}
	// a secret whose text contains a placeholder stays as it is
	out, err := domain.ResolveTemplate("x-${X}-{app}", domain.SecretContext{App: "shop"}, func(string) (string, error) { return "has {app} and ${Y}", nil })
	require.NoError(t, err)
	assert.Equal(t, "x-has {app} and ${Y}-shop", out)
}

// At the write, a reference whose name holds a placeholder is refused: no
// partition, app or participant chooses a reference's name.
func TestAReferenceNameHoldingAPlaceholderIsRefusedAtTheWrite(t *testing.T) {
	for _, v := range []string{"${{partition}}", "${{app}NAME}", "${NA{app}ME}", "secret:k_{app}", "secret:{partition}"} {
		ds := domain.HeaderPlaceholderDetails("", map[string]string{"x-gw": v})
		require.Len(t, ds, 1, v)
		assert.Equal(t, "headers.x-gw", ds[0].Field, v)
		assert.Equal(t, "placeholder", ds[0].Code)
	}
	for _, v := range []string{"${X}-{partition}", "{app}", "a-{partition}-${X}", "${X}"} {
		assert.Empty(t, domain.HeaderPlaceholderDetails("", map[string]string{"x-gw": v}), v)
	}
}
