package arbor_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
	"github.com/loaapp/arbor/usecase"
)

// The registry end to end (docs/2026-10-10-design-application.md §8): an app published
// under a version is a package npm itself reads from the node, with the
// node's token as the .npmrc's _authToken; the tarball npm pulls is the one
// the release recorded, and it unpacks to the generated files.

const registryApp = `import { actor, bundle } from '@arbor/sdk';

const desk = actor('desk', { state: {} }).wake('chat').receive(() => {});

export default bundle({ app: 'frontdesk', roots: [desk], session: { exposed: [desk] } });
`

func TestNpmReadsTheNodesRegistry(t *testing.T) {
	npm, err := exec.LookPath("npm")
	require.NoError(t, err, "npm is required on PATH (it ships with node) to read the registry end to end")

	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{
		"app.ts":       {Data: []byte(registryApp)},
		"package.json": {Data: []byte(`{"name":"frontdesk","version":"1.0.0"}`)},
	})
	require.Equal(t, "frontdesk", app)
	ctx := context.Background()
	rel, err := n.App.Stores.Catalog.GetRelease(ctx, app, "1.0.0")
	require.NoError(t, err)
	require.Equal(t, "@arbor/frontdesk", rel.Package.Name, "the release carries its package")

	srv := n.Server()
	host := strings.TrimPrefix(srv.URL, "http://")
	tok := n.Identity("dev-1", domain.AudienceCustomer).Token

	// the release's wire shape names the package
	ops := n.Identity("ops", domain.AudienceEmployee)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/admin/apps/"+app+"/releases", nil)
	req.Header.Set("Authorization", "Bearer "+ops.Token)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode, string(body))
	assert.Contains(t, string(body), `"package":{"name":"@arbor/frontdesk","integrity":"`+rel.Package.Integrity+`"`)

	dir := t.TempDir()
	npmrc := filepath.Join(dir, ".npmrc")
	require.NoError(t, os.WriteFile(npmrc, []byte("@arbor:registry="+srv.URL+"/npm/\n//"+host+"/npm/:_authToken="+tok+"\n"), 0o600))
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(npm, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir, "npm_config_userconfig="+npmrc, "npm_config_cache="+filepath.Join(dir, "cache"),
			"npm_config_update_notifier=false", "npm_config_fund=false", "npm_config_audit=false")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		require.NoError(t, cmd.Run(), "npm %v: %s\n%s", args, stderr.String(), stdout.String())
		return stdout.String()
	}

	var view struct {
		Versions []string          `json:"versions"`
		DistTags map[string]string `json:"dist-tags"`
	}
	require.NoError(t, json.Unmarshal([]byte(run("view", "@arbor/frontdesk", "versions", "dist-tags", "--json")), &view))
	assert.Equal(t, []string{"1.0.0"}, view.Versions)
	assert.Equal(t, map[string]string{"latest": "1.0.0"}, view.DistTags)

	out := run("pack", "@arbor/frontdesk", "--pack-destination", dir, "--json")
	var packed []struct {
		Filename  string `json:"filename"`
		Integrity string `json:"integrity"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &packed), out)
	require.Len(t, packed, 1)
	assert.Equal(t, rel.Package.Integrity, packed[0].Integrity, "npm pulled the tarball the release recorded")
	tgz, err := os.ReadFile(filepath.Join(dir, packed[0].Filename))
	require.NoError(t, err)
	assert.Equal(t, rel.Package.Integrity, usecase.Integrity(tgz))

	// it unpacks to the generated package of the release's manifest
	b, err := n.App.Stores.Catalog.GetBuild(ctx, app, rel.Digest)
	require.NoError(t, err)
	m, err := domain.ParseManifest(b.Manifest)
	require.NoError(t, err)
	want, err := tsgen.Package(tsgen.PackageInput{Manifest: m, Name: "@arbor/frontdesk", Version: "1.0.0", ClientRange: "^" + arbor.ClientVersion()})
	require.NoError(t, err)
	assert.Equal(t, want, untar(t, tgz))

	// @arbor/client comes from the same registry: when the binary carries
	// it (make client), npm installs the app's package beside it and node
	// imports it; when it does not, the registry says how to build it
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/npm/@arbor%2Fclient", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, _ = io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode == http.StatusServiceUnavailable {
		assert.Contains(t, string(body), usecase.CodeClientNotBuilt)
		assert.Contains(t, string(body), "make client")
	} else {
		require.Equal(t, http.StatusOK, res.StatusCode, string(body))
		var client struct {
			DistTags map[string]string `json:"dist-tags"`
		}
		require.NoError(t, json.Unmarshal([]byte(run("view", "@arbor/client", "version", "dist-tags", "--json")), &client))
		assert.Equal(t, arbor.ClientVersion(), client.DistTags["latest"])
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"consumer","private":true,"type":"module"}`), 0o644))
		run("install", "@arbor/frontdesk@^1.0.0", "@arbor/client")
		hash := domain.ContractOf(m).Hash()
		cmd := exec.Command("node", "-e", `const m = await import('@arbor/frontdesk'); console.log(typeof m.frontdesk.connect, m.contract.hash);`)
		cmd.Dir = dir
		outb, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", outb)
		assert.Equal(t, "function "+hash, strings.TrimSpace(string(outb)), "the installed package binds the client")
	}

	// no token: npm is told to sign in
	require.NoError(t, os.WriteFile(npmrc, []byte("@arbor:registry="+srv.URL+"/npm/\n"), 0o600))
	cmd := exec.Command(npm, "view", "@arbor/frontdesk", "--json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir, "npm_config_userconfig="+npmrc, "npm_config_cache="+filepath.Join(dir, "cache2"), "npm_config_update_notifier=false")
	outb, err := cmd.CombinedOutput()
	require.Error(t, err, "an anonymous caller holds no packages:read: %s", outb)
	assert.Contains(t, string(outb), "401")
}

func untar(t *testing.T, tgz []byte) map[string][]byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	require.NoError(t, err)
	tr := tar.NewReader(zr)
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		b, err := io.ReadAll(tr)
		require.NoError(t, err)
		out[strings.TrimPrefix(h.Name, "package/")] = b
	}
}
