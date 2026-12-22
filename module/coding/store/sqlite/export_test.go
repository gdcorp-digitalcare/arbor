package sqlite

import "context"

// Fail is the store's error helper, for the tests of its classification.
func Fail(ctx context.Context, op string, err error) error { return fail(ctx, op, err) }

// HostsQuery is the sweep's read of n states, for its plan test.
func HostsQuery(n int, limit bool) string { return hostsQuery(n, limit) }
