package sqlite

import "context"

// Fail is the store's error helper, for the tests of its classification.
func Fail(ctx context.Context, op string, err error) error { return fail(ctx, op, err) }

// ByCallQuery is the read of the version a call wrote, for a test that reads
// its plan; its arguments are the instance's app, scope, kind, name and the call.
const ByCallQuery = byCallQuery
