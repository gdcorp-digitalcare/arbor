// Package shipped_test holds the tests that read what ships beside the Go
// code: the documents (the docs package, the binary's arbor docs and the
// console module's read_guide) and the console's sources under web/, read
// from disk. They live here, in a package nothing imports, so that a change
// to a document or to the console re-runs only this small package and
// leaves the root package, cli and tests/* cached (CLAUDE.md "Test inputs";
// internal/boundaries TestTestsReadNoDocumentsOrConsole keeps it so).
package shipped_test
