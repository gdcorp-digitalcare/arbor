package postgres

import "context"

// Fail is the store's error helper, for the tests of its classification.
func Fail(ctx context.Context, op string, err error) error { return fail(ctx, op, err) }

// HostsQuery is the sweep's read, for its plan test.
func HostsQuery(limit bool) string { return hostsQuery(limit) }
