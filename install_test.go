package arbor

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/script/build"
)

// An install is told from where the binary resolved to and where the SDK
// is: a Homebrew Cellar, a checkout's sdk/, anything else.
func TestInstallIsToldFromTheExecutableAndTheSDK(t *testing.T) {
	checkout := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(checkout, "sdk", "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "sdk", "package.json"), []byte("{}"), 0o644))
	cache := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(cache, "abc123", "src"), 0o755))

	for _, tc := range []struct {
		name, exe, sdk string
		want           build.Install
	}{
		{"cellar on Apple silicon", "/opt/homebrew/Cellar/arbor/0.2.1/bin/arbor", filepath.Join(cache, "abc123", "src", "index.ts"), build.InstallHomebrew},
		{"cellar on Intel", "/usr/local/Cellar/arbor/0.2.1/bin/arbor", "", build.InstallHomebrew},
		{"cellar over a checkout", "/opt/homebrew/Cellar/arbor/0.2.1/bin/arbor", filepath.Join(checkout, "sdk", "src", "index.ts"), build.InstallHomebrew},
		{"checkout by its entry", "/home/me/bin/arbor", filepath.Join(checkout, "sdk", "src", "index.ts"), build.InstallCheckout},
		{"checkout by its directory", "/home/me/bin/arbor", filepath.Join(checkout, "sdk"), build.InstallCheckout},
		{"the embedded SDK's copy", "/home/me/bin/arbor", filepath.Join(cache, "abc123", "src", "index.ts"), build.InstallOther},
		{"a symlink in bin is not a cellar", "/opt/homebrew/bin/arbor", "", build.InstallOther},
		{"no SDK", "/usr/local/bin/arbor", "", build.InstallOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, installOf(tc.exe, tc.sdk))
		})
	}
}

// WithInstall is what a test injects, so none depends on where its binary
// lives.
func TestWithInstallReplacesTheProcessesOwn(t *testing.T) {
	var d Deps
	WithInstall(build.InstallHomebrew)(&d)
	require.NotNil(t, d.Install)
	assert.Equal(t, build.InstallHomebrew, *d.Install)
}

// logRecorder is a slog handler that keeps each line's level and message and
// says when one arrives.
type logRecorder struct {
	mu    sync.Mutex
	lines []recordedLine
	ch    chan struct{}
}

type recordedLine struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

func newLogRecorder() *logRecorder { return &logRecorder{ch: make(chan struct{}, 16)} }

func (h *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *logRecorder) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h *logRecorder) WithGroup(string) slog.Handler            { return h }
func (h *logRecorder) Handle(_ context.Context, r slog.Record) error {
	l := recordedLine{level: r.Level, msg: r.Message, attrs: map[string]string{}}
	r.Attrs(func(a slog.Attr) bool { l.attrs[a.Key] = a.Value.String(); return true })
	h.mu.Lock()
	h.lines = append(h.lines, l)
	h.mu.Unlock()
	h.ch <- struct{}{}
	return nil
}

func (h *logRecorder) snapshot() []recordedLine {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]recordedLine(nil), h.lines...)
}

// probeWith runs a probe over a fake tsc that prints version, and waits for
// the line that says it is available (the probe's last log after it ran the tsc).
func probeWith(t *testing.T, version string) (*typecheckProbe, *logRecorder) {
	t.Helper()
	bins := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bins, "tsc"), []byte("#!/bin/sh\necho 'Version "+version+"'\n"), 0o755))
	rec := newLogRecorder()
	p := newTypecheckProbe(context.Background(), slog.New(rec), "", func() []string { return []string{bins} }, build.InstallOther)
	for done := false; !done; {
		select {
		case <-rec.ch:
			for _, l := range rec.snapshot() {
				done = done || strings.HasPrefix(l.msg, "typecheck available")
			}
		case <-time.After(30 * time.Second): // a hang guard
			t.Fatal("the probe never logged the tsc's version")
		}
	}
	return p, rec
}

// A tsc of another major than the SDK's pin is warned of once, naming both
// versions; the probe still says it is available.
func TestTheProbeWarnsOfAnotherMajorThanTheSDKs(t *testing.T) {
	p, rec := probeWith(t, "5.9.3")
	var warns []recordedLine
	for _, l := range rec.snapshot() {
		if l.level == slog.LevelWarn {
			warns = append(warns, l)
		}
	}
	require.Len(t, warns, 1, "%+v", rec.snapshot())
	assert.Contains(t, warns[0].msg, "5.9.3")
	assert.Contains(t, warns[0].msg, build.SDKTypeScript)
	assert.Contains(t, warns[0].msg, "type errors may differ")
	assert.True(t, p.Reflect().Available, "it refuses nothing")
}

// The same major is not warned of.
func TestTheProbeDoesNotWarnOfTheSameMajor(t *testing.T) {
	p, rec := probeWith(t, "7.4.0")
	for _, l := range rec.snapshot() {
		assert.NotEqual(t, slog.LevelWarn, l.level, l.msg)
	}
	assert.Equal(t, "Version 7.4.0", p.Reflect().TSC.Version)
}
