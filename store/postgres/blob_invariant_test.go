//go:build integration

package postgres_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The blob invariant (K-88): every sha a row names exists in ledger_blob. No
// foreign key says so (a step's entries_ref and an outbox row's payload_ref
// are partial-indexed columns, not references), and commit_step names a blob
// in its rows before it puts it, at the commit's end, so a commit that left
// out a put on one exit, or an archive that deleted a shared blob between
// the rows and the put, would leave a row whose read returns nothing. It is
// asserted after each commit of the contract suite and of the stress
// harness (for the commit's session, existing blobs included, not only the
// ones the commit made), and on what every contract case leaves.

// TestBlobInvariant_EdgeBodiesAreNamedAndPut calls commit_step as the store
// does, but with what the store itself never sends: a step recorded as ”
// (jsonArg makes empty bytes NULL) and an outbox send with no body key (a
// sendJSON always writes one), beside a send whose body is JSON null. Each
// row names a sha, or NULL for no body, and every sha named is put: the end
// loop takes the outbox bodies from the rows the insert writes, with its
// expression, and puts ” like any other body.
func TestBlobInvariant_EdgeBodiesAreNamedAndPut(t *testing.T) {
	k := newBlobKit(t, 0)
	ctx := k.ctx
	k.createSession("ses-edge", "e-root")
	c := k.claim("e-root")
	sends := `[{"to": "@outside", "type": "reply", "body": null, "trace": "", "grant": []},
	           {"to": "@outside", "type": "reply", "trace": "", "grant": []}]`
	_, err := k.pool.Exec(ctx, `SELECT commit_step($1, $2, 1, $3, '', '[]'::jsonb, $4::bigint[], '{}'::text[], NULL, 'running', NULL,
		$5::jsonb, NULL, '{}'::jsonb, '[]'::jsonb, '[]'::jsonb, true, $6, $7)`,
		"e-root", c.Agent.Epoch, blobNode, blobSeqs(c), sends, domain.MaxTreeDepth, k.t0)
	require.NoError(t, err)

	var entries *string
	require.NoError(t, k.pool.QueryRow(ctx, `SELECT entries_ref FROM turn_step WHERE agent_id = 'e-root' AND step = 1`).Scan(&entries))
	require.NotNil(t, entries)
	require.Equal(t, blobSha(blobRaw(``)), *entries, "a step recorded as '' names the sha of ''")

	rows, err := k.pool.Query(ctx, `SELECT payload_ref FROM outbox_event WHERE agent_id = 'e-root' AND kind = 'reply' ORDER BY pos`)
	require.NoError(t, err)
	var refs []*string
	for rows.Next() {
		var r *string
		require.NoError(t, rows.Scan(&r))
		refs = append(refs, r)
	}
	require.NoError(t, rows.Err())
	require.Len(t, refs, 2)
	require.NotNil(t, refs[0])
	require.Equal(t, blobSha(blobRaw(`null`)), *refs[0], "a JSON null body names the sha of 'null'")
	require.Nil(t, refs[1], "a send with no body names no blob")

	got, err := danglingBlobs(ctx, k.pool, "ses-edge")
	require.NoError(t, err)
	require.Empty(t, got, "every sha a row names is stored")
}
