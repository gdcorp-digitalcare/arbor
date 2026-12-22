package localfs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/artifacttest"
	"github.com/loaapp/arbor/store/localfs"
	"github.com/loaapp/arbor/store/memory"
)

func TestArtifactStore_Contract(t *testing.T) {
	artifacttest.Run(t, func(t *testing.T) domain.ArtifactStore {
		s, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
		require.NoError(t, err)
		return s
	})
}

// The failure modes, over a root directory that goes away: the directory
// is moved aside and a file stands in its place, so every write fails
// (even for root, which permissions would not stop); moving it back
// recovers.
func TestArtifactStore_Faults(t *testing.T) {
	artifacttest.RunFaults(t, func(t *testing.T) (domain.ArtifactStore, func(bool)) {
		root := filepath.Join(t.TempDir(), "artifacts")
		s, err := localfs.NewArtifactStore(root, memory.NewIDGen("tmp"))
		require.NoError(t, err)
		return s, func(failing bool) {
			if failing {
				require.NoError(t, os.Rename(root, root+".away"))
				require.NoError(t, os.WriteFile(root, []byte("not a directory"), 0o644))
				return
			}
			require.NoError(t, os.Remove(root))
			require.NoError(t, os.Rename(root+".away", root))
		}
	})
}

func TestArtifactStore_RejectsTraversal(t *testing.T) {
	s, err := localfs.NewArtifactStore(t.TempDir(), memory.NewIDGen("tmp"))
	require.NoError(t, err)
	_, err = s.Put(t.Context(), "../escape", "text/plain", []byte("x"), "x", artifacttest.T0())
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams))
	_, _, err = s.Get(t.Context(), "s1", "../../etc/passwd")
	require.True(t, domain.HasCode(err, "not_found.artifact"))
}
