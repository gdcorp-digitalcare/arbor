package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A dev node lists the variables the .env files define (the node drops the
// reserved ones): the names alone, in file order, never a value.
func TestDotEnvNamesAreWhatTheFilesDefine(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.env")
	b := filepath.Join(dir, "b.env")
	require.NoError(t, os.WriteFile(a, []byte("OPENAI_KEY=sk-1\nexport STRIPE_KEY='x'\n# C=3\nARBOR_SECRET=s\n"), 0o600))
	require.NoError(t, os.WriteFile(b, []byte("OPENAI_KEY=again\nLAST=1\n"), 0o600))
	got := dotEnvNames([]string{"dev", "watch", "--env-file", a, "--env-file", b})
	assert.Equal(t, []string{"OPENAI_KEY", "STRIPE_KEY", "ARBOR_SECRET", "LAST"}, got)
	assert.Empty(t, dotEnvNames([]string{"dev", "--env-file", filepath.Join(dir, "missing.env")}))
}

// --env-refs is a node flag, read from ARBOR_ENV_REFS; a list that names or
// covers a variable the node reserves refuses the boot, naming it.
func TestEnvRefsRefusesAReservedNameAtBoot(t *testing.T) {
	newProject(t, "hello")
	t.Setenv(devPortEnv, "")
	for _, list := range []string{"ARBOR_SECRET", "AWS_*", "A*"} {
		_, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(freePort(t)), "--env-refs", list)
		require.Error(t, err, list)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", list, err)
		assert.Contains(t, err.Error()+errOut, "--env-refs", list)
	}
	t.Setenv("ARBOR_ENV_REFS", "ARBOR_*")
	_, _, err := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(freePort(t)))
	assert.True(t, domain.HasCode(err, "req.invalid"), "the variable is the flag's too: %v", err)
}
