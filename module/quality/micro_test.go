package quality

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestMicroCutsEveryTimeAndCopies(t *testing.T) {
	fine := time.Date(2026, 11, 21, 1, 2, 3, 123456789, time.UTC)
	cut := time.Date(2026, 11, 21, 1, 2, 3, 123456000, time.UTC)
	type inner struct {
		At   time.Time
		Ptr  *time.Time
		List []time.Time
		Map  map[string]time.Time
		Any  any
		Raw  []byte
		N    int
	}
	in := inner{At: fine, Ptr: &fine, List: []time.Time{fine}, Map: map[string]time.Time{"k": fine}, Any: fine, Raw: []byte("x"), N: 3}
	out := Micro([]inner{in})[0]
	assert.Equal(t, cut, out.At)
	assert.Equal(t, cut, *out.Ptr)
	assert.Equal(t, []time.Time{cut}, out.List)
	assert.Equal(t, cut, out.Map["k"])
	assert.Equal(t, cut, out.Any)
	assert.Equal(t, []byte("x"), out.Raw)
	assert.Equal(t, 3, out.N)
	assert.Equal(t, fine, in.At, "the caller's value is not written")
	assert.Equal(t, fine, *in.Ptr)
	assert.Equal(t, fine, in.List[0])
	assert.Equal(t, time.Time{}, Micro(time.Time{}), "the zero time stays zero")
}

// A real record: every time in a case, its grades and its experiment's runs
// reads back cut.
func TestMicroReachesTheRecords(t *testing.T) {
	fine := time.Date(2026, 11, 21, 1, 2, 3, 123456789, time.UTC)
	cut := fine.Truncate(time.Microsecond)
	v := 0.5
	c := Case{CreatedAt: fine, Grades: []Grade{{MatchedAt: fine, At: fine, Value: &v}}}
	got := Micro(c)
	assert.Equal(t, cut, got.CreatedAt)
	assert.Equal(t, cut, got.Grades[0].MatchedAt)
	assert.Equal(t, cut, got.Grades[0].At)
	assert.Equal(t, fine, c.Grades[0].At)
	r := Run{CreatedAt: fine, StartedAt: &fine}
	assert.Equal(t, cut, *Micro(r).StartedAt)
}
