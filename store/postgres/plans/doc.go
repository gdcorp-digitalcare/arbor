// Package plans holds the Postgres store's plan tests that need none of
// its test-only exports (store/postgres/export_test.go), and nothing else:
// it has no code, only tests (build tag integration). They are apart from
// the store's own package so the two integration packages run side by
// side, each well inside the per-package timeout. The young-plan survey
// and the plan tests that read the store's statements through those
// exports stay in store/postgres, and the stream reads' tests (the heal's,
// a stream's prev, the pump's page) are store/postgres/plans/streams's; the
// helpers all use are store/plantest's.
package plans
