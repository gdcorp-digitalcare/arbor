package arbor_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

const probeApp = `import { actor, bundle } from '@arbor/sdk';
import { endpoint } from 'arbor:http';
const api = endpoint('api');
const front = actor('front', { state: {} }).wake('chat').receive(async () => { void api; });
export default bundle({ app: 'probe', roots: [front], session: { exposed: [front] }, http: {
  api: { url: 'https://api.example/v1', auth: { header: 'Authorization', prefix: 'Bearer ' } },
} });
`

// The capability sheet's environment probe is no oracle: a variable the node
// does not list, one it reserves and one the process lacks are all reported
// missing, in the same words, and the process is asked only about a listed
// one.
func TestTheCapabilitySheetSaysTheSameOfAnUnlistedAReservedAndAMissingVariable(t *testing.T) {
	env := newProcessEnv()
	env.vars["LISTED_PRESENT"] = "present-value"
	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "LISTED_PRESENT,LISTED_ABSENT" }),
		arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(probeApp)}})
	require.Equal(t, "probe", app)
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)

	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	revs, err := n.App.Stores.Catalog.ListRevisions(svc, app)
	require.NoError(t, err)
	require.NotEmpty(t, revs)
	release := revs[len(revs)-1].ReleaseVersion

	text := func(credential string) string {
		s := domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
			HTTP: map[string]domain.HTTPEndpointSettings{"api": {Credential: credential}}}
		// stored directly: the writers would refuse the unlisted names
		put, err := catalog.PutSettingsAs(svc, n.App.Stores.Catalog, catalog.SettingsEnvironment, s)
		require.NoError(t, err)
		_, err = n.App.Stores.Catalog.CreateRevision(svc, catalog.Revision{App: app, ReleaseVersion: release, SettingsVersion: put.Version, Settings: put, CreatedAt: n.App.Clock.Now()})
		require.NoError(t, err)
		sheet, err := n.App.CapabilitySheet.Do(svc, usecase.SheetQuery{App: app})
		require.NoError(t, err)
		for _, sec := range sheet.Sections {
			if sec.Key != usecase.SheetNeeds {
				continue
			}
			for _, r := range sec.Rows {
				if r.Label == "endpoint api" {
					return r.Text
				}
			}
		}
		t.Fatalf("no endpoint row for %q: %+v", credential, sheet.Sections)
		return ""
	}

	assert.NotContains(t, text("Bearer ${LISTED_PRESENT}"), "missing_env", "a listed variable the process has is not missing")
	env.reads = nil
	absent := text("Bearer ${LISTED_ABSENT}")
	unlisted := text("Bearer ${UNLISTED_KEY}")
	reserved := text("Bearer ${ARBOR_SECRET}")
	cloud := text("Bearer ${AWS_SECRET_ACCESS_KEY}")
	for _, got := range []string{absent, unlisted, reserved, cloud} {
		assert.Contains(t, got, "(missing_env)")
	}
	norm := func(s, name string) string { return strings.ReplaceAll(s, name, "X") }
	assert.Equal(t, norm(absent, "LISTED_ABSENT"), norm(unlisted, "UNLISTED_KEY"))
	assert.Equal(t, norm(absent, "LISTED_ABSENT"), norm(reserved, "ARBOR_SECRET"))
	assert.Equal(t, norm(absent, "LISTED_ABSENT"), norm(cloud, "AWS_SECRET_ACCESS_KEY"))
	for _, r := range env.reads {
		assert.Equal(t, "LISTED_ABSENT", r, "the process was asked about %s", r)
	}
}

// A draft patch naming a variable the node does not list is refused, at the
// key it was written, naming the variable and the flag and no value; a
// listed one is staged.
func TestADraftPatchRefusesAnUnlistedVariable(t *testing.T) {
	env := newProcessEnv()
	n := arbortest.New(t,
		arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "LISTED_KEY" }),
		arbortest.WithArborOptions(arbor.WithEnvLookup(env.lookup)))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(probeApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)

	for _, v := range []string{"Bearer ${UNLISTED_KEY}", "${ARBOR_SECRET}", "x-${HOME}", "${AWS_SECRET_ACCESS_KEY}"} {
		_, err := n.App.PatchDraft.Do(svc, usecase.PatchDraftCmd{App: app, Overlay: domain.Overlay{"http.api.credential": json.RawMessage(strconv.Quote(v))}})
		requireRefusedAt(t, err, "http.api.credential", v[strings.Index(v, "{")+1:strings.Index(v, "}")])
	}
	d, err := n.App.PatchDraft.Do(svc, usecase.PatchDraftCmd{App: app, Overlay: domain.Overlay{"http.api.credential": json.RawMessage(`"Bearer ${LISTED_KEY}"`)}})
	require.NoError(t, err)
	assert.Equal(t, "Bearer ${LISTED_KEY}", d.Settings.HTTP["api"].Credential)
	for _, r := range env.reads {
		assert.Equal(t, "env/root", r)
	}
}
