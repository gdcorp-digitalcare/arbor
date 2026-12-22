package cli

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// devBlockOf is the dev block of an arbor.yaml's content.
func devBlockOf(t *testing.T, raw string) (devBlock, error) {
	t.Helper()
	var f projectFile
	require.NoError(t, yaml.Unmarshal([]byte(raw), &f))
	return parseDevBlock(&f.Dev)
}

func TestDevBlockReadsEveryKey(t *testing.T) {
	d, err := devBlockOf(t, `
name: hello
dev:
  port: 8899
  ui: http://localhost:5173
  model:
    name: '@cf/qwen/qwen3.8-27b'
    api: chat
    base_url: https://gateway.example/v1
    idle_timeout: 4m
`)
	require.NoError(t, err)
	assert.Equal(t, devBlock{Port: 8899, UI: "http://localhost:5173", Model: devModel{
		Name: "@cf/qwen/qwen3.8-27b", API: "chat", BaseURL: "https://gateway.example/v1", IdleTimeout: "4m"}}, d)

	none, err := devBlockOf(t, "name: hello\n")
	require.NoError(t, err)
	assert.Equal(t, devBlock{}, none, "every key is optional, the block too")
	empty, err := devBlockOf(t, "name: hello\ndev:\n")
	require.NoError(t, err)
	assert.Equal(t, devBlock{}, empty)
}

func TestDevBlockRefusesSecretsUnknownKeysAndBadValues(t *testing.T) {
	for _, tc := range []struct {
		name, block, field, reason string
	}{
		{"api key", "model:\n    api_key: sk-nope", "dev.model.api_key", devSecretReason},
		{"headers", "model:\n    headers:\n      cf-aig-authorization: nope", "dev.model.headers", devSecretReason},
		{"header", "header: x=y", "dev.header", devSecretReason},
		{"token", "token: nope", "dev.token", devSecretReason},
		{"secret deep", "extra:\n    nested:\n      secret: nope", "dev.extra.nested.secret", devSecretReason},
		{"unknown key", "prot: 8899", "dev", ""},
		{"unknown model key", "model:\n    nmae: x", "dev", ""},
		{"wrong type", "port: eighty", "dev", ""},
		{"port range", "port: 70000", "dev.port", ""},
		{"api", "model:\n    api: grpc", "dev.model.api", ""},
		{"idle_timeout", "model:\n    idle_timeout: soon", "dev.model.idle_timeout", ""},
		{"ui", "ui: localhost:5173", "dev.ui", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := devBlockOf(t, "name: hello\ndev:\n  "+tc.block+"\n")
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
			de := domain.As(err)
			require.NotNil(t, de)
			require.NotEmpty(t, de.Details)
			assert.Equal(t, tc.field, de.Details[0].Field)
			if tc.reason != "" {
				assert.Equal(t, tc.reason, de.Reason)
			}
		})
	}
}

func TestLoadProjectRefusesASecretInTheDevBlock(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "arbor.yaml"), "name: hello\ndev:\n  model:\n    api_key: sk-nope\n")
	_, err := loadProject(dir)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.NotContains(t, err.Error(), "sk-nope", "the refusal never repeats the secret")
}

// TestResolveDevPrecedence is arbor dev watch's precedence for every key
// the dev block feeds: the flag on the command line, then the ARBOR_*
// variable, then the dev block, then the built-in default.
func TestResolveDevPrecedence(t *testing.T) {
	block := devBlock{Port: 8899, UI: "http://block:5173", Model: devModel{Name: "block-model", API: "chat", BaseURL: "https://block/v1", IdleTimeout: "4m"}}
	keys := map[string]struct{ env, flag, env2, block, def string }{
		"port":               {devPortEnv, "8001", "8002", "8899", "8787"},
		"ui-dev":             {"ARBOR_UI_DEV", "http://flag:5173", "http://env:5173", "http://block:5173", ""},
		"model":              {"ARBOR_MODEL", "flag-model", "env-model", "block-model", "qwen3.8:27b"},
		"model-api":          {"ARBOR_MODEL_API", "anthropic", "responses", "chat", "responses"},
		"model-base-url":     {"ARBOR_MODEL_BASE_URL", "https://flag/v1", "https://env/v1", "https://block/v1", "http://localhost:11434/v1"},
		"model-idle-timeout": {"ARBOR_MODEL_IDLE_TIMEOUT", "1m", "2m", "4m", "0s"},
	}
	for name, k := range keys {
		for _, level := range []struct {
			level                     string
			flagSet, envSet, blockSet bool
			want                      string
		}{
			{"flag", true, true, true, k.flag},
			{"env", false, true, true, k.env2},
			{"block", false, false, true, k.block},
			{"default", false, false, false, k.def},
		} {
			t.Run(name+"/"+level.level, func(t *testing.T) {
				d := devBlock{}
				if level.blockSet {
					d = block
				}
				flag := func(n string) (devFlag, bool) {
					if n != name {
						return devFlag{}, false
					}
					f := devFlag{Value: k.def, Default: k.def}
					if level.flagSet {
						f.Value, f.Changed = k.flag, true
					}
					return f, true
				}
				getenv := func(v string) string {
					if level.envSet && v == k.env {
						return k.env2
					}
					return ""
				}
				got := resolveDev(d, flag, getenv)
				assert.Equal(t, map[string]string{name: level.want}, got)
			})
		}
	}
}

// TestLocalPortPrecedence is the port every command but dev watch talks to:
// ARBOR_DEV_PORT (this shell's intent), then .arbor/port (the port dev watch
// last recorded, which can be stale), then dev.port, then 8787: dev watch's
// own order with the record between the variable and the configuration.
func TestLocalPortPrecedence(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "arbor.yaml"), "name: hello\n")
	p, err := loadProject(dir)
	require.NoError(t, err)
	t.Setenv(devPortEnv, "")
	assert.Equal(t, 8787, p.localPort(), "nothing names a port")

	writeFile(t, filepath.Join(dir, "arbor.yaml"), "name: hello\ndev:\n  port: 8899\n")
	p, err = loadProject(dir)
	require.NoError(t, err)
	assert.Equal(t, 8899, p.localPort(), "dev.port")

	require.NoError(t, p.setLocalPort(8898))
	assert.Equal(t, 8898, p.localPort(), ".arbor/port over dev.port: the running node wins")
	host, err := p.envHost(localEnv)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:8898", host, "local's host is the same resolution")

	t.Setenv(devPortEnv, "8897")
	assert.Equal(t, 8897, p.localPort(), "ARBOR_DEV_PORT over a stale .arbor/port: the shell's intent wins")
	host, err = p.envHost(localEnv)
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:8897", host, "local's host follows the variable too")

	require.NoError(t, p.clearLocalPort())
	assert.Equal(t, 8897, p.localPort(), "cleared, the variable still over dev.port")
	t.Setenv(devPortEnv, "")
	assert.Equal(t, 8899, p.localPort(), "cleared and unset, dev.port again")
	require.NoError(t, p.clearLocalPort(), "clearing nothing is fine")

	for _, bad := range []string{"x", "0", "70000"} {
		t.Setenv(devPortEnv, bad)
		assert.Equal(t, 8899, p.localPort(), "a variable that names no port is passed over: %q", bad)
	}
}

// TestDevWatchPicksItsPortWithoutReadingTheFile: dev watch's port is the
// flag, ARBOR_DEV_PORT, dev.port, then 8787, never .arbor/port.
func TestDevWatchPicksItsPortWithoutReadingTheFile(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		args      []string
		block     devBlock
		want      int
	}{
		{"flag", "8002", []string{"--port", "8001"}, devBlock{Port: 8899}, 8001},
		{"env", "8002", nil, devBlock{Port: 8899}, 8002},
		{"block", "", nil, devBlock{Port: 8899}, 8899},
		{"default", "", nil, devBlock{}, 8787},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(devPortEnv, tc.env)
			c := newDevWatchCmd(&cliConfig{})
			require.NoError(t, c.ParseFlags(tc.args))
			require.NoError(t, applyDevBlock(c, tc.block))
			got, err := c.Flags().GetInt("port")
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestDevWatchAppliesTheDevBlockBelowFlagsAndVariables(t *testing.T) {
	for _, k := range []string{"ARBOR_MODEL", "ARBOR_MODEL_API", "ARBOR_MODEL_BASE_URL", "ARBOR_MODEL_IDLE_TIMEOUT", "ARBOR_UI_DEV"} {
		t.Setenv(k, "")
	}
	t.Setenv("ARBOR_MODEL_API", "anthropic")
	cfg := &cliConfig{}
	c := newDevWatchCmd(cfg)
	require.NoError(t, c.ParseFlags([]string{"--model", "flag-model"}))
	d := devBlock{Model: devModel{Name: "block-model", API: "chat", BaseURL: "https://block/v1", IdleTimeout: "4m"}}
	require.NoError(t, applyDevBlock(c, d))
	assert.Equal(t, "flag-model", cfg.Model, "the flag wins")
	assert.Equal(t, "anthropic", cfg.ModelAPI, "the variable over the block")
	assert.Equal(t, "https://block/v1", cfg.ModelBaseURL, "the block over the default")
	assert.Equal(t, 4*time.Minute, cfg.ModelIdleTimeout)
}

func TestInitWritesACommentedDevBlockAndIgnoresDotEnv(t *testing.T) {
	dir, _ := newProject(t, "hello")
	raw := readFile(t, filepath.Join(dir, "arbor.yaml"))
	assert.Contains(t, raw, "# dev:")
	assert.Contains(t, raw, "Secrets go in .env")
	p, err := loadProject(dir)
	require.NoError(t, err)
	assert.Equal(t, devBlock{}, p.Dev, "the example is commented out")

	// uncommented, the example is a block the CLI reads
	var lines []string
	in := false
	for _, l := range strings.Split(raw, "\n") {
		if strings.HasPrefix(l, "# dev:") {
			in = true
		}
		if in && strings.HasPrefix(l, "#") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(l, "#"), " "))
		}
	}
	block := strings.ReplaceAll(strings.Join(lines, "\n"), "https://…/v1", "https://gateway.example/v1")
	d, err := devBlockOf(t, "name: hello\n"+block+"\n")
	require.NoError(t, err)
	assert.Equal(t, 8787, d.Port)
	assert.Equal(t, "http://localhost:5173", d.UI)
	assert.Equal(t, "chat", d.Model.API)

	ignore := readFile(t, filepath.Join(dir, ".gitignore"))
	for _, want := range []string{".env", ".arbor/"} {
		assert.Contains(t, strings.Split(ignore, "\n"), want)
	}
	_, err = os.Stat(filepath.Join(dir, ".env"))
	assert.True(t, os.IsNotExist(err), "init writes no .env")
}

func TestDevWatchProxiesTheConsoleToTheViteServer(t *testing.T) {
	t.Setenv("ARBOR_UI_DEV", "")
	dir, _ := newProject(t, "hello")
	port := freePort(t)
	t.Setenv(devPortEnv, strconv.Itoa(port)) // every run below, never 8787
	host := "http://127.0.0.1:" + strconv.Itoa(port)

	_, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(port), "--ui-dev", "http://127.0.0.1:5199")
	require.NoError(t, err, errOut)
	assert.Contains(t, errOut, "Console: "+host+"/ui/ (proxied to http://127.0.0.1:5199)")

	// dev.ui in arbor.yaml does the same when no flag says otherwise
	raw := readFile(t, filepath.Join(dir, "arbor.yaml"))
	writeFile(t, filepath.Join(dir, "arbor.yaml"), raw+"dev:\n  ui: http://127.0.0.1:5198\n")
	_, errOut, err = runArbor(t, "", "dev", "watch", "--once")
	require.NoError(t, err, errOut)
	assert.Contains(t, errOut, "Console: "+host+"/ui/ (proxied to http://127.0.0.1:5198)")

	// without a proxy there is no such line
	writeFile(t, filepath.Join(dir, "arbor.yaml"), raw)
	_, errOut, err = runArbor(t, "", "dev", "watch", "--once")
	require.NoError(t, err, errOut)
	assert.NotContains(t, errOut, "Console:")
}

// healthy is an Arbor node's probe only: a 200 without Server: arbor/ is
// something else (field report finding 1).
func TestHealthyRequiresArborsServerHeader(t *testing.T) {
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(foreign.Close)
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Server", httpapi.ServerHeaderPrefix+"dev")
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(node.Close)
	assert.False(t, healthy(context.Background(), foreign.URL))
	assert.Equal(t, probeForeign, probeNode(context.Background(), foreign.URL))
	assert.True(t, healthy(context.Background(), node.URL))
	assert.Equal(t, probeArbor, probeNode(context.Background(), node.URL))
	assert.Equal(t, probeNone, probeNode(context.Background(), "http://127.0.0.1:"+strconv.Itoa(freePort(t))))
}

// dev watch never adopts a port something else holds: a 200 on /healthz
// with no Server: arbor/ header is refused, exit 6, and no node starts.
func TestDevWatchRefusesAPortHeldByAnotherServer(t *testing.T) {
	newProject(t, "hello")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	t.Setenv(devPortEnv, "")

	_, errOut, err := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(port))
	require.Error(t, err)
	assert.Equal(t, 6, ExitCode(err))
	assert.Equal(t, "unavailable.not_arbor", domain.CodeOf(err))
	assert.Contains(t, err.Error(), "port "+strconv.Itoa(port)+" is held by something that is not an Arbor node")
	assert.NotContains(t, errOut, "local node:")
}

// A node already answering dev watch's port is recorded in .arbor/port too,
// when the file is missing or names another port.
func TestDevWatchRecordsThePortOfANodeAlreadyRunning(t *testing.T) {
	dir, _ := newProject(t, "hello")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", httpapi.ServerHeaderPrefix+"dev")
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, `{"code":"internal","reason":"not this test's"}`, http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	t.Setenv(devPortEnv, "")
	writeFile(t, filepath.Join(dir, ".arbor", "port"), "1\n")

	_, errOut, _ := runArbor(t, "", "dev", "watch", "--once", "--port", strconv.Itoa(port))
	assert.Contains(t, errOut, "(already running)")
	assert.Equal(t, strconv.Itoa(port), strings.TrimSpace(readFile(t, filepath.Join(dir, ".arbor", "port"))))
}

// The dev block's cors (F1): the origins a browser app on another origin
// may call the local node from, below the flag and ARBOR_CORS_ORIGINS.
func TestDevBlockCORSOrigins(t *testing.T) {
	d, err := devBlockOf(t, "name: hello\ndev:\n  cors: [http://localhost:3000, '*']\n")
	require.NoError(t, err)
	assert.Equal(t, []string{"http://localhost:3000", "*"}, d.CORS)

	_, err = devBlockOf(t, "name: hello\ndev:\n  cors: [localhost:3000]\n")
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "dev.cors", de.Details[0].Field)

	for _, tc := range []struct {
		name, env string
		args      []string
		want      []string
	}{
		{"flag", "http://env:1", []string{"--cors-origins", "http://flag:1"}, []string{"http://flag:1"}},
		{"env", "http://env:1,http://env:2", nil, []string{"http://env:1", "http://env:2"}},
		{"block", "", nil, []string{"http://localhost:3000", "*"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARBOR_CORS_ORIGINS", tc.env)
			cfg := &cliConfig{}
			c := newDevWatchCmd(cfg)
			require.NoError(t, c.ParseFlags(tc.args))
			require.NoError(t, applyDevBlock(c, d))
			assert.Equal(t, tc.want, cfg.CORSOrigins)
		})
	}
	t.Run("none", func(t *testing.T) {
		t.Setenv("ARBOR_CORS_ORIGINS", "")
		cfg := &cliConfig{}
		c := newDevWatchCmd(cfg)
		require.NoError(t, c.ParseFlags(nil))
		require.NoError(t, applyDevBlock(c, devBlock{}))
		assert.Empty(t, cfg.CORSOrigins)
	})
}
