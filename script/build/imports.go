package build

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/loaapp/arbor/script"
)

// hostImports lists the host modules (arbor:*) any file of the program
// imports, sorted and once each, from esbuild's metafile. They are esbuild
// externals, so the metafile names them as written. Imports are module-level
// in a bundle: which agent uses one is not derivable, so the manifest
// records them for the bundle as a whole (Manifest.Imports).
func hostImports(metafile string) ([]string, error) {
	if metafile == "" {
		return nil, nil
	}
	var meta struct {
		Inputs map[string]struct {
			Imports []struct {
				Path     string `json:"path"`
				External bool   `json:"external"`
			} `json:"imports"`
		} `json:"inputs"`
	}
	if err := json.Unmarshal([]byte(metafile), &meta); err != nil {
		return nil, fmt.Errorf("build: read esbuild metafile: %w", err)
	}
	seen := map[string]bool{}
	for _, in := range meta.Inputs {
		for _, imp := range in.Imports {
			if imp.External && strings.HasPrefix(imp.Path, script.ModulePrefix) {
				seen[imp.Path] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// withHostImports records the program's host-module imports in the
// manifest as "imports" (absent when there are none). The build's list is
// the record: whatever the bundle's manifest() said under that key is
// replaced, since grants are decided on it.
func withHostImports(manifest json.RawMessage, metafile string) (json.RawMessage, error) {
	imports, err := hostImports(metafile)
	if err != nil {
		return nil, err
	}
	var probe struct {
		Imports json.RawMessage `json:"imports"`
	}
	if err := json.Unmarshal(manifest, &probe); err != nil {
		return nil, fmt.Errorf("build: manifest: %w", err)
	}
	if probe.Imports != nil {
		// The bundle claimed a list of its own: rebuild the object without it.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(manifest, &fields); err != nil {
			return nil, fmt.Errorf("build: manifest: %w", err)
		}
		delete(fields, "imports")
		if manifest, err = json.Marshal(fields); err != nil {
			return nil, err
		}
	}
	if len(imports) == 0 {
		return manifest, nil
	}
	// Append the key, keeping the order the bundle gave the rest.
	list, err := json.Marshal(imports)
	if err != nil {
		return nil, err
	}
	body := bytes.TrimSpace(manifest)
	if len(body) < 2 || body[len(body)-1] != '}' {
		return nil, fmt.Errorf("build: manifest is not a JSON object")
	}
	sep := ","
	if bytes.Equal(bytes.TrimSpace(body[1:len(body)-1]), nil) {
		sep = ""
	}
	out := append(append([]byte(nil), body[:len(body)-1]...), []byte(sep+`"imports":`+string(list)+"}")...)
	return out, nil
}
