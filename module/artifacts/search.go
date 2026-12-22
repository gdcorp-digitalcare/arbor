package artifacts

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/textindex"
)

// Search is a facility of this module (docs/2026-10-04-design-resource.md §4): a
// lexical ranking (textindex, BM25) over the bundle's reference files (an
// actor whose definition opts in with `.docs({ search: true })`) and over
// the searchable kinds the caller reads. Each kind's index is per scope,
// built on first use and kept per process until a version in the scope
// moves (a write on another node is seen at the next search).

// Hit is one result: a section of a source. Source is "docs" or an
// artifact kind; Ref is what read takes (a docs path, or
// kind/name@version); Section the heading path ("" for a whole file or an
// unsectioned artifact).
type Hit struct {
	Source  string  `json:"source"`
	Ref     string  `json:"ref"`
	Section string  `json:"section,omitempty"`
	Snippet string  `json:"snippet"`
	Score   float64 `json:"score"`
}

// MaxQuery bounds a search query.
const MaxQuery = 512

// SortHits orders hits from several sources deterministically: score
// (highest first), then source, ref, section; and keeps the best limit
// (1..textindex.MaxLimit, 0 = the default).
func SortHits(hits []Hit, limit int) []Hit {
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Ref != b.Ref {
			return a.Ref < b.Ref
		}
		return a.Section < b.Section
	})
	if limit <= 0 {
		limit = textindex.DefaultLimit
	}
	limit = min(limit, textindex.MaxLimit)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

// searchFile is the file name an instance's content is indexed under (a
// markdown kind splits at headings like a reference file); refOfFile
// reads the instance's path back.
func searchFile(v Version) string {
	if strings.HasPrefix(v.Mime, "text/markdown") {
		return v.Path() + ".md"
	}
	return v.Path() + ".txt"
}

func refOfFile(file string) string {
	return strings.TrimSuffix(strings.TrimSuffix(file, ".md"), ".txt")
}

// searchKey is one index: the current versions of a kind in one scope.
type searchKey struct{ app, scope, kind string }

// searchEntry is a built index and the versions it was built from (sig is
// their paths, in order: a write anywhere moves it).
type searchEntry struct {
	sig      string
	ix       *textindex.Index
	versions map[string]Version
}

const searchIndexMax = 256

func (m *Module) dropIndex(id ID) {
	m.mu.Lock()
	delete(m.indexes, searchKey{id.App, id.Scope, id.Kind})
	m.mu.Unlock()
}

func (m *Module) dropIndexes(app string) {
	m.mu.Lock()
	for k := range m.indexes {
		if k.app == app {
			delete(m.indexes, k)
		}
	}
	m.mu.Unlock()
}

// index is the kind's index in scope, rebuilt when its versions moved.
func (m *Module) index(ctx context.Context, key searchKey) (*searchEntry, error) {
	live, err := m.store.List(ctx, Filter{App: key.app, Scopes: []string{key.scope}, Kind: key.kind})
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(live))
	for _, v := range live {
		paths = append(paths, v.Path())
	}
	sig := strings.Join(paths, "\n")
	m.mu.Lock()
	e, ok := m.indexes[key]
	m.mu.Unlock()
	if ok && e.sig == sig {
		return e, nil
	}
	files := map[string]string{}
	versions := map[string]Version{}
	for _, v := range live {
		data, err := m.content(ctx, v)
		if err != nil {
			return nil, err
		}
		files[searchFile(v)] = string(data)
		versions[v.Path()] = v
	}
	e = &searchEntry{sig: sig, ix: textindex.New(files), versions: versions}
	m.mu.Lock()
	if len(m.indexes) >= searchIndexMax {
		m.indexes = map[searchKey]*searchEntry{}
	}
	m.indexes[key] = e
	m.mu.Unlock()
	return e, nil
}

// treeKeys is the scope keys of a session's tree that hold an instance of
// kind: the session's own, and its agents' private cells.
func (m *Module) treeKeys(ctx context.Context, app, session, kind string) ([]string, error) {
	vs, err := m.store.List(ctx, Filter{App: app, SessionTree: session, Kind: kind})
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, v := range vs {
		if !slices.Contains(keys, v.Scope) {
			keys = append(keys, v.Scope)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// SearchKinds is the searchable kinds the caller reads, in its order (an
// actor's listing, else the declaration's): a kind its grants read, or any
// kind for a signed-in participant (its own instances).
func SearchKinds(acc Access) []string {
	var kinds []string
	if a := acc.Caller.Actor; a != nil {
		kinds = a.Config.Kinds
	} else {
		kinds = acc.Decl.KindNames()
	}
	var out []string
	for _, kn := range kinds {
		k, ok := acc.Decl.Kinds[kn]
		if ok && k.Searchable() && (acc.Caller.mayReadKind(kn, k) || acc.Caller.mayOwn()) {
			out = append(out, kn)
		}
	}
	return out
}

// Search ranks the sections of the searchable kinds the caller reads
// (those in kinds when given) against query and returns every hit it
// sees, ordered and cut at limit. The reference files are an actor's
// (searchDocs).
func (m *Module) Search(ctx context.Context, acc Access, query string, kinds []string, limit int) ([]Hit, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(textindex.Tokens(query)) == 0 {
		return nil, domain.Invalid("query is required: words to look for", domain.FieldDetail("q", "required", "a query"))
	}
	if len(query) > MaxQuery {
		return nil, domain.Invalid("the query is too long", domain.FieldDetail("q", "range.size", "at most 512 bytes"))
	}
	w, err := m.whereOf(ctx, acc.Scope)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, kn := range SearchKinds(acc) {
		if len(kinds) > 0 && !slices.Contains(kinds, kn) {
			continue
		}
		k := acc.Decl.Kinds[kn]
		keys, tree := readKeys(k, w, acc.Caller)
		if tree != "" {
			// a participant's or an operator's session-wide kind: every
			// key of the session's tree holding one, an agent's private
			// cells too, as its list reads them (visible decides each hit)
			if keys, err = m.treeKeys(ctx, w.app, tree, kn); err != nil {
				return nil, err
			}
		}
		for _, scope := range keys {
			e, err := m.index(ctx, searchKey{w.app, scope, kn})
			if err != nil {
				return nil, err
			}
			for _, h := range e.ix.Search(query, nil, textindex.MaxLimit) {
				ref := refOfFile(h.Path)
				v, ok := e.versions[ref]
				if !ok || !acc.Caller.visible(v, k) {
					continue
				}
				hits = append(hits, Hit{Source: kn, Ref: ref, Section: h.Heading, Snippet: h.Snippet, Score: h.Score})
			}
		}
	}
	return SortHits(hits, limit), nil
}
