package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// processReaders are the packages under domain/ that may import os (or
// os/..., syscall), each with its reason. Package domain itself is never
// here.
var processReaders = map[string]string{}

// exportedVars are the exported package variables a package under domain/
// may still declare, by "dir.Name", each with its reason. Package domain
// itself is never here.
var exportedVars = map[string]string{}

// processImport says p reads or acts on the process: os and its
// subpackages (os/exec, os/signal, ...) and syscall.
func processImport(p string) bool {
	return p == "os" || strings.HasPrefix(p, "os/") || p == "syscall" || strings.HasPrefix(p, "syscall/")
}

// domainFiles is every non-test Go file of package domain and the packages
// under it, by directory relative to the module root.
func domainFiles(t *testing.T) (*token.FileSet, map[string][]*ast.File, map[string][]string) {
	t.Helper()
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	files := map[string][]*ast.File{}
	names := map[string][]string{}
	err := filepath.WalkDir(filepath.Join(root, "domain"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(path))
		dir := filepath.ToSlash(rel)
		files[dir] = append(files[dir], f)
		names[dir] = append(names[dir], filepath.Base(path))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fset, files, names
}

// domain keeps the model (docs/2026-10-04-design-catalog.md 5d): nothing in it or in
// a package under it can be reassigned from outside (no exported
// package-level variable: a default is a function or a constant), and it
// reads nothing of the process (no os, os/..., or syscall: the environment
// lookup is package secrets'; processReaders lists the one test helper
// under domain/ that does).
func TestDomainHoldsNoMutableStateAndReadsNoEnvironment(t *testing.T) {
	fset, files, names := domainFiles(t)
	seen := map[string]bool{}
	for dir, pkg := range files {
		for i, f := range pkg {
			n := dir + "/" + names[dir][i]
			for _, im := range f.Imports {
				p, _ := strconv.Unquote(im.Path.Value)
				if !processImport(p) {
					continue
				}
				if _, ok := processReaders[dir]; ok && dir != "domain" {
					seen[dir] = true
					continue
				}
				t.Errorf("%s imports %s: domain reads nothing of the process (the environment lookup is package secrets')", n, p)
			}
			for _, v := range exportedVarsOf(f) {
				key := dir + "." + v.Name
				if _, ok := exportedVars[key]; ok && dir != "domain" {
					seen[key] = true
					continue
				}
				t.Errorf("%s: %s.%s is an exported package variable anyone may reassign; make it a function or a constant", fset.Position(v.Pos()), f.Name.Name, v.Name)
			}
		}
	}
	for key := range exportedVars {
		if !seen[key] {
			t.Errorf("exportedVars lists %s, which is no longer an exported variable: drop it from the list", key)
		}
	}
	for dir := range processReaders {
		if !seen[dir] {
			t.Errorf("processReaders lists %s, which no longer imports os or syscall: drop it from the list", dir)
		}
	}
}

// exportedVarsOf is the exported package-level variables f declares.
func exportedVarsOf(f *ast.File) []*ast.Ident {
	var out []*ast.Ident
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.VAR {
			continue
		}
		for _, s := range g.Specs {
			for _, name := range s.(*ast.ValueSpec).Names {
				if name.IsExported() {
					out = append(out, name)
				}
			}
		}
	}
	return out
}
