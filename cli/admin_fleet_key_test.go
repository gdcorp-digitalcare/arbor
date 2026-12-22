package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/tokens"
)

// `arbor admin fleet-key` (docs/2026-11-11-design-identity.md §9.3): list, add,
// set <kid> --active, rm <kid> --yes, run on the machine against the
// fleet's SQLite store with the nodes' root key.

const fleetRootEnv = "ARBOR_TEST_FLEET_ROOT"

// fleetBox is a data dir with the fleet's root key in the environment.
type fleetBox struct {
	t   *testing.T
	dir string
}

func newFleetBox(t *testing.T) *fleetBox {
	t.Setenv(fleetRootEnv, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)))
	t.Setenv("ARBOR_MASTER_KEY_REF", "")
	return &fleetBox{t: t, dir: t.TempDir()}
}

type fleetRun struct {
	code           int
	stdout, stderr string
}

// run is `arbor admin fleet-key <args>` on the box's data dir, sealed
// (the root key given) unless clear.
func (b *fleetBox) run(clear bool, args ...string) fleetRun {
	b.t.Helper()
	args = append(append([]string{"admin", "fleet-key"}, args...), "--data-dir", b.dir)
	if !clear {
		args = append(args, "--master-key-ref", "secret:"+fleetRootEnv)
	}
	root := NewRoot()
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	code := execute(context.Background(), root, args, &stderr)
	return fleetRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// keys opens the box's keys as the commands do.
func (b *fleetBox) keys() tokens.Keys {
	b.t.Helper()
	keys, closer, err := arbor.OpenFleetKeys(context.Background(), arbor.Config{Store: "sqlite", DataDir: b.dir, MasterKeyRef: "secret:" + fleetRootEnv})
	require.NoError(b.t, err)
	b.t.Cleanup(func() { _ = closer() })
	return keys
}

type listedKeys struct {
	Keys []struct {
		Kid   string         `json:"kid"`
		State string         `json:"state"`
		JWK   map[string]any `json:"jwk"`
	} `json:"keys"`
}

func (b *fleetBox) list() listedKeys {
	b.t.Helper()
	r := b.run(false, "list", "--json")
	require.Equal(b.t, 0, r.code, r.stderr)
	var out listedKeys
	require.NoError(b.t, json.Unmarshal([]byte(r.stdout), &out), r.stdout)
	return out
}

func envelope(t *testing.T, stderr string) domain.Error {
	t.Helper()
	var e struct {
		Code    string `json:"code"`
		Reason  string `json:"reason"`
		Details []struct {
			Field string `json:"field"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(stderr)), &e), "the envelope alone on stderr: %s", stderr)
	out := domain.Error{Code: e.Code, Reason: e.Reason}
	for _, d := range e.Details {
		out.Details = append(out.Details, domain.Detail{Field: d.Field})
	}
	return out
}

// An empty store is an empty list, never an error.
func TestFleetKeyListOnAnEmptyStore(t *testing.T) {
	b := newFleetBox(t)
	r := b.run(false, "list")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, "no fleet key")
	r = b.run(false, "list", "--json")
	require.Equal(t, 0, r.code, r.stderr)
	assert.JSONEq(t, `{"keys": []}`, r.stdout)
}

// add makes a pending key; list shows it pending with its public JWK;
// set --active makes it active and the one before pending; rm refuses
// the active key and erases a pending one.
func TestFleetKeyAddListSetAndRm(t *testing.T) {
	b := newFleetBox(t)
	r := b.run(false, "add")
	require.Equal(t, 0, r.code, r.stderr)
	first := strings.Fields(r.stdout)[0]
	assert.Contains(t, r.stdout, first+"  pending")
	assert.Contains(t, r.stdout, "register its public key")
	assert.Contains(t, r.stdout, "arbor admin fleet-key set "+first+" --active")

	l := b.list()
	require.Len(t, l.Keys, 1)
	assert.Equal(t, first, l.Keys[0].Kid)
	assert.Equal(t, "pending", l.Keys[0].State)
	assert.Equal(t, map[string]any{"kty": "EC", "crv": "P-256", "kid": first, "alg": "ES256", "use": "sig",
		"x": l.Keys[0].JWK["x"], "y": l.Keys[0].JWK["y"]}, l.Keys[0].JWK, "the public JWK alone")

	r = b.run(false, "set", first, "--active", "--json")
	require.Equal(t, 0, r.code, r.stderr)
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	assert.Equal(t, first, doc["kid"])
	assert.Equal(t, "active", doc["state"])
	assert.Contains(t, doc, "jwk")

	r = b.run(false, "add", "--json")
	require.Equal(t, 0, r.code, r.stderr)
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	second := doc["kid"].(string)
	assert.Equal(t, "pending", doc["state"])

	r = b.run(false, "set", second, "--active")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, second+"  active")
	states := map[string]string{}
	for _, k := range b.list().Keys {
		states[k.Kid] = k.State
	}
	assert.Equal(t, map[string]string{first: "pending", second: "active"}, states, "the key that was active is pending")

	r = b.run(false, "rm", second, "--yes")
	assert.Equal(t, 5, r.code, "conflict: %s", r.stderr)
	assert.Contains(t, r.stderr, tokens.CodeActiveChanged)
	r = b.run(false, "rm", second, "--yes", "--json")
	assert.Equal(t, 5, r.code)
	assert.Equal(t, tokens.CodeActiveChanged, envelope(t, r.stderr).Code)

	r = b.run(false, "rm", first, "--yes", "--json")
	require.Equal(t, 0, r.code, r.stderr)
	assert.JSONEq(t, `{"kid": "`+first+`", "removed": true}`, r.stdout)
	assert.Len(t, b.list().Keys, 1)
	r = b.run(false, "rm", first, "--yes")
	assert.Equal(t, 4, r.code, "gone: %s", r.stderr)
	assert.Contains(t, r.stderr, tokens.CodeKeyNotFound)
}

// set without --active has nothing to set; set of an unknown kid is
// not_found.fleet_key.
func TestFleetKeySetRefusals(t *testing.T) {
	b := newFleetBox(t)
	r := b.run(false, "set", "Xq1")
	assert.Equal(t, 2, r.code, r.stderr)
	assert.Contains(t, r.stderr, "req.invalid")
	r = b.run(false, "set", "Xq1", "--json")
	assert.Equal(t, 2, r.code)
	e := envelope(t, r.stderr)
	assert.True(t, domain.HasCode(&e, "req.invalid"), e.Code)
	require.Len(t, e.Details, 1)
	assert.Equal(t, "active", e.Details[0].Field)

	for _, kid := range []string{"Xq1", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		r = b.run(false, "set", kid, "--active")
		assert.Equal(t, 4, r.code, r.stderr)
		assert.Contains(t, r.stderr, tokens.CodeKeyNotFound)
		r = b.run(false, "set", kid, "--active", "--json")
		assert.Equal(t, 4, r.code)
		assert.Equal(t, tokens.CodeKeyNotFound, envelope(t, r.stderr).Code)
	}
}

// rm without --yes is refused before anything is opened: no file appears
// in the home or the working directory.
func TestFleetKeyRmWithoutYesTouchesNothing(t *testing.T) {
	home, wd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(wd)
	for _, asJSON := range []bool{false, true} {
		args := []string{"admin", "fleet-key", "rm", "Xq1"}
		if asJSON {
			args = append(args, "--json")
		}
		root := NewRoot()
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetIn(strings.NewReader("y\n"))
		assert.Equal(t, 2, execute(context.Background(), root, args, &stderr), stderr.String())
		assert.Contains(t, stderr.String(), "pass --yes")
	}
	for _, d := range []string{home, wd} {
		entries, err := os.ReadDir(d)
		require.NoError(t, err)
		assert.Empty(t, entries, "nothing created in %s", d)
	}
}

// On a store whose secrets are in clear (no root key) every command is
// refused in plain words, in prose and as the envelope, and nothing is
// kept.
func TestFleetKeyOnAStoreInClear(t *testing.T) {
	b := newFleetBox(t)
	for _, args := range [][]string{{"list"}, {"add"}, {"set", "Xq1", "--active"}, {"rm", "Xq1", "--yes"}} {
		r := b.run(true, args...)
		assert.Equal(t, 6, r.code, "%v: %s", args, r.stderr)
		assert.Contains(t, r.stderr, domain.CodeTokenSource, args)
		assert.Contains(t, r.stderr, "never kept in clear", args)
		assert.Contains(t, r.stderr, "--master-key-ref", args)
		assert.Empty(t, r.stdout, args)
		r = b.run(true, append(args, "--json")...)
		assert.Equal(t, 6, r.code, args)
		e := envelope(t, r.stderr)
		assert.Equal(t, domain.CodeTokenSource, e.Code, args)
		assert.Contains(t, e.Reason, "never kept in clear", args)
		require.Len(t, e.Details, 1, args)
		assert.Equal(t, "master_key_ref", e.Details[0].Field, args)
	}
	assert.Empty(t, b.list().Keys, "nothing kept")
}

// A first activation that failed after its put left a pending key beside
// the one a later ensure made active: list shows it pending, rm removes it.
func TestFleetKeyListsAndRemovesAPendingKeyLeftByAFailedActivation(t *testing.T) {
	b := newFleetBox(t)
	keys := b.keys()
	ctx := context.Background()
	_, err := tokens.EnsureKey(ctx, failSetActiveOnce{Keys: keys, left: new(int)}, nil)
	require.Error(t, err, "the activation failed after the put")
	held, err := keys.List(ctx)
	require.NoError(t, err)
	require.Len(t, held, 1)
	orphan := held[0].Kid
	active, err := tokens.EnsureKey(ctx, keys, nil)
	require.NoError(t, err)

	r := b.run(false, "list")
	require.Equal(t, 0, r.code, r.stderr)
	assert.Contains(t, r.stdout, orphan+"  pending")
	assert.Contains(t, r.stdout, active.Kid+"  active")
	r = b.run(false, "rm", orphan, "--yes")
	require.Equal(t, 0, r.code, r.stderr)
	l := b.list()
	require.Len(t, l.Keys, 1)
	assert.Equal(t, active.Kid, l.Keys[0].Kid)
}

// failSetActiveOnce fails the first SetActive, as a store that failed the
// active record's write after the key's put.
type failSetActiveOnce struct {
	tokens.Keys
	left *int
}

func (f failSetActiveOnce) SetActive(ctx context.Context, kid, prev string) error {
	if *f.left == 0 {
		*f.left++
		return domain.Unavailable("secret store unavailable (injected)", nil)
	}
	return f.Keys.SetActive(ctx, kid, prev)
}

// The private half never appears: for every command, in prose and as
// JSON, on success and on failure, neither stdout nor stderr holds a JSON
// member named d nor any stored key's PKCS #8 base64.
func TestFleetKeyNeverPrintsThePrivateHalf(t *testing.T) {
	b := newFleetBox(t)
	ctx := context.Background()
	active, err := tokens.EnsureKey(ctx, b.keys(), nil)
	require.NoError(t, err)
	var runs []fleetRun
	both := func(clear bool, args ...string) {
		runs = append(runs, b.run(clear, args...), b.run(clear, append(args, "--json")...))
	}
	both(false, "list")
	both(false, "add") // two keys: in prose, then as JSON
	held, err := b.keys().List(ctx)
	require.NoError(t, err)
	require.Len(t, held, 3)
	var pending []string
	for _, k := range held {
		if !k.Active {
			pending = append(pending, k.Kid)
		}
	}
	both(false, "set", pending[0], "--active") // success, then again (already active)
	both(false, "set", "Xq1", "--active")      // unknown
	both(false, "rm", pending[0], "--yes")     // the active key: refused
	both(false, "rm", active.Kid, "--yes")     // success, then not found
	both(true, "list")                         // in clear
	both(true, "add")                          // in clear
	both(true, "set", pending[1], "--active")  // in clear
	both(true, "rm", pending[1], "--yes")      // in clear
	both(false, "list")

	stored := map[string]string{}
	for _, k := range held {
		v, err := tokens.EncodeKey(k)
		require.NoError(t, err)
		stored[k.Kid] = v
	}
	// what the store holds now, read the way the plane reads it
	now, err := b.keys().List(ctx)
	require.NoError(t, err)
	for _, k := range now {
		v, err := tokens.EncodeKey(k)
		require.NoError(t, err)
		stored[k.Kid] = v
	}
	var successes, failures int
	for i, r := range runs {
		if r.code == 0 {
			successes++
		} else {
			failures++
		}
		for _, out := range []string{r.stdout, r.stderr} {
			assert.NotContains(t, out, `"d"`, "run %d", i)
			for kid, v := range stored {
				assert.NotContains(t, out, v, "run %d: %s's PKCS #8", i, kid)
			}
		}
	}
	assert.Positive(t, successes)
	assert.Positive(t, failures)
}
