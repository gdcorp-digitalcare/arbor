// Package races holds the Postgres store's tests of concurrent writers (the
// stress tests, the races of an actor's own close, a parent's and a child's
// commits, and a fork against an archive), and nothing else: it has no code, only tests
// (build tag integration). They are apart from the store's own package so
// the integration packages run side by side, each well inside the
// per-package timeout; the helpers they share with store/postgres are
// store/plantest's. K-88's blob and renewal tests stay in store/postgres
// beside the kit they share with a test of its test-only exports.
package races
