package archive_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/domain"
)

var t0 = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

// gen is a random archive: every section, with the shapes the stores read
// back (UTC times, compact JSON, nil or non-empty collections).
func gen(r *rand.Rand) domain.Archive {
	at := func() time.Time { return t0.Add(time.Duration(r.Int63n(int64(48 * time.Hour)))) }
	js := func() json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"n":%d,"s":"x<%d"}`, r.Intn(100), r.Intn(9)))
	}
	id := func(p string) string { return fmt.Sprintf("%s%d", p, r.Intn(1000)) }
	closed := at()
	s := domain.Session{ID: "care." + id("s"), Placement: "care", EntryAgent: "r1", Status: domain.SessionClosed, CreatedAt: t0, ClosedAt: &closed,
		Definition: domain.Definition{App: "care", Release: fmt.Sprintf("%d.0.0", 1+r.Intn(3)), Revision: 2, Partition: "ashfall", Build: "d1", Manifest: js(), Params: js()},
		Labels:     map[string]string{"k": id("v")}, Meter: domain.Meter{"money": r.Int63n(500)},
		Grants:       []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "u1"}, Actions: []domain.Action{domain.ActionPost}}},
		Participants: []domain.Participant{{ID: "p1", Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, Scopes: []string{domain.ScopeSessionsWrite}, JoinedAt: t0}},
	}
	s.Kind = domain.SessionLive
	s.OriginApp, s.OriginPartition = "care", "ashfall" // an import of another partition's archive
	if r.Intn(2) == 0 {
		s.ForkedFrom = &domain.ForkOrigin{Session: id("o"), At: r.Int63n(99)}
		if r.Intn(2) == 0 {
			s.Kind = domain.SessionReplay
		}
	}
	a := domain.Archive{Version: archive.Version, Session: s, Head: r.Int63n(1000)}
	for i := r.Intn(4); i >= 0; i-- {
		ag := domain.Agent{ID: id("a"), SessionID: s.ID, DefinitionURN: "care:x:1", Path: "/r1", Status: domain.AgentClosed, State: js(),
			Epoch: r.Int63n(9), MaxLifetimeAt: at(), CreatedAt: t0, ClosedAt: &closed, ClosedPos: r.Int63n(99), Meter: domain.Meter{"steps": 3},
			Principal: domain.AppPrincipal(), SpawnedSessionStep: int64(i), LastSessionStep: 3 + int64(i)} // the session steps (version 21)
		if r.Intn(2) == 0 {
			ag.Principal = domain.ParticipantPrincipal("p1")
			ag.Projection = js()
			ag.Idle = domain.Duration(time.Duration(r.Intn(90)) * time.Second)
		}
		a.Actors = append(a.Actors, ag)
	}
	for i := r.Intn(3); i > 0; i-- {
		a.Bindings = append(a.Bindings, domain.Binding{ID: id("b"), Session: s.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: "r1"},
			Types: []string{"reply"}, Target: domain.BindingTarget{Stream: "r1"}, Made: domain.MadeByDefinition, Position: r.Int63n(50)})
	}
	for pos := int64(1); pos < 2+r.Int63n(30); pos++ {
		e := domain.LedgerEntry{Pos: pos, Entry: "message", Kind: "user_msg", ToAgent: "r1", Seq: pos, Payload: js(), At: at(), TraceContext: "00-t-s-01"}
		switch r.Intn(4) {
		case 0:
			st := domain.TurnStep{AgentID: "r1", Epoch: 1, Step: 1, Pos: pos, SessionStep: pos, Entries: json.RawMessage(`[{"t":1}]`), Processed: []int64{pos - 1},
				Meter: domain.Meter{"steps": 1}, Final: true, CommittedAt: at(), Notes: []domain.Note{{Type: "loop.note", Body: js()}}}
			e = domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, FromAgent: "r1", At: st.CommittedAt, Epoch: 1, Step: &st}
		case 1:
			e = domain.LedgerEntry{Pos: pos, Entry: domain.EntryEvent, Kind: "x.fact", FromAgent: "r1", Payload: js(), At: at(), OriginPos: r.Int63n(5)}
		}
		if e.Entry == "message" && r.Intn(2) == 0 {
			e.Speaker = &domain.Speaker{Participant: id("p"), Role: "player"} // who spoke (version 9)
		}
		a.Entries = append(a.Entries, e)
		if r.Intn(3) == 0 {
			a.Outside = append(a.Outside, domain.OutsideEntry{Pos: pos, Entry: domain.OutsideEmitted, Agent: "r1", Kind: "reply", Payload: js(), For: domain.ForAll, At: at()})
		}
	}
	// a withdrawal (version 19): a timer its sender took back, at its own
	// position, naming the message by its seq
	last := a.Entries[len(a.Entries)-1].Pos
	a.Entries = append(a.Entries, domain.LedgerEntry{Pos: last + 1, Entry: domain.EntryWithdrawn, Kind: "wake", FromAgent: "r1", ToAgent: "r1", Seq: 1,
		Payload: js(), At: at(), Epoch: 1})
	// an outbox row no stream binding can carry (version 21)
	a.Entries = append(a.Entries, domain.LedgerEntry{Pos: last + 2, Entry: "outbox", Kind: "reply", FromAgent: "r1", Payload: js(), At: at(), Epoch: 1,
		For: domain.ForAll, Uncarried: true})
	for _, m := range []string{"artifacts", "memory"}[:r.Intn(3)] {
		a.Modules = append(a.Modules, domain.ModuleExport{Module: m, Data: js()})
	}
	for i, n := int64(1), r.Int63n(4); i <= n; i++ {
		a.Index = append(a.Index, domain.ActorIndexRow{AgentID: "r1", Index: i, Pos: i, Entry: domain.EntryStep, Epoch: 1, Step: int(i)})
	}
	a.Index = append(a.Index, domain.ActorIndexRow{AgentID: "r1", Index: int64(len(a.Index)) + 1, Pos: last + 1, Entry: domain.EntryWithdrawn, Epoch: 1, Step: 1})
	for i := 1 + r.Intn(2); i > 0; i-- {
		doc := domain.StateDocument(js()) // the documents the steps name (version 17)
		a.States = append(a.States, domain.StateDoc{SHA256: domain.StateHash(doc), Document: doc})
	}
	return a
}

// Whatever is written reads back the same, through the streaming writer and
// reader alike (a property over seeded random archives).
func TestRoundTrip(t *testing.T) {
	for seed := int64(1); seed <= 300; seed++ {
		want := gen(rand.New(rand.NewSource(seed)))
		var buf bytes.Buffer
		require.NoError(t, archive.Write(&buf, want), "seed %d", seed)
		got, err := archive.Read(bytes.NewReader(buf.Bytes()))
		require.NoError(t, err, "seed %d", seed)
		require.Equal(t, want, got, "seed %d", seed)

		var again bytes.Buffer
		require.NoError(t, archive.Codec{}.Encode(&again, got))
		require.Equal(t, buf.Bytes(), again.Bytes(), "seed %d: the same archive is the same bytes (its ref is its content)", seed)
	}
}

// The format is pinned: the golden file is what a fixed archive writes. A
// difference is a format change, which is a new Version made on purpose;
// ARBOR_WRITE_GOLDEN=1 rewrites the file once it is.
func TestGolden(t *testing.T) {
	a := gen(rand.New(rand.NewSource(42)))
	var buf bytes.Buffer
	require.NoError(t, archive.Write(&buf, a))
	gz, err := gzip.NewReader(&buf)
	require.NoError(t, err)
	lines, err := io.ReadAll(gz)
	require.NoError(t, err)
	path := filepath.Join("testdata", "golden.jsonl")
	if os.Getenv("ARBOR_WRITE_GOLDEN") != "" {
		require.NoError(t, os.WriteFile(path, lines, 0o644))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(lines), "the archive format changed: bump archive.Version and rewrite the golden file (ARBOR_WRITE_GOLDEN=1)")
	got, err := archive.Read(gzipped(t, want))
	require.NoError(t, err, "the golden file reads")
	assert.Equal(t, a, got)
}

func gzipped(t *testing.T, b []byte) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, err := w.Write(b)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return &buf
}

// A reader refuses what is not an archive it reads, and a writer a line out
// of its section's order.
func TestRefusals(t *testing.T) {
	_, err := archive.Read(bytes.NewReader([]byte("not gzip")))
	assert.Error(t, err)
	_, err = archive.Read(gzipped(t, nil))
	assert.Error(t, err, "empty")
	_, err = archive.Read(gzipped(t, []byte(`{"kind":"actor","actor":{}}`+"\n")))
	assert.ErrorContains(t, err, "not the header")
	_, err = archive.Read(gzipped(t, []byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":99}}`+"\n")))
	assert.ErrorContains(t, err, "version 99")
	head := fmt.Sprintf(`{"kind":"header","header":{"format":"arbor.session-archive","version":%d}}`, archive.Version)
	_, err = archive.Read(gzipped(t, []byte(head+"\n"+`{"kind":"entry","entry":{}}`+"\n"+`{"kind":"actor","actor":{}}`+"\n")))
	assert.ErrorContains(t, err, "after the entry section")
	_, err = archive.Read(gzipped(t, []byte(head+"\n"+`{"kind":"entry"}`+"\n")))
	assert.ErrorContains(t, err, "without its record")

	w, err := archive.NewWriter(io.Discard, domain.Session{ID: "s"}, 3)
	require.NoError(t, err)
	require.NoError(t, w.Entry(domain.LedgerEntry{Pos: 1}))
	assert.Error(t, w.Actor(domain.Agent{ID: "a"}), "an actor after the ledger")
	assert.Error(t, w.Close())

	// a reader streams: the header at once, then a record at a time
	var buf bytes.Buffer
	require.NoError(t, archive.Write(&buf, domain.Archive{Session: domain.Session{ID: "s"}, Head: 7, Entries: []domain.LedgerEntry{{Pos: 7, Entry: "message"}}}))
	r, err := archive.NewReader(&buf)
	require.NoError(t, err)
	assert.Equal(t, int64(7), r.Header().Head)
	rec, err := r.Next()
	require.NoError(t, err)
	assert.Equal(t, archive.KindEntry, rec.Kind)
	_, err = r.Next()
	assert.True(t, errors.Is(err, io.EOF))
}

// The header names the origin's definition (its build digest, app, release
// and revision): what an import runs by default. A session row that leaves
// its definition out (a transcript written outside) reads the header's.
func TestHeaderNamesTheDefinition(t *testing.T) {
	s := domain.Session{ID: "s", Definition: domain.Definition{App: "care", Release: "1.2.0", Revision: 3, Build: "sha-1"}}
	var buf bytes.Buffer
	require.NoError(t, archive.Write(&buf, domain.Archive{Session: s, Head: 4}))
	r, err := archive.NewReader(bytes.NewReader(buf.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, archive.Definition{Digest: "sha-1", App: "care", Release: "1.2.0", Revision: 3}, r.Header().Definition)

	head := fmt.Sprintf(`{"kind":"header","header":{"format":"arbor.session-archive","version":%d,"head":2,`+
		`"definition":{"digest":"sha-2","app":"care","release":"2.0.0","revision":5},"session":{"ID":"outside"}}}`, archive.Version)
	got, err := archive.Read(gzipped(t, []byte(head+"\n"+`{"kind":"index","index":{"AgentID":"r1","Index":1,"Pos":2,"Entry":"step"}}`+"\n")))
	require.NoError(t, err)
	assert.Equal(t, domain.Definition{App: "care", Release: "2.0.0", Revision: 5, Build: "sha-2"}, got.Session.Definition)
	assert.Equal(t, []domain.ActorIndexRow{{AgentID: "r1", Index: 1, Pos: 2, Entry: "step"}}, got.Index)
}

// A file of another version of the format is refused with a VersionError, told
// apart from a file that is no archive by its type and not by its text.
func TestAVersionMismatchIsATypedError(t *testing.T) {
	_, err := archive.Read(gzipped(t, []byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":20}}`+"\n")))
	var ve *archive.VersionError
	require.True(t, errors.As(err, &ve), "%v", err)
	assert.Equal(t, 20, ve.Found)
	assert.Equal(t, archive.Version, ve.Reads)

	_, err = archive.Read(gzipped(t, []byte(`{"kind":"header","header":{"format":"another","version":21}}`+"\n")))
	require.Error(t, err)
	assert.False(t, errors.As(err, &ve), "another format is no version mismatch: %v", err)
}

// ActorIDs reads the actors of a file of any version of the format: the
// golden file's, the same file written as another version, and refuses what
// is no archive of this format or whose actor lines are not JSON.
func TestActorIDsAreReadFromAnyVersion(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "golden.jsonl"))
	require.NoError(t, err)
	var want []string
	for _, l := range bytes.Split(golden, []byte("\n")) {
		var x struct {
			Kind  string
			Actor struct{ ID string }
		}
		if json.Unmarshal(l, &x) == nil && x.Kind == archive.KindActor {
			want = append(want, x.Actor.ID)
		}
	}
	require.NotEmpty(t, want)

	got, err := archive.ActorIDs(gzipped(t, golden))
	require.NoError(t, err)
	assert.Equal(t, want, got, "the version this node reads")

	older := bytes.Replace(golden, []byte(fmt.Sprintf(`"version":%d`, archive.Version)), []byte(`"version":3`), 1)
	require.NotEqual(t, golden, older)
	got, err = archive.ActorIDs(gzipped(t, older))
	require.NoError(t, err)
	assert.Equal(t, want, got, "another version's file")

	_, err = archive.ActorIDs(gzipped(t, []byte(`{"kind":"header","header":{"format":"another","version":21}}`+"\n")))
	require.Error(t, err, "another format")
	_, err = archive.ActorIDs(gzipped(t, nil))
	require.Error(t, err, "an empty file")
	_, err = archive.ActorIDs(bytes.NewReader([]byte("not gzip")))
	require.Error(t, err, "no archive")
	_, err = archive.ActorIDs(gzipped(t, []byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":20}}`+"\n"+`{"kind":"actor","actor": nope`+"\n")))
	require.Error(t, err, "an actor line that is not JSON")
	got, err = archive.ActorIDs(gzipped(t, []byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":20}}`+"\n")))
	require.NoError(t, err)
	assert.Empty(t, got, "a file with no actors")
}
