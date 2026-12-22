package usecase_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

func (e *env) importer(dev bool) usecase.ImportSession {
	return usecase.ImportSession{Coord: e.coord, Codec: archive.Codec{}, Code: catalog.CodeOf(e.cat), Pins: e.create, Clock: e.clock, IDs: e.ids, Dev: dev}
}

// fileOf is session sid's archive file now, up to head (0: its own).
func fileOf(t *testing.T, e *env, sid string, head int64) []byte {
	t.Helper()
	_, file, err := usecase.ArchiveFile{Coord: e.coord, Codec: archive.Codec{}, Clock: e.clock}.Do(context.Background(), operatorOn(t, e.coord, sid), sid, head)
	require.NoError(t, err)
	return file
}

// An import of a session's file is a new session of its kind at the
// archive's head, running the archived pin, with params.import (the
// digest, the head, the time there) in place of the archive's own marks;
// a live import is refused outside development mode, a replay admitted; an
// until stops it at the archive's steps plus N; an overlay goes over the
// pin; recorded (a fork's) is refused; its labels are the definition's.
func TestImportSession_AReplayOfTheArchivedPin(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	file := fileOf(t, e, sid, at)

	u := e.importer(false)
	_, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file)})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "a live import outside dev: %v", err)

	res, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay, Until: domain.Until{Steps: 4}})
	require.NoError(t, err)
	s := res.Session
	assert.Equal(t, domain.SessionReplay, s.Kind)
	assert.Nil(t, s.ForkedFrom)
	assert.Equal(t, created.Session.Build, s.Build)
	assert.Equal(t, created.Session.Revision, s.Revision)
	mark, ok := domain.ImportOf(s.Params)
	require.True(t, ok)
	assert.Equal(t, domain.ImportParams{Digest: created.Session.Build, Head: at, At: mark.At, OriginSession: sid, Replay: true, Until: &domain.Until{Steps: 4}}, mark, "the first origin session, a fact")
	assert.False(t, mark.At.IsZero(), "the time of the archive's entry at its head")
	require.NotEmpty(t, s.Caps)
	last := s.Caps[len(s.Caps)-1]
	assert.Equal(t, domain.CounterSteps, last.Counter)
	assert.Equal(t, s.Meter.Get(domain.CounterSteps)+4, last.Thresholds[0].At, "the stop is the steps it carries plus N")
	assert.NotEmpty(t, res.Agents)
	for old, n := range res.Agents {
		assert.NotEqual(t, old, n, "fresh ids")
	}

	// an import of an import is no fork, and records this import
	again, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(fileOf(t, e, s.ID, 0)), Kind: domain.SessionReplay})
	require.NoError(t, err)
	_, isFork := domain.ForkOf(again.Session.Params)
	assert.False(t, isFork)
	mark, _ = domain.ImportOf(again.Session.Params)
	assert.Nil(t, mark.Until, "this import's mark, not the archive's")

	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay,
		Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptRecorded}}})
	assert.True(t, domain.HasCode(err, "req.invalid.intercepts"), "recorded is a fork's: %v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay, Labels: map[string]string{"nope": "x"}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "an undeclared label: %v", err)
}

// A file that is no archive is req.invalid.archive; an archive of another
// app runs only on a revision named; a node without the archived pin's
// build is not_found.build with the digest in the detail.
func TestImportSession_Refusals(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	file := fileOf(t, e, created.Session.ID, 0)
	u := e.importer(true)

	_, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: strings.NewReader("nope")})
	assert.True(t, domain.HasCode(err, usecase.CodeInvalidArchive), "%v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care"})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "no file: %v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "other", File: bytes.NewReader(file)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "another app's pin: %v", err)

	bare := newEnv(t)
	_, err = bare.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file)})
	require.True(t, domain.HasCode(err, "not_found.build"), "%v", err)
	assert.Equal(t, created.Session.Build, domain.As(err).Details[0].Value)
}

// A version-20 archive (the format before the session step, version 21) is
// refused as a file this node does not read: req.invalid.archive, its Reason
// naming the version it found and the one this node reads, its detail the
// archive package's own account.
func TestImportSession_AVersion20ArchiveIsRefused(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write([]byte(`{"kind":"header","header":{"format":"arbor.session-archive","version":20,"head":2}}` + "\n"))
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	_, err = e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: &buf})
	require.True(t, domain.HasCode(err, usecase.CodeInvalidArchive), "%v", err)
	de := domain.As(err)
	assert.Equal(t, fmt.Sprintf("the archive is version 20; this node reads version %d", archive.Version), de.Reason)
	require.NotEmpty(t, de.Details)
	assert.Equal(t, "format.archive", de.Details[0].Code)
	assert.Contains(t, de.Details[0].Message, "version 20")
}

// An import onto a revision runs that revision when every imported actor
// is still defined there, and is refused as a fork onto it is
// (conflict.fork_incompatible, the same details) when not.
func TestImportSession_OntoARevision(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	file := fileOf(t, e, created.Session.ID, 0)
	v2 := e.publishCareAgain(t)
	second := latestRevision(t, e)
	u := e.importer(true)
	res, err := u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Revision: second})
	require.NoError(t, err)
	assert.Equal(t, v2.Hash, res.Session.Build)
	mark, _ := domain.ImportOf(res.Session.Params)
	assert.Equal(t, second, mark.Revision)
	assert.Equal(t, created.Session.Build, mark.Digest, "the origin's digest")

	e.publishManifest(t, strings.Replace(strings.Replace(manifestJSON, `"roots": ["one", "two"]`, `"roots": ["one"]`, 1),
		`"two": {
      "modules": {"wiretap": {"source": "one"}, "lifetime": {"max": "10m"}}
    },`, "", 1))
	gone := latestRevision(t, e)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Revision: gone})
	require.True(t, domain.HasCode(err, usecase.CodeForkIncompatible), "%v", err)
	var named []string
	for _, d := range domain.As(err).Details {
		if d.Field == "roots" || d.Field == "definitions" {
			named = append(named, d.Value)
		}
	}
	assert.Equal(t, []string{"two"}, named)
}

// A replay carries the harness's marks (domain.HarnessLabel: quality.run,
// quality.case, quality.variant) without its app declaring them, on an import
// and on a fresh open alike; a live session does not, and any other
// undeclared label is refused on a replay too.
func TestAReplayCarriesTheHarnessLabels(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid := created.Session.ID
	file := fileOf(t, e, sid, forkPointOf(t, e, sid))
	marks := map[string]string{"quality.run": "r1", "quality.case": "c1", "quality.variant": "v1"}

	res, err := e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay, Labels: marks})
	require.NoError(t, err)
	assert.Equal(t, "r1", res.Session.Labels["quality.run"])
	_, err = e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Labels: marks})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a live import: %v", err)

	open, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay, Labels: marks})
	require.NoError(t, err)
	assert.Equal(t, "v1", open.Session.Labels["quality.variant"])
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Labels: marks})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a live open: %v", err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"greeting":true}`), Kind: domain.SessionReplay, Labels: map[string]string{"nope": "x"}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "any other undeclared label: %v", err)
}

// params.import records what the import was asked (model.md §2.13
// "Import"): a label it ran by (with the revision the label named), an
// overlay (pinned over the revision's prompts, marked overlaid) and an
// until, beside the digest and the head.
func TestImportSession_RecordsTheLabelTheOverlayAndTheUntil(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	file := fileOf(t, e, sid, at)
	rev := latestRevision(t, e)
	_, err := usecase.PutLabel{Coord: e.cat, Clock: e.clock}.Do(as(service), usecase.PutLabelCmd{App: "care", Label: "stable", Revision: rev})
	require.NoError(t, err)

	o := overlayOf(t, `{"prompt.style":{"text":"Be terse."}}`)
	res, err := e.importer(false).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay,
		Label: "stable", Overlay: o, Until: domain.Until{Steps: 2}})
	require.NoError(t, err)
	mark, ok := domain.ImportOf(res.Session.Params)
	require.True(t, ok)
	assert.Equal(t, "stable", mark.Label)
	assert.Equal(t, rev, mark.Revision, "the revision the label named")
	assert.True(t, mark.Replay)
	require.NotNil(t, mark.Overlay)
	assert.Equal(t, o, mark.Overlay)
	require.NotNil(t, mark.Until)
	assert.Equal(t, domain.Until{Steps: 2}, *mark.Until)
	assert.Equal(t, created.Session.Build, mark.Digest)
	assert.Equal(t, at, mark.Head)
	pin := domain.ParamsOf(res.Session).Prompts["file:style"]
	assert.Equal(t, "Be terse.", pin.Text)
	assert.Equal(t, domain.PromptFromText, pin.From)

	_, err = e.importer(false).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay,
		Overlay: overlayOf(t, `{"prompt.nope": {"text": "x"}}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "an overlay the definition does not declare: %v", err)
	_, err = e.importer(false).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionReplay, Until: domain.Until{Steps: -1}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a negative until: %v", err)
}

// A node that pins no revisions answers an import onto one
// unavailable.import_revision; a revision the app lacks is
// not_found.revision; a kind other than live or replay is refused.
func TestImportSession_OntoARevisionRefusals(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	file := fileOf(t, e, created.Session.ID, 0)
	u := e.importer(true)

	nopins := u
	nopins.Pins = nil
	_, err := nopins.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Revision: 1})
	assert.True(t, domain.HasCode(err, "unavailable.import_revision"), "%v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Revision: 99})
	assert.True(t, domain.HasCode(err, "not_found.revision"), "%v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: "trial"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = u.Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Kind: domain.SessionKindAny})
	assert.True(t, domain.HasCode(err, "req.invalid"), "any is a listing's, not a session's: %v", err)
	all, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, all, 1, "nothing written")
}

// The archive file is served for any session up to a head
// (usecase.ArchiveFile): a running session's written now, and an archived
// one's cut from the stored file; the prefix's rows end at the head, and a
// head that ends no write is refused req.invalid.params.
func TestArchiveFile_APrefixOfARunningAndAnArchivedSession(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	closed, _ := e.closedCare(t)
	l, err := e.coord.LedgerSince(ctx, closed.ID, 0, 0)
	require.NoError(t, err)
	var ends []int64
	for _, x := range l {
		if x.ForkPoint {
			ends = append(ends, x.Pos)
		}
	}
	require.GreaterOrEqual(t, len(ends), 2)
	head := ends[0]
	files := usecase.ArchiveFile{Coord: e.coord, Artifacts: e.blobs, Codec: archive.Codec{}, Clock: e.clock}

	read := func(file []byte) domain.Archive {
		t.Helper()
		a, err := archive.Codec{}.Decode(bytes.NewReader(file))
		require.NoError(t, err)
		return a
	}
	check := func(what string, rec domain.SessionArchive, file []byte) {
		t.Helper()
		a := read(file)
		assert.Equal(t, head, a.Head, what)
		assert.Equal(t, head, rec.Head, what)
		require.NotEmpty(t, a.Entries, what)
		for _, x := range a.Entries {
			assert.LessOrEqual(t, x.Pos, head, "%s: no row past the head", what)
		}
		assert.Equal(t, closed.Build, a.Session.Build, what)
	}
	rec, file, err := files.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, head)
	require.NoError(t, err)
	check("before the archive", rec, file)
	whole, err := e.archive.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID)
	require.NoError(t, err)
	require.True(t, whole.Archived)
	rec, file, err = files.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, head)
	require.NoError(t, err)
	check("an archived session", rec, file)
	rec, file, err = files.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, whole.Archive.Ref, rec.Ref, "no head: the stored file as it is")
	assert.Equal(t, ends[len(ends)-1], read(file).Head)

	var inside int64
	for _, x := range l {
		if !x.ForkPoint {
			inside = x.Pos
			break
		}
	}
	require.NotZero(t, inside, "a row inside a write")
	_, _, err = files.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, inside)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a head that ends no write: %v", err)
	_, _, err = files.Do(ctx, operatorOn(t, e.coord, closed.ID), closed.ID, -1)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	running := e.createCare(t, customer)
	at := forkPointOf(t, e.env, running.Session.ID)
	_, file, err = files.Do(ctx, operatorOn(t, e.coord, running.Session.ID), running.Session.ID, at)
	require.NoError(t, err)
	assert.Equal(t, at, read(file).Head, "a running session's prefix")
	assert.Equal(t, domain.SessionRunning, read(file).Session.Status)
}

// An overlay on an import goes over the archived pin's revision here, which
// must be the revision the archive ran: the same build and the same
// settings snapshot. A node whose revision of that number runs the build
// with other settings refuses it (name a revision), rather than running
// those settings silently.
func TestImportSession_AnOverlayNeedsTheArchivedSettings(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	file := fileOf(t, e, created.Session.ID, 0)
	o := overlayOf(t, `{"tool.lookup.description": "overlaid"}`)
	_, err := e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Overlay: o})
	require.NoError(t, err, "the same node: the same revision")

	other := newEnv(t)
	s, ok := v1Settings(t, promptedManifest)
	require.True(t, ok)
	s.Lifetime = &domain.LifetimeConfig{Max: domain.Duration(time.Hour)}
	_, err = catalog.PutSettingsAs(context.Background(), other.cat, catalog.SettingsEnvironment, s)
	require.NoError(t, err)
	other.publishManifest(t, promptedManifest)
	require.Equal(t, created.Session.Revision, latestRevision(t, other), "the same revision number")
	_, err = other.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file), Overlay: o})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "another settings snapshot under the number: %v", err)
	assert.Equal(t, "revision", domain.As(err).Details[0].Field)

	_, err = other.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: bytes.NewReader(file)})
	require.NoError(t, err, "without an overlay the archived pin runs as it is")
}

// outsideTranscript is a care session's archive written the way a
// transcript from outside is (see below), with the archive package's
// writer; it returns the file and the number of steps it holds.
func outsideTranscript(t *testing.T, e *env) (*bytes.Buffer, int) {
	t.Helper()
	ctx := context.Background()
	created := e.createCare(t, customer)
	sid := created.Session.ID
	// the session's actors take their first turns: a step each
	for _, id := range created.Roots {
		c, ok, err := e.coord.ClaimAgent(ctx, id, "node-a", time.Minute, e.clock.Now())
		require.NoError(t, err)
		require.True(t, ok)
		var due []int64
		for _, m := range c.Due {
			due = append(due, m.Seq)
		}
		require.NoError(t, e.coord.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
			Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: due, Status: domain.AgentRunning, Done: true}}, e.clock.Now()))
		require.NoError(t, e.coord.ReleaseLease(ctx, id, c.Agent.Epoch))
	}
	real, err := archive.Codec{}.Decode(bytes.NewReader(fileOf(t, e, sid, 0)))
	require.NoError(t, err)
	steps := 0
	for i, x := range real.Entries {
		if x.Entry == domain.EntryStep && x.Step != nil {
			st := *x.Step
			st.SessionStep = 0
			st.Meter = st.Meter.Clone()
			delete(st.Meter, domain.CounterSteps)
			real.Entries[i].Step = &st
			steps++
		}
	}
	require.Greater(t, steps, 1)
	real.Session.Meter, real.Index = nil, nil
	for i := range real.Actors {
		real.Actors[i].SpawnedSessionStep, real.Actors[i].LastSessionStep = 0, 0
	}
	var file bytes.Buffer
	require.NoError(t, archive.Codec{}.Encode(&file, real))

	return &file, steps
}

// A transcript from outside (the archive's shape with none of the step
// numbers a store writes: no session step on a step, none on an actor, no
// index, no header meter, no steps in a step row's meter), written with the
// archive package's writer so its header names the version this node reads,
// is imported through the route's use case: the import numbers the steps
// 1..k, counts k, and the imported session's next commit is k+1.
func TestImportSession_ATranscriptFromOutsideIsNumbered(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	file, steps := outsideTranscript(t, e)
	res, err := e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: file})
	require.NoError(t, err)
	assert.Equal(t, int64(steps), res.Session.Meter.Get(domain.CounterSteps), "the counter is the steps' count")
	rows, err := e.coord.LedgerSince(ctx, res.Session.ID, 0, 0)
	require.NoError(t, err)
	var got []int64
	for _, x := range rows {
		if x.Entry == domain.EntryStep && x.Step != nil {
			got = append(got, x.Step.SessionStep)
		}
	}
	require.Len(t, got, steps)
	for i, n := range got {
		assert.Equal(t, int64(i+1), n)
	}

	// the next commit is k+1
	var one string
	for _, id := range res.Agents {
		one = id
	}
	now := e.clock.Now()
	_, _, err = e.coord.InsertMessage(ctx, domain.Message{ID: "outside-next", SessionID: res.Session.ID, ToAgent: one, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"more"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", time.Minute, now)
	require.NoError(t, err)
	require.True(t, ok)
	var due []int64
	for _, m := range c.Due {
		due = append(due, m.Seq)
	}
	require.NoError(t, e.coord.CommitStep(ctx, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: due, Done: true}}, now))
	s, err := e.coord.GetSession(ctx, res.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(steps+1), s.Meter.Get(domain.CounterSteps))
	a, err := e.coord.GetAgent(ctx, one)
	require.NoError(t, err)
	assert.Equal(t, int64(steps+1), a.LastSessionStep, "the next commit is numbered k+1")
}

// An until on a transcript from outside stops the replay at the steps the
// import carries plus N: the carried steps are the step rows, not what their
// meters say (a transcript's say nothing).
func TestImportSession_AnUntilOnATranscriptFromOutside(t *testing.T) {
	e := newEnv(t)
	file, steps := outsideTranscript(t, e)
	res, err := e.importer(true).Do(as(employee), usecase.ImportSessionCmd{App: "care", File: file, Kind: domain.SessionReplay, Until: domain.Until{Steps: 4}})
	require.NoError(t, err)
	assert.Equal(t, int64(steps), res.Session.Meter.Get(domain.CounterSteps))
	require.NotEmpty(t, res.Session.Caps)
	last := res.Session.Caps[len(res.Session.Caps)-1]
	assert.Equal(t, domain.CounterSteps, last.Counter)
	assert.Equal(t, int64(steps+4), last.Thresholds[0].At, "the stop is the steps it carries plus N")
}
