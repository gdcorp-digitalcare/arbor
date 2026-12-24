package usecase

import (
	"context"
	"testing"

	"github.com/loaapp/arbor/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A cold view/ledger read of a session longer than the cap loads only the
// newest cap rows, numbers the steps from the session's count, and says
// so in Window.
func TestAColdLedgerReadOfALongSessionLoadsOnlyTheNewestRows(t *testing.T) {
	const capRows = 100
	node, s := turnsNode(1000) // 200 turns, one step each
	u := node.views(nil)
	u.LedgerCap = capRows
	ctx := context.Background()
	v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	assert.LessOrEqual(t, node.read, capRows, "the rows the read took from the store")
	require.NotNil(t, v.Window)
	assert.False(t, v.Window.Relative)
	assert.LessOrEqual(t, v.Window.Rows, capRows)
	assert.GreaterOrEqual(t, v.Window.FromPos, int64(1000-capRows))
	require.Len(t, v.Rows, 10)
	assert.Equal(t, int64(200), v.Rows[9].SessionStep, "numbered from the session's count")
	assert.Equal(t, int64(191), v.Rows[0].SessionStep)
	assert.Equal(t, int64(191), v.Next.BeforeStep)
	assert.Equal(t, int64(200), v.Steps.Count)
	assert.LessOrEqual(t, v.Window.FromStep, int64(191))
}

// A session within the cap reads as it always did: no window.
func TestAColdLedgerReadWithinTheCapIsWhole(t *testing.T) {
	node, s := turnsNode(1000)
	u := node.views(nil)
	u.LedgerCap = 1000
	ctx := context.Background()
	v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	assert.Nil(t, v.Window)
	assert.Equal(t, 1000, node.read)
	ref, err := u.ledgerWholeLedgerReference(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, ref.Rows, v.Rows)
}

// An older page inside the window is served and numbered by the session;
// before the window's start the page is empty; around_step before the
// window is answered with the window's first page.
func TestTheWindowPagesAndAroundStepKeepTheSessionsNumbers(t *testing.T) {
	node, s := turnsNode(1000)
	u := node.views(nil)
	u.LedgerCap = 100
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	older, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, BeforeStep: first.Next.BeforeStep})
	require.NoError(t, err)
	require.Len(t, older.Rows, 10)
	assert.Equal(t, int64(190), older.Rows[9].SessionStep)
	gone, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, BeforeStep: first.Window.FromStep})
	require.NoError(t, err)
	assert.Empty(t, gone.Rows)
	assert.Nil(t, gone.Next)
	n := int64(5)
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, AroundStep: &n})
	require.True(t, domain.HasCode(err, "not_found.step"), "%v", err)
	assert.Contains(t, err.Error(), `step "5" not found`, "the session's own step number")
	past := int64(500)
	_, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, AroundStep: &past})
	require.True(t, domain.HasCode(err, "not_found.step"), "%v", err)
	assert.Contains(t, err.Error(), `step "500" not found`)
	m := int64(195)
	mid, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, AroundStep: &m})
	require.NoError(t, err)
	var found bool
	for _, r := range mid.Rows {
		found = found || r.SessionStep == 195
	}
	assert.True(t, found)
}

// A book kept at the head serves the whole ledger whatever the cap.
func TestAWarmBookIsServedWholeWhateverTheCap(t *testing.T) {
	node, s := turnsNode(1000)
	books := NewActivityBooks(0)
	books.Floor = BookFloor{}
	u := node.views(books)
	ctx := context.Background()
	_, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	u.LedgerCap = 100
	v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	assert.Nil(t, v.Window)
}

// A forward read (after) of a cold session past the cap reads the window
// alone, not the whole ledger, and numbers its steps by the session's own
// count; an after older than the window is served from the window's start,
// and the window says where that is.
func TestAColdForwardLedgerReadIsBoundedByTheCap(t *testing.T) {
	const capRows = 100
	node, s := turnsNode(1000)
	u := node.views(nil)
	u.LedgerCap = capRows
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	require.NotNil(t, first.Window)

	// after inside the window
	node.read = 0
	mid := first.Window.FromPos + 50
	after := mid
	v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 1000, After: &after})
	require.NoError(t, err)
	assert.LessOrEqual(t, node.read, capRows, "the rows the forward read took from the store")
	require.NotEmpty(t, v.Rows)
	assert.Greater(t, v.Rows[0].Pos, mid)
	assert.Equal(t, int64(200), v.Rows[len(v.Rows)-1].SessionStep, "the session's own numbers")
	require.NotNil(t, v.Window)
	assert.Equal(t, first.Window.FromPos, v.Window.FromPos)
	for _, tn := range v.Turns {
		assert.Greater(t, tn.FirstStep, first.Window.FromStep-1)
		assert.LessOrEqual(t, tn.LastStep, int64(200))
	}

	// after older than the window: from the window's start
	node.read = 0
	zero := int64(0)
	v, err = u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 1000, After: &zero})
	require.NoError(t, err)
	assert.LessOrEqual(t, node.read, capRows)
	require.NotEmpty(t, v.Rows)
	assert.Equal(t, first.Window.FromStep, v.Rows[0].SessionStep)
	assert.Equal(t, int64(200), v.Rows[len(v.Rows)-1].SessionStep)
	require.NotNil(t, v.Window)
	assert.Greater(t, v.Window.FromPos, zero, "the gap before the window is said")
}

// before_step in the middle of the window pages by the session's own
// numbers, with the lanes and the turns of the page in the same numbers.
func TestTheWindowsOlderPageKeepsLanesAndTurnsInTheSessionsNumbers(t *testing.T) {
	node, s := turnsNode(1000)
	u := node.views(nil)
	u.LedgerCap = 100
	ctx := context.Background()
	first, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10})
	require.NoError(t, err)
	require.NotNil(t, first.Window)
	b := int64(195)
	v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 10, BeforeStep: b})
	require.NoError(t, err)
	require.Len(t, v.Rows, 10)
	assert.Equal(t, int64(185), v.Rows[0].SessionStep)
	assert.Equal(t, int64(194), v.Rows[9].SessionStep)
	assert.Equal(t, int64(185), v.Next.BeforeStep)
	assert.NotNil(t, v.Newer)
	assert.True(t, v.Newer.More)
	require.NotNil(t, v.Window)
	assert.Equal(t, first.Window, v.Window)
	require.NotEmpty(t, v.Turns)
	for _, tn := range v.Turns {
		assert.GreaterOrEqual(t, tn.FirstStep, int64(185))
		assert.LessOrEqual(t, tn.LastStep, int64(194))
	}
	require.NotEmpty(t, v.Actors)
	for _, a := range v.Actors {
		assert.True(t, a.SpawnedStep == 0 || a.SpawnedStep >= first.Window.FromStep, "lane %s spawned at %d", a.ID, a.SpawnedStep)
		assert.LessOrEqual(t, a.ClosedStep, int64(194))
	}
}

// A session whose ledger holds steps its meter did not count (a fork) is
// numbered from 1 at the window's start and says so; so is one whose meter
// holds fewer steps than the window. An imported session, whose meter is the
// sum of the steps it carries (domain.PlanFork over the archive's rows, each
// step counting 1: domain.TestPlanImportMeterCountsTheStepsItCarries), is the
// session's own numbering.
func TestTheWindowIsRelativeWhereTheMeterCannotBeTrusted(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		edit     func(n *booksNode, x *booksSession)
		relative bool
	}{
		"a fork": {func(n *booksNode, x *booksSession) {
			x.s.ForkedFrom = &domain.ForkOrigin{Session: "origin", At: 5}
		}, true},
		"an import whose meter counts the ledger's steps": {func(n *booksNode, x *booksSession) {}, false},
		"a meter short of the window": {func(n *booksNode, x *booksSession) {
			n.meterSteps = 3
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			node, s := turnsNode(1000)
			tc.edit(node, node.sessions[s.ID])
			s = node.sessions[s.ID].s
			u := node.views(nil)
			u.LedgerCap = 100
			v, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 1000})
			require.NoError(t, err)
			require.NotNil(t, v.Window)
			assert.Equal(t, tc.relative, v.Window.Relative)
			last := v.Rows[len(v.Rows)-1].SessionStep
			if tc.relative {
				assert.Equal(t, int64(1), v.Window.FromStep)
				assert.Equal(t, int64(1), v.Rows[0].SessionStep)
				assert.Equal(t, int64(len(v.Rows)), last, "counted from 1, one row a step")
			} else {
				assert.Equal(t, int64(200), last)
			}
			// the older pages and the lanes keep to the same numbers
			b := last - 5
			old, err := u.Ledger(ctx, booksOps(s), LedgerViewQuery{Limit: 3, BeforeStep: b})
			require.NoError(t, err)
			require.Len(t, old.Rows, 3)
			assert.Equal(t, b-1, old.Rows[2].SessionStep)
			for _, a := range old.Actors {
				assert.True(t, a.SpawnedStep == 0 || a.SpawnedStep >= v.Window.FromStep)
			}
		})
	}
}
