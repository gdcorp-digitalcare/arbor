package cli

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// A command that posts a message or opens a session sends an
// Idempotency-Key (docs/model.md §7.2, "A key on a post"): one per
// invocation, minted here unless --key names one, so the repeat of an
// invocation whose answer was lost (the reply dropped, a 5xx) lands once:
// the node answers the repeat with the first message or session. The key
// is printed (stderr; with --json in the body, beside the node's repeated
// mark), and a failure that leaves it unknown whether the request applied
// says how to repeat it.

const keyFlagHelp = "the request's Idempotency-Key (default: a fresh one); repeat an invocation whose answer was lost under the same --key and it lands once"

// withKey is cl sending key (the invocation's: --key, else a fresh one) as
// the Idempotency-Key of its requests, and the key.
func withKey(cl *client, key string) (*client, string) {
	if key == "" {
		key = uuid.NewString()
	}
	return cl.withHeader(domain.IdempotencyKeyHeader, key), key
}

// keyedFailure is err, the failure of a request sent under key: when it
// leaves it unknown whether the request applied (the node unavailable or
// failing, a request that got no answer), the command says how to repeat it.
func keyedFailure(cmd *cobra.Command, key string, err error) error {
	if err != nil && (domain.HasCode(err, domain.CodeUnavailable) || domain.HasCode(err, domain.CodeInternal)) {
		fmt.Fprintf(cmd.ErrOrStderr(), "it may have applied: repeat it with --key %s and the node answers the first attempt\n", key)
	}
	return err
}

// printKey tells which key a request went under (stderr).
func printKey(cmd *cobra.Command, key string) {
	fmt.Fprintf(cmd.ErrOrStderr(), "key: %s\n", key)
}
