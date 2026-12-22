//go:build integration

package integtest

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

// A port found free can be taken before the server binds it. The start
// then fails on that port and is tried again on another: the picker's first
// answer here is a port this test holds open.
func TestAStartOnATakenPortIsTriedAgainOnAnother(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	taken := l.Addr().(*net.TCPAddr).Port

	picks := 0
	url, stop, err := startPostgres(func() (int, error) {
		picks++
		if picks == 1 {
			return taken, nil
		}
		return freePort()
	})
	if err != nil {
		t.Fatalf("the start was not tried again: %v", err)
	}
	defer stop()
	if picks != 2 {
		t.Fatalf("picked a port %d times, want 2 (the taken one, then another)", picks)
	}
	if strings.Contains(url, ":"+strconv.Itoa(taken)+"/") {
		t.Fatalf("the server is said to be on the taken port: %s", url)
	}
}

// A server that cannot start on any port fails after its attempts, with the
// last error and the count.
func TestAStartThatNeverSucceedsFailsAfterItsAttempts(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	taken := l.Addr().(*net.TCPAddr).Port

	picks := 0
	_, _, err = startPostgres(func() (int, error) { picks++; return taken, nil })
	if err == nil {
		t.Fatal("a start on a port that is always taken succeeded")
	}
	if picks != startAttempts {
		t.Fatalf("picked a port %d times, want %d", picks, startAttempts)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(startAttempts)+" attempts") {
		t.Fatalf("the error does not say how many attempts were made: %v", err)
	}
}
