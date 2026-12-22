// Package streams holds the plan tests of the Postgres store's reads of a
// stream: the heal's read of a stream's actor's rows, a stream's prev read
// off the row, the pump's page and the backlog read's prev once per page.
// They are apart from store/postgres/plans, which holds the delivery reads
// (the pump's and the sweeper's of the undelivered rows, the others step,
// the outbox's seeks by actor, the candidates and the kept-plan survey), so
// the two integration packages, each with a Postgres of its own, run side
// by side, each well inside the per-package time the CI guard allows. Like
// it, it has no code, only tests (build tag integration); the helpers both
// use are store/plantest's.
package streams
