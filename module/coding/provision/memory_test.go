package provision_test

import (
	"context"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/provisiontest"
)

func newMemory() *provision.Memory {
	return provision.NewMemory(provisiontest.NewClock())
}

func TestMemoryHonoursTheContract(t *testing.T) {
	provisiontest.Run(t, func(t *testing.T) provisiontest.Subject {
		m := newMemory()
		return provisiontest.Subject{
			Provisioner: m,
			Other:       m.WithScope("other"),
			HasDisk: func(_ context.Context, ref provision.HostRef) (bool, error) {
				return m.HasDisk(ref), nil
			},
			Crash: func(_ context.Context, ref provision.HostRef) error { m.Crash(ref, 137); return nil },
			Lose:  func(_ context.Context, ref provision.HostRef) error { m.Lose(ref); return nil },
		}
	})
}

func TestMemoryFaults(t *testing.T) {
	ctx := context.Background()
	spec := provisiontest.Spec("ws-1")

	t.Run("FailNext fails one call and applies nothing", func(t *testing.T) {
		m := newMemory()
		m.FailNext(provision.OpProvision)
		if _, err := m.Provision(ctx, spec); !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
			t.Fatalf("err = %v", err)
		}
		if hosts, _ := m.List(ctx); len(hosts) != 0 {
			t.Fatalf("a failed Provision made %d hosts", len(hosts))
		}
		if _, err := m.Provision(ctx, spec); err != nil {
			t.Fatalf("the next call is not failed: %v", err)
		}
	})

	t.Run("a Provision applied with its reply lost leaves a host List finds", func(t *testing.T) {
		m := newMemory()
		m.FailNextAfterApply(provision.OpProvision)
		if _, err := m.Provision(ctx, spec); !domain.HasCode(err, provision.CodeUnavailable) {
			t.Fatalf("err = %v", err)
		}
		hosts, _ := m.List(ctx)
		if len(hosts) != 1 || hosts[0].WorkspaceID != "ws-1" {
			t.Fatalf("hosts = %+v, want the one the lost reply made", hosts)
		}
		// the caller retries, or asks, and learns the host is there
		retry, err := m.Provision(ctx, spec)
		if err != nil || retry.Ref != hosts[0].Ref {
			t.Fatalf("retry = %+v, %v, want the host the lost reply made", retry, err)
		}
		if got, err := m.Get(ctx, "ws-1"); err != nil || got.Ref != retry.Ref {
			t.Fatalf("Get = %+v, %v", got, err)
		}
	})

	t.Run("a backend that is down refuses everything until it is back", func(t *testing.T) {
		m := newMemory()
		h, _ := m.Provision(ctx, spec)
		m.SetUnavailable(true)
		if _, err := m.Status(ctx, h.Ref); !domain.HasCode(err, provision.CodeUnavailable) {
			t.Fatalf("Status: %v", err)
		}
		if err := m.Destroy(ctx, h.Ref); !domain.HasCode(err, provision.CodeUnavailable) {
			t.Fatalf("Destroy: %v", err)
		}
		m.SetUnavailable(false)
		if st, err := m.Status(ctx, h.Ref); err != nil || st.State != provision.StateRunning {
			t.Fatalf("Status = %+v, %v", st, err)
		}
	})

	t.Run("a host that never becomes running stays starting until it is told", func(t *testing.T) {
		m := newMemory()
		m.HoldStarting(true)
		h, _ := m.Provision(ctx, spec)
		st, _ := m.Status(ctx, h.Ref)
		if st.State != provision.StateStarting || st.Endpoint != "" {
			t.Fatalf("status = %+v, want starting with no endpoint", st)
		}
		m.Ready(h.Ref)
		st, _ = m.Status(ctx, h.Ref)
		if st.State != provision.StateRunning || st.Endpoint == "" {
			t.Fatalf("status = %+v", st)
		}
	})

	t.Run("a restarted host has another endpoint, as a published port does", func(t *testing.T) {
		m := newMemory()
		h, _ := m.Provision(ctx, spec)
		_ = m.Stop(ctx, h.Ref)
		again, err := m.Start(ctx, h.Ref)
		if err != nil || again.Endpoint == h.Endpoint {
			t.Fatalf("started = %+v, %v; first endpoint %s", again, err, h.Endpoint)
		}
	})
}

// A route makes a running host answer at the address a test serves, also a
// host made before the route was set; a host that is not running has none.
func TestMemoryRoutesAHostToAServedAddress(t *testing.T) {
	ctx := context.Background()
	m := newMemory()
	h, err := m.Provision(ctx, provisiontest.Spec("ws-1"))
	if err != nil {
		t.Fatal(err)
	}
	if h.Endpoint == "http://127.0.0.1:9" {
		t.Fatal("not routed yet")
	}
	m.RouteTo(func(ref provision.HostRef) string { return "http://127.0.0.1:9/" + ref.ID })
	for name, got := range map[string]func() (string, error){
		"Get":    func() (string, error) { h, err := m.Get(ctx, "ws-1"); return h.Endpoint, err },
		"Status": func() (string, error) { s, err := m.Status(ctx, h.Ref); return s.Endpoint, err },
	} {
		ep, err := got()
		if err != nil || ep != "http://127.0.0.1:9/"+h.Ref.ID {
			t.Fatalf("%s: endpoint %q, err %v", name, ep, err)
		}
	}
	m.HoldStarting(true)
	held, err := m.Provision(ctx, provisiontest.Spec("ws-2"))
	if err != nil || held.Endpoint != "" {
		t.Fatalf("a starting host has no endpoint: %q %v", held.Endpoint, err)
	}
	m.RouteTo(nil)
	if h, _ := m.Get(ctx, "ws-1"); h.Endpoint == "http://127.0.0.1:9/"+h.Ref.ID {
		t.Fatal("the route was not cleared")
	}
}

func TestMemoryWithNoKeptDiskHonoursTheDisklessContract(t *testing.T) {
	provisiontest.Run(t, func(t *testing.T) provisiontest.Subject {
		m := newMemory()
		m.SetCapabilities(provision.Capabilities{MaxLifetime: 8 * time.Hour, IdleEndsBy: time.Hour})
		return provisiontest.Subject{
			Provisioner: m,
			Other:       m.WithScope("other"),
			HasDisk:     func(_ context.Context, ref provision.HostRef) (bool, error) { return m.HasDisk(ref), nil },
		}
	})
}

func TestACapabilityThatDoesNotFitIsRefused(t *testing.T) {
	for name, c := range map[string]provision.Capabilities{
		"a kept disk with no stop": {KeepsDisk: true},
		"a negative lifetime":      {MaxLifetime: -1},
		"a negative idle end":      {IdleEndsBy: -time.Second},
	} {
		if err := c.Validate(); !domain.HasCode(err, "req.invalid") {
			t.Errorf("%s: %v, want req.invalid", name, err)
		}
	}
	if err := provision.DockerCapabilities().Validate(); err != nil {
		t.Fatal(err)
	}
}

// A host the backend ends by its maximum lifetime is gone at the next call, whatever it was doing.
func TestMemoryEndsAHostPastItsMaximumLifetime(t *testing.T) {
	clock := provisiontest.NewClock()
	m := provision.NewMemory(clock)
	m.SetCapabilities(provision.Capabilities{MaxLifetime: time.Hour})
	ctx := context.Background()
	h, err := m.Provision(ctx, provisiontest.Spec("ws-1"))
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(59 * time.Minute)
	if st, _ := m.Status(ctx, h.Ref); st.State != provision.StateRunning {
		t.Fatalf("before its lifetime: %+v", st)
	}
	clock.Advance(time.Minute)
	if st, _ := m.Status(ctx, h.Ref); st.State != provision.StateGone {
		t.Fatalf("at its lifetime: %+v, want gone", st)
	}
}
