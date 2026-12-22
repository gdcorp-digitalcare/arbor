// Package docs is the documentation the binary ships: docs/*.md,
// docs/scenarios/*.md and docs/console-handoff/*.md, embedded here (a go:embed reaches only below its own
// package's directory) so that no other package's inputs hold them. It
// imports nothing of ours. Only the binary's main (cmd/arbor) imports it,
// and hands it to the CLI and the nodes it builds (arbor.WithDocs): a change
// to a document then recompiles this package and the binary, and leaves the
// root package, the CLI and their tests cached.
package docs

import (
	"embed"
	"io"
	"io/fs"
	"strings"
	"time"
)

//go:embed *.md scenarios/*.md console-handoff/*.md
var files embed.FS

// FS is the shipped documentation at its repository paths (docs/model.md,
// docs/scenarios/rpg.md): what arbor docs searches and shows, and what the
// console module's read_guide reads docs/scripting.md from.
func FS() fs.FS { return shipped{} }

// Dir is the one directory the shipped tree holds at its root.
const Dir = "docs"

// shipped is the embedded tree under the docs/ prefix: the root holds only
// docs/, and docs/<p> is the embed's <p>.
type shipped struct{}

func (shipped) inner(name string) (string, bool) {
	if name == Dir {
		return ".", true
	}
	rest, ok := strings.CutPrefix(name, Dir+"/")
	return rest, ok
}

func (s shipped) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return &rootDir{}, nil
	}
	inner, ok := s.inner(name)
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	f, err := files.Open(inner)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if inner == "." {
		return docsDir{f.(fs.ReadDirFile)}, nil
	}
	return f, nil
}

func (s shipped) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		return []fs.DirEntry{fs.FileInfoToDirEntry(dirInfo{})}, nil
	}
	inner, ok := s.inner(name)
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	return files.ReadDir(inner)
}

func (s shipped) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	inner, ok := s.inner(name)
	if !ok || inner == "." {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrNotExist}
	}
	return files.ReadFile(inner)
}

// dirInfo is the docs/ directory's (and, named ".", the root's) FileInfo.
type dirInfo struct{ name string }

func (d dirInfo) Name() string {
	if d.name == "" {
		return Dir
	}
	return d.name
}
func (dirInfo) Size() int64        { return 0 }
func (dirInfo) Mode() fs.FileMode  { return fs.ModeDir | 0o555 }
func (dirInfo) ModTime() time.Time { return time.Time{} }
func (dirInfo) IsDir() bool        { return true }
func (dirInfo) Sys() any           { return nil }

// rootDir is the root of the tree, opened: one entry, docs/.
type rootDir struct{ read bool }

func (*rootDir) Stat() (fs.FileInfo, error) { return dirInfo{name: "."}, nil }
func (*rootDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: fs.ErrInvalid}
}
func (*rootDir) Close() error { return nil }
func (r *rootDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if r.read {
		if n > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	r.read = true
	return []fs.DirEntry{fs.FileInfoToDirEntry(dirInfo{})}, nil
}

// docsDir is the embed's root, opened as docs/: named docs.
type docsDir struct{ fs.ReadDirFile }

func (d docsDir) Stat() (fs.FileInfo, error) { return dirInfo{}, nil }
