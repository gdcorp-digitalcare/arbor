//go:build integration

package runtime

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// A relay's setup that fails part way ends, and its cleanup returns. The
// database the relay is opened over is reached through a role that may hold
// only so many connections at once (a database's CONNECTION LIMIT does not
// bind the superuser the package's server makes), so the setup's Nth
// connection is refused as a full server refuses it (SQLSTATE 53300). The
// limits put the refusal at each step that makes a connection: the pool's
// own (3 of 8), the sentinels' connection (the 9th), and a watch's (the
// 10th). A pool's Close waits for every connection lent, so a setup that
// returned with one still held hung its test's cleanup until the package's
// timeout (CI's hyperv host, 2026-11-14).
func TestWakePathSetupFailureEnds(t *testing.T) {
	for _, limit := range []int{3, wpPGConns + 1, wpPGConns + 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			done := make(chan error, 1)
			go func() { done <- wpSetupFailsAt(t, limit) }()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(30 * time.Second): // a hang guard, never a measure
				t.Fatalf("the setup or its cleanup did not end with the role limited to %d connections", limit)
			}
		})
	}
}

// wpSetupFailsAt opens a relay as a role limited to limit connections and
// returns an error when the setup does not fail; a cleanup that does not
// return is the caller's guard's to see.
func wpSetupFailsAt(t *testing.T, limit int) error {
	var cl wpCleanups
	defer cl.run()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, pgAdminURL)
	if err != nil {
		return err
	}
	// closed last: the role's drop below runs on it
	cl.add(func() { _ = admin.Close(ctx) })
	role := fmt.Sprintf("arbor_wp_limited_%d_%d", os.Getpid(), limit)
	if _, err := admin.Exec(ctx, fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD 'x' CONNECTION LIMIT %d", pgx.Identifier{role}.Sanitize(), limit)); err != nil {
		return err
	}
	cl.add(func() {
		if _, err := admin.Exec(ctx, "DROP ROLE "+pgx.Identifier{role}.Sanitize()); err != nil {
			fmt.Fprintf(os.Stderr, "drop role %s: %v\n", role, err)
		}
	})
	name := fmt.Sprintf("arbor_wp_%d_%d", os.Getpid(), wpPGDatabases.Add(1))
	if err := wpPGCreateDB(ctx, name, wpTemplate(t), &cl); err != nil {
		return err
	}
	u, err := url.Parse(pgAdminURL)
	if err != nil {
		return err
	}
	u.User = url.UserPassword(role, "x")
	u.Path = "/" + name
	cfg, err := pgxpool.ParseConfig(u.String())
	if err != nil {
		return err
	}
	_, err = wpPGOpen(ctx, cfg, &cl)
	if err == nil {
		return fmt.Errorf("the setup succeeded with the role limited to %d connections", limit)
	}
	t.Logf("limit %d: %v", limit, err)
	return nil
}
