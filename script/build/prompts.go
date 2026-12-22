package build

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// PromptsDir is the directory of an app whose .md files the build ships as
// prompts: prompts/<id>.md becomes manifest.prompt_files[id] and is
// declared as {id, source: "file"} when the bundle did not declare it, so
// loadPrompt(id, { source: 'file' }) and fromPromptFile(id) find it. Only
// files directly under it count; a subdirectory is not read.
const PromptsDir = "prompts"

// readPromptFiles reads <dir>/prompts/*.md: id -> text. A file whose name
// is not a prompt id is a build error (located on the file).
func readPromptFiles(dir string) (map[string]string, []Diagnostic, error) {
	entries, err := os.ReadDir(filepath.Join(dir, PromptsDir))
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("build: read %s: %w", PromptsDir, err)
	}
	files := map[string]string{}
	var diags []Diagnostic
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if e.IsDir() || !ok {
			continue
		}
		rel := PromptsDir + "/" + e.Name()
		if !domain.ValidPromptID(id) {
			diags = append(diags, Diagnostic{File: rel, Severity: SeverityError, Code: CodePromptFileName,
				Message: fmt.Sprintf("%s: %q is not a prompt id (a lower-case letter, then up to 63 of a-z, 0-9, '_' or '-'); rename the file", rel, id)})
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, PromptsDir, e.Name()))
		if err != nil {
			return nil, nil, fmt.Errorf("build: read %s: %w", rel, err)
		}
		files[id] = string(raw)
	}
	return files, diags, nil
}

// withPromptFiles records the shipped prompt files in the manifest as
// "prompt_files" (replacing whatever the bundle's manifest() claimed: the
// build's read is the record) and declares each file the bundle did not
// as {id, source: "file"}. It returns the ids it declared implicitly.
func withPromptFiles(manifest json.RawMessage, files map[string]string) (json.RawMessage, map[string]bool, error) {
	obj, err := decodeOrdered(manifest)
	if err != nil {
		return nil, nil, err
	}
	obj.del("prompt_files")
	if len(files) == 0 {
		out, err := obj.encode()
		return out, nil, err
	}
	var decls []domain.PromptDecl
	if raw, ok := obj.get("prompts"); ok {
		if err := json.Unmarshal(raw, &decls); err != nil {
			return nil, nil, fmt.Errorf("build: manifest prompts: %w", err)
		}
	}
	declared := map[string]bool{}
	for _, d := range decls {
		declared[d.Key()] = true
	}
	ids := make([]string, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	implicit := map[string]bool{}
	for _, id := range ids {
		d := domain.PromptDecl{ID: id, Source: domain.PromptFromFile}
		if !declared[d.Key()] {
			decls = append(decls, d)
			implicit[id] = true
		}
	}
	list, err := json.Marshal(decls)
	if err != nil {
		return nil, nil, err
	}
	obj.set("prompts", list)
	text, err := json.Marshal(files)
	if err != nil {
		return nil, nil, err
	}
	obj.set("prompt_files", text)
	out, err := obj.encode()
	return out, implicit, err
}

// orderedObject is a JSON object that keeps its keys' order, so the build's
// additions do not reshuffle what the bundle wrote.
type orderedObject struct {
	keys []string
	vals map[string]json.RawMessage
}

func decodeOrdered(raw json.RawMessage) (*orderedObject, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("build: manifest is not a JSON object")
	}
	o := &orderedObject{vals: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("build: manifest: %w", err)
		}
		key, _ := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, fmt.Errorf("build: manifest: %w", err)
		}
		o.set(key, v)
	}
	return o, nil
}

func (o *orderedObject) get(k string) (json.RawMessage, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *orderedObject) set(k string, v json.RawMessage) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *orderedObject) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	for i, x := range o.keys {
		if x == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
}

func (o *orderedObject) encode() (json.RawMessage, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}
