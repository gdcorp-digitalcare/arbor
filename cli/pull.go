package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// newPullCmd is `arbor pull`: an environment's overrides back into the
// project as defaults (docs/2026-10-10-design-application.md §5).
func newPullCmd(cfg *cliConfig) *cobra.Command {
	var dryRun, asJSON bool
	c := &cobra.Command{
		Use:   "pull --env <env> [--dry-run]",
		Short: "Turn an environment's overrides into the project's defaults: arbor.yaml and prompts/",
		Long: `Reads the environment's overrides document (what an operator tuned and
published in the console or with arbor draft publish, or wrote with arbor settings override) and merges it into arbor.yaml's
defaults (RFC 7386: an object merges key by key, anything else replaces;
the rest of arbor.yaml stays as it is), and writes each prompt the
overrides give (prompt.<id>: store:<id>@<tag>, the text the node's store
has under that tag, or {text: ...} inline) to prompts/<id>.md. The next
deploy carries them to every environment.

It never pulls what lives only in an environment (models, providers,
credentials, hosts) nor a redacted value: those are listed as not pulled.
It prints the diff of each file it changes; --dry-run prints it and writes
nothing. --json prints the result as one object.

  arbor pull --env play --dry-run
  arbor pull --env play --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			cl, tgt, err := cfg.nodeClient(cmd, p, cfg.Env)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			app := url.PathEscape(p.Name)
			doc, _, err := readSettingsDoc(ctx, cl, app, catalog.SettingsOverrides)
			if err != nil {
				return err
			}
			var skipped []string
			prompts := map[string]domain.PromptValue{}
			if raw, ok := doc[domain.KeyPrefixPrompt].(map[string]any); ok {
				for id, v := range raw {
					var pv domain.PromptValue
					if b, err := json.Marshal(v); err == nil && json.Unmarshal(b, &pv) == nil {
						prompts[id] = pv
					}
				}
			}
			delete(doc, domain.KeyPrefixPrompt)
			skipped = append(skipped, stripEnvironmentOnly(doc)...)
			skipped = append(skipped, stripRedacted(doc, "")...)

			files := map[string][2]string{} // path -> before, after
			before, after, err := editProjectFile(p.Dir, func(top *yaml.Node) error {
				defaults := mapValue(top, "defaults")
				if defaults == nil || defaults.Kind != yaml.MappingNode {
					defaults = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
					setMapValue(top, "defaults", defaults)
				}
				return mergeYAML(defaults, doc)
			})
			if err != nil {
				return err
			}
			if string(before) != string(after) && len(doc) > 0 {
				files[usecase.ProjectFile] = [2]string{string(before), string(after)}
			}
			for _, id := range sortedMapKeys(prompts) {
				text, why, err := pullPrompt(ctx, cl, app, prompts[id])
				if err != nil {
					return err
				}
				if why != "" {
					skipped = append(skipped, "prompt."+id+" ("+why+")")
					continue
				}
				if !domain.ValidPromptID(id) {
					skipped = append(skipped, "prompt."+id+" (not a prompt id)")
					continue
				}
				rel := "prompts/" + id + ".md"
				if !strings.HasSuffix(text, "\n") {
					text += "\n"
				}
				old, _ := os.ReadFile(filepath.Join(p.Dir, filepath.FromSlash(rel)))
				if string(old) != text {
					files[rel] = [2]string{string(old), text}
				}
			}
			sort.Strings(skipped)

			if !dryRun {
				for _, rel := range sortedMapKeys(files) {
					full := filepath.Join(p.Dir, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						return domain.Internal("write "+rel, err)
					}
					if err := os.WriteFile(full, []byte(files[rel][1]), 0o644); err != nil {
						return domain.Internal("write "+rel, err)
					}
				}
			}
			if asJSON {
				changed := sortedMapKeys(files)
				return writeJSON(cmd.OutOrStdout(), map[string]any{"env": tgt.Env, "changed": changed, "not_pulled": orEmptyStrings(skipped), "dry_run": dryRun})
			}
			out := cmd.OutOrStdout()
			if len(files) == 0 {
				fmt.Fprintf(out, "%s: no changes\n", tgt.Env)
			}
			for _, rel := range sortedMapKeys(files) {
				fmt.Fprintf(out, "%s: updated from %s's overrides\n", rel, tgt.Env)
				printDiff(out, rel, files[rel][0], files[rel][1])
			}
			for _, s := range skipped {
				fmt.Fprintf(out, "not pulled: %s\n", s)
			}
			if dryRun && len(files) > 0 {
				fmt.Fprintln(out, "(--dry-run: nothing written)")
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the diffs and write nothing")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return c
}

// stripEnvironmentOnly removes from doc every field whose home is the
// environment (catalog.CheckDefaultsDoc's), and returns their paths.
func stripEnvironmentOnly(doc map[string]any) []string {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil
	}
	de := domain.As(catalog.CheckDefaultsDoc(arbor.ShippedSettings(), raw))
	if de == nil {
		return nil
	}
	var out []string
	for _, d := range de.Details {
		if d.Code != catalog.CodeEnvironmentOnly {
			continue
		}
		setPath(doc, strings.Split(d.Field, "."), nil, true)
		out = append(out, d.Field+" (environment only)")
	}
	return out
}

// stripRedacted removes every value shown redacted (a credential the node
// will not show) and returns their paths.
func stripRedacted(m map[string]any, prefix string) []string {
	var out []string
	for _, k := range sortedMapKeys(m) {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		switch v := m[k].(type) {
		case string:
			if v == domain.Redacted {
				delete(m, k)
				out = append(out, path+" (a credential)")
			}
		case map[string]any:
			out = append(out, stripRedacted(v, path)...)
			if len(v) == 0 {
				delete(m, k)
			}
		}
	}
	return out
}

// pullPrompt is the text a prompt value gives: inline, or what its store
// pointer names in the node's store; why says what keeps it from being
// pulled ("" when it was).
func pullPrompt(ctx context.Context, cl *client, app string, v domain.PromptValue) (text, why string, err error) {
	if v.Inline() {
		return v.Text, "", nil
	}
	target, ok := domain.ParsePromptPointer(v.Pointer)
	if !ok {
		return "", "not a prompt pointer: " + v.Pointer, nil
	}
	if target.Source != domain.PromptFromStore {
		return "", "a " + target.Source + " prompt stays where it is", nil
	}
	o := struct{ Target domain.PromptDecl }{target}
	var got struct {
		Latest   int            `json:"latest"`
		Tags     map[string]int `json:"tags"`
		Versions []struct {
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"versions"`
	}
	if err := cl.do(ctx, "GET", "/v1/admin/apps/"+app+"/prompts/"+url.PathEscape(o.Target.ID), nil, &got); err != nil {
		if domain.HasCode(err, "not_found") {
			return "", "the store has no prompt " + o.Target.ID, nil
		}
		return "", "", err
	}
	want := got.Latest
	if ref := o.Target.Ref; ref != "" {
		v, ok := domain.PromptRefVersion(ref)
		if !ok {
			v, ok = got.Tags[ref]
		}
		if !ok {
			return "", "no tag " + ref + " on " + o.Target.ID, nil
		}
		want = v
	}
	for _, v := range got.Versions {
		if v.Version == want {
			return v.Text, "", nil
		}
	}
	return "", fmt.Sprintf("no version %d of %s", want, o.Target.ID), nil
}

// printDiff prints the lines that changed between a and b, as a minimal
// line diff (- removed, + added) under a header naming the file.
func printDiff(w io.Writer, name, a, b string) {
	al, bl := splitLines(a), splitLines(b)
	// longest common subsequence, by dynamic programming over the lines
	lcs := make([][]int, len(al)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(bl)+1)
	}
	for i := len(al) - 1; i >= 0; i-- {
		for j := len(bl) - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	fmt.Fprintf(w, "--- a/%s\n+++ b/%s\n", name, name)
	i, j := 0, 0
	for i < len(al) || j < len(bl) {
		switch {
		case i < len(al) && j < len(bl) && al[i] == bl[j]:
			i++
			j++
		case j < len(bl) && (i == len(al) || lcs[i][j+1] >= lcs[i+1][j]):
			fmt.Fprintf(w, "+%s\n", bl[j])
			j++
		default:
			fmt.Fprintf(w, "-%s\n", al[i])
			i++
		}
	}
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func orEmptyStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
