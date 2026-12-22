package usecase_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// labelDetails returns the validation details of a labels error keyed by
// field, after asserting the error is req.invalid.params.
func labelDetails(t *testing.T, err error) map[string]domain.Detail {
	t.Helper()
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	out := map[string]domain.Detail{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d
	}
	return out
}

func TestCreateSession_LabelsHappyPath(t *testing.T) {
	e := newEnv(t)
	e.publishCare(t)

	labels := map[string]string{
		"correlation_id": "order-42",
		"channel":        "sms",
		"sale_captured":  "false",
		"attempts":       "-12",
	}
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: labels})
	require.NoError(t, err)
	want := map[string]string{domain.LabelIngress: "latest"}
	for k, v := range labels {
		want[k] = v
	}
	assert.Equal(t, want, res.Session.Labels, "labels stored as sent, with the ingress Arbor stamps")

	// Nothing is required in the fixture: no labels at all is fine too.
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{}})
	require.NoError(t, err)
}

func TestCreateSession_LabelViolations(t *testing.T) {
	cases := map[string]struct {
		labels map[string]string
		field  string
		code   string
	}{
		"unknown key":    {map[string]string{"tenant": "x"}, "labels.tenant", "unknown_label"},
		"pattern miss":   {map[string]string{"correlation_id": "Order 42"}, "labels.correlation_id", "pattern"},
		"enum miss":      {map[string]string{"channel": "fax"}, "labels.channel", "enum"},
		"boolean format": {map[string]string{"sale_captured": "yes"}, "labels.sale_captured", "format.boolean"},
		"integer format": {map[string]string{"attempts": "3.5"}, "labels.attempts", "format.integer"},
		"too long":       {map[string]string{"attempts": "1234"}, "labels.attempts", "max_length"},
		"empty value":    {map[string]string{"channel": ""}, "labels.channel", "empty_value"},
		"empty key":      {map[string]string{"": "x"}, "labels", "empty_key"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.publishCare(t)
			_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: tc.labels})
			details := labelDetails(t, err)
			require.Contains(t, details, tc.field, "details: %v", domain.As(err).Details)
			assert.Equal(t, tc.code, details[tc.field].Code)
			assert.NotEmpty(t, details[tc.field].Message)
		})
	}
}

func TestCreateSession_RequiredLabel(t *testing.T) {
	e := newEnv(t)
	required := strings.Replace(manifestJSON, `"pattern": "^[a-z0-9-]{1,64}$"}`, `"pattern": "^[a-z0-9-]{1,64}$", "required": true}`, 1)
	require.NotEqual(t, manifestJSON, required, "fixture must have been rewritten")
	e.publishManifest(t, required)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	details := labelDetails(t, err)
	assert.Equal(t, "required", details["labels.correlation_id"].Code)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"channel": "web"}})
	details = labelDetails(t, err)
	assert.Equal(t, "required", details["labels.correlation_id"].Code)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"correlation_id": "abc"}})
	assert.NoError(t, err)
}

func TestCreateSession_UndeclaredLabelsAlwaysRejected(t *testing.T) {
	// An app with no labels section accepts an empty or absent map only.
	e := newEnv(t)
	start := strings.Index(manifestJSON, `"labels": {`)
	end := strings.Index(manifestJSON, `"agents": {`)
	require.True(t, start > 0 && end > start)
	noLabels := manifestJSON[:start] + manifestJSON[end:]
	e.publishManifest(t, noLabels)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{}})
	require.NoError(t, err)

	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"correlation_id": "abc"}})
	details := labelDetails(t, err)
	assert.Equal(t, "unknown_label", details["labels.correlation_id"].Code)

	// Same for an explicitly empty labels section.
	e = newEnv(t)
	e.publishManifest(t, manifestJSON[:start]+`"labels": {},`+manifestJSON[end:])
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{"correlation_id": "abc"}})
	details = labelDetails(t, err)
	assert.Equal(t, "unknown_label", details["labels.correlation_id"].Code)
}

func TestCreateSession_AllLabelViolationsReportedTogether(t *testing.T) {
	e := newEnv(t)
	required := strings.Replace(manifestJSON, `"pattern": "^[a-z0-9-]{1,64}$"}`, `"pattern": "^[a-z0-9-]{1,64}$", "required": true}`, 1)
	e.publishManifest(t, required)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Labels: map[string]string{
		"tenant":        "acme",
		"channel":       "fax",
		"sale_captured": "maybe",
		"attempts":      "1234",
		"":              "x",
	}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	var got []string
	for _, d := range domain.As(err).Details {
		got = append(got, d.Field+":"+d.Code)
	}
	assert.Equal(t, []string{
		"labels:empty_key",
		"labels.attempts:max_length",
		"labels.channel:enum",
		"labels.sale_captured:format.boolean",
		"labels.tenant:unknown_label",
		"labels.correlation_id:required",
	}, got, "every violation, keys in order, missing required last")
	assert.Empty(t, e.tokens.minted)
}
