package usecase

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ProjectFile is the project's file at the sources' root
// (docs/2026-10-10-design-application.md §3): its defaults key is the deploy's
// defaults settings document.
const ProjectFile = "arbor.yaml"

// CollectedSources is what CollectBundleSources found: the build's files
// and the deploy's defaults (BuildCmd.Defaults): arbor.yaml's defaults as
// JSON, {} when arbor.yaml sets none, nil when there is no arbor.yaml.
type CollectedSources struct {
	catalog.Source
	Defaults json.RawMessage
	// Scope is arbor.yaml's scope: the npm scope of the app's package
	// (BuildCmd.Scope); "" when it names none.
	Scope string
}

// CollectBundleSources gathers an app directory's TypeScript files (relative
// slash paths; node_modules, dist and dot-directories skipped) as the files
// of a build: what `arbor deploy`, `arbor dev watch` and `arbor seed` send, and
// what the boot path (--app) and `arbor run` hand to Build. The entry must
// be among them (req.invalid otherwise). The size bound is Build's to
// enforce. Only .ts files travel, plus the root README.md (stored with the
// version so the UI can show it), prompts/*.md one level down (the
// build ships them as manifest.prompt_files) and docs/**/*.{md,txt} (the
// reference files, manifest.doc_files): an app that imports anything
// else (JSON, node_modules) does not build on the node. arbor.yaml at the
// root is read for the deploy's defaults (CollectedSources.Defaults); it does
// not travel with the build. The CLI calls it directly.
func CollectBundleSources(dir, entry string) (CollectedSources, error) {
	return CollectBundleSourcesFS(os.DirFS(dir), entry)
}

// CollectBundleSourcesFS is CollectBundleSources over any file tree rooted
// at the app: an embedded one (a go:embed of a bundle, such as the quality app's), an
// fstest.MapFS in a test, or a directory (os.DirFS). The same files travel
// and the same entry rule applies.
func CollectBundleSourcesFS(fsys fs.FS, entry string) (CollectedSources, error) {
	if entry == "" {
		entry = "app.ts"
	}
	entry = path.Clean(strings.TrimPrefix(strings.ReplaceAll(entry, `\`, "/"), "./"))
	if _, err := fs.Stat(fsys, entry); err != nil {
		return CollectedSources{}, domain.Invalid("app entry not found", domain.FieldDetail("entry", "io", err.Error()))
	}
	files := map[string]string{}
	walkErr := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p != "." && (name == "node_modules" || name == "dist" || strings.HasPrefix(name, ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if !collected(p) {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		files[p] = string(data)
		return nil
	})
	if walkErr != nil {
		return CollectedSources{}, domain.Invalid("cannot read sources", domain.FieldDetail("dir", "io", walkErr.Error()))
	}
	defaults, scope, err := readProject(fsys)
	if err != nil {
		return CollectedSources{}, err
	}
	return CollectedSources{Source: catalog.Source{Entry: entry, Files: files}, Defaults: defaults, Scope: scope}, nil
}

// collected reports whether a file (relative slash path) travels with a
// build: any .ts, the root README.md, the root package.json (the version a
// release carries, BuildCmd.Version), prompts/<name>.md, and the reference
// files under docs/ at any depth (.md and .txt; the build ships them as
// manifest.doc_files, model.md §6 "Reference files and search").
func collected(rel string) bool {
	if strings.HasSuffix(rel, ".ts") || rel == "README.md" || rel == PackageJSON || domain.ValidDocPath(rel) {
		return true
	}
	name, ok := strings.CutPrefix(rel, "prompts/")
	return ok && !strings.Contains(name, "/") && strings.HasSuffix(name, ".md")
}

// readProject is arbor.yaml's defaults key as JSON (nil when there is no
// arbor.yaml, {} when it sets no defaults) and its scope ("" when it names
// none); YAML that is not valid, defaults that are not a mapping, or a scope
// that is not an npm scope is req.invalid.params on field arbor.yaml.
func readProject(fsys fs.FS) (json.RawMessage, string, error) {
	raw, err := fs.ReadFile(fsys, ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", domain.Invalid("cannot read "+ProjectFile, domain.FieldDetail(ProjectFile, "io", err.Error()))
	}
	var project struct {
		Defaults any    `yaml:"defaults"`
		Scope    string `yaml:"scope"`
	}
	if err := yaml.Unmarshal(raw, &project); err != nil {
		return nil, "", domain.Invalid(ProjectFile+" is not valid YAML", domain.FieldDetail(ProjectFile, "format.yaml", err.Error()))
	}
	if project.Scope != "" && !ValidPackageScope(project.Scope) {
		return nil, "", domain.Invalid(ProjectFile+"'s scope is not an npm scope",
			domain.FieldDetail(ProjectFile+".scope", "format.npm_scope", project.Scope+": @ and a lowercase name (@arbor, @my-org)"))
	}
	if project.Defaults == nil {
		return json.RawMessage(`{}`), project.Scope, nil
	}
	if _, ok := project.Defaults.(map[string]any); !ok {
		return nil, "", domain.Invalid(ProjectFile+"'s defaults are settings", domain.FieldDetail(ProjectFile+".defaults", "format", "defaults is a mapping of settings"))
	}
	out, err := json.Marshal(project.Defaults)
	if err != nil {
		return nil, "", domain.Invalid(ProjectFile+"'s defaults do not map to JSON", domain.FieldDetail(ProjectFile+".defaults", "format.yaml", err.Error()))
	}
	return out, project.Scope, nil
}
