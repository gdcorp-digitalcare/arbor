package tools

import "github.com/loaapp/arbor/domain"

// Searcher ranks an agent's resolved tools for tool_search (progressive
// loading, model.md §6). The seam is the domain's, so the loop consumes it
// without importing the registry; another (embeddings over the
// descriptions, a registry's search) is passed to the root's
// WithToolSearcher.
type Searcher = domain.ToolSearcher

// Lexical is the default Searcher: deterministic scoring over the name
// (exact, prefix, substring) and the token overlap with the description.
type Lexical = domain.LexicalToolSearch
