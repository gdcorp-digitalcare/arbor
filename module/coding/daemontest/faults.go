package daemontest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/workspace/tool"
)

// wrap is the tools the daemon serves: each the pinned tool set's own, behind
// the stand-in's door of a call, where a credential is refused, a refusal the
// test queued is answered, and a call the test holds waits.
func (d *Daemon) wrap(inner *tool.Registry) (*tool.Registry, error) {
	reg := tool.NewRegistry()
	for _, def := range inner.Defs() {
		name := def.Name
		if name == "git_fetch" {
			continue // not modelled: a call of it is refused loudly at the door
		}
		err := reg.Add(tool.Tool{Def: def, Handler: func(ctx context.Context, args json.RawMessage) (any, error) {
			if ref := d.takeFailure(name); ref != nil {
				return nil, ref
			}
			if h := d.takeHold(name); h != nil {
				if err := h.wait(ctx); err != nil {
					return nil, err
				}
			}
			out, ref := inner.Call(ctx, name, args)
			if ref != nil {
				return nil, ref
			}
			if name == "workspace" {
				out = d.asConfigured(out)
			}
			return out, nil
		}})
		if err != nil {
			return nil, fmt.Errorf("the tool %s could not be served: %w", name, err)
		}
	}
	return reg, nil
}

// FailNext makes the next call of the tool answer ref and do nothing; one
// call of it for each time it is queued, in order. A refusal that is not whole
// (a field missing, a retry that is not no, yes or after <seconds>) fails the
// test: the daemon makes no other.
func (d *Daemon) FailNext(toolName string, ref Refusal) {
	d.t.Helper()
	r := &tool.Refusal{Code: ref.Code, Reason: ref.Reason, Now: ref.Now, Next: ref.Next, Retry: ref.Retry, Details: ref.Details}
	if err := r.Check(); err != nil {
		d.t.Fatalf("daemontest: FailNext(%s): the refusal is not whole: %v", toolName, err)
	}
	d.mu.Lock()
	d.failures[toolName] = append(d.failures[toolName], r)
	d.mu.Unlock()
}

func (d *Daemon) takeFailure(name string) *tool.Refusal {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.failures[name]
	if len(q) == 0 {
		return nil
	}
	d.failures[name] = q[1:]
	return q[0]
}

// Hold is a call the daemon holds before it does anything, until it is
// released.
type Hold struct {
	tool    string
	reached chan struct{}
	release chan struct{}
	once    sync.Once
	taken   bool
}

// HoldNext makes the next call of the tool (of any tool, for "") wait, before
// it applies anything, until Release: a call that hangs. The test ends it at
// the latest.
func (d *Daemon) HoldNext(toolName string) *Hold {
	h := &Hold{tool: toolName, reached: make(chan struct{}), release: make(chan struct{})}
	d.mu.Lock()
	d.holds = append(d.holds, h)
	d.mu.Unlock()
	return h
}

// Reached is closed when a call has come to the hold and waits.
func (h *Hold) Reached() <-chan struct{} { return h.reached }

// Wait blocks until a call has come to the hold, and fails the test if none
// does in twenty seconds: a guard against a hang, not a wait.
func (h *Hold) Wait(t testing.TB) {
	t.Helper()
	select {
	case <-h.reached:
	case <-time.After(20 * time.Second):
		t.Fatalf("daemontest: no call came to the hold")
	}
}

// Release lets the held call go on, to do what it was asked.
func (h *Hold) Release() { h.once.Do(func() { close(h.release) }) }

func (h *Hold) wait(ctx context.Context) error {
	close(h.reached)
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Daemon) takeHold(name string) *Hold {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, h := range d.holds {
		if !h.taken && (h.tool == "" || h.tool == name) {
			h.taken = true
			return h
		}
	}
	return nil
}

// CutNext makes the next call of the tool be applied and its reply cut in the
// middle: the connection closes after part of the result event, as a host
// that died does, so that the caller does not know whether the call was done.
func (d *Daemon) CutNext(toolName string) {
	d.mu.Lock()
	d.cuts = append(d.cuts, toolName)
	d.mu.Unlock()
}

func (d *Daemon) takeCut(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i, c := range d.cuts {
		if c == name {
			d.cuts = append(d.cuts[:i], d.cuts[i+1:]...)
			return true
		}
	}
	return false
}

// cutWriter lets a reply through until the event that holds the result, then
// writes half of it and closes the connection.
type cutWriter struct {
	http.ResponseWriter
	cut bool
}

func (c *cutWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// FlushError flushes until the connection is cut, and after it is a no-op:
// the connection is the hijacker's and flushing it is a panic.
func (c *cutWriter) FlushError() error {
	if c.cut {
		return http.ErrAbortHandler
	}
	return http.NewResponseController(c.ResponseWriter).Flush()
}

func (c *cutWriter) Write(b []byte) (int, error) {
	if c.cut {
		return 0, http.ErrAbortHandler
	}
	if bytes.Contains(b, []byte(`"jsonrpc"`)) && !strings.Contains(string(b), `"method"`) {
		c.cut = true
		half := b[:len(b)/2]
		_, _ = c.ResponseWriter.Write(half)
		rc := http.NewResponseController(c.ResponseWriter)
		_ = rc.Flush()
		if conn, _, err := rc.Hijack(); err == nil {
			_ = conn.Close()
		}
		return 0, http.ErrAbortHandler
	}
	return c.ResponseWriter.Write(b)
}
