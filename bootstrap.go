package arbor

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// Bootstrap (model.md §4): on a node whose chain has users and that has no
// identity yet, Run mints one setup invite (the first admin: an employee
// with admin:write, 10 minutes) and prints its URL once; `arbor admin
// bootstrap` mints another from the box when the admin is lost.

// printSetup mints the start-up setup invite when there is no identity and
// prints "setup: <url>" to out. Nothing happens without users or out.
func (a *App) printSetup(ctx context.Context, out io.Writer, base string) error {
	if !a.Users || out == nil {
		return nil
	}
	inv, minted, err := a.Bootstrap.Do(ctx, false)
	if err != nil || !minted {
		return err
	}
	a.Telemetry.Logger().InfoContext(ctx, "bootstrap invite minted", slog.String("identity.subject", inv.Subject), slog.Time("expires_at", inv.ExpiresAt))
	_, err = fmt.Fprintf(out, "setup: %s (one time, expires %s)\n", directory.InviteURL(httpapi.ConsoleURL(base), inv.Code), inv.ExpiresAt.UTC().Format("15:04:05 MST"))
	return err
}

// AdminBootstrap is `arbor admin bootstrap`: it opens the coordination
// store cfg names (beside a node that may be running on it: a SQLite file's
// leases are left alone) and mints a setup invite whatever the store holds,
// for when the admin is lost. It returns the setup URL on base.
func AdminBootstrap(ctx context.Context, cfg Config, base string) (string, directory.Invite, error) {
	store := cfg.Store
	if cfg.InMemory {
		store = "memory"
	}
	if store == "" {
		store = cfg.PostgresURL
	}
	coord, closer, err := openCoord(ctx, cfg, store, nil, sqlite.OpenBeside)
	if err != nil {
		return "", directory.Invite{}, err
	}
	defer func() { _ = closer() }()
	identities, err := DirectoryStore(ctx, coord)
	if err != nil {
		return "", directory.Invite{}, err
	}
	u := usecase.Bootstrap{Identities: identities, Clock: SystemClock{}, IDs: UUIDGen{}, Codes: RandomCode}
	inv, _, err := u.Do(ctx, true)
	if err != nil {
		return "", directory.Invite{}, err
	}
	return directory.InviteURL(httpapi.ConsoleURL(base), inv.Code), inv, nil
}

// SetupBase is the base URL a setup link uses for a listener: the scheme
// and the listen address, with an unspecified host (":8080", 0.0.0.0, ::)
// read as localhost.
func SetupBase(scheme, addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return scheme + "://" + addr
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}
