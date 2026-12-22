package coding

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The runtime directory (docs/2026-11-09-design-coding-tools.md, "The runtime
// directory"): each workspace has a short directory of its own under the
// node's runtime root (Deps.Runtime, under /tmp: a Unix socket's path is at
// most 104 bytes on macOS), named by runtimeKey of its actor. It holds the
// actor file (ActorFile, written first), the proxy's socket, the published
// ports, the commands' temporary files and their spill files
// (out/cmd-*.log). The engine's close removes what it made but out/, and
// does not wait for a foreground command it killed, so the module removes a
// key only under keyGuard: at a session's removal (its archive or its
// purge), and at the node's start (sweepRuntime) when no open or forked row
// is named by its actor file.

// RuntimeMargin is how recently anything in a workspace's runtime directory
// may have changed for the directory to be kept: a command that was killed
// and not waited for, or an open on another node that placed its directory
// and has not recorded its row yet, has touched it within the margin.
const RuntimeMargin = 10 * time.Minute

// RuntimeDirFile is the file in the coding home that holds the path of the
// node's runtime root, written at the node's start: where an operator finds
// the workspaces' short directories.
const RuntimeDirFile = "runtime-dir"

// ActorFile is the file in a workspace's runtime directory that holds its
// actor's id and nothing else: what the start's sweep asks the store about.
const ActorFile = "actor"

// proxySocket is the proxy's socket in a workspace's runtime directory
// (the workspace module's engine/proxy: socketDir/proxy.sock).
const proxySocket = "proxy.sock"

// RuntimeRoot is the node's runtime root: where each workspace's short
// directory lives ("" on a node without git or a runtime).
func (m *Module) RuntimeRoot() string {
	if m.d.Git == nil && m.d.Runtime == "" {
		return ""
	}
	return m.runtimeBase()
}

// announceRuntime writes RuntimeDirFile in the coding home, holding the
// runtime root's path, and logs it once. A failure is logged and never
// stops the node.
func (m *Module) announceRuntime(ctx context.Context) {
	g, root := m.d.Git, m.RuntimeRoot()
	if g == nil || root == "" {
		return
	}
	path := filepath.Join(g.Home(), RuntimeDirFile)
	if err := os.MkdirAll(g.Home(), 0o700); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the coding home could not be made", slog.String("home", g.Home()), slog.Any("error", err))
		return
	}
	if err := os.WriteFile(path, []byte(root+"\n"), 0o600); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the runtime directory's path could not be written", slog.String("file", path), slog.Any("error", err))
		return
	}
	m.d.Logger.InfoContext(ctx, "coding: the workspaces' runtime directories", slog.String("root", root), slog.String("file", path))
}

// keyGuard says why the runtime directory dir must be kept, "" when it may
// be removed; absent says there is no such directory (nothing to keep or
// remove). It never follows a link: dir is read with Lstat and walked with
// filepath.WalkDir, which follows none.
func keyGuard(dir string, now time.Time) (reason string, absent bool) {
	fi, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return "", true
	}
	if err != nil {
		return "it could not be read: " + err.Error(), false
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return "it is a symbolic link", false
	}
	if !fi.IsDir() {
		return "it is not a directory", false
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		return fmt.Sprintf("its mode is %#o, not 0700", perm), false
	}
	if why := notOurs(fi); why != "" {
		return why, false
	}
	if answers(filepath.Join(dir, proxySocket)) {
		return "its proxy socket answers", false
	}
	newest, err := newestChange(dir)
	if err != nil {
		return "it could not be walked: " + err.Error(), false
	}
	if newest.After(now.Add(-RuntimeMargin)) {
		return fmt.Sprintf("something in it changed within %s", RuntimeMargin), false
	}
	return "", false
}

// notOurs says why fi is not this process's user's, "" when it is.
func notOurs(fi fs.FileInfo) string {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return "its owner could not be read"
	}
	if uid := os.Getuid(); int(st.Uid) != uid {
		return fmt.Sprintf("it is owned by uid %d, not this node's %d", st.Uid, uid)
	}
	return ""
}

// answers says a Unix socket at path accepts a connection.
func answers(path string) bool {
	if _, err := os.Lstat(path); err != nil {
		return false
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// newestChange is the newest modification time of dir and everything under
// it, links not followed.
func newestChange(dir string) (time.Time, error) {
	var newest time.Time
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil // gone while walked
			}
			return err
		}
		if t := info.ModTime(); t.After(newest) {
			newest = t
		}
		return nil
	})
	return newest, err
}

// removeKey removes the runtime directory of key under the runtime root
// when keyGuard lets it: removed says it did, kept why it did not ("" and
// false: there was none). The root itself must be a plain directory.
func (m *Module) removeKey(key string, now time.Time) (removed bool, kept string, err error) {
	root := m.RuntimeRoot()
	if root == "" || key == "" || filepath.Base(key) != key {
		return false, "", nil
	}
	rfi, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return false, "", nil
	}
	if err != nil {
		return false, "", domain.Unavailable("coding: the runtime root", err)
	}
	if rfi.Mode()&fs.ModeSymlink != 0 || !rfi.IsDir() {
		return false, "the runtime root is not a plain directory", nil
	}
	dir := filepath.Join(root, key)
	reason, absent := keyGuard(dir, now)
	if absent {
		return false, "", nil
	}
	if reason != "" {
		return false, reason, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return false, "", domain.Unavailable("coding: remove a workspace's runtime directory", err)
	}
	return true, "", nil
}

// removeEndedRuntime removes actor's runtime directory after its engine's
// Close answered nil, the engine's word that nothing of the workspace it can
// reach still runs: the guard of removeKey (age, a socket that answers) is
// for what no engine vouches for. A failure is logged and left to the sweep.
func (m *Module) removeEndedRuntime(ctx context.Context, actor string) {
	root, key := m.RuntimeRoot(), runtimeKey(actor)
	if root == "" {
		return
	}
	if rfi, err := os.Lstat(root); err != nil || rfi.Mode()&fs.ModeSymlink != 0 || !rfi.IsDir() {
		return
	}
	if err := os.RemoveAll(filepath.Join(root, key)); err != nil {
		m.d.Logger.WarnContext(ctx, "coding: a workspace's runtime directory was left for the next start's sweep",
			slog.String("workspace", actor), slog.String("key", key), slog.Any("error", err))
	}
}

// removeRuntimeOf removes, at a session's removal, the runtime directory of
// each of ws under keyGuard; one kept is logged as left for the next start's
// sweep. It never fails the removal.
func (m *Module) removeRuntimeOf(ctx context.Context, session string, ws []Workspace) {
	now := m.d.Clock.Now()
	for _, w := range ws {
		key := runtimeKey(w.Actor)
		_, kept, err := m.removeKey(key, now)
		switch {
		case err != nil:
			m.d.Logger.WarnContext(ctx, "coding: a workspace's runtime directory was left for the next start's sweep",
				slog.String("session", session), slog.String("key", key), slog.Any("error", err))
		case kept != "":
			m.d.Logger.InfoContext(ctx, "coding: a workspace's runtime directory was left for the next start's sweep",
				slog.String("session", session), slog.String("key", key), slog.String("why", kept))
		}
	}
}

// writeActorFile writes ActorFile in dir holding actor's id (mode 0600),
// unless one is there. A command in the sandbox can alter this file only
// toward keeping the directory: a forged id naming a live workspace keeps
// it, and removing or garbling the file makes the key rowless, which still
// needs the silent socket and the age margin before it goes. So it is
// trusted for nothing but the sweep's "has a row" question.
func writeActorFile(dir, actor string) error {
	f, err := os.OpenFile(filepath.Join(dir, ActorFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(actor); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// maxActorFile is the most of an actor file the sweep reads: an id is far
// shorter.
const maxActorFile = 512

// actorOf is the actor dir's actor file names, "" when there is none, it is
// not a plain file (a link is never followed) or it cannot be read.
func actorOf(dir string) string { return readIDFile(filepath.Join(dir, ActorFile)) }

// readIDFile is the id the file at path holds, "" when there is none, it is
// not a plain file (a link is never followed) or it cannot be read.
func readIDFile(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxActorFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// keyName is a workspace's key: runtimeKey's 12 hex digits.
var keyName = regexp.MustCompile(`^[0-9a-f]{12}$`)

// sweepRuntime removes, at the node's start, the keys of this node's
// runtime root that no workspace needs: a key goes only when its actor file
// names no open or forked row (no file, an unreadable one or an unknown
// actor is rowless) and keyGuard lets it go (its socket silent, nothing in
// it changed within RuntimeMargin of the clock, a plain directory of this
// user's with mode 0700). The coding home's lock (Hold) keeps a second node
// on this machine off it; where nothing is locked (no flock here, or a
// coding home shared over a network filesystem) another node's live keys
// name actors this node's store does not know, so they look rowless, and
// the socket and the age guard are what keep them. One line says what was removed (none when nothing was); one line
// per key kept by the guard says why. It never fails the start: on a store
// error it keeps everything.
func (m *Module) sweepRuntime(ctx context.Context) {
	root := m.RuntimeRoot()
	if root == "" {
		return
	}
	fi, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return
	}
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		m.d.Logger.WarnContext(ctx, "coding: the runtime root is not a plain directory: nothing swept", slog.String("root", root), slog.Any("error", err))
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the runtime root could not be read: nothing swept", slog.String("root", root), slog.Any("error", err))
		return
	}
	now := m.d.Clock.Now()
	var removed []string
	defer func() {
		if len(removed) > 0 {
			m.d.Logger.InfoContext(ctx, "coding: swept workspaces' runtime directories no workspace needs",
				slog.Int("count", len(removed)), slog.Any("keys", removed))
		}
	}()
	// every row read first: a store error keeps everything
	var rowless []string
	for _, e := range entries {
		key := e.Name()
		if !keyName.MatchString(key) {
			m.d.Logger.InfoContext(ctx, "coding: a runtime directory was skipped by the sweep", slog.String("key", key), slog.String("why", "it is not a workspace's key"))
			continue
		}
		if actor := actorOf(filepath.Join(root, key)); actor != "" {
			w, err := m.d.Store.Get(ctx, actor)
			switch {
			case err == nil && (w.State == StateOpen || w.State == StateForked):
				continue
			case err != nil && !domain.HasCode(err, CodeWorkspaceNotFound):
				m.d.Logger.WarnContext(ctx, "coding: the workspaces could not be read: the sweep keeps every runtime directory", slog.Any("error", err))
				return
			}
		}
		rowless = append(rowless, key)
	}
	for _, key := range rowless {
		ok, kept, err := m.removeKey(key, now)
		switch {
		case err != nil:
			m.d.Logger.WarnContext(ctx, "coding: a runtime directory could not be swept", slog.String("key", key), slog.Any("error", err))
		case kept != "":
			m.d.Logger.InfoContext(ctx, "coding: a runtime directory was skipped by the sweep", slog.String("key", key), slog.String("why", kept))
		case ok:
			removed = append(removed, key)
		}
	}
}

// dropEmptyRuntimeRoot removes the runtime root at the node's clean stop
// when it holds nothing (no key is left in it): a plain directory of this
// user's, removed with rmdir, so a key made meanwhile keeps it. Anything
// else leaves it, silently: the next start's sweep reads it.
func (m *Module) dropEmptyRuntimeRoot(ctx context.Context) {
	root := m.RuntimeRoot()
	if root == "" {
		return
	}
	fi, err := os.Lstat(root)
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() || notOurs(fi) != "" {
		return
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		return
	}
	if err := os.Remove(root); err != nil && !os.IsNotExist(err) {
		m.d.Logger.DebugContext(ctx, "coding: the empty runtime root was left", slog.String("root", root), slog.Any("error", err))
	}
}

// RemoveRuntimeRoot removes the node's runtime root whole, every key in it:
// for a node whose coding home was its own temporary one (arbor run with no
// data directory), once it has stopped, since no later node has that coding
// home and so none sweeps its root. The root must be a plain directory of
// this user's; nothing in it is followed (os.RemoveAll removes a link, never
// its target).
func (m *Module) RemoveRuntimeRoot() error {
	root := m.RuntimeRoot()
	if root == "" {
		return nil
	}
	fi, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return domain.Unavailable("coding: the runtime root", err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		return domain.Internal("coding: the runtime root "+root+" is not a plain directory", nil)
	}
	if why := notOurs(fi); why != "" {
		return domain.Internal("coding: the runtime root "+root+": "+why, nil)
	}
	if err := os.RemoveAll(root); err != nil {
		return domain.Unavailable("coding: remove the runtime root", err)
	}
	return nil
}
