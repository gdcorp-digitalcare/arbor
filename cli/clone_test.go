package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// seedDataDir writes a single node's data directory: two sessions in its
// database and one artifact in its blobs. The store stays open (the node
// "runs") until close is called.
func seedDataDir(t *testing.T, dir string) (close func()) {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(filepath.Join(dir, "arbor.db"))
	require.NoError(t, err)
	at := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"s1", "s2"} {
		require.NoError(t, db.CreateSession(ctx, domain.Session{ID: id, Definition: domain.Definition{App: "hello", Release: "0.1.0", Params: []byte(`{}`)}, Status: domain.SessionRunning, CreatedAt: at}, nil, nil, nil))
	}
	blobs, err := localfs.NewArtifactStore(filepath.Join(dir, "artifacts"), memory.NewIDGen("tmp"))
	require.NoError(t, err)
	_, err = blobs.Put(ctx, "s1", "text/plain", []byte("the brief"), "a1", at)
	require.NoError(t, err)
	closed := false
	return func() {
		if !closed {
			closed = true
			require.NoError(t, db.Close())
		}
	}
}

func sessionsIn(t *testing.T, dir string) []string {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(dir, "arbor.db"))
	require.NoError(t, err)
	defer db.Close()
	ss, err := db.FindSessions(context.Background(), domain.SessionFilter{App: "hello"})
	require.NoError(t, err)
	var ids []string
	for _, s := range ss {
		ids = append(ids, s.ID)
	}
	return ids
}

// arbor admin clone copies a stopped node's database (SQLite's backup) and
// blobs into an empty directory: the copy opens and lists the same
// sessions, and the artifact's bytes are there. A running source is
// refused unless --force; a target that holds a database is refused.
func TestAdminCloneCopiesAStoppedNode(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	stop := seedDataDir(t, src)

	// running: the node's lock beside arbor.db says so
	_, _, err := runArbor(t, "", "admin", "clone", "--data-dir", src, "--to", dst)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "conflict.node_running"), err)
	assert.NoFileExists(t, filepath.Join(dst, "arbor.db"), "nothing copied")

	stop()
	out := mustArbor(t, "admin", "clone", "--data-dir", src, "--to", dst, "--json")
	var res struct {
		From, To string
		Database struct {
			Path  string
			Bytes int64
		}
		Blobs struct {
			Files int
			Bytes int64
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.Equal(t, filepath.Join(dst, "arbor.db"), res.Database.Path)
	assert.Positive(t, res.Database.Bytes)
	assert.Equal(t, 2, res.Blobs.Files, "the artifact's bytes and its metadata")
	assert.Positive(t, res.Blobs.Bytes)

	assert.ElementsMatch(t, []string{"s1", "s2"}, sessionsIn(t, dst))
	blobs, err := localfs.NewArtifactStore(filepath.Join(dst, "artifacts"), memory.NewIDGen("tmp"))
	require.NoError(t, err)
	list, err := blobs.List(context.Background(), "s1")
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, data, err := blobs.Get(context.Background(), "s1", list[0].Ref)
	require.NoError(t, err)
	assert.Equal(t, "the brief", string(data))

	// the target now holds a database: a second clone into it is refused
	_, _, err = runArbor(t, "", "admin", "clone", "--data-dir", src, "--to", dst)
	assert.True(t, domain.HasCode(err, "conflict.clone_target"), err)

	// text output names both parts with their sizes
	out = mustArbor(t, "admin", "clone", "--data-dir", src, "--to", filepath.Join(t.TempDir(), "again"))
	assert.Contains(t, out, "database")
	assert.Contains(t, out, "blobs")
	assert.Contains(t, out, "2 files")
}

// --force copies a running source: the database copy is a consistent
// read (VACUUM INTO under the live WAL).
func TestAdminCloneForceCopiesARunningNode(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	stop := seedDataDir(t, src)
	defer stop()
	out := mustArbor(t, "admin", "clone", "--data-dir", src, "--to", dst, "--force", "--json")
	assert.Contains(t, out, `"forced": true`)
	assert.ElementsMatch(t, []string{"s1", "s2"}, sessionsIn(t, dst))
}

// arbor dev clone --from <env> copies an environment arbor.yaml names a
// data-dir for into the project's local node directory, replacing what the
// local node had; an environment with no data-dir is a node elsewhere,
// which a clone does not reach.
func TestDevCloneCopiesAnEnvironmentsDataDirIntoLocal(t *testing.T) {
	dir, home := newProject(t, "hello")
	src := t.TempDir()
	seedDataDir(t, src)()
	writeFile(t, filepath.Join(dir, "arbor.yaml"), "name: hello\nenvironments:\n  - name: staging\n    host: https://staging.example\n    data-dir: "+src+"\n  - name: prod\n    host: https://prod.example\n")
	writeFile(t, filepath.Join(dir, ".arbor", "port"), strconv.Itoa(freePort(t))+"\n") // nothing answers there: the local node is not running
	local := filepath.Join(home, ".arbor", "projects", "hello")
	require.NoError(t, os.MkdirAll(local, 0o755))
	writeFile(t, filepath.Join(local, "arbor.db"), "an old local database")

	out := mustArbor(t, "dev", "clone", "--from", "staging", "--yes")
	assert.Contains(t, out, local)
	assert.ElementsMatch(t, []string{"s1", "s2"}, sessionsIn(t, local))

	_, _, err := runArbor(t, "", "dev", "clone", "--from", "prod", "--yes")
	assert.True(t, domain.HasCode(err, "req.invalid"), err)

	// the local node running (its lock held) is refused
	db, err := sqlite.Open(filepath.Join(local, "arbor.db"))
	require.NoError(t, err)
	defer db.Close()
	_, _, err = runArbor(t, "", "dev", "clone", "--from", "staging", "--yes")
	assert.True(t, domain.HasCode(err, "conflict.node_running"), err)
}
