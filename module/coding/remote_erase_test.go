package coding_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// The erase of a partition at the kernel's level, with a workspace on a host in
// it: the coding module's purge pays the provisioner for the hosts of the
// session, and a provisioner that cannot be reached makes the erase answer
// complete: false, naming the module, never a success an operator may mistake.
func TestAnErasePartitionIsIncompleteWhenTheCodingModulesPurgeFails(t *testing.T) {
	tooltest.Path(t, tooltest.Git)
	ctx := context.Background()
	clock := memory.NewClock(storetest.T0)
	prov := provision.NewMemory(clock)
	d := daemontest.New(t, daemontest.Config{Token: hostToken})
	prov.RouteTo(func(provision.HostRef) string { return d.URL() })
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithCodingHosts(arbor.CodingHosts{
		Provisioners: map[string]provision.Provisioner{provision.MemoryBackend: prov},
		HostToken: func(context.Context, string, int) (string, string, error) {
			return hostToken, tokenHash(hostToken), nil
		},
	})))
	src := strings.Replace(arbortest.KeeperApp, "uses: {", "uses: {\n    coding: {},", 1)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}}.
		WithSection(coding.Name, onTheMemoryBackend(t, `{"repo":{"app":{"url":"https://git.example.test/app.git"}}}`)))
	svc := arbortest.Caller{Identity: arbortest.Service}

	res, err := n.App.CreateSession.Do(svc.Context(n.Ctx), usecase.CreateSessionCmd{App: app, Params: json.RawMessage(`{"campaign":"ashfall"}`)})
	require.NoError(t, err)
	sid := res.Session.ID
	ref := module.SessionRef{ID: sid, App: app, Partition: "ashfall"}
	w, err := n.App.Coding.Open(ctx, ref, sid+".ws1", coding.OpenInput{Repo: "app"})
	require.NoError(t, err)
	require.Equal(t, provision.MemoryBackend, w.Host.Backend)
	require.NoError(t, n.App.Coding.Reconcile(ctx))
	hosts, err := prov.List(ctx)
	require.NoError(t, err)
	require.Len(t, hosts, 1, "the workspace has a host")
	arbortest.CloseAndWait(t, n, sid, svc)

	prov.SetUnavailable(true)
	out, err := n.App.ErasePartition.Do(svc.Context(n.Ctx), usecase.ErasePartitionCmd{App: app, Partition: "ashfall"})
	require.NoError(t, err, "the erase itself goes on")
	assert.False(t, out.Complete, "a purge call failed: the answer is not a success")
	require.NotEmpty(t, out.ModuleFailures)
	assert.Equal(t, coding.Name, out.ModuleFailures[0].Module)
	assert.Equal(t, sid, out.ModuleFailures[0].Session)

	// the provisioner is back: the call stays owed and the node's sweep makes it again, idempotently
	// (the module's own call, as the sweep makes it): the host is destroyed with the session
	prov.SetUnavailable(false)
	require.NoError(t, n.App.Coding.SessionPurged(ctx, ref))
	require.NoError(t, n.App.Coding.SessionPurged(ctx, ref), "and again, as a sweep that repeats it")
	hosts, err = prov.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, hosts, "the host was destroyed with the session")
}
