package agentcore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/provision/agentcore"
	"github.com/loaapp/arbor/module/coding/provision/provisiontest"
)

const (
	arnSmall = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/small-AbCdEf"
	arnLarge = "arn:aws:bedrock-agentcore:us-east-1:111122223333:runtime/large-GhIjKl"
)

func runtimes() []agentcore.Runtime {
	return []agentcore.Runtime{
		{Name: "large", ARN: arnLarge, CPUs: 8, MemoryBytes: 32 << 30, Epoch: 1},
		{Name: "small", ARN: arnSmall, CPUs: 2, MemoryBytes: 8 << 30, Epoch: 1},
	}
}

type rig struct {
	p     *agentcore.Provisioner
	c     *agentcore.Fake
	clock *provisiontest.Clock
	ids   *provisiontest.IDs
	cfg   agentcore.Config
	logs  *bytes.Buffer
}

// environment is a coding environment's id source.
func environment(id string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return id, nil }
}

func newRig(t *testing.T, mut ...func(*agentcore.Config)) *rig {
	t.Helper()
	r := &rig{c: nil, clock: provisiontest.NewClock(), ids: &provisiontest.IDs{}, logs: &bytes.Buffer{}}
	r.c = agentcore.NewFake(r.clock)
	r.c.AddRuntime(arnSmall)
	r.c.AddRuntime(arnLarge)
	r.cfg = agentcore.Config{Runtimes: runtimes(), Client: r.c, Clock: r.clock, IDs: r.ids, Environment: environment("env-a"),
		Logger: slog.New(slog.NewTextHandler(r.logs, nil))}
	for _, m := range mut {
		m(&r.cfg)
	}
	p, err := agentcore.New(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.p = p
	return r
}

// The contract every provisioner keeps, on the Fake client: the backend keeps no disk, so
// the suite's diskless scenarios run.
func TestContract(t *testing.T) {
	provisiontest.Run(t, func(t *testing.T) provisiontest.Subject {
		r := newRig(t)
		other := r.cfg
		other.Scope = "other"
		op, err := agentcore.New(other)
		if err != nil {
			t.Fatal(err)
		}
		return provisiontest.Subject{Provisioner: r.p, Other: op}
	})
}

func TestCapabilitiesAreTheConfiguredBounds(t *testing.T) {
	r := newRig(t)
	want := provision.Capabilities{KeepsDisk: false, MaxLifetime: agentcore.DefaultMaxLifetime, IdleEndsBy: agentcore.DefaultIdleEndsBy, StopStart: false}
	if got := r.p.Capabilities(); got != want {
		t.Fatalf("Capabilities = %+v, want %+v", got, want)
	}
	r = newRig(t, func(c *agentcore.Config) { c.MaxLifetime, c.IdleEndsBy = time.Hour, 5*time.Minute })
	if c := r.p.Capabilities(); c.MaxLifetime != time.Hour || c.IdleEndsBy != 5*time.Minute {
		t.Fatalf("Capabilities = %+v, want the configured bounds", c)
	}
}

func TestConfigurationIsRefusedReadably(t *testing.T) {
	r := newRig(t)
	cases := map[string]func(*agentcore.Config){
		"no runtime": func(c *agentcore.Config) { c.Runtimes = nil },
		"a bad ARN": func(c *agentcore.Config) {
			c.Runtimes = []agentcore.Runtime{{Name: "x", ARN: "arn:aws:s3:::b", CPUs: 1, MemoryBytes: 1, Epoch: 1}}
		},
		"a bad name": func(c *agentcore.Config) {
			c.Runtimes = []agentcore.Runtime{{Name: "Big-One", ARN: arnSmall, CPUs: 1, MemoryBytes: 1, Epoch: 1}}
		},
		"no size":         func(c *agentcore.Config) { c.Runtimes = []agentcore.Runtime{{Name: "x", ARN: arnSmall}} },
		"a repeated name": func(c *agentcore.Config) { c.Runtimes = append(runtimes(), runtimes()[0]) },
		"no client":       func(c *agentcore.Config) { c.Client = nil },
		"no clock":        func(c *agentcore.Config) { c.Clock = nil },
	}
	for name, mut := range cases {
		cfg := r.cfg
		mut(&cfg)
		if _, err := agentcore.New(cfg); !domain.HasCode(err, "req.invalid") {
			t.Errorf("%s: New = %v, want req.invalid", name, err)
		}
	}
}

// The form of a session's address has been observed in one partition only: a runtime of another is refused with the reason.
func TestAnotherPartitionIsRefusedBecauseItsSessionFormHasNotBeenObserved(t *testing.T) {
	r := newRig(t)
	cfg := r.cfg
	cfg.Runtimes = []agentcore.Runtime{{Name: "x", ARN: "arn:aws-cn:bedrock-agentcore:us-east-1:111122223333:runtime/x-AbCdEf", CPUs: 1, MemoryBytes: 1, Epoch: 1}}
	_, err := agentcore.New(cfg)
	if !domain.HasCode(err, "req.invalid") || !strings.Contains(fmt.Sprint(domain.As(err).Details), "has not been observed") {
		t.Fatalf("New = %v (%v), want a refusal that says the form has not been observed", err, domain.As(err))
	}
}

func TestAHostIsMadeInTheSmallestRuntimeThatFitsAndIsReachedSigned(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	spec := provisiontest.Spec("ws-1")
	h, err := r.p.Provision(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h.Ref.ID, "ac-") || !strings.Contains(h.Ref.ID, "-small-") || len(h.Ref.ID) < 33 || h.Ref.Backend != agentcore.Backend {
		t.Fatalf("host ref = %+v: a session id of 33 characters or more that names its size", h.Ref)
	}
	if h.State != provision.StateRunning || !strings.HasPrefix(h.Endpoint, "https://") {
		t.Fatalf("host = %+v, want running at an https endpoint", h)
	}
	want := provision.Access{TokenHeader: "X-Workspace-Token", Signer: provision.SignByBackend}
	if h.Access != want {
		t.Fatalf("Access = %+v, want %+v: the token in AgentCore's allowed header, every request signed, not local", h.Access, want)
	}
	if err := h.Transport().Validate(); err != nil {
		t.Fatalf("the host's transport is not one the node accepts: %v", err)
	}
	big := provisiontest.Spec("ws-2")
	big.Size = provision.Size{CPUs: 4, MemoryBytes: 16 << 30}
	hb, err := r.p.Provision(ctx, big)
	if err != nil || !strings.Contains(hb.Ref.ID, "-large-") {
		t.Fatalf("a spec that asks for 4 cpus and 16 GiB = %+v, %v, want the large runtime", hb, err)
	}
	huge := provisiontest.Spec("ws-3")
	huge.Size = provision.Size{CPUs: 16, MemoryBytes: 64 << 30}
	if _, err := r.p.Provision(ctx, huge); !domain.HasCode(err, "req.invalid") {
		t.Fatalf("a spec larger than every runtime = %v, want req.invalid", err)
	}
	if got := r.c.Sessions(); len(got) != 2 {
		t.Fatalf("sessions = %v, want two: the refused spec began none", got)
	}
}

func TestEveryHostHasItsOwnSessionEvenForTheSameSpec(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	a, _ := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	if err := r.p.Destroy(ctx, a.Ref); err != nil {
		t.Fatal(err)
	}
	b, err := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	if err != nil || a.Ref == b.Ref {
		t.Fatalf("second host = %+v, %v: its session must not be the first's (a late destroy of the first)", b, err)
	}
	if r.c.Alive(a.Ref.ID) || !r.c.Alive(b.Ref.ID) {
		t.Fatalf("first alive=%v second alive=%v", r.c.Alive(a.Ref.ID), r.c.Alive(b.Ref.ID))
	}
}

func TestDestroyEndsTheSessionAndRepeatsAndAHostThatWasDestroyedIsNeverWoken(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	h, _ := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	if err := r.p.Destroy(ctx, h.Ref); err != nil || r.c.Alive(h.Ref.ID) {
		t.Fatalf("Destroy = %v, alive %v", err, r.c.Alive(h.Ref.ID))
	}
	if err := r.p.Destroy(ctx, h.Ref); err != nil {
		t.Fatalf("a second Destroy: %v", err)
	}
	starts := r.c.Calls(agentcore.OpStart)
	st, err := r.p.Status(ctx, h.Ref)
	if err != nil || st.State != provision.StateGone {
		t.Fatalf("Status = %+v, %v, want gone", st, err)
	}
	if r.c.Calls(agentcore.OpStart) != starts {
		t.Fatal("a Status of a destroyed host made a request to its session, which would have made it again")
	}
	if err := r.p.Destroy(ctx, provision.HostRef{Backend: "docker", ID: "x"}); err != nil {
		t.Fatalf("Destroy of another backend's host = %v, want left alone", err)
	}
}

// What the provisioner can say of a host it made, which the service cannot be asked about: running while it
// is younger than the idle time (it cannot have ended by idling), unknown after that, gone at its lifetime.
func TestWhatIsKnownOfAHostFollowsTheServicesOwnClocks(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	h, _ := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	r.clock.Advance(agentcore.DefaultIdleEndsBy - time.Minute)
	if st, _ := r.p.Status(ctx, h.Ref); st.State != provision.StateRunning || st.Endpoint != h.Endpoint {
		t.Fatalf("Status a minute before the idle time = %+v, want running at the host's address", st)
	}
	r.clock.Advance(time.Minute)
	st, err := r.p.Status(ctx, h.Ref)
	if err != nil || st.State != provision.StateUnknown || st.Endpoint != "" || st.Reason == "" {
		t.Fatalf("Status at the idle time = %+v, %v, want unknown with no address and a reason: the service may have ended it and cannot be asked", st, err)
	}
	if got, err := r.p.Get(ctx, "ws-1"); err != nil || got.State != provision.StateUnknown {
		t.Fatalf("Get = %+v, %v, want the host, unknown", got, err)
	}
	if infos, _ := r.p.List(ctx); len(infos) != 1 || infos[0].State != provision.StateUnknown {
		t.Fatalf("List = %+v, want the host, unknown", infos)
	}
	r.clock.Advance(agentcore.DefaultMaxLifetime)
	st, err = r.p.Status(ctx, h.Ref)
	if err != nil || st.State != provision.StateGone || st.Reason == "" {
		t.Fatalf("Status at the lifetime = %+v, %v, want gone with a reason", st, err)
	}
	if infos, _ := r.p.List(ctx); len(infos) != 0 {
		t.Fatalf("List = %+v, want none", infos)
	}
	if _, err := r.p.Get(ctx, "ws-1"); !domain.HasCode(err, provision.CodeNotFound) {
		t.Fatalf("Get = %v, want not found", err)
	}
}

// Status, Get and List never send a request to a session: a request renews a live session and wakes an ended one, which
// is billed. A node that has just started knows no host, and says unknown, and the sweep that follows wakes nothing.
func TestNoReadOfAHostEverMakesARequestToItsSession(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	h, _ := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	starts := r.c.Calls(agentcore.OpStart)
	r.c.End(h.Ref.ID) // the service ended it by itself, as it does when idle
	for i := 0; i < 3; i++ {
		r.clock.Advance(time.Hour)
		_, _ = r.p.Status(ctx, h.Ref)
		_, _ = r.p.Get(ctx, "ws-1")
		_, _ = r.p.List(ctx)
	}
	if r.c.Calls(agentcore.OpStart) != starts || r.c.Wakes(h.Ref.ID) != 0 {
		t.Fatalf("starts %d -> %d, wakes %d: a read made a request to the session", starts, r.c.Calls(agentcore.OpStart), r.c.Wakes(h.Ref.ID))
	}

	// a process that never saw the host (the node restarted): unknown, with no request
	p2 := newOverSame(t, r)
	st, err := p2.Status(ctx, h.Ref)
	if err != nil || st.State != provision.StateUnknown || st.Endpoint != "" {
		t.Fatalf("Status by a process that never saw the host = %+v, %v, want unknown", st, err)
	}
	if _, err := p2.Get(ctx, "ws-1"); !domain.HasCode(err, provision.CodeNotFound) {
		t.Fatalf("Get = %v, want not found: nothing is remembered", err)
	}
	if infos, _ := p2.List(ctx); len(infos) != 0 {
		t.Fatalf("List = %+v, want none", infos)
	}
	if r.c.Calls(agentcore.OpStart) != starts {
		t.Fatalf("start calls %d, want %d: a restarted node woke a session", r.c.Calls(agentcore.OpStart), starts)
	}
	// Destroy needs no memory: it ends the session by its id, and so does the sweep of a row that owes one
	if err := p2.Destroy(ctx, h.Ref); err != nil {
		t.Fatal(err)
	}
	if st, _ := p2.Status(ctx, h.Ref); st.State != provision.StateGone {
		t.Fatalf("Status after the destroy = %+v, want gone", st)
	}
}

func newOverSame(t *testing.T, r *rig) *agentcore.Provisioner {
	t.Helper()
	p, err := agentcore.New(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// AgentCore has no call that lists sessions: List says what this process made, and says nothing of what it did not.
func TestListIsThisProcessesHostsOnly(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	h, _ := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	infos, err := r.p.List(ctx)
	if err != nil || len(infos) != 1 || infos[0].Ref != h.Ref || infos[0].WorkspaceID != "ws-1" || infos[0].Labels["team"] != "contract" {
		t.Fatalf("List = %+v, %v", infos, err)
	}
	if other, _ := newOverSame(t, r).List(ctx); len(other) != 0 {
		t.Fatalf("a process that made nothing lists %+v: the service cannot be asked", other)
	}
}

// On a backend that keeps no disk a host of another generation of the workspace stands beside an earlier one that could
// not be removed; a rotated token with a new generation is no conflict, and the same generation with another token is.
func TestAHostOfAnotherGenerationStandsBesideTheEarlierOne(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	gen := func(n, token string) provision.Spec {
		sp := provisiontest.Spec("ws-1")
		sp.Labels["generation"] = n
		sp.TokenSHA256 = provisiontest.TokenHash(token)
		return sp
	}
	first, err := r.p.Provision(ctx, gen("1", "t1"))
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.p.Provision(ctx, gen("1", "t1"))
	if err != nil || again.Ref != first.Ref {
		t.Fatalf("the same generation = %+v, %v, want the host that exists", again, err)
	}
	if _, err := r.p.Provision(ctx, gen("1", "another")); !domain.HasCode(err, provision.CodeConflict) {
		t.Fatalf("the same generation with another token = %v, want a conflict", err)
	}
	second, err := r.p.Provision(ctx, gen("2", "t2"))
	if err != nil || second.Ref == first.Ref {
		t.Fatalf("the next generation, its own token = %+v, %v, want another host beside the first", second, err)
	}
	if got, err := r.p.Get(ctx, "ws-1"); err != nil || got.Ref != second.Ref {
		t.Fatalf("Get = %+v, %v, want the newest", got, err)
	}
	if infos, _ := r.p.List(ctx); len(infos) != 2 {
		t.Fatalf("List = %+v, want both", infos)
	}
	if err := r.p.Destroy(ctx, first.Ref); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.p.Status(ctx, second.Ref); st.State != provision.StateRunning {
		t.Fatalf("the newest after the earlier one's destroy = %+v", st)
	}
}

// Two environments on one runtime cannot address each other's sessions: a host's id carries a tag made from the
// environment, so another environment's node does not parse it, and its Destroy leaves the session alone.
func TestTwoEnvironmentsOnOneRuntimeCannotAddressEachOthersSessions(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	cfgB := r.cfg
	cfgB.Environment = environment("env-b")
	pb, err := agentcore.New(cfgB)
	if err != nil {
		t.Fatal(err)
	}
	ha, err := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
	if err != nil {
		t.Fatal(err)
	}
	hb, err := pb.Provision(ctx, provisiontest.Spec("ws-1"))
	if err != nil || hb.Ref == ha.Ref {
		t.Fatalf("the same workspace in another environment = %+v, %v, want its own session", hb, err)
	}
	if st, _ := pb.Status(ctx, ha.Ref); st.State != provision.StateGone {
		t.Fatalf("env-b's Status of env-a's host = %+v, want gone: not its own", st)
	}
	if err := pb.Destroy(ctx, ha.Ref); err != nil || !r.c.Alive(ha.Ref.ID) {
		t.Fatalf("env-b's Destroy of env-a's host = %v, alive %v: it must leave it alone", err, r.c.Alive(ha.Ref.ID))
	}
	if err := pb.Stop(ctx, ha.Ref); !domain.HasCode(err, provision.CodeNotFound) {
		t.Fatalf("env-b's Stop = %v, want not found", err)
	}
	// the default scope is the same constant for both; the tag is not
	if ha.Ref.ID[3:9] == hb.Ref.ID[3:9] {
		t.Fatalf("ids %s and %s carry one tag", ha.Ref.ID, hb.Ref.ID)
	}
}

// A session's address that is not an AgentCore address of the runtimes' region is refused before it is stored or signed
// to, with the host in the log, and is not retried blindly.
func TestASessionEndpointThatIsNotAnAgentCoreAddressIsRefused(t *testing.T) {
	good := "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws"
	cases := map[string]string{
		"another region":                        "https://abc123.sessions.bedrock-agentcore.eu-west-1.amazonaws.com",
		"another AWS service":                   "https://abc123.s3.us-east-1.amazonaws.com",
		"a look-alike suffix":                   "https://abc123.sessions.bedrock-agentcore.us-east-1.amazonaws.com.evil.example",
		"a look-alike label":                    "https://bedrock-agentcore.us-east-1.amazonaws.com.evil.example",
		"an IP address":                         "https://203.0.113.9",
		"an IPv6 address":                       "https://[2001:db8::1]",
		"plain http":                            "http://abc123.sessions.bedrock-agentcore.us-east-1.amazonaws.com",
		"a user in the address":                 "https://user:pw@abc123.sessions.bedrock-agentcore.us-east-1.amazonaws.com",
		"another port":                          "https://abc123.sessions.bedrock-agentcore.us-east-1.amazonaws.com:8443",
		"a path":                                "https://abc123.sessions.bedrock-agentcore.us-east-1.amazonaws.com/x",
		"no host":                               "https:///x",
		"not a URL":                             "::::",
		"the domain alone":                      "https://bedrock-agentcore.us-east-1.amazonaws.com.",
		"a host that does not name the service": "https://abc123.sessions.us-east-1.amazonaws.com",
		// a name the customer chooses, under another service: never an AgentCore session
		"an S3 bucket named like the service":  "https://x--bedrock-agentcore.s3.us-east-1.amazonaws.com",
		"an S3 bucket, no region in the host":  "https://x--bedrock-agentcore.s3.amazonaws.com",
		"an S3 bucket named bedrock-agentcore": "https://bedrock-agentcore.s3.us-east-1.amazonaws.com",
		"a bucket under the service's label":   "https://x.bedrock-agentcore.s3.us-east-1.amazonaws.com",
		"another service of the region":        "https://x.execute-api.us-east-1.amazonaws.com",
		"a function url":                       "https://x.lambda-url.us-east-1.on.aws",
		"a load balancer":                      "https://x.us-east-1.elb.amazonaws.com",
		"a distribution":                       "https://x.cloudfront.net",
		"the service's label with no region":   "https://x.bedrock-agentcore.amazonaws.com",
		"two labels where the id is one":       "https://a.b.bedrock-agentcore.us-east-1.amazonaws.com",
		"a port-prefixed id":                   "https://8000--abc123.bedrock-agentcore.us-east-1.amazonaws.com",
		"an id with the service's suffix":      "https://x--bedrock-agentcore.bedrock-agentcore.us-east-1.amazonaws.com",
		"the FIPS service":                     "https://abc123.bedrock-agentcore-fips.us-east-1.amazonaws.com",
		"the form this code assumed before the first live run (no runtime label, the API's domain)": "https://abc123.bedrock-agentcore.us-east-1.amazonaws.com",
		"the real form with the API's domain":                                                       "https://abc123.runtime.bedrock-agentcore.us-east-1.amazonaws.com",
		"the real form with no runtime label":                                                       "https://abc123.bedrock-agentcore.us-east-1.on.aws",
		"the real form of another region":                                                           "https://abc123.runtime.bedrock-agentcore.eu-west-1.on.aws",
		"the real form with two id labels":                                                          "https://a.b.runtime.bedrock-agentcore.us-east-1.on.aws",
		"the real form with a label under on.aws":                                                   "https://abc123.runtime.bedrock-agentcore.us-east-1.x.on.aws",
		"a lambda function url":                                                                     "https://abc123.lambda-url.us-east-1.on.aws",
		"the labels with no id":                                                                     "https://runtime.bedrock-agentcore.us-east-1.on.aws",
		"the real form with a suffix after":                                                         "https://abc123.runtime.bedrock-agentcore.us-east-1.on.aws.evil.example",
		"the api.aws form":                                                                          "https://abc123.bedrock-agentcore.us-east-1.api.aws",
		"an id longer than a DNS label":                                                             "https://" + strings.Repeat("a", 64) + ".runtime.bedrock-agentcore.us-east-1.on.aws",
		"the region twice":                                                                          "https://abc123.bedrock-agentcore.us-east-1.us-east-1.amazonaws.com",
		"a lookalike partition domain":                                                              "https://abc123.bedrock-agentcore.us-east-1.amazonaws.com.cn",
	}
	for name, url := range cases {
		r := newRig(t)
		u := url
		r.c.RouteURLs(func(_, _ string) string { return u })
		_, err := r.p.Provision(context.Background(), provisiontest.Spec("ws-1"))
		if !domain.HasCode(err, provision.CodeUnavailable) || domain.IsRetryable(err) {
			t.Errorf("%s: Provision = %v (retryable %v), want a refusal that is not retried", name, err, domain.IsRetryable(err))
		}
		if infos, _ := r.p.List(context.Background()); len(infos) != 0 {
			t.Errorf("%s: a refused address was stored: %+v", name, infos)
		}
		if len(r.c.Sessions()) != 0 {
			t.Errorf("%s: the session was left alive", name)
		}
		if !strings.Contains(r.logs.String(), "refuses") {
			t.Errorf("%s: nothing was logged: %q", name, r.logs.String())
		}
	}
	r := newRig(t)
	r.c.RouteURLs(func(_, _ string) string { return good + "/" })
	if h, err := r.p.Provision(context.Background(), provisiontest.Spec("ws-1")); err != nil || h.Endpoint != good {
		t.Fatalf("a good address with a trailing slash = %+v, %v, want it as a base", h, err)
	}
	// the host is in the log
	r = newRig(t)
	r.c.RouteURLs(func(_, _ string) string { return "https://evil.example" })
	_, _ = r.p.Provision(context.Background(), provisiontest.Spec("ws-1"))
	if !strings.Contains(r.logs.String(), "evil.example") {
		t.Errorf("the log %q does not name the refused host", r.logs.String())
	}
}

func TestFailuresAreDomainErrorsWithTheRightRetryability(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name      string
		err       error
		retryable bool
	}{
		{"throttled", agentcore.ErrThrottled, true},
		{"access denied", agentcore.ErrAccessDenied, false},
		{"the runtime is not ready", agentcore.ErrRuntimeNotReady, true},
		{"the command did not run", agentcore.ErrCommand, true},
		{"no endpoint", agentcore.ErrNoEndpoint, true},
		{"an endpoint that is refused", agentcore.ErrEndpointRefused, false},
		{"busy", agentcore.ErrBusy, true},
		{"the call was not carried", errors.New("connection reset"), true},
	}
	for _, c := range cases {
		r := newRig(t)
		r.c.FailNext(agentcore.OpStart, c.err)
		_, err := r.p.Provision(ctx, provisiontest.Spec("ws-1"))
		if !domain.HasCode(err, provision.CodeUnavailable) || domain.IsRetryable(err) != c.retryable {
			t.Errorf("%s: Provision = %v (retryable %v), want unavailable.workspace_host retryable=%v", c.name, err, domain.IsRetryable(err), c.retryable)
		}
		if infos, _ := r.p.List(ctx); len(infos) != 0 {
			t.Errorf("%s: a failed Provision left %+v", c.name, infos)
		}
		// the call can be made again at once
		if h, err := r.p.Provision(ctx, provisiontest.Spec("ws-1")); err != nil || h.State != provision.StateRunning {
			t.Errorf("%s: Provision after the failure = %+v, %v", c.name, h, err)
		}
	}
	r := newRig(t)
	r.c.SetReady(arnSmall, false)
	if _, err := r.p.Provision(ctx, provisiontest.Spec("ws-1")); !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
		t.Fatalf("a runtime that is not READY = %v, want retryable unavailable", err)
	}
	r.c.SetReady(arnSmall, true)
	r.c.FailNext(agentcore.OpStop, agentcore.ErrThrottled)
	h, _ := r.p.Provision(ctx, provisiontest.Spec("ws-2"))
	if err := r.p.Destroy(ctx, h.Ref); !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
		t.Fatalf("a throttled Destroy = %v, want retryable", err)
	}
	if err := r.p.Destroy(ctx, h.Ref); err != nil || r.c.Alive(h.Ref.ID) {
		t.Fatalf("the Destroy repeated = %v, alive %v", err, r.c.Alive(h.Ref.ID))
	}
}

func TestAFailedStartLeavesNoSessionBehind(t *testing.T) {
	r := newRig(t)
	r.c.OmitEndpoint(true)
	if _, err := r.p.Provision(context.Background(), provisiontest.Spec("ws-1")); err == nil {
		t.Fatal("Provision with no session endpoint succeeded")
	}
	if got := r.c.Sessions(); len(got) != 0 {
		t.Fatalf("sessions alive = %v: a failed Provision ends the session it may have begun", got)
	}
}

func TestADoneContextIsACallThatWasNotCarried(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.p.Provision(ctx, provisiontest.Spec("ws-1")); !domain.HasCode(err, provision.CodeUnavailable) || !domain.IsRetryable(err) {
		t.Fatalf("Provision on a done context = %v, want retryable unavailable", err)
	}
}
