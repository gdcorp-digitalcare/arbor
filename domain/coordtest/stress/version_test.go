package stress

import (
	"os"
	"strings"
	"testing"
)

// pinnedVersion is the generator the table below was made by.
const pinnedVersion = 15

// pinned is what a few seeds produce under generator pinnedVersion. To
// regenerate it (after bumping GeneratorVersion, and setting pinnedVersion
// to it), print the new table and paste it here:
//
//	ARBOR_STRESS_PIN=print go test -run TestTheGeneratorIsPinned -v ./domain/coordtest/stress/
var pinned = []Fingerprint{
	{Seed: 1, Ops: 150, Sequential: "227d5bd387a8fcbf", Concurrent: map[string]string{"archiver": "b691fa08ce9f3494", "client0": "a1eae5308bb2a28f", "client1": "8ac4c712d8fe9d2a", "client2": "f6775bf57eb64730", "module-host": "46670b772baaf13a", "node-a": "2c5b765f83803161", "node-b": "8ffed3c62e301e4f", "racer": "8ae5558be42b19a9"}},
	{Seed: 2, Ops: 150, Sequential: "330c07e377ca89f5", Concurrent: map[string]string{"archiver": "990b1d4c7a8307e2", "client0": "96751b8c8fe68f9c", "client1": "9e1ba9fe8a3385fa", "client2": "9dd53132bebae076", "module-host": "52910998d27c88bc", "node-a": "455b51afa199fe48", "node-b": "6da220b786f13b7d", "racer": "706053e25b94884d"}},
	{Seed: 7, Ops: 60, Sequential: "14435efadfbd332e", Concurrent: map[string]string{"archiver": "6b50017670e68bcd", "client0": "aff2ba4e046cd27c", "client1": "fdff56cb76c7a751", "client2": "7617872598ed7e45", "module-host": "d4dbb456d5126ab2", "node-a": "5c8d66245e36e35c", "node-b": "71a8cbf545a590aa", "racer": "6be049e001a795b0"}},
}

// pinnedSeeds are the seeds and operations the table holds.
var pinnedSeeds = []struct {
	seed int64
	ops  int
}{{1, 150}, {2, 150}, {7, 60}}

// A seed means one run of one generator: a change to what a seed produces
// (in either mode) fails here until GeneratorVersion is bumped and the
// table regenerated (GeneratorVersion's comment says why).
func TestTheGeneratorIsPinned(t *testing.T) {
	if os.Getenv("ARBOR_STRESS_PIN") == "print" {
		var b strings.Builder
		b.WriteString("var pinned = []Fingerprint{\n")
		for _, s := range pinnedSeeds {
			fp, err := Fingerprints(s.seed, s.ops)
			if err != nil {
				t.Fatal(err)
			}
			b.WriteString("\t" + fp.GoString() + "\n")
		}
		b.WriteString("}\n")
		t.Logf("generator %d's table:\n%s", GeneratorVersion, b.String())
		return
	}
	regen := "ARBOR_STRESS_PIN=print go test -run TestTheGeneratorIsPinned -v ./domain/coordtest/stress/"
	if pinnedVersion != GeneratorVersion {
		t.Fatalf("the table is generator %d's, the generator is %d: regenerate it (%s) and set pinnedVersion", pinnedVersion, GeneratorVersion, regen)
	}
	if len(pinned) != len(pinnedSeeds) {
		t.Fatalf("the table holds %d rows of the %d seeds pinned: regenerate it (%s)", len(pinned), len(pinnedSeeds), regen)
	}
	for _, want := range pinned {
		got, err := Fingerprints(want.Seed, want.Ops)
		if err != nil {
			t.Fatal(err)
		}
		if got.GoString() != want.GoString() {
			t.Errorf("seed %d at %d ops no longer produces what generator %d did:\n got %s\nwant %s\nwhat a seed produces changed: bump GeneratorVersion, then regenerate the table (%s)", want.Seed, want.Ops, GeneratorVersion, got.GoString(), want.GoString(), regen)
		}
	}
}

// The fingerprint is a function of the seed alone: twice the same.
func TestAFingerprintIsTheSeeds(t *testing.T) {
	a, err := Fingerprints(3, 60)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Fingerprints(3, 60)
	if err != nil {
		t.Fatal(err)
	}
	if a.GoString() != b.GoString() {
		t.Fatalf("two fingerprints of seed 3 differ:\n%s\n%s", a.GoString(), b.GoString())
	}
	if len(a.Concurrent) != len(nodes)+3+3 {
		t.Fatalf("want a hash per worker: %v", a.Concurrent)
	}
}
