package cli

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDotEnv(t *testing.T) {
	src := []byte(`
# a comment, and the blank line above are both skipped
FOO=bar
export BAR=baz
QUOTED="has spaces and a # that is not a comment"
SINGLE='no $escapes or "quotes" processed here'
ESCAPED="line one\nline two, a literal backslash: \\, a quote: \""
TRAILING=value   # trailing comment is stripped
EMPTY=
NOEQUALS this line has no equals sign and is skipped
`)
	vars, err := ParseDotEnv(src)
	require.NoError(t, err)
	got := map[string]string{}
	for _, kv := range vars {
		got[kv.Key] = kv.Value
	}
	assert.Equal(t, "bar", got["FOO"])
	assert.Equal(t, "baz", got["BAR"], "a leading \"export \" is stripped")
	assert.Equal(t, "has spaces and a # that is not a comment", got["QUOTED"], "a # inside double quotes is not a comment")
	assert.Equal(t, `no $escapes or "quotes" processed here`, got["SINGLE"], "single quotes: no escape processing")
	assert.Equal(t, "line one\nline two, a literal backslash: \\, a quote: \"", got["ESCAPED"])
	assert.Equal(t, "value", got["TRAILING"], "an unquoted trailing \" #...\" comment is stripped")
	assert.Equal(t, "", got["EMPTY"])
	_, ok := got["NOEQUALS this line has no equals sign and is skipped"]
	assert.False(t, ok)
	assert.Len(t, vars, 7, "NOEQUALS produced no entry")
}

func TestParseDotEnvDuplicateKeysLastWins(t *testing.T) {
	vars, err := ParseDotEnv([]byte("A=1\nA=2\n"))
	require.NoError(t, err)
	require.Len(t, vars, 2)
	n, err := writeTempEnvFile(t, "A=1\nA=2\n")
	require.NoError(t, err)
	t.Setenv("A", "")
	os.Unsetenv("A")
	set, err := loadEnvFile(n)
	require.NoError(t, err)
	assert.Equal(t, 1, set)
	assert.Equal(t, "2", os.Getenv("A"), "the last occurrence in the file wins when applied")
}

// The process environment always wins over the file: a variable already
// set is left alone, never overridden.
func TestLoadEnvFileNeverOverridesTheProcessEnvironment(t *testing.T) {
	t.Setenv("ARBOR_DOTENV_TEST_ALREADY_SET", "from-process")
	path, err := writeTempEnvFile(t, "ARBOR_DOTENV_TEST_ALREADY_SET=from-file\nARBOR_DOTENV_TEST_NEW=from-file\n")
	require.NoError(t, err)
	t.Setenv("ARBOR_DOTENV_TEST_NEW", "")
	os.Unsetenv("ARBOR_DOTENV_TEST_NEW")

	set, err := loadEnvFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, set, "only the variable not already set is counted")
	assert.Equal(t, "from-process", os.Getenv("ARBOR_DOTENV_TEST_ALREADY_SET"), "process env wins")
	assert.Equal(t, "from-file", os.Getenv("ARBOR_DOTENV_TEST_NEW"))
}

func TestResolveEnvFilesPrecedence(t *testing.T) {
	// No flag, no env, no .env in a scratch directory: nothing to load.
	dir := t.TempDir()
	wd, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(wd) })

	files, explicit := resolveEnvFiles(nil)
	assert.Empty(t, files)
	assert.False(t, explicit)

	// A default .env, when present and nothing else names one.
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("X=1\n"), 0o600))
	files, explicit = resolveEnvFiles(nil)
	assert.Equal(t, []string{".env"}, files)
	assert.False(t, explicit, "a defaulted .env is not explicit: missing is fine")

	// ARBOR_ENV_FILE overrides the default.
	t.Setenv("ARBOR_ENV_FILE", "named.env")
	files, explicit = resolveEnvFiles(nil)
	assert.Equal(t, []string{"named.env"}, files)
	assert.True(t, explicit)

	// --env-file (repeatable) overrides ARBOR_ENV_FILE.
	files, explicit = resolveEnvFiles([]string{"serve", "--env-file", "a.env", "--env-file=b.env"})
	assert.Equal(t, []string{"a.env", "b.env"}, files)
	assert.True(t, explicit)
}

// An explicit --env-file that cannot be read is an error (loadDotEnvFiles
// propagates it); a defaulted .env that does not exist is silently skipped.
func TestLoadDotEnvFilesExplicitMissingFileErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	err := loadDotEnvFiles([]string{"serve", "--env-file", "/does/not/exist.env"}, logger)
	assert.Error(t, err)

	dir := t.TempDir()
	wd, err2 := os.Getwd()
	require.NoError(t, err2)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(wd) })
	assert.NoError(t, loadDotEnvFiles(nil, logger), "no .env here: silently nothing to load")
}

// loadDotEnvFiles logs one INFO line per file, naming it and the count of
// variables it set, and never the values.
func TestLoadDotEnvFilesLogsFileAndCountNotValues(t *testing.T) {
	path, err := writeTempEnvFile(t, "ARBOR_DOTENV_TEST_LOGGED=super-secret-value\n")
	require.NoError(t, err)
	t.Setenv("ARBOR_DOTENV_TEST_LOGGED", "")
	os.Unsetenv("ARBOR_DOTENV_TEST_LOGGED")

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	require.NoError(t, loadDotEnvFiles([]string{"serve", "--env-file", path}, logger))
	out := buf.String()
	assert.Contains(t, out, path)
	assert.Contains(t, out, "vars_set=1")
	assert.NotContains(t, out, "super-secret-value")
}

// serve, node and run are long-running: the one line loadDotEnvFiles logs
// per file is worth an INFO there, and shows up on the default handler
// (Main's, level Info).
func TestDotEnvLogLevelInfoForLongRunningCommands(t *testing.T) {
	for _, args := range [][]string{
		{"serve"}, {"serve", "--listen", ":8080"},
		{"node"},
		{"run", "examples/seed/01-ping"},
		{"--data-dir", "/tmp/x", "serve"}, // a value-taking global flag before the subcommand
	} {
		assert.Equal(t, slog.LevelInfo, dotEnvLogLevel(args), "%v", args)
	}
}

// Every other subcommand — client, admin (including bootstrap), seed,
// soak, trace, or no recognized subcommand at all — logs at DEBUG, which
// the default handler drops: no line on every short client-command
// invocation that happens to find a .env.
func TestDotEnvLogLevelDebugForEverythingElse(t *testing.T) {
	for _, args := range [][]string{
		{"client", "session"},
		{"admin", "bootstrap"},
		{"seed"},
		{"soak"},
		{"trace", "session", "s1"},
		nil,
		{"--secret", "s", "admin", "bootstrap"}, // a value-taking global flag before the subcommand
	} {
		assert.Equal(t, slog.LevelDebug, dotEnvLogLevel(args), "%v", args)
	}
}

// End to end: the default handler (nil options, like Main's) prints the
// line for serve but not for a client command, over the same file.
func TestLoadDotEnvFilesQuietForClientCommandsOnTheDefaultHandler(t *testing.T) {
	path, err := writeTempEnvFile(t, "ARBOR_DOTENV_TEST_QUIET=1\n")
	require.NoError(t, err)
	t.Setenv("ARBOR_DOTENV_TEST_QUIET", "")
	os.Unsetenv("ARBOR_DOTENV_TEST_QUIET")

	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil)) // default level: Info
	require.NoError(t, loadDotEnvFiles([]string{"client", "session", "--env-file", path}, logger))
	assert.Empty(t, buf.String(), "a client command stays quiet on the default handler")

	os.Unsetenv("ARBOR_DOTENV_TEST_QUIET")
	buf.Reset()
	require.NoError(t, loadDotEnvFiles([]string{"serve", "--env-file", path}, logger))
	assert.Contains(t, buf.String(), "loaded env file", "serve still logs it")
	assert.Contains(t, buf.String(), "level=INFO")
}

func writeTempEnvFile(t *testing.T, content string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// Inside a project, a command run from a subdirectory loads the working
// directory's .env and then the project root's: the process environment
// wins over both, and the first file to set a variable wins.
func TestLoadDotEnvFilesAddsTheProjectRootsDotEnv(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir()) // as the working directory reports it (/private/var on macOS)
	require.NoError(t, err)
	sub := filepath.Join(root, "src", "deep")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "arbor.yaml"), []byte("name: hello\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env"),
		[]byte("ARBOR_DOTENV_TEST_ROOT=root\nARBOR_DOTENV_TEST_BOTH=root\nARBOR_DOTENV_TEST_PROC=root\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sub, ".env"), []byte("ARBOR_DOTENV_TEST_BOTH=here\n"), 0o600))
	for _, k := range []string{"ARBOR_DOTENV_TEST_ROOT", "ARBOR_DOTENV_TEST_BOTH", "ARBOR_ENV_FILE"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("ARBOR_DOTENV_TEST_PROC", "process")
	t.Chdir(sub)

	files, explicit := resolveEnvFiles(nil)
	assert.Equal(t, []string{".env", filepath.Join(root, ".env")}, files)
	assert.False(t, explicit)

	require.NoError(t, loadDotEnvFiles(nil, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))))
	assert.Equal(t, "root", os.Getenv("ARBOR_DOTENV_TEST_ROOT"), "the root's .env is loaded")
	assert.Equal(t, "here", os.Getenv("ARBOR_DOTENV_TEST_BOTH"), "the working directory's first: the first file to set a variable wins")
	assert.Equal(t, "process", os.Getenv("ARBOR_DOTENV_TEST_PROC"), "the process environment wins")

	// at the root itself the root's .env is the working directory's, loaded once
	t.Chdir(root)
	files, _ = resolveEnvFiles(nil)
	assert.Equal(t, []string{".env"}, files)

	// a subdirectory with no .env of its own still gets the root's
	bare := filepath.Join(root, "bare")
	require.NoError(t, os.MkdirAll(bare, 0o755))
	t.Chdir(bare)
	files, _ = resolveEnvFiles(nil)
	assert.Equal(t, []string{filepath.Join(root, ".env")}, files)

	// --env-file names the files: nothing is added
	files, explicit = resolveEnvFiles([]string{"--env-file", "a.env"})
	assert.Equal(t, []string{"a.env"}, files)
	assert.True(t, explicit)
}
