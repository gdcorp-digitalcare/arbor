package coding_test

// The workspace engine refuses a push whose repository's own configuration
// steers where git goes (workspace v0.11.1: conflict.git_config, the key in
// the reason), before any credential is carried. A command of the workspace
// can write its clone's configuration, and the shared mirror's: ws_push is
// refused at the ask, with no person asked and nothing sent, and the other
// repository the key points at is never reached.

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestWsPushOfASteeredConfigurationIsRefusedAndReachesNothingElse(t *testing.T) {
	cases := []struct {
		name  string
		steer func(t *testing.T, f *pushFixture, other string)
		key   string
	}{
		{"the clone's pushurl", func(t *testing.T, f *pushFixture, other string) {
			git(t, f.clone(t), "config", "remote.origin.pushurl", other)
		}, "pushurl"},
		{"the clone's insteadOf", func(t *testing.T, f *pushFixture, other string) {
			git(t, f.clone(t), "config", "url."+other+".insteadOf", f.remote)
		}, "insteadof"},
		{"the mirror's pushurl", func(t *testing.T, f *pushFixture, other string) {
			git(t, f.m.Git().MirrorPath(f.remote), "config", "remote.origin.pushurl", other)
		}, "pushurl"},
		{"the mirror's insteadOf", func(t *testing.T, f *pushFixture, other string) {
			git(t, f.m.Git().MirrorPath(f.remote), "config", "url."+other+".insteadOf", f.remote)
		}, "insteadof"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newPushFixture(t)
			other := bareRemote(t)
			otherRefs := git(t, other, "for-each-ref")
			f.workspaceCommit(t, "one.txt")
			c.steer(t, f, other)

			_, h, err := f.pushAs(t, "c1", `{}`, "")
			require.Error(t, err)
			_, held := domain.AsHold(err)
			assert.False(t, held, "no person is asked about a push that will be refused")
			de := domain.As(err)
			require.NotNil(t, de, "%v", err)
			assert.Equal(t, "conflict.git_config", de.Code)
			assert.Contains(t, strings.ToLower(de.Reason), c.key, "the reason names the key")
			assert.Empty(t, h.sends)
			_, remembered, rerr := f.store.Approval(context.Background(), f.ref.ID, "push:p.w1")
			require.NoError(t, rerr)
			assert.False(t, remembered)

			assert.Equal(t, otherRefs, git(t, other, "for-each-ref"), "the other repository was never reached")
			assert.Empty(t, git(t, other, "branch", "--list", pushBranch))
			assert.Empty(t, git(t, f.remote, "branch", "--list", pushBranch), "nor was the remote asked for")
		})
	}
}
