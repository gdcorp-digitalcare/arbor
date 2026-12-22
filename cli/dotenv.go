package cli

// dotenv.go is a minimal .env loader (no third-party dependency), used by
// Main (root.go) to fill the process environment before newRoot() builds
// the cobra command tree.
//
// Ordering matters and is easy to get backwards: cobra flag defaults such
// as pf.StringVar(&cfg.PostgresURL, "postgres", envOr("ARBOR_POSTGRES_URL",
// ...), ...) in newRoot() call envOr — which reads os.Getenv — exactly
// once, when the flag is registered. That happens inside newRoot(), before
// cobra ever parses argv. So a dotenv file's variables must already be in
// the process environment by the time newRoot() runs, not merely by the
// time the command's RunE executes; loading it from inside a RunE, or from
// a PersistentPreRunE, would be too late for every envOr(...) default
// above it. This is also why --env-file cannot be an ordinary cobra flag:
// cobra does not exist yet when it needs to be read. Main instead
// pre-scans the raw args for "--env-file" (and "--env-file=...", repeated)
// the same way cobra would, before calling newRoot(). --env-file is also
// registered as a real (inert) flag in newRoot() purely so --help documents
// it and cobra does not reject it as unknown; by the time cobra sees it,
// loadDotEnvFiles has already acted on it.
//
// By default the files are the working directory's .env and, when the
// working directory is inside a project (arbor.yaml upward) rooted in a
// directory above it, the project root's .env after it: a command run from
// a subdirectory of the project sees the same variables as one run at its
// root. Finding the root here is a plain upward stat, before cobra exists.
//
// The one load happens once, in Main, which "arbor serve", "arbor node",
// "arbor run" and "arbor admin bootstrap" all go through (they are
// subcommands of the one root built by newRoot()).
//
// The one line it logs per file is worth an INFO for the long-running
// commands (serve, node, run) but would otherwise print on every short
// session/admin/seed/soak/trace invocation that happens to have a .env
// around; those log it at DEBUG instead, which the default handler (Main's
// slog.NewTextHandler(os.Stderr, nil), level Info) silently drops. Which
// one applies is decided by pre-scanning argv for the subcommand name, the
// same way envFilesFromArgs pre-scans for --env-file above: cobra has not
// parsed anything yet at this point either.

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaapp/arbor/usecase"
)

// longRunningSubcommands are the top-level commands that run until
// stopped (serve a node, or follow a session to completion): one INFO
// line at start, naming what filled the environment, costs nothing. Every
// other subcommand — the project's commands, admin, seed, soak, trace, or no
// recognized subcommand at all — logs the same line at DEBUG.
var longRunningSubcommands = map[string]bool{"serve": true, "node": true, "run": true}

// rootPersistentValueFlags are this root's persistent flags that take the
// next argv token as their value (as opposed to a bool flag, or
// "--flag=value", which already carries its value in one token). Used only
// to skip past them while pre-scanning for the subcommand name below; an
// unrecognized or unknown flag is assumed to take no value, which is fine
// since this only ever picks a log level.
var rootPersistentValueFlags = map[string]bool{
	"--env-file": true, "--postgres": true, "--redis": true, "--otlp": true,
	"--store": true, "--ephemeral": true, "--data-dir": true, "--secret": true,
	"--auth": true, "--server": true, "--token": true, "--ca": true, "--env": true,
}

// subcommandFromArgs pre-scans argv for the first top-level subcommand
// name, skipping recognized persistent flags (and the value a
// rootPersistentValueFlags one takes), before cobra parses anything.
func subcommandFromArgs(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "":
			continue
		case strings.HasPrefix(a, "-") && strings.Contains(a, "="):
			continue // --flag=value: one token, no value to skip separately
		case strings.HasPrefix(a, "-"):
			if rootPersistentValueFlags[a] {
				i++
			}
			continue
		default:
			return a
		}
	}
	return ""
}

// dotEnvLogLevel is the level loadDotEnvFiles logs at for this invocation.
func dotEnvLogLevel(args []string) slog.Level {
	if longRunningSubcommands[subcommandFromArgs(args)] {
		return slog.LevelInfo
	}
	return slog.LevelDebug
}

// envFileFlagName is the repeatable flag naming a dotenv file to load.
const envFileFlagName = "--env-file"

// envFileEnvVar is the fallback env var naming one, used only when no
// --env-file was given on argv.
const envFileEnvVar = "ARBOR_ENV_FILE"

// defaultEnvFile is loaded when neither --env-file nor ARBOR_ENV_FILE name
// one, and it exists in the working directory; inside a project whose root
// is a directory above, the root's is loaded after it (the first file to set
// a variable wins, and the process environment over both).
const defaultEnvFile = ".env"

// envFilesFromArgs pre-scans argv for repeatable --env-file / --env-file=X,
// the same two forms cobra would accept for a StringArrayVar, without
// needing cobra (see the package comment for why).
func envFilesFromArgs(args []string) []string {
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == envFileFlagName:
			if i+1 < len(args) {
				files = append(files, args[i+1])
				i++
			}
		case strings.HasPrefix(a, envFileFlagName+"="):
			files = append(files, strings.TrimPrefix(a, envFileFlagName+"="))
		}
	}
	return files
}

// resolveEnvFiles is the dotenv files to load, in order, and whether they
// were named explicitly (--env-file or ARBOR_ENV_FILE) rather than
// defaulted. An explicit file that cannot be read is an error; a defaulted
// ".env" that does not exist is silently skipped.
func resolveEnvFiles(args []string) (files []string, explicit bool) {
	files = envFilesFromArgs(args)
	if len(files) == 0 {
		if v := os.Getenv(envFileEnvVar); v != "" {
			for _, f := range strings.Split(v, ",") {
				if f = strings.TrimSpace(f); f != "" {
					files = append(files, f)
				}
			}
		}
	}
	if len(files) > 0 {
		return files, true
	}
	if _, err := os.Stat(defaultEnvFile); err == nil {
		files = append(files, defaultEnvFile)
	}
	if root := projectRootAbove(); root != "" {
		if _, err := os.Stat(filepath.Join(root, defaultEnvFile)); err == nil {
			files = append(files, filepath.Join(root, defaultEnvFile))
		}
	}
	return files, false
}

// projectRootAbove is the directory of the nearest arbor.yaml above the
// working directory, when it is not the working directory itself ("" when
// there is none). It only looks for the file: a project arbor.yaml that does
// not load is the command's to report, not the .env loader's.
func projectRootAbove() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	for dir := wd; ; {
		if _, err := os.Stat(filepath.Join(dir, usecase.ProjectFile)); err == nil {
			if dir == wd {
				return ""
			}
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// loadDotEnvFiles resolves and loads every dotenv file for this run. It
// must run before newRoot() (see the package comment). A variable already
// in the process environment is left alone: the process environment always
// wins over the file. One INFO line is logged per file loaded, naming the
// file and the count of variables it actually set — never the values.
func loadDotEnvFiles(args []string, logger *slog.Logger) error {
	files, explicit := resolveEnvFiles(args)
	level := dotEnvLogLevel(args)
	for _, f := range files {
		n, err := loadEnvFile(f)
		if err != nil {
			if !explicit && os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("env-file %s: %w", f, err)
		}
		logger.Log(context.Background(), level, "loaded env file", "file", f, "vars_set", n)
	}
	return nil
}

// dotEnvNames is the names the run's .env files define, in file order and
// once each, never a value (a file that cannot be read or parsed names
// none: loadDotEnvFiles has reported it). A --dev node lists them as the
// variables an app's reference may read (arbor.WithDevEnvRefs); the node
// drops the ones it reserves.
func dotEnvNames(args []string) []string {
	files, _ := resolveEnvFiles(args)
	var names []string
	seen := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		vars, err := ParseDotEnv(data)
		if err != nil {
			continue
		}
		for _, kv := range vars {
			if !seen[kv.Key] {
				seen[kv.Key] = true
				names = append(names, kv.Key)
			}
		}
	}
	return names
}

// loadEnvFile parses one dotenv file and sets every variable it names that
// is not already in the process environment, returning how many it set.
func loadEnvFile(path string) (set int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	vars, err := ParseDotEnv(data)
	if err != nil {
		return 0, fmt.Errorf("parse: %w", err)
	}
	// A key repeated in the file has its last value win; resolved first, so
	// that applying it below never mistakes one of this file's own earlier
	// Setenv calls for "already set" by the existence check.
	resolved := map[string]string{}
	order := make([]string, 0, len(vars))
	for _, kv := range vars {
		if _, seen := resolved[kv.Key]; !seen {
			order = append(order, kv.Key)
		}
		resolved[kv.Key] = kv.Value
	}
	for _, k := range order {
		if _, exists := os.LookupEnv(k); exists {
			continue
		}
		if err := os.Setenv(k, resolved[k]); err != nil {
			return set, err
		}
		set++
	}
	return set, nil
}

// EnvVar is one KEY=value pair parsed from a dotenv file, in file order.
type EnvVar struct {
	Key, Value string
}

// ParseDotEnv parses .env-style content: KEY=value, KEY="quoted value"
// (backslash-escaped \" \\ \n \t inside double quotes), KEY='literal value'
// (no escapes), an optional leading "export " on any line, "#" line
// comments, and blank lines. An unquoted value may end in a " #..."
// trailing comment. A line with no "=" is skipped. Duplicate keys are all
// returned, in file order; the last one for a key wins when applied
// (loadEnvFile applies them in order). This is the whole parser — no
// third-party dependency.
func ParseDotEnv(data []byte) ([]EnvVar, error) {
	var out []EnvVar
	sc := bufio.NewScanner(bytes.NewReader(data))
	for lineNo := 1; sc.Scan(); lineNo++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if key == "" {
			continue
		}
		val, err := parseDotEnvValue(strings.TrimSpace(line[eq+1:]))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}
		out = append(out, EnvVar{Key: key, Value: val})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// parseDotEnvValue strips and unescapes one value as ParseDotEnv documents.
func parseDotEnvValue(v string) (string, error) {
	switch {
	case len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"':
		return unescapeDoubleQuoted(v[1 : len(v)-1])
	case len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'':
		return v[1 : len(v)-1], nil
	default:
		if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimRight(v[:i], " \t")
		}
		return v, nil
	}
}

// unescapeDoubleQuoted processes \" \\ \n \t \$ inside a double-quoted
// value; any other backslash is kept literally.
func unescapeDoubleQuoted(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i == len(s)-1 {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '$':
			b.WriteByte('$')
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String(), nil
}
