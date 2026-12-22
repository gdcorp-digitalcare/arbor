// Package workflows_test checks the repository's GitHub workflows as files:
// what GitHub decides only when a run starts, decided here first.
package workflows_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const dir = "../../.github/workflows"

type workflow struct {
	Permissions any            `yaml:"permissions"`
	Jobs        map[string]job `yaml:"jobs"`
}

type job struct {
	Permissions any    `yaml:"permissions"`
	Uses        string `yaml:"uses"`
}

var level = map[string]int{"none": 0, "read": 1, "write": 2}

// The scopes a token may carry (GitHub's list), for read-all and write-all.
var scopes = []string{"actions", "attestations", "checks", "contents", "deployments", "discussions", "id-token",
	"issues", "models", "packages", "pages", "pull-requests", "repository-projects", "security-events", "statuses"}

func load(t *testing.T, name string) workflow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	require.NoError(t, err)
	var w workflow
	require.NoError(t, yaml.Unmarshal(b, &w), name)
	return w
}

// grants reads a permissions value: a map of scope to level, or read-all or
// write-all. ok is false when the value is absent.
func grants(t *testing.T, where string, v any) (map[string]int, bool) {
	t.Helper()
	switch p := v.(type) {
	case nil:
		return nil, false
	case string:
		l, found := map[string]int{"read-all": 1, "write-all": 2}[p]
		require.True(t, found, "%s: permissions %q", where, p)
		m := map[string]int{}
		for _, s := range scopes {
			m[s] = l
		}
		return m, true
	case map[string]any:
		m := map[string]int{}
		for s, l := range p {
			name, _ := l.(string)
			n, found := level[name]
			require.True(t, found, "%s: %s: %v", where, s, l)
			m[s] = n
		}
		return m, true
	}
	t.Fatalf("%s: permissions of type %T", where, v)
	return nil, false
}

// A called workflow's jobs get no more than the caller grants, and a job that
// asks for more fails the caller's whole run at its start (startup_failure):
// pull request 673 gave ci.yml's scheduled verdict checks: read, release.yml's
// call to ci.yml did not grant it, and every Release run failed at its start
// for an hour (2026-11-23, pull request 678). So every caller of ci.yml
// grants, in the job that calls it, at least what any job of ci.yml asks for.
func TestEveryCallerOfCIGrantsWhatItsJobsAsk(t *testing.T) {
	ci := load(t, "ci.yml")
	asked := map[string]int{}
	who := map[string]string{}
	ask := func(where string, v any) {
		m, ok := grants(t, where, v)
		if !ok {
			return
		}
		for s, l := range m {
			if l > asked[s] {
				asked[s], who[s] = l, where
			}
		}
	}
	ask("ci.yml", ci.Permissions)
	for name, j := range ci.Jobs {
		ask("ci.yml job "+name, j.Permissions)
	}
	require.NotEmpty(t, asked, "ci.yml asks for no permission: the parse found nothing")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	callers := 0
	for _, e := range entries {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".yml") || strings.HasSuffix(e.Name(), ".yaml")) {
			continue
		}
		w := load(t, e.Name())
		for name, j := range w.Jobs {
			if j.Uses != "./.github/workflows/ci.yml" {
				continue
			}
			callers++
			where := e.Name() + " job " + name
			granted, ok := grants(t, where, j.Permissions)
			if !ok {
				granted, ok = grants(t, e.Name(), w.Permissions)
			}
			require.True(t, ok, "%s calls ci.yml without a permissions block, its own or its workflow's: what it grants is the repository's default, not written here", where)
			var short []string
			for s, l := range asked {
				if granted[s] < l {
					short = append(short, s+": "+names(l)+" (asked by "+who[s]+"), granted "+names(granted[s]))
				}
			}
			sort.Strings(short)
			assert.Empty(t, short, "%s grants less than ci.yml's jobs ask for; every run of %s would fail at its start", where, e.Name())
		}
	}
	require.NotZero(t, callers, "no workflow calls ci.yml: the check found nothing to check")
}

func names(l int) string {
	for n, v := range level {
		if v == l {
			return n
		}
	}
	return "?"
}
