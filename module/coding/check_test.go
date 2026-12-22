package coding_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An edit of a file whose language has a check (coding.check.<language>)
// lands when the check passes and is put back when it fails
// (conflict.check_failed: the edit's own check, files.Options.Check), on a node that takes no snapshots (the module
// hands the engine none: the check runs with none).
func TestAnEditRunsItsLanguagesCheck(t *testing.T) {
	f := newShellFixture(t, nil, hosts{})
	f.set.s.Check = map[string]string{"go": "true"}
	require.Nil(t, f.call(t, "p.pass", "open", map[string]any{"repo": "app", "name": "pass"}).Error)
	f.set.s.Check = map[string]string{"go": "exit 3"}
	require.Nil(t, f.call(t, "p.fail", "open", map[string]any{"repo": "app", "name": "fail"}).Error)

	for actor, want := range map[string]string{"p.pass": "", "p.fail": "conflict.check_failed"} {
		read := f.call(t, actor, "read", map[string]any{"path": "calc.go"})
		require.Nil(t, read.Error, actor)
		edit := f.call(t, actor, "edit", map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b", "shown": read.State.Shown["calc.go"]})
		w, err := f.store.Get(context.Background(), actor)
		require.NoError(t, err)
		b, err := os.ReadFile(filepath.Join(w.Clone, "calc.go"))
		require.NoError(t, err)
		if want == "" {
			require.Nil(t, edit.Error, "%s: %+v", actor, edit.Error)
			assert.Contains(t, string(b), "a + b", actor)
			continue
		}
		require.NotNil(t, edit.Error, actor)
		assert.Equal(t, want, edit.Error.Code, actor)
		assert.Contains(t, string(b), "a - b", "%s: the failed check put the edit back", actor)
	}
}
