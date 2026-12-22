package stress

import (
	"embed"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The fixed cases: seeds and traces that once failed, kept so that each
// runs clean on the model and on every store (Fixed, run by each store's
// TestStressFixed), all in one embedded directory, fixed/:
//
//   - seeds.json: the seeds, each with the operations that reach what it
//     found and why it is kept. A seed is run as a seed run is, at its own
//     budget (a store's default may stop short of it).
//   - <name>.jsonl: the traces, as JSON lines WriteTrace wrote, each
//     replayed as Replay does (a trace a shrink cut short is drained before
//     its liveness is checked, then torn down).
//
// The traces:
//
//   - seed2076400032-two-roots-closed-back-to-back (11 operations): r3 sends
//     r2 a peer message, r3 is killed, then r2 is killed unread. Both close
//     at positions no row holds, one after the other, and the sender closed
//     first, so nothing bounces; the normalizer once gave the two closes one
//     value, and NothingSentIsLostAtAClose then asked for a bounce (the
//     harness's own false alarm).
//   - seed14-two-roots-killed-at-once (51 operations, of seed 14 at 150):
//     the same shape (r22 sends r21 two peer messages, r22 is killed, then
//     r21 unread).
//   - terminate-closing-48 (48 operations): a terminate to a child already
//     closing left the child's live descendants open on SQLite and Postgres.
//   - seed2076800113-terminate-closing-150: seed 2076800113's run at 150
//     operations and its drain (163), as the generator made it before its
//     weighting (directed.go) changed what every seed means; the same
//     defect at op 103. The seed itself is still run (seeds.json), and no
//     longer reaches it.
//
// Since an actor's own close ends its subtree (generator 4), neither
// terminate-closing trace can reach its defect: the child's descendants
// close with it, so the terminate finds none live. Both are kept, and each
// still replays clean with the cure: they now exercise a terminate to a
// child already closing or closed with nothing live below it, and the
// cascade of the own close that came before it. What they defended, the
// walk of a terminate through a closing or closed actor to live
// descendants, is held by the contract scenarios that build that state by
// an import (coordtest ownclose_fixture.go).
//   - seed15-closing-step-subscribes (43 operations, of seed 15 at 150, as
//     the generator made it while its close step kept what it subscribed
//     to, before DeliveredExactlyOnce knew Facts.MadeClosing): a50, closing,
//     closes in a step that subscribes it to r14 with history. No store
//     delivers r14's report to it (memory, SQLite and Postgres agreed with
//     the model at every step), and DeliveredExactlyOnce once asked for
//     that delivery (the harness's own false alarm).
//
//go:embed fixed/*.jsonl fixed/seeds.json
var fixed embed.FS

// FixedSeed is a seed of the fixed cases.
type FixedSeed struct {
	Seed int64  `json:"seed"`
	Ops  int    `json:"ops"`
	Why  string `json:"why"`
}

// FixedSeeds are the fixed seeds (fixed/seeds.json).
func FixedSeeds() ([]FixedSeed, error) {
	b, err := fixed.ReadFile("fixed/seeds.json")
	if err != nil {
		return nil, err
	}
	var out []FixedSeed
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Traces are the fixed traces by name (the file's, without .jsonl).
func Traces() (map[string][]Op, error) {
	files, err := fixed.ReadDir("fixed")
	if err != nil {
		return nil, err
	}
	out := map[string][]Op{}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		b, err := fixed.ReadFile(path.Join("fixed", f.Name()))
		if err != nil {
			return nil, err
		}
		ops, err := ParseTrace(b)
		if err != nil {
			return nil, err
		}
		out[strings.TrimSuffix(f.Name(), ".jsonl")] = ops
	}
	return out, nil
}

// Fixed runs every fixed seed and trace on stores made by f, each its own
// subtest (seed-<n>, trace-<name>).
func Fixed(t *testing.T, store string, f Factory) {
	t.Helper()
	seeds, err := FixedSeeds()
	if err != nil {
		t.Fatal(err)
	}
	traces, err := Traces()
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) == 0 || len(traces) == 0 {
		t.Fatalf("stress: the fixed cases are missing: %d seeds, %d traces", len(seeds), len(traces))
	}
	t.Logf("stress %s (fixed): generator %d, %d seeds and %d traces", store, GeneratorVersion, len(seeds), len(traces))
	for _, c := range seeds {
		t.Run("seed-"+strconv.FormatInt(c.Seed, 10), func(t *testing.T) {
			if fail := runSeed(t, store, f, c.Seed, Budget{Seeds: 1, First: c.Seed, Ops: c.Ops}, Stats{}, nil); fail != nil {
				t.Fatalf("%s (%s)", fail.Error(), c.Why)
			}
		})
	}
	for _, name := range slices.Sorted(maps.Keys(traces)) {
		t.Run("trace-"+name, func(t *testing.T) {
			if fail := Replay(t, store, f, traces[name], 0); fail != nil {
				t.Fatal(fail.Error())
			}
		})
	}
}
