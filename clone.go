package arbor

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/telemetry"
)

// A single node's data directory (Config.DataDir with --store sqlite) is
// arbor.db, its WAL, and artifacts/: what CloneDataDir copies. The node's
// own token key and TLS files beside them are not data and stay behind.
const (
	dataDirDatabase  = "arbor.db"
	dataDirArtifacts = "artifacts"
)

// CloneCmd copies one single node's data directory into another, offline
// (`arbor admin clone`, `arbor dev clone`).
type CloneCmd struct {
	From, To string
	// Force copies although a node holds the source open (its lock beside
	// arbor.db): the database copy is still consistent (SQLite's backup
	// reads one transaction), the blobs may be mid-write.
	Force bool
	// Replace deletes a database and blobs already at To first; without it
	// a target that holds a database is conflict.clone_target.
	Replace bool
}

// CloneResult is what a clone copied, with sizes.
type CloneResult struct {
	From     string     `json:"from"`
	To       string     `json:"to"`
	Database CloneFiles `json:"database"`
	Blobs    CloneFiles `json:"blobs"`
	// Forced is true when the source was running and Force copied it anyway.
	Forced bool `json:"forced,omitempty"`
}

// CloneFiles is one part of a clone: where it landed, how many files, how
// many bytes.
type CloneFiles struct {
	Path  string `json:"path"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

// CloneDataDir copies the SQLite database with SQLite's backup (VACUUM
// INTO, never a file copy under a live WAL) and the blob directory. It
// refuses a source a node holds open (conflict.node_running) unless Force,
// a target that holds a database unless Replace, and a target that a node
// holds open whatever the flags.
func CloneDataDir(ctx context.Context, cmd CloneCmd) (CloneResult, error) {
	if cmd.From == "" || cmd.To == "" {
		return CloneResult{}, domain.Invalid("a clone needs a source and a target", domain.FieldDetail("to", "required", "--data-dir <source> --to <target>"))
	}
	from, err := filepath.Abs(cmd.From)
	if err != nil {
		return CloneResult{}, domain.Internal("resolve the source", err)
	}
	to, err := filepath.Abs(cmd.To)
	if err != nil {
		return CloneResult{}, domain.Internal("resolve the target", err)
	}
	if from == to {
		return CloneResult{}, domain.Invalid("the source and the target are the same directory", domain.FieldDetail("to", "distinct", to))
	}
	srcDB := filepath.Join(from, dataDirDatabase)
	if _, err := os.Stat(srcDB); err != nil {
		e := domain.NotFound("database", srcDB)
		e.Reason = "no single-node database at " + srcDB + " (a node with --store sqlite keeps arbor.db in its data directory)"
		return CloneResult{}, e
	}
	res := CloneResult{From: from, To: to}
	if pid, running := sqlite.Running(srcDB); running {
		if !cmd.Force {
			return CloneResult{}, domain.Conflict("conflict.node_running", runningReason("a node is running on "+from, pid)+": stop it first, or pass --force").WithRetryable(false)
		}
		res.Forced = true
	}
	dstDB := filepath.Join(to, dataDirDatabase)
	if pid, running := sqlite.Running(dstDB); running {
		return CloneResult{}, domain.Conflict("conflict.node_running", runningReason("a node is running on the target "+to, pid)+": stop it first").WithRetryable(false)
	}
	if _, err := os.Stat(dstDB); err == nil {
		if !cmd.Replace {
			return CloneResult{}, domain.Conflict("conflict.clone_target", "the target "+to+" already holds a database: choose an empty directory").WithRetryable(false)
		}
		for _, p := range []string{dstDB, dstDB + "-wal", dstDB + "-shm", filepath.Join(to, dataDirArtifacts)} {
			if err := os.RemoveAll(p); err != nil {
				return CloneResult{}, domain.Internal("clear the target", err)
			}
		}
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return CloneResult{}, domain.Internal("create the target", err)
	}
	if err := sqlite.Backup(ctx, srcDB, dstDB); err != nil {
		return CloneResult{}, err
	}
	n, err := telemetry.FileBytes(dstDB)
	if err != nil {
		return CloneResult{}, domain.Internal("measure the copy", err)
	}
	res.Database = CloneFiles{Path: dstDB, Files: 1, Bytes: n}
	blobs, err := copyTree(ctx, filepath.Join(from, dataDirArtifacts), filepath.Join(to, dataDirArtifacts))
	if err != nil {
		return CloneResult{}, err
	}
	res.Blobs = blobs
	return res, nil
}

func runningReason(what string, pid int) string {
	if pid > 0 {
		return fmt.Sprintf("%s (pid %d)", what, pid)
	}
	return what
}

// copyTree copies the regular files under src into dst, keeping their
// relative paths; a missing src copies nothing.
func copyTree(ctx context.Context, src, dst string) (CloneFiles, error) {
	out := CloneFiles{Path: dst}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return out, domain.Internal("create the blob directory", err)
	}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == src {
				return filepath.SkipDir
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		n, err := copyFile(path, target)
		if err != nil {
			return err
		}
		out.Files++
		out.Bytes += n
		return nil
	})
	if err != nil {
		return out, domain.Internal("copy the blobs", err)
	}
	return out, nil
}

func copyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}
