package uplinktest

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Options shape a Check.
type Options struct {
	// Only names the checks to run (Names); empty runs every one.
	Only []string
	// Timeout bounds each check (0: DefaultTimeout).
	Timeout time.Duration
}

// DefaultTimeout bounds one check: above the document's idle_ms (2
// minutes), which IdleStreamReset waits out against an edge by URL.
const DefaultTimeout = 3 * time.Minute

// The statuses of a check.
const (
	StatusPass = "pass"
	StatusFail = "fail"
	StatusSkip = "skip"
)

// Result is one check's outcome: its name, the document's section it holds
// the edge to, what it verifies, pass, fail or skip, each failure in words
// (what the protocol expected, what the edge did), and a skip's reason.
type Result struct {
	Name     string   `json:"name"`
	Section  string   `json:"section"`
	About    string   `json:"about"`
	Status   string   `json:"status"`
	Failures []string `json:"failures"`
	Reason   string   `json:"reason,omitempty"`
}

// UnknownCheck is a check name the suite does not have.
type UnknownCheck struct{ Name string }

func (e *UnknownCheck) Error() string {
	return fmt.Sprintf("%q is not a check of the suite; its checks: %s", e.Name, strings.Join(Names(), ", "))
}

// BadTarget is an edge that cannot be run against (an origin or a dial
// the suite cannot read, no token).
type BadTarget struct{ Reason string }

func (e *BadTarget) Error() string { return e.Reason }

// Unreachable is an edge whose origin did not answer at all.
type Unreachable struct {
	Origin string
	Err    error
}

func (e *Unreachable) Error() string {
	return fmt.Sprintf("the edge at %s cannot be reached: %v", e.Origin, e.Err)
}

// Check runs the suite's checks against one edge, one after another, each
// in its own goroutine under o.Timeout, and answers a Result for each in
// order. A failed assertion ends its check alone; a check's cleanups (its
// nodes' sockets closed, its responses' bodies) run whatever its end.
func Check(ctx context.Context, e Edge, o Options) ([]Result, error) {
	run, err := selected(o.Only)
	if err != nil {
		return nil, err
	}
	if _, _, _, _, _, err := ParseOrigin(e.Origin); err != nil {
		return nil, &BadTarget{Reason: err.Error()}
	}
	if e.Token == "" {
		return nil, &BadTarget{Reason: "a dial token is required: every check but the refusals dials"}
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	out := make([]Result, 0, len(run))
	for _, sc := range run {
		res := Result{Name: sc.name, Section: sc.section, About: sc.about, Failures: []string{}}
		if sc.reference != "" && e.Control == nil {
			res.Status, res.Reason = StatusSkip, sc.reference
			out = append(out, res)
			continue
		}
		out = append(out, runOne(ctx, e, sc, o, res))
	}
	return out, nil
}

// selected is the scenarios only names, in the suite's order.
func selected(only []string) ([]scenario, error) {
	want := map[string]bool{}
	for _, n := range only {
		known := false
		for _, sc := range scenarios {
			known = known || sc.name == n
		}
		if !known {
			return nil, &UnknownCheck{Name: n}
		}
		want[n] = true
	}
	var out []scenario
	for _, sc := range scenarios {
		if len(want) == 0 || want[sc.name] {
			out = append(out, sc)
		}
	}
	return out, nil
}

// runOne runs one scenario on a recorder in its own goroutine.
func runOne(parent context.Context, e Edge, sc scenario, o Options, res Result) Result {
	ctx, cancel := context.WithTimeout(parent, o.Timeout)
	defer cancel()
	rec := &recorder{name: sc.name}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				rec.Errorf("the check stopped on an answer it could not read (%v): look at the failures above it", p)
			}
		}()
		c, err := newCase(rec, ctx, e, sc.name)
		if err != nil {
			rec.Errorf("%v", err)
			return
		}
		sc.run(c)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		if parent.Err() == nil {
			rec.Errorf("the check did not finish within %s", o.Timeout)
		} else {
			rec.Errorf("the run was cancelled")
		}
		grace := time.NewTimer(30 * time.Second)
		select {
		case <-done:
		case <-grace.C:
		}
		grace.Stop()
	}
	rec.cleanup()
	rec.mu.Lock()
	defer rec.mu.Unlock()
	res.Failures = append(res.Failures, rec.failures...)
	switch {
	case rec.failed:
		res.Status = StatusFail
	case rec.skipped:
		res.Status, res.Reason = StatusSkip, rec.reason
	default:
		res.Status = StatusPass
	}
	return res
}

// recorder is the T of a check outside a test: it records what fails, and
// its FailNow and Skip end the check's goroutine alone.
type recorder struct {
	name string

	mu       sync.Mutex
	failed   bool
	skipped  bool
	reason   string
	failures []string
	cleanups []func()
}

func (r *recorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = true
	r.failures = append(r.failures, Plain(fmt.Sprintf(format, args...)))
}

func (r *recorder) FailNow() {
	r.mu.Lock()
	r.failed = true
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recorder) Helper() {}

func (r *recorder) Name() string { return r.name }

func (r *recorder) Skip(args ...any) {
	r.mu.Lock()
	r.skipped, r.reason = true, fmt.Sprint(args...)
	r.mu.Unlock()
	runtime.Goexit()
}

func (r *recorder) Cleanup(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanups = append(r.cleanups, f)
}

// cleanup runs the cleanups last first, each in its own goroutine (a
// failure in one ends it alone).
func (r *recorder) cleanup() {
	r.mu.Lock()
	fns := r.cleanups
	r.cleanups = nil
	r.mu.Unlock()
	for i := len(fns) - 1; i >= 0; i-- {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if p := recover(); p != nil {
					r.Errorf("a cleanup failed: %v", p)
				}
			}()
			fns[i]()
		}()
		<-done
	}
}

// Plain is an assertion's failure as a reader without the suite's source
// reads it: testify's labelled block without its file trace and test name,
// the message first, then what was expected and what came.
func Plain(msg string) string {
	if !strings.Contains(msg, "Error Trace:") {
		return strings.TrimSpace(msg)
	}
	sections := map[string][]string{}
	label := ""
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimPrefix(line, "\t")
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if label != "" {
				sections[label] = append(sections[label], strings.TrimLeft(line, " \t"))
			}
			continue
		}
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		label = name
		sections[label] = append(sections[label], strings.TrimLeft(rest, " \t"))
	}
	var out []string
	out = append(out, sections["Messages"]...)
	for _, l := range sections["Error"] {
		if l == "Diff:" {
			break
		}
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// Report is a run of the suite against an edge by its addresses.
type Report struct {
	Origin   string
	Dial     string
	Callback string
	Results  []Result
}

// Counts are the report's passed, failed and skipped checks.
func (r Report) Counts() (passed, failed, skipped int) {
	for _, res := range r.Results {
		switch res.Status {
		case StatusPass:
			passed++
		case StatusFail:
			failed++
		default:
			skipped++
		}
	}
	return
}

// Endpoint is an edge by its addresses: the app's tunnel origin, the dial
// ("" the origin's), a dial token for the app, the tenant's callback URL
// ("" none), and how connections are opened (nil: the network, by host).
type Endpoint struct {
	Origin   string
	Dial     string
	Token    string
	Callback string
	NetDial  func(ctx context.Context, network, addr string) (net.Conn, error)
}

// CheckEndpoint runs the suite against the edge at e, every check that
// needs the reference's Control skipped with its reason. An origin that
// does not answer an HTTP request at all is *Unreachable before any check
// runs (any answer will do: an edge answers a path outside every rule).
func CheckEndpoint(ctx context.Context, e Endpoint, o Options) (Report, error) {
	if _, err := selected(o.Only); err != nil {
		return Report{}, err
	}
	edge := Edge{Origin: strings.TrimSuffix(e.Origin, "/"), Dial: e.Dial, Token: e.Token, Callback: e.Callback, NetDial: e.NetDial}
	if _, _, _, _, _, err := ParseOrigin(edge.Origin); err != nil {
		return Report{}, &BadTarget{Reason: err.Error()}
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probe, http.MethodGet, edge.Origin+"/v1/uplink-conformance-probe", nil)
	if err != nil {
		return Report{}, &BadTarget{Reason: err.Error()}
	}
	client := &http.Client{Transport: &http.Transport{DialContext: e.NetDial, ForceAttemptHTTP2: true}}
	if e.NetDial == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Report{}, &Unreachable{Origin: edge.Origin, Err: err}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	rep := Report{Origin: edge.Origin, Dial: e.Dial, Callback: e.Callback}
	rep.Results, err = Check(ctx, edge, o)
	return rep, err
}
