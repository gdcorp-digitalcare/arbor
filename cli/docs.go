package cli

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/textindex"
)

// newDocsCmd is `arbor docs`: the documentation shipped in the binary,
// searched and shown with no checkout and no node (for a person, or an
// agent told to consult arbor docs).
func newDocsCmd(cfg *cliConfig) *cobra.Command {
	c := &cobra.Command{
		Use:   "docs",
		Short: "Search and read Arbor's documentation, shipped in the binary",
		Long: `The repository's docs/*.md, docs/scenarios/*.md and docs/console-handoff/*.md
ship inside the binary.
search ranks their sections (split at Markdown headings) against a query
(BM25) and prints path:line, the heading and a snippet; show prints a file,
or one section of it with --heading. Both work offline.`,
	}
	c.AddCommand(newDocsSearchCmd(cfg), newDocsGetCmd(cfg), newDocsListCmd(cfg))
	return c
}

// docsHit is one search result as printed.
type docsHit struct {
	Path    string  `json:"path"`
	Line    int     `json:"line"`
	Heading string  `json:"heading"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

// docsOf is the documentation arbor.WithDocs among opts gives (the last
// one); nil when none does. The options are applied to a scratch Deps,
// which they only fill.
func docsOf(opts []arbor.Option) fs.FS {
	var d arbor.Deps
	for _, o := range opts {
		if o != nil {
			o(&d)
		}
	}
	return d.Docs
}

// shippedFS is the shipped documentation, or unavailable.docs when the
// binary was built without it (a CLI built with no arbor.WithDocs: the
// documents live in the docs package, which only cmd/arbor imports).
func (c *cliConfig) shippedFS() (fs.FS, error) {
	if c.docs == nil {
		return nil, domain.New("unavailable.docs", "this binary was built without the shipped documentation (arbor.WithDocs)")
	}
	return c.docs, nil
}

// shippedDocs is every shipped document by path.
func (c *cliConfig) shippedDocs() (map[string]string, error) {
	docs, err := c.shippedFS()
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	err = fs.WalkDir(docs, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(docs, p)
		if err != nil {
			return err
		}
		files[p] = string(raw)
		return nil
	})
	if err != nil {
		return nil, domain.Internal("read the shipped docs", err)
	}
	return files, nil
}

func newDocsSearchCmd(cfg *cliConfig) *cobra.Command {
	var limit int
	var asJSON bool
	c := &cobra.Command{
		Use:   "search <query...>",
		Short: "Search the docs by section; prints path:line heading and a snippet",
		Long: `Ranks the shipped docs' sections (split at Markdown headings) against the
query (BM25) and prints the best --limit, each path:line, its heading and a
snippet. --json prints [{path, line, heading, snippet, score}].

  arbor docs search session fork intercepts
  arbor docs search overlay keys --json | jq -r '.[] | "\(.path):\(.line) \(.heading)"'`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			files, err := cfg.shippedDocs()
			if err != nil {
				return err
			}
			hits := textindex.New(files).Search(strings.Join(args, " "), nil, limit)
			out := make([]docsHit, 0, len(hits))
			for _, h := range hits {
				out = append(out, docsHit{Path: h.Path, Line: headingLine(files[h.Path], h.Heading), Heading: h.Heading, Snippet: h.Snippet, Score: h.Score})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			if len(out) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no section matches; try other words, or arbor docs list")
			}
			for _, h := range out {
				fmt.Fprintf(cmd.OutOrStdout(), "%s:%d %s\n    %s\n", h.Path, h.Line, h.Heading, strings.Join(strings.Fields(h.Snippet), " "))
			}
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 8, fmt.Sprintf("at most this many sections (1..%d)", textindex.MaxLimit))
	c.Flags().BoolVar(&asJSON, "json", false, "print the hits as JSON")
	return c
}

func newDocsGetCmd(cfg *cliConfig) *cobra.Command {
	var heading string
	var asJSON bool
	c := &cobra.Command{
		Use:   "get <path> [--heading <heading>] [--json]",
		Short: "Print a shipped document, or one section of it",
		Long: `Prints a shipped document (docs/<path>; the docs/ prefix may be left out),
or with --heading one section of it (its heading, or its heading path
A > B; any case, its section number optional: "The rules" finds "5. The
rules"). --json prints {"path", "heading", "text"}.

  arbor docs get docs/agent.md
  arbor docs get model.md --heading "Glossary" --json | jq -r .text`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p := strings.TrimPrefix(args[0], "./")
			if !strings.HasPrefix(p, "docs/") {
				p = "docs/" + p
			}
			docs, err := cfg.shippedFS()
			if err != nil {
				return err
			}
			raw, err := fs.ReadFile(docs, p)
			if err != nil {
				e := domain.NotFound("doc", args[0])
				e.Reason = "no shipped document " + args[0] + ": arbor docs list names them"
				return e
			}
			text := string(raw)
			if heading != "" {
				ex, err := textindex.New(map[string]string{p: string(raw)}).Read(p, heading)
				if err != nil {
					return err
				}
				text = ex.Text
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"path": p, "heading": heading, "text": text})
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), text)
			return err
		},
	}
	c.Flags().StringVar(&heading, "heading", "", "print only this section (its heading, or its heading path A > B)")
	addJSONFlag(c, &asJSON, `print {"path", "heading", "text"}`)
	return c
}

func newDocsListCmd(cfg *cliConfig) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list [--json]",
		Short: "List the shipped documents",
		Long: `Lists the shipped documents, a path a line, by path; the console handoff's
entries (docs/console-handoff/) newest first. --json prints {"docs": [paths]}.

  arbor docs list
  arbor docs list --json | jq -r '.docs[] | select(startswith("docs/scenarios/"))'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			files, err := cfg.shippedDocs()
			if err != nil {
				return err
			}
			paths := handoffNewestFirst(sortedMapKeys(files))
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), map[string][]string{"docs": paths})
			}
			for _, p := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			return nil
		},
	}
	addJSONFlag(c, &asJSON, `print {"docs": [paths]}`)
	return c
}

var mdHeading = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?)[ \t]*#*[ \t]*$`)

// headingLine is the 1-based line of the section heading names (its last
// part) in text; 1 when it names none.
func headingLine(text, heading string) int {
	if heading == "" {
		return 1
	}
	parts := strings.Split(heading, " > ")
	want := parts[len(parts)-1]
	for i, ln := range strings.Split(text, "\n") {
		if m := mdHeading.FindStringSubmatch(ln); m != nil && strings.TrimSpace(m[1]) == want {
			return i + 1
		}
	}
	return 1
}

// handoffDir is where the console handoff's entries live, one file a change,
// named by date (docs/console-handoff.md's header).
const handoffDir = "docs/console-handoff/"

// handoffNewestFirst is sorted paths with the console handoff's entries,
// which sort by date, reversed in place: the newest first (and the
// directory's README, which sorts after every date, before them).
func handoffNewestFirst(paths []string) []string {
	from, to := -1, -1
	for i, p := range paths {
		if strings.HasPrefix(p, handoffDir) {
			if from < 0 {
				from = i
			}
			to = i + 1
		}
	}
	if from >= 0 {
		slices.Reverse(paths[from:to])
	}
	return paths
}
