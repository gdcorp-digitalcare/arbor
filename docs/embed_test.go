package docs_test

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/loaapp/arbor/docs"
)

// The shipped tree is a well-formed fs.FS at the repository's paths: the
// root holds docs/, which holds the documents, scenarios/ and
// console-handoff/.
func TestTheShippedDocsAreAFileSystemAtTheRepositoryPaths(t *testing.T) {
	if err := fstest.TestFS(docs.FS(), "docs/model.md", "docs/scripting.md", "docs/agent.md", "docs/scenarios", "docs/console-handoff/README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(docs.FS(), "model.md"); err == nil {
		t.Fatal("a document is only at its repository path")
	}
}
