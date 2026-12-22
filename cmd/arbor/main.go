// Command arbor is the single binary for Arbor: runtime node,
// client, admin, and telemetry commands.
package main

import (
	"os"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/cli"
	"github.com/loaapp/arbor/docs"
)

// main hands the CLI the shipped documentation: the docs package is
// imported here and nowhere else in non-test code, so a document's change
// recompiles only it and this binary (CLAUDE.md "Test inputs").
func main() {
	os.Exit(cli.Main(os.Args[1:], arbor.WithDocs(docs.FS())))
}
