package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/loaapp/arbor/store/memory"
)

// A stdio server the operator's tools file starts is given a minimal
// environment from the node (PATH, HOME and their like) and the variables
// its entry names, never the node's whole environment: no ARBOR_* secret,
// database URL or cloud credential reaches a third-party server unasked.
func TestAStdioServerGetsAMinimalEnvironmentNotTheNodes(t *testing.T) {
	t.Setenv("ARBOR_SECRET", "node-token-secret")
	t.Setenv("ARBOR_POSTGRES_URL", "postgres://u:p@db/arbor")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "cloud-secret")
	t.Setenv("SOME_UNRELATED", "x")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", "/home/op")
	src, err := New(nil, Options{Clock: memory.NewClock(time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC))})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := src.transport(context.Background(), Server{Name: "s", Command: []string{"/bin/true"}, Env: map[string]string{"SERVER_KEY": "given"}})
	if err != nil {
		t.Fatal(err)
	}
	ct, ok := tr.(*mcp.CommandTransport)
	if !ok {
		t.Fatalf("transport %T", tr)
	}
	env := strings.Join(ct.Command.Env, "\n")
	for _, leaked := range []string{"ARBOR_SECRET", "ARBOR_POSTGRES_URL", "AWS_SECRET_ACCESS_KEY", "SOME_UNRELATED"} {
		if strings.Contains(env, leaked+"=") {
			t.Errorf("the server was given %s from the node's environment", leaked)
		}
	}
	for _, want := range []string{"PATH=/usr/bin:/bin", "HOME=/home/op", "SERVER_KEY=given"} {
		if !strings.Contains(env, want) {
			t.Errorf("the server's environment lacks %q: %v", want, ct.Command.Env)
		}
	}
}
