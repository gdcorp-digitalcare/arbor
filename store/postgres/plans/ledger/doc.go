// Package ledger holds the Postgres store's tests of what reading the ledger
// costs (a ledger page, an actor's page read first, a session's head, the
// open-turn table, the head checks, the snapshot) that need none of its
// test-only exports (store/postgres/export_test.go), and nothing else: it
// has no code, only tests (build tag integration). The plan tests that read
// the store's statements through those exports stay in store/postgres; the
// helpers all use are store/plantest's.
package ledger
