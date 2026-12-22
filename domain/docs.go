package domain

import (
	"fmt"
	"path"
	"strings"
)

// Reference files and search (model.md §6 "Reference files and search"): a
// bundle may ship reference text (a rule book, a policy manual) as
// docs/**/*.md and docs/**/*.txt beside its code. The build embeds them in
// the manifest (Manifest.DocFiles), versioned with the release like prompt
// files; an agent that opts in (the docs module, `.docs({ search: true })`)
// gets search, a lexical ranking over the files' sections, and
// read, one section whole. Nothing is dumped into the context: the
// model pulls what it needs.

// ModuleDocs is the docs host module: { search, paths? }.
const ModuleDocs = "docs"

// DocsConfig is the docs module: Search offers search and read over them;
// Paths, when set, limits both to the files matching one of its patterns
// (MatchDocPath: "docs/rules/**", "docs/faq.md"); empty = every file.
type DocsConfig struct {
	Search bool     `json:"search"`
	Paths  []string `json:"paths,omitempty"`
}

// Bounds.
const (
	// MaxDocFilesBytes bounds the reference files of one bundle, in all.
	MaxDocFilesBytes = 2 << 20
	// MaxDocPathLen bounds one file's path.
	MaxDocPathLen = 256
	// DocsDir is the directory of an app whose files ship as doc files.
	DocsDir = "docs"
)

// ValidDocPath reports whether p can name a shipped reference file: a clean
// relative slash path under docs/, ending in .md or .txt.
func ValidDocPath(p string) bool {
	if len(p) > MaxDocPathLen || !strings.HasPrefix(p, DocsDir+"/") || path.Clean(p) != p {
		return false
	}
	if !strings.HasSuffix(p, ".md") && !strings.HasSuffix(p, ".txt") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// ValidDocPattern reports whether pat is a docs path pattern: under docs/,
// each segment "**" or a path.Match pattern.
func ValidDocPattern(pat string) bool {
	if pat != DocsDir && !strings.HasPrefix(pat, DocsDir+"/") {
		return false
	}
	for _, seg := range strings.Split(pat, "/") {
		if seg == "" {
			return false
		}
		if seg == "**" {
			continue
		}
		if _, err := path.Match(seg, ""); err != nil {
			return false
		}
	}
	return true
}

// docDetails validates the shipped reference files (paths, the total size)
// and every agent's docs module (its patterns).
func docDetails(m Manifest) []Detail {
	var details []Detail
	total := 0
	for _, p := range sortedKeys(m.DocFiles) {
		if !ValidDocPath(p) {
			details = append(details, FieldDetail("doc_files."+p, "format", fmt.Sprintf("%q is not a reference file path (docs/**/*.md or .txt)", p)))
		}
		total += len(m.DocFiles[p])
	}
	if total > MaxDocFilesBytes {
		details = append(details, FieldDetail("doc_files", "range.size", fmt.Sprintf("the reference files are %d bytes; at most %d in all", total, MaxDocFilesBytes)))
	}
	for _, n := range sortedKeys(m.Agents) {
		cfg, ok, err := ModuleConfig[DocsConfig](m.Agents[n].Modules, ModuleDocs)
		f := "agents." + n + ".modules.docs"
		if err != nil {
			details = append(details, FieldDetail(f, "format.json", err.Error()))
			continue
		}
		if !ok {
			continue
		}
		for _, p := range cfg.Paths {
			if !ValidDocPattern(p) {
				details = append(details, FieldDetail(f+".paths", "format", fmt.Sprintf("%q is not a docs path pattern (docs/..., segments may be ** or a glob)", p)))
			}
		}
	}
	return details
}
