package coding

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine/gitws"
)

// The work trees' sweep at the start (docs/2026-11-09-design-coding-tools.md, "A node
// owns its coding home"). A work tree lives at
// <coding home>/clones/<app>/<short session>-<name>-<digest of the actor>
// (treePath), with no directory of its own above it, so its actor file sits
// beside it, <tree>.actor (mode 0600, holding the actor's id), written
// before the tree is placed and removed after it (removeTree). The tree
// itself is the person's repository and holds nothing of Arbor's.
//
// At a prune and a session's removal a tree goes at once, with no guard
// (removeTree). What the start's sweep catches is the tree a node left when
// it died between placing it and recording its row (sweepTrees). What a
// detached process recreates under a purged tree's path has no actor file; a
// fileless tree is kept only when the home's mirror registered it
// (registeredWorktree), else swept; the process itself is the engine's to
// cure.

// TreeActorSuffix is the suffix of a work tree's actor file, beside it.
const TreeActorSuffix = ".actor"

func treeActorPath(tree string) string { return tree + TreeActorSuffix }

// writeTreeActor writes the actor file beside tree (its parent made) before
// the tree is placed: whatever was at the file's path is replaced, never
// written through.
func writeTreeActor(tree, actor string) error {
	if err := os.MkdirAll(filepath.Dir(tree), 0o755); err != nil {
		return domain.Unavailable("coding: the work tree's directory", err)
	}
	path := treeActorPath(tree)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return domain.Unavailable("coding: the work tree's actor file", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return domain.Unavailable("coding: the work tree's actor file", err)
	}
	if _, err := f.WriteString(actor); err != nil {
		_ = f.Close()
		return domain.Unavailable("coding: the work tree's actor file", err)
	}
	if err := f.Close(); err != nil {
		return domain.Unavailable("coding: the work tree's actor file", err)
	}
	return nil
}

// removeTreeActor removes the actor file beside tree, if it is a plain file.
func removeTreeActor(tree string) {
	path := treeActorPath(tree)
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

// The tree sweep's log lines.
const (
	sweptTreesMsg  = "coding: swept work trees no workspace's row names"
	skippedTreeMsg = "coding: a work tree was skipped by the sweep"
	// sweptLeftoverMsg is one line for each fileless tree that is no registered
	// worktree of this home's mirrors (a detached writer's leftovers), by path.
	sweptLeftoverMsg = "coding: swept a work tree that is no registered worktree"
	// leftoverLinkedMsg: a leftover (or its state) has a link on its path from
	// the coding home; nothing of it is removed. The line carries that path.
	leftoverLinkedMsg = "coding: a leftover work tree was kept: a link is on its path"
)

// treeGuard says why the work tree dir must be kept, "" when it may be
// removed: it is a plain directory (never a link) owned by this process's
// user, and nothing in it changed within RuntimeMargin of now. A tree's
// mode is git's (0755 under the usual umask), so none is required. The
// walk follows no link and stops at the first entry newer than the margin.
func treeGuard(dir string, now time.Time) string {
	fi, err := os.Lstat(dir)
	if err != nil {
		return "it could not be read: " + err.Error()
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return "it is a symbolic link"
	}
	if !fi.IsDir() {
		return "it is not a directory"
	}
	if why := notOurs(fi); why != "" {
		return why
	}
	fresh, err := changedSince(dir, now.Add(-RuntimeMargin))
	if err != nil {
		return "it could not be walked: " + err.Error()
	}
	if fresh {
		return fmt.Sprintf("something in it changed within %s", RuntimeMargin)
	}
	return ""
}

// changedSince says something in dir (itself among it) was modified after
// cutoff, links not followed; the walk ends at the first such entry.
func changedSince(dir string, cutoff time.Time) (bool, error) {
	fresh := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil // gone while walked
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.ModTime().After(cutoff) {
			fresh = true
			return fs.SkipAll
		}
		return nil
	})
	return fresh, err
}

// sweepTrees removes, at the node's start, the work trees under the coding
// home whose actor file names an actor the store says has no row that keeps
// a tree: the tree of a node that died between placing it and recording its
// row, and a purged actor's tree whose file outlived the purge. Nothing
// else is removed but what a detached process recreated after a purge: a
// tree with no actor file that is no registered worktree of this home's
// mirrors (registeredWorktree) goes, one line by its path. A tree with no
// actor file that is registered (one placed before the file existed, an open
// workspace's among them), or with one that is empty or cannot be read, is
// kept and logged by its path with why, once a start. The no-compatibility rule is about not
// carrying old shapes in code, not about new code destroying a tree on its
// first start.
//
// It runs only while this module holds the coding home's lock (Hold): then
// this node is the only one placing trees there, so what its own store says
// is the whole truth. A row keeps a tree when it is open, forked or closed
// (not yet pruned); a tree that is the clone of a row the store lists as
// closed and not pruned (Closed) or held by this node's id (Held) is kept
// too. Every row is read before anything is removed, so a store error keeps
// everything. A removable tree still goes only when treeGuard lets it; it
// is removed by git as a work tree of the repository its .git file names,
// when that is a mirror of this coding home or a clone under the node's
// roots, else as a plain directory; its actor file and its engine's state go
// with it. One line says what was removed (none when nothing was), one line
// per entry kept says why. It never fails the start.
func (m *Module) sweepTrees(ctx context.Context) {
	g := m.d.Git
	if g == nil || !m.Holds() {
		return
	}
	clones := filepath.Join(g.Home(), "clones")
	fi, err := os.Lstat(clones)
	if os.IsNotExist(err) {
		return
	}
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
		m.d.Logger.WarnContext(ctx, "coding: the work trees' directory is not a plain directory: no tree swept", slog.String("dir", clones), slog.Any("error", err))
		return
	}
	skip := func(key, why string) {
		m.d.Logger.InfoContext(ctx, skippedTreeMsg, slog.String("key", key), slog.String("path", filepath.Join(clones, key)), slog.String("why", why))
	}
	type tree struct{ key, path string }
	var trees []tree
	var actorFiles []string
	apps, err := os.ReadDir(clones)
	if err != nil {
		m.d.Logger.WarnContext(ctx, "coding: the work trees' directory could not be read: no tree swept", slog.String("dir", clones), slog.Any("error", err))
		return
	}
	for _, app := range apps {
		key := app.Name()
		switch {
		case app.Type()&fs.ModeSymlink != 0:
			skip(key, "it is a symbolic link")
			continue
		case !app.IsDir():
			skip(key, "it is not a directory")
			continue
		}
		entries, err := os.ReadDir(filepath.Join(clones, key))
		if err != nil {
			m.d.Logger.WarnContext(ctx, "coding: the work trees' directory could not be read: no tree swept", slog.String("dir", filepath.Join(clones, key)), slog.Any("error", err))
			return
		}
		for _, e := range entries {
			name, path := e.Name(), filepath.Join(clones, key, e.Name())
			switch {
			case e.Type().IsRegular() && strings.HasSuffix(name, TreeActorSuffix):
				actorFiles = append(actorFiles, path)
			case e.Type()&fs.ModeSymlink != 0:
				skip(key+"/"+name, "it is a symbolic link")
			case e.IsDir():
				trees = append(trees, tree{key: key + "/" + name, path: path})
			default:
				skip(key+"/"+name, "it is not a directory")
			}
		}
	}
	if len(trees) == 0 && len(actorFiles) == 0 {
		return
	}
	now := m.d.Clock.Now()
	storeFailed := func(err error) {
		m.d.Logger.WarnContext(ctx, "coding: the workspaces could not be read: the sweep keeps every work tree", slog.Any("error", err))
	}
	// every row read first: a store error keeps everything
	named := map[string]bool{}
	closed, err := m.d.Store.Closed(ctx, now.AddDate(100, 0, 0), 0)
	if err != nil {
		storeFailed(err)
		return
	}
	var held []Workspace
	if m.d.Node != "" {
		if held, err = m.d.Store.Held(ctx, m.d.Node); err != nil {
			storeFailed(err)
			return
		}
	}
	for _, w := range append(closed, held...) {
		if w.Clone != "" {
			named[filepath.Clean(w.Clone)] = true
		}
	}
	var rowless, leftovers []tree
	var keptWhy [][2]string
	for _, t := range trees {
		if named[t.path] {
			continue
		}
		// only an actor file naming an actor with no row that keeps a tree
		// makes a tree removable; no file, or one that says nothing, keeps it
		if _, err := os.Lstat(treeActorPath(t.path)); os.IsNotExist(err) {
			// no file: kept only when it is a worktree this home's mirror
			// registered; else what a detached writer recreated, swept
			if registeredWorktree(g.Home(), t.path) {
				keptWhy = append(keptWhy, [2]string{t.key, "it has no actor file"})
			} else {
				leftovers = append(leftovers, t)
			}
			continue
		}
		actor := readIDFile(treeActorPath(t.path))
		if actor == "" {
			keptWhy = append(keptWhy, [2]string{t.key, "its actor file is empty or cannot be read"})
			continue
		}
		w, err := m.d.Store.Get(ctx, actor)
		switch {
		case err == nil && w.State != StatePruned:
			continue
		case err != nil && !domain.HasCode(err, CodeWorkspaceNotFound):
			storeFailed(err)
			return
		}
		rowless = append(rowless, t)
	}
	for _, k := range keptWhy {
		skip(k[0], k[1])
	}
	var removed []string
	for _, t := range rowless {
		if why := treeGuard(t.path, now); why != "" {
			skip(t.key, why)
			continue
		}
		if err := m.removeOrphanTree(ctx, g, t.path); err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a work tree could not be swept", slog.String("key", t.key), slog.Any("error", err))
			continue
		}
		removed = append(removed, t.key)
	}
	for _, t := range leftovers {
		if why := treeGuard(t.path, now); why != "" {
			skip(t.key, why)
			continue
		}
		removed, err := m.removeLeftover(ctx, g, t.path)
		if err != nil {
			m.d.Logger.WarnContext(ctx, "coding: a work tree could not be swept", slog.String("key", t.key), slog.Any("error", err))
		}
		if removed {
			m.d.Logger.InfoContext(ctx, sweptLeftoverMsg, slog.String("path", t.path))
		}
	}
	// an actor file whose tree is gone (an open that failed after writing
	// it) says nothing: it goes once it is past the margin
	for _, f := range actorFiles {
		tree := strings.TrimSuffix(f, TreeActorSuffix)
		if _, err := os.Lstat(tree); !os.IsNotExist(err) {
			continue
		}
		if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() && !fi.ModTime().After(now.Add(-RuntimeMargin)) {
			_ = os.Remove(f)
		}
	}
	if len(removed) > 0 {
		m.d.Logger.InfoContext(ctx, sweptTreesMsg, slog.Int("count", len(removed)), slog.Any("keys", removed))
	}
}

// removeOrphanTree removes a work tree no row names, its actor file and
// its engine's state (statePath's place beside it).
func (m *Module) removeOrphanTree(ctx context.Context, g *gitws.Git, tree string) error {
	if repo := m.repoOfTree(g, tree); repo != "" {
		if _, err := g.Remove(ctx, repo, tree); err != nil {
			return err
		}
	} else if err := os.RemoveAll(tree); err != nil {
		return domain.Internal("coding: remove a work tree", err)
	}
	removeTreeActor(tree)
	if rel, err := filepath.Rel(filepath.Join(g.Home(), "clones"), tree); err == nil && !strings.HasPrefix(rel, "..") {
		state := filepath.Join(g.Home(), "state", rel)
		if fi, err := os.Lstat(state); err == nil && fi.IsDir() && fi.Mode()&fs.ModeSymlink == 0 {
			if err := os.RemoveAll(state); err != nil {
				return domain.Internal("coding: remove a work tree's state", err)
			}
		}
	}
	return nil
}

// removeLeftover removes a fileless tree that is no registered worktree, as a
// plain directory (no git is asked about what the mirror does not list), with
// its engine's state. The path must lie under <home>/clones, never the
// directory itself nor beyond it; RemoveAll follows no link.
func (m *Module) removeLeftover(ctx context.Context, g *gitws.Git, tree string) (bool, error) {
	home := g.Home()
	clones := filepath.Join(home, "clones")
	rel, err := filepath.Rel(clones, tree)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, domain.Internal("coding: a work tree outside the trees directory", nil)
	}
	state := filepath.Join(home, "state", rel)
	// both paths are checked before anything is removed: a link anywhere on
	// either would make RemoveAll act beyond the coding home
	for _, p := range []string{tree, state} {
		if bad := notPlainChain(home, p); bad != "" {
			m.d.Logger.InfoContext(ctx, leftoverLinkedMsg, slog.String("path", bad))
			return false, nil
		}
	}
	if err := os.RemoveAll(tree); err != nil {
		return false, domain.Internal("coding: remove a work tree", err)
	}
	if _, err := os.Lstat(state); err == nil {
		if err := os.RemoveAll(state); err != nil {
			return true, domain.Internal("coding: remove a work tree's state", err)
		}
	}
	return true, nil
}

// notPlainChain checks every component of path below home (path under it) is
// a plain directory, no link, and returns the first that is not (a link, or a
// non-directory), "" when all are plain or the path ends where nothing is
// (a missing component has nothing beneath it to remove). home itself is the
// trusted start.
func notPlainChain(home, path string) string {
	rel, err := filepath.Rel(home, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return path
	}
	cur := home
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return ""
		}
		if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return cur
		}
	}
	return ""
}

// firstLine reads the first line of a plain file (never through a link), at
// most maxGitFile bytes; "" when it cannot be.
func firstLine(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, maxGitFile)).ReadString('\n')
	if err != nil && err != io.EOF {
		return ""
	}
	return strings.TrimSpace(line)
}

// registeredWorktree says tree is a worktree this coding home's mirror
// registered, strictly: its .git is a plain file (not a directory, not a
// link) reading "gitdir: <path>", the path (relative to the tree, else
// absolute) is <home>/mirrors/<name>.git/worktrees/<entry>, a real directory
// on every step (no link), and the entry's gitdir file names this tree's
// .git file back. Forging the first half takes a write in the tree, which a
// detached writer has; the second takes a write inside the mirror, which no
// confined sandbox lets a process in a tree make. Under sandbox none the
// writer is the user and could forge both: the rule then proves nothing, and
// such a tree still has to fail it to be swept, not to be kept.
func registeredWorktree(home, tree string) bool {
	dotgit := filepath.Join(tree, ".git")
	rest, ok := strings.CutPrefix(firstLine(dotgit), "gitdir:")
	if !ok {
		return false
	}
	gitdir := strings.TrimSpace(rest)
	if gitdir == "" {
		return false
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(tree, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	worktrees, mirror := filepath.Dir(gitdir), filepath.Dir(filepath.Dir(gitdir))
	mirrors := filepath.Join(home, "mirrors")
	if filepath.Base(worktrees) != "worktrees" || !strings.HasSuffix(mirror, ".git") || !samePath(filepath.Dir(mirror), mirrors) {
		return false
	}
	for _, d := range []string{mirror, worktrees, gitdir} {
		if fi, err := os.Lstat(d); err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	back := firstLine(filepath.Join(gitdir, "gitdir"))
	return back != "" && samePath(back, dotgit)
}

// maxGitFile is the most of a work tree's .git file read: a gitdir line.
const maxGitFile = 4096

// repoOfTree is the repository tree is a work tree of, as its .git file
// names it, when that is one the module places trees from: a mirror of the
// coding home (<home>/mirrors/<digest>.git) or a clone under the node's
// roots; "" otherwise (then the tree is removed as a plain directory).
// The file is read as a plain file, never through a link, and no git is
// run to read it.
func (m *Module) repoOfTree(g *gitws.Git, tree string) string {
	path := filepath.Join(tree, ".git")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	line, err := bufio.NewReader(io.LimitReader(f, maxGitFile)).ReadString('\n')
	if err != nil && err != io.EOF {
		return ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if !ok {
		return ""
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(tree, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	if filepath.Base(filepath.Dir(gitdir)) != "worktrees" {
		return ""
	}
	repo := filepath.Dir(filepath.Dir(gitdir))
	mirrors := filepath.Join(g.Home(), "mirrors")
	if strings.HasSuffix(repo, ".git") && samePath(filepath.Dir(repo), mirrors) {
		return repo
	}
	if filepath.Base(repo) == ".git" {
		if clone, ok := gitws.UnderRoots(filepath.Dir(repo), m.d.Roots); ok {
			return clone
		}
	}
	return ""
}

// samePath says a and b name one directory, links resolved.
func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}
