package pgerr_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/storeerr"
	"github.com/loaapp/arbor/storeerr/pgerr"
)

func TestNilIsInternalAndNoError(t *testing.T) {
	got, pe := pgerr.Classify(context.Background(), nil)
	assert.Equal(t, storeerr.Internal, got)
	assert.Nil(t, pe)
}

// CONSTRUCTED: the server's error built with each code, as pgconn hands it
// over. 57P01 (terminated, server
// stopped), 53300 (a role's connection limit), 57014, 40001, 40P01, 23505,
// P0001, 42601 and 42P01 are staged for real in pgerr_integration_test.go;
// class 08, 57P02 and 57P03 are not (they need a protocol fault, a crash
// or a server starting up).
func TestBySQLState(t *testing.T) {
	bg := context.Background()
	for code, want := range map[string]storeerr.Class{
		"08000": storeerr.Unavailable, // connection_exception
		"08003": storeerr.Unavailable, // connection_does_not_exist
		"08006": storeerr.Unavailable, // connection_failure
		"08001": storeerr.Unavailable, // sqlclient_unable_to_establish_sqlconnection
		"08004": storeerr.Unavailable, // sqlserver_rejected_establishment_of_sqlconnection
		"08P01": storeerr.Unavailable, // protocol_violation
		"57P01": storeerr.Unavailable, // admin_shutdown
		"57P02": storeerr.Unavailable, // crash_shutdown
		"57P03": storeerr.Unavailable, // cannot_connect_now
		"53300": storeerr.Unavailable, // too_many_connections
		"57014": storeerr.Driver,      // query_canceled with a live context (statement_timeout)
		"40001": storeerr.Driver,      // serialization_failure: the store's retry
		"40P01": storeerr.Driver,      // deadlock_detected: the store's retry
		"23505": storeerr.Driver,      // unique_violation
		"P0001": storeerr.Driver,      // raise_exception
		"2D000": storeerr.Driver,      // invalid_transaction_termination: a COMMIT inside a transaction block (renew_leases)
		"53100": storeerr.Driver,      // disk_full
		"53200": storeerr.Driver,      // out_of_memory
		"28P01": storeerr.Driver,      // invalid_password: a misconfiguration, the store's (internal)
		"3D000": storeerr.Driver,      // invalid_catalog_name: no such database
		"XX001": storeerr.Driver,      // data_corrupted
		"0800":  storeerr.Driver,      // not a SQLSTATE of class 08 (four characters)
	} {
		err := fmt.Errorf("call: %w", &pgconn.PgError{Severity: "ERROR", Code: code, Message: "m"})
		got, pe := pgerr.Classify(bg, err)
		assert.Equal(t, want, got, "SQLSTATE %s", code)
		if want == storeerr.Driver {
			assert.Equal(t, code, pe.Code)
		} else {
			assert.Nil(t, pe)
		}
	}
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	got, _ := pgerr.Classify(cancelled, &pgconn.PgError{Code: "57014"})
	assert.Equal(t, storeerr.Unavailable, got, "57014 while the call's context is done is the cancel pgx sent for it")
}

// CONSTRUCTED: failures with no code (the network's, a closed connection's
// value, a bare EOF), as the driver would wrap them.
func TestNoCode(t *testing.T) {
	bg := context.Background()
	for name, c := range map[string]struct {
		err  error
		want storeerr.Class
	}{
		"net.OpError (a reset socket)": {&net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, storeerr.Unavailable},
		"ECONNREFUSED wrapped":         {fmt.Errorf("dial: %w", syscall.ECONNREFUSED), storeerr.Unavailable},
		"EPIPE wrapped":                {fmt.Errorf("write: %w", syscall.EPIPE), storeerr.Unavailable},
		"os.ErrDeadlineExceeded":       {fmt.Errorf("read: %w", os.ErrDeadlineExceeded), storeerr.Unavailable},
		"pgconn.ErrConnClosed wrapped": {fmt.Errorf("exec: %w", pgconn.ErrConnClosed), storeerr.Unavailable},
		"context error wrapped":        {fmt.Errorf("timeout: %w", context.DeadlineExceeded), storeerr.Unavailable},
		"bare io.EOF":                  {io.EOF, storeerr.Internal},
		"bare io.ErrUnexpectedEOF":     {fmt.Errorf("decode: %w", io.ErrUnexpectedEOF), storeerr.Internal},
		"an unrecognised error":        {errors.New("something nobody knows"), storeerr.Internal},
	} {
		got, pe := pgerr.Classify(bg, c.err)
		assert.Equal(t, c.want, got, "%s: %T %v", name, c.err, c.err)
		assert.Nil(t, pe, name)
	}
}
