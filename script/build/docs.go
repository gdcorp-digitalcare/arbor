package build

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The reference files an app ships (model.md §6 "Reference files and
// search"): every .md and .txt under the app's docs/ directory, at any
// depth (dot-files and dot-directories skipped), becomes
// manifest.doc_files[<path relative to the app>]. They are versioned with
// the release like prompt files; the total is bounded by
// domain.MaxDocFilesBytes (lint docs/too-large).

// readDocFiles reads <dir>/docs/**/*.{md,txt}: relative slash path -> text.
func readDocFiles(dir string) (map[string]string, error) {
	root := filepath.Join(dir, domain.DocsDir)
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return nil, nil
	}
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".") && p != root {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !domain.ValidDocPath(rel) {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = string(raw)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("build: read %s: %w", domain.DocsDir, err)
	}
	return files, nil
}

// withDocFiles records the shipped reference files in the manifest as
// "doc_files", replacing whatever the bundle's manifest() claimed.
func withDocFiles(manifest json.RawMessage, files map[string]string) (json.RawMessage, error) {
	obj, err := decodeOrdered(manifest)
	if err != nil {
		return nil, err
	}
	obj.del("doc_files")
	if len(files) > 0 {
		raw, err := json.Marshal(files)
		if err != nil {
			return nil, err
		}
		obj.set("doc_files", raw)
	}
	return obj.encode()
}
