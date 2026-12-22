// Package provisiontest is the contract suite of provision.Provisioner: one
// set of scenarios run against the in-memory implementation and every real
// backend, so a difference between them is a bug in the abstraction. It
// imports domain and provision alone.
package provisiontest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
)

// Subject is one provisioner under test, fresh for the test that asked.
type Subject struct {
	Provisioner provision.Provisioner
	// Other is a provisioner of another scope on the same machine: it
	// shares the hosts and never sees or touches this one's.
	Other provision.Provisioner
	// HasDisk says whether the host's disk exists (a backend's own read of
	// it, not the provisioner's).
	HasDisk func(ctx context.Context, ref provision.HostRef) (bool, error)
	// Crash ends a running host as its daemon dying does, with exit code
	// 137, and returns when the backend says it is not running.
	Crash func(ctx context.Context, ref provision.HostRef) error
	// Lose takes the machine away and leaves its disk, as a container
	// removed outside the provisioner does.
	Lose func(ctx context.Context, ref provision.HostRef) error
}

// Factory makes a Subject for t and registers its cleanup with t.Cleanup:
// whatever the test leaves behind, also when it fails, is removed.
type Factory func(t *testing.T) Subject

// Clock is a manual clock for the provisioners' tests.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// NewClock is a clock at a fixed instant.
func NewClock() *Clock { return &Clock{t: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)} }

// Now implements domain.Clock.
func (c *Clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

// Advance moves the clock.
func (c *Clock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// IDs makes deterministic ids: "a1", "a2", ...
type IDs struct {
	mu sync.Mutex
	n  int
}

// NewID implements domain.IDGen.
func (g *IDs) NewID() string { g.mu.Lock(); defer g.mu.Unlock(); g.n++; return fmt.Sprintf("a%d", g.n) }

var (
	_ domain.Clock = (*Clock)(nil)
	_ domain.IDGen = (*IDs)(nil)
)

// TokenHash is the hash of a token, as a spec carries it.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Spec is a valid spec for a workspace, small enough for any backend.
func Spec(workspace string) provision.Spec {
	return provision.Spec{
		WorkspaceID: workspace,
		Size:        provision.Size{CPUs: 1, MemoryBytes: 256 << 20, PIDs: provision.DefaultPIDs},
		TokenSHA256: TokenHash("wst_" + workspace),
		Labels:      map[string]string{"team": "contract"},
	}
}

// Run runs the suite against the provisioners the factory makes.
func Run(t *testing.T, newSubject Factory) {
	t.Helper()
	ctx := context.Background()
	specFor := func(_ Subject, ws string) provision.Spec { return Spec(ws) }
	code := func(t *testing.T, err error, want string) {
		t.Helper()
		if !domain.HasCode(err, want) {
			t.Fatalf("error = %v (code %q), want code %q", err, domain.CodeOf(err), want)
		}
	}
	t.Run("capabilities are coherent and the same at every call", func(t *testing.T) {
		s := newSubject(t)
		c := s.Provisioner.Capabilities()
		if err := c.Validate(); err != nil {
			t.Fatalf("capabilities %+v: %v", c, err)
		}
		if again := s.Provisioner.Capabilities(); again != c {
			t.Fatalf("capabilities %+v then %+v", c, again)
		}
	})
	if !newSubject(t).Provisioner.Capabilities().KeepsDisk {
		// a backend that keeps no disk has no kept disk to assert: its own scenarios
		runDiskless(t, newSubject)
		return
	}
	disk := func(t *testing.T, s Subject, ref provision.HostRef, want bool) {
		t.Helper()
		got, err := s.HasDisk(ctx, ref)
		if err != nil {
			t.Fatalf("HasDisk: %v", err)
		}
		if got != want {
			t.Fatalf("disk exists = %v, want %v", got, want)
		}
	}

	t.Run("provision makes a running host with an endpoint and a disk", func(t *testing.T) {
		s := newSubject(t)
		h, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatalf("Provision: %v", err)
		}
		if h.Ref.Backend == "" || h.Ref.ID == "" || h.Endpoint == "" {
			t.Fatalf("host = %+v: want a ref and an endpoint", h)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if st.State != provision.StateRunning && st.State != provision.StateStarting {
			t.Fatalf("state = %q, want running or starting", st.State)
		}
		disk(t, s, h.Ref, true)
	})

	t.Run("a spec that does not fit is refused and makes nothing", func(t *testing.T) {
		s := newSubject(t)
		for name, mutate := range map[string]func(*provision.Spec){
			"no workspace":  func(sp *provision.Spec) { sp.WorkspaceID = "" },
			"short hash":    func(sp *provision.Spec) { sp.TokenSHA256 = "abc" },
			"too few pids":  func(sp *provision.Spec) { sp.Size.PIDs = 10 },
			"negative cpus": func(sp *provision.Spec) { sp.Size.CPUs = -1 },
			"reserved label": func(sp *provision.Spec) {
				sp.Labels = map[string]string{provision.LabelWorkspace: "x"}
			},
		} {
			sp := specFor(s, "ws-bad")
			mutate(&sp)
			_, err := s.Provisioner.Provision(ctx, sp)
			if !domain.HasCode(err, domain.CodeInvalidParams) {
				t.Errorf("%s: error = %v, want %s", name, err, domain.CodeInvalidParams)
			}
		}
		hosts, err := s.Provisioner.List(ctx)
		if err != nil || len(hosts) != 0 {
			t.Fatalf("List = %v, %v: a refused spec made a host", hosts, err)
		}
	})

	t.Run("provision is idempotent per workspace", func(t *testing.T) {
		s := newSubject(t)
		first, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil || again.Ref != first.Ref {
			t.Fatalf("a repeated Provision = %+v, %v, want the host that exists (%+v)", again, err, first.Ref)
		}
		if again.Endpoint != first.Endpoint {
			t.Fatalf("endpoint %q then %q", first.Endpoint, again.Endpoint)
		}
		other, err := s.Provisioner.Provision(ctx, specFor(s, "ws-2"))
		if err != nil || other.Ref == first.Ref {
			t.Fatalf("another workspace = %+v, %v", other, err)
		}
		hosts, _ := s.Provisioner.List(ctx)
		if len(hosts) != 2 {
			t.Fatalf("hosts = %d, want 2", len(hosts))
		}
		if err := s.Provisioner.Stop(ctx, first.Ref); err != nil {
			t.Fatal(err)
		}
		stopped, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil || stopped.Ref != first.Ref {
			t.Fatalf("Provision of a stopped workspace = %+v, %v, want its host", stopped, err)
		}
	})

	t.Run("a repeated provision of a different spec is a conflict that names the field", func(t *testing.T) {
		s := newSubject(t)
		first, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		for field, mutate := range map[string]func(*provision.Spec){
			"token_sha256":      func(sp *provision.Spec) { sp.TokenSHA256 = TokenHash("another token") },
			"size.memory_bytes": func(sp *provision.Spec) { sp.Size.MemoryBytes *= 2 },
			"size.cpus":         func(sp *provision.Spec) { sp.Size.CPUs = 2 },
			"size.pids":         func(sp *provision.Spec) { sp.Size.PIDs = 512 },
		} {
			sp := specFor(s, "ws-1")
			mutate(&sp)
			_, err := s.Provisioner.Provision(ctx, sp)
			e := domain.As(err)
			if e == nil || e.Code != provision.CodeConflict {
				t.Fatalf("%s differs: err = %v, want %s", field, err, provision.CodeConflict)
			}
			named := false
			for _, d := range e.Details {
				named = named || d.Field == field
			}
			if !named {
				t.Errorf("%s differs: details %+v do not name it", field, e.Details)
			}
		}
		same, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil || same.Ref != first.Ref {
			t.Fatalf("the same spec again = %+v, %v", same, err)
		}
	})

	t.Run("concurrent provisions of one workspace make one host", func(t *testing.T) {
		s := newSubject(t)
		const n = 8
		var wg sync.WaitGroup
		start := make(chan struct{})
		refs := make([]provision.HostRef, n)
		errs := make([]error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				h, err := s.Provisioner.Provision(ctx, specFor(s, "ws-race"))
				refs[i], errs[i] = h.Ref, err
			}()
		}
		close(start)
		wg.Wait()
		for i := 0; i < n; i++ {
			if errs[i] != nil || refs[i] != refs[0] || refs[0].ID == "" {
				t.Fatalf("call %d = %+v, %v; call 0 = %+v: want every caller the same host", i, refs[i], errs[i], refs[0])
			}
		}
		if hosts, _ := s.Provisioner.List(ctx); len(hosts) != 1 {
			t.Fatalf("hosts = %d, want 1", len(hosts))
		}
	})

	t.Run("get finds a workspace's host", func(t *testing.T) {
		s := newSubject(t)
		_, err := s.Provisioner.Get(ctx, "ws-1")
		code(t, err, provision.CodeNotFound)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		got, err := s.Provisioner.Get(ctx, "ws-1")
		if err != nil || got.Ref != h.Ref || got.Endpoint != h.Endpoint || got.State != provision.StateRunning {
			t.Fatalf("Get = %+v, %v, want %+v running", got, err, h)
		}
		_, err = s.Provisioner.Get(ctx, "ws-2")
		code(t, err, provision.CodeNotFound)
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		_, err = s.Provisioner.Get(ctx, "ws-1")
		code(t, err, provision.CodeNotFound)
	})

	t.Run("a host that died says its exit code", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err := s.Crash(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil || st.State != provision.StateStopped || !strings.Contains(st.Reason, "137") {
			t.Fatalf("status = %+v, %v, want stopped with the exit code in its reason", st, err)
		}
		disk(t, s, h.Ref, true)
	})

	t.Run("a lost machine leaves a disk that is listed, never reattached, and reclaimed by destroy", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err := s.Lose(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil || st.State != provision.StateDiskOnly {
			t.Fatalf("status = %+v, %v, want disk_only", st, err)
		}
		disk(t, s, h.Ref, true)
		hosts, _ := s.Provisioner.List(ctx)
		if len(hosts) != 1 || hosts[0].Ref != h.Ref || hosts[0].State != provision.StateDiskOnly || hosts[0].WorkspaceID != "ws-1" || hosts[0].Labels["team"] != "contract" {
			t.Fatalf("List = %+v, want the left disk as a disk_only host of its workspace", hosts)
		}
		got, err := s.Provisioner.Get(ctx, "ws-1")
		if err != nil || got.Ref != h.Ref || got.State != provision.StateDiskOnly || got.Endpoint != "" {
			t.Fatalf("Get = %+v, %v, want the ref with state disk_only, so the caller can Destroy it", got, err)
		}
		_, err = s.Provisioner.Start(ctx, h.Ref)
		code(t, err, provision.CodeNotFound)
		_, err = s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		code(t, err, provision.CodeConflict)
		disk(t, s, h.Ref, true)
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("Destroy of a left disk: %v", err)
		}
		disk(t, s, h.Ref, false)
		if hosts, _ := s.Provisioner.List(ctx); len(hosts) != 0 {
			t.Fatalf("hosts after Destroy = %+v", hosts)
		}
		if _, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1")); err != nil {
			t.Fatalf("a new host after the left disk was destroyed: %v", err)
		}
	})

	t.Run("a provisioner of another scope neither sees nor touches the host", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if hosts, err := s.Other.List(ctx); err != nil || len(hosts) != 0 {
			t.Fatalf("other's List = %+v, %v", hosts, err)
		}
		if st, err := s.Other.Status(ctx, h.Ref); err != nil || st.State != provision.StateGone {
			t.Fatalf("other's Status = %+v, %v, want gone", st, err)
		}
		code(t, s.Other.Stop(ctx, h.Ref), provision.CodeNotFound)
		_, err := s.Other.Start(ctx, h.Ref)
		code(t, err, provision.CodeNotFound)
		_, err = s.Other.Get(ctx, "ws-1")
		code(t, err, provision.CodeNotFound)
		if err := s.Other.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("other's Destroy: %v", err)
		}
		if st, _ := s.Provisioner.Status(ctx, h.Ref); st.State != provision.StateRunning {
			t.Fatalf("the host is %q after another scope's Destroy, want running", st.State)
		}
		disk(t, s, h.Ref, true)
	})

	t.Run("stop keeps the disk and start brings the host back", func(t *testing.T) {
		s := newSubject(t)
		h, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Stop(ctx, h.Ref); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		st, _ := s.Provisioner.Status(ctx, h.Ref)
		if st.State != provision.StateStopped {
			t.Fatalf("state after Stop = %q, want stopped", st.State)
		}
		disk(t, s, h.Ref, true)
		if err := s.Provisioner.Stop(ctx, h.Ref); err != nil {
			t.Fatalf("a second Stop: %v", err)
		}
		again, err := s.Provisioner.Start(ctx, h.Ref)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if again.Ref != h.Ref || again.Endpoint == "" {
			t.Fatalf("started host = %+v, want the same ref and an endpoint", again)
		}
		st, _ = s.Provisioner.Status(ctx, h.Ref)
		if st.State != provision.StateRunning && st.State != provision.StateStarting {
			t.Fatalf("state after Start = %q", st.State)
		}
		if _, err := s.Provisioner.Start(ctx, h.Ref); err != nil {
			t.Fatalf("Start of a running host: %v", err)
		}
		disk(t, s, h.Ref, true)
	})

	t.Run("destroy removes the host and its disk, and is repeatable", func(t *testing.T) {
		s := newSubject(t)
		h, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("Destroy: %v", err)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil || st.State != provision.StateGone {
			t.Fatalf("Status after Destroy = %+v, %v, want gone", st, err)
		}
		disk(t, s, h.Ref, false)
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("a second Destroy: %v", err)
		}
		hosts, _ := s.Provisioner.List(ctx)
		if len(hosts) != 0 {
			t.Fatalf("hosts after Destroy = %v", hosts)
		}
		if _, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1")); err != nil {
			t.Fatalf("the workspace gets a host again after its host was destroyed: %v", err)
		}
	})

	t.Run("a stopped host is destroyed with its disk", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err := s.Provisioner.Stop(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		disk(t, s, h.Ref, false)
	})

	t.Run("a host that is not there", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		missing := provision.HostRef{Backend: h.Ref.Backend, ID: h.Ref.ID + "-missing"}
		st, err := s.Provisioner.Status(ctx, missing)
		if err != nil || st.State != provision.StateGone {
			t.Fatalf("Status = %+v, %v, want gone and no error", st, err)
		}
		code(t, s.Provisioner.Stop(ctx, missing), provision.CodeNotFound)
		_, err = s.Provisioner.Start(ctx, missing)
		code(t, err, provision.CodeNotFound)
		if err := s.Provisioner.Destroy(ctx, missing); err != nil {
			t.Fatalf("Destroy of a host that is not there: %v", err)
		}
	})

	t.Run("list names every host with its workspace and the caller's labels", func(t *testing.T) {
		s := newSubject(t)
		a, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-a"))
		b, _ := s.Provisioner.Provision(ctx, specFor(s, "ws-b"))
		hosts, err := s.Provisioner.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[provision.HostRef]provision.HostInfo{}
		for _, h := range hosts {
			got[h.Ref] = h
		}
		if len(got) != 2 || got[a.Ref].WorkspaceID != "ws-a" || got[b.Ref].WorkspaceID != "ws-b" {
			t.Fatalf("hosts = %+v", hosts)
		}
		if got[a.Ref].Labels["team"] != "contract" {
			t.Fatalf("labels = %v, want the caller's back", got[a.Ref].Labels)
		}
		for k := range got[a.Ref].Labels {
			if len(k) >= len(provision.LabelPrefix) && k[:len(provision.LabelPrefix)] == provision.LabelPrefix {
				t.Fatalf("label %q is the backend's and is not the caller's", k)
			}
		}
		if got[a.Ref].State == "" {
			t.Fatal("a listed host has a state")
		}
	})

	t.Run("a done context is refused as unavailable", func(t *testing.T) {
		s := newSubject(t)
		h, err := s.Provisioner.Provision(ctx, specFor(s, "ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		done, cancel := context.WithCancel(ctx)
		cancel()
		check := func(op string, err error) {
			t.Helper()
			if !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
				t.Errorf("%s with a done context: %v, want retryable %s", op, err, provision.CodeUnavailable)
			}
		}
		_, err = s.Provisioner.Provision(done, specFor(s, "ws-2"))
		check("Provision", err)
		check("Stop", s.Provisioner.Stop(done, h.Ref))
		_, err = s.Provisioner.Start(done, h.Ref)
		check("Start", err)
		_, err = s.Provisioner.Get(done, "ws-1")
		check("Get", err)
		check("Destroy", s.Provisioner.Destroy(done, h.Ref))
		_, err = s.Provisioner.Status(done, h.Ref)
		check("Status", err)
		_, err = s.Provisioner.List(done)
		check("List", err)
		if st, _ := s.Provisioner.Status(ctx, h.Ref); st.State == provision.StateGone {
			t.Fatal("a refused Destroy destroyed the host")
		}
		if hosts, _ := s.Provisioner.List(ctx); len(hosts) != 1 {
			t.Fatalf("hosts = %d, want 1: a refused Provision made one", len(hosts))
		}
	})
}

// runDiskless is the suite for a backend whose hosts keep no disk
// (Capabilities.KeepsDisk false): what holds of every backend (a host named by
// its workspace, an idempotent Provision, spec conflicts, scopes, a repeatable
// Destroy, a host that is not there) and what is its own: a Stop is an end with
// nothing kept, and no host is started again from one.
func runDiskless(t *testing.T, newSubject Factory) {
	t.Helper()
	ctx := context.Background()
	code := func(t *testing.T, err error, want string) {
		t.Helper()
		if !domain.HasCode(err, want) {
			t.Fatalf("error = %v (code %q), want code %q", err, domain.CodeOf(err), want)
		}
	}
	t.Run("diskless: provision is idempotent per workspace and a different spec is a conflict", func(t *testing.T) {
		s := newSubject(t)
		first, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil || first.Ref.ID == "" || first.Endpoint == "" || first.State != provision.StateRunning {
			t.Fatalf("Provision = %+v, %v", first, err)
		}
		again, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil || again.Ref != first.Ref {
			t.Fatalf("a repeated Provision = %+v, %v, want the host that exists", again, err)
		}
		other := Spec("ws-1")
		other.TokenSHA256 = TokenHash("another")
		_, err = s.Provisioner.Provision(ctx, other)
		code(t, err, provision.CodeConflict)
		got, err := s.Provisioner.Get(ctx, "ws-1")
		if err != nil || got.Ref != first.Ref {
			t.Fatalf("Get = %+v, %v", got, err)
		}
	})
	t.Run("diskless: a stop ends the host with nothing kept and no start brings it back", func(t *testing.T) {
		s := newSubject(t)
		h, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Stop(ctx, h.Ref); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil || st.State != provision.StateGone {
			t.Fatalf("status after Stop = %+v, %v, want gone: nothing is kept", st, err)
		}
		if _, err := s.Provisioner.Get(ctx, "ws-1"); !domain.HasCode(err, provision.CodeNotFound) {
			t.Fatalf("Get after Stop = %v, want not found", err)
		}
		_, err = s.Provisioner.Start(ctx, h.Ref)
		code(t, err, provision.CodeNotFound)
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("Destroy of an ended host: %v", err)
		}
		again, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil || again.State != provision.StateRunning {
			t.Fatalf("the workspace gets a host again = %+v, %v", again, err)
		}
	})
	t.Run("diskless: a host's handle is its own, so a late destroy never takes the next host", func(t *testing.T) {
		s := newSubject(t)
		first, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Destroy(ctx, first.Ref); err != nil {
			t.Fatal(err)
		}
		second, err := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err != nil {
			t.Fatal(err)
		}
		if second.Ref == first.Ref {
			t.Fatalf("both hosts are %+v: a destroy of the first would take the second", first.Ref)
		}
		if err := s.Provisioner.Destroy(ctx, first.Ref); err != nil {
			t.Fatalf("the late Destroy: %v", err)
		}
		st, err := s.Provisioner.Status(ctx, second.Ref)
		if err != nil || st.State != provision.StateRunning {
			t.Fatalf("the second host after a late Destroy of the first = %+v, %v, want running", st, err)
		}
		got, err := s.Provisioner.Get(ctx, "ws-1")
		if err != nil || got.Ref != second.Ref {
			t.Fatalf("Get = %+v, %v, want the second", got, err)
		}
	})
	t.Run("diskless: a host of another generation stands beside one that could not be removed", func(t *testing.T) {
		s := newSubject(t)
		gen := func(n string) provision.Spec {
			sp := Spec("ws-1")
			sp.Labels[provision.LabelGeneration] = n
			return sp
		}
		first, err := s.Provisioner.Provision(ctx, gen("1"))
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.Provisioner.Provision(ctx, gen("1"))
		if err != nil || again.Ref != first.Ref {
			t.Fatalf("the same generation is the idempotent Provision: %+v, %v", again, err)
		}
		second, err := s.Provisioner.Provision(ctx, gen("2"))
		if err != nil || second.Ref == first.Ref {
			t.Fatalf("another generation = %+v, %v, want another host beside the first", second, err)
		}
		got, err := s.Provisioner.Get(ctx, "ws-1")
		if err != nil || got.Ref != second.Ref {
			t.Fatalf("Get = %+v, %v, want the newest", got, err)
		}
		hosts, _ := s.Provisioner.List(ctx)
		if len(hosts) != 2 {
			t.Fatalf("hosts = %d, want both", len(hosts))
		}
		if err := s.Provisioner.Destroy(ctx, first.Ref); err != nil {
			t.Fatal(err)
		}
		if st, _ := s.Provisioner.Status(ctx, second.Ref); st.State != provision.StateRunning {
			t.Fatalf("the newest is %+v after the earlier one's destroy", st)
		}
	})
	t.Run("diskless: destroy is repeatable and a host that is not there is gone", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		if err := s.Provisioner.Destroy(ctx, h.Ref); err != nil {
			t.Fatalf("a second Destroy: %v", err)
		}
		st, err := s.Provisioner.Status(ctx, h.Ref)
		if err != nil || st.State != provision.StateGone {
			t.Fatalf("Status = %+v, %v, want gone", st, err)
		}
		code(t, s.Provisioner.Stop(ctx, h.Ref), provision.CodeNotFound)
	})
	t.Run("diskless: another scope never sees or touches a host", func(t *testing.T) {
		s := newSubject(t)
		h, _ := s.Provisioner.Provision(ctx, Spec("ws-1"))
		if st, _ := s.Other.Status(ctx, h.Ref); st.State != provision.StateGone {
			t.Fatalf("other's Status = %+v, want gone", st)
		}
		code(t, s.Other.Stop(ctx, h.Ref), provision.CodeNotFound)
		if err := s.Other.Destroy(ctx, h.Ref); err != nil {
			t.Fatal(err)
		}
		if st, _ := s.Provisioner.Status(ctx, h.Ref); st.State != provision.StateRunning {
			t.Fatalf("the host is %q after another scope's Destroy, want running", st.State)
		}
	})
}
