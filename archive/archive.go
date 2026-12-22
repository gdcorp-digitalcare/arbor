// Package archive is the archive file of a session (docs/2026-10-04-design-archive.md
// §2): gzip-compressed JSON Lines, one line per record, streamed in and out.
// Its lines, in order:
//
//  1. the header: the format and its version, the origin's definition
//     (its build digest, app, release and revision: what an import runs
//     by default and checks a revision against), the session row, and the
//     ledger position the archive was read at;
//  2. every actor as it ended ("actor");
//  3. every binding ("binding");
//  4. the whole ledger in position order ("entry"), in the shape
//     Ledger.LedgerSince returns it;
//  5. each actor's own ledger ("index"), by actor and index, in the shape
//     domain.ActorIndexRow keeps it: which rows each actor's steps wrote
//     (absent in a transcript written outside: an import derives it);
//  6. the session's exchange with the outside in position order
//     ("outside"), in the shape Bindings.OutsideSince returns it;
//  7. one line per module the app used ("module"): what it kept for the
//     session, as it exports it;
//  8. each state document its steps name ("state"), once, in the order
//     the steps first name them: the hash and the document
//     (domain.StateDoc).
//
// The version is in the header; a reader refuses a version it does not
// know. A change to the format is a new version, made on purpose: the
// golden file (testdata/golden.jsonl) fails any change that is not.
//
// It imports domain only; Codec is domain.ArchiveCodec.
package archive

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/loaapp/arbor/domain"
)

// Format names the file; Version is the one this package writes and reads.
const (
	Format  = "arbor.session-archive"
	Version = 23 // 23: a binding row carries the position it was made at (Binding.Created: a fork or an import keeps a binding only if it was made at or before its point), a step row the projection it returned (TurnStep.Projection) and an actor row the one it was created with (Agent.InitialProjection: a fork or an import shows an actor's projection as of its point); 22: the session row carries the partition an import came from (Session.OriginApp, OriginPartition, written by an import from the archive's session row; a whole-archive import keeps them); 21: a step row carries its session step (TurnStep.SessionStep), an actor row the session step that spawned it and its newest (Agent.SpawnedSessionStep, LastSessionStep), and an outbox row its uncarried mark (LedgerEntry.Uncarried); 20: the session row carries how it ended (Session.Outcome, written by its close); 19: a ledger row may be a withdrawal (domain.EntryWithdrawn: a pending message its sender took back, Step.Withdraw), and an actor's own ledger indexes it; 18: the session row carries its clock's offset (Session.ClockOffset, Sessions.AdvanceClock); 17: the state documents the steps name are a section ("state", domain.StateDoc); 16: an outbox row carries its audience (LedgerEntry.For); 15: a message row carries its due time when it is later than its arrival (LedgerEntry.DeliverAt), and an import keeps it; 14: an actor row carries its principal (domain.Agent.Principal: who it acts for); 13: the session row carries its placement (Session.Placement, the origin's, for the record: an import is placed anew); 12: an outside row carries its speaker (OutsideEntry.Speaker) and a posted payload no copy of it; 11: a binding to a root's stream targets {"stream": <root>} (BindingTarget.Stream); 10: an actor row carries the epoch of its newest final step (domain.Agent.FinalEpoch); 9: a message row and an outbox row carry their speaker (LedgerEntry.Speaker: who spoke, the platform's); 8: the header carries the origin's definition (Definition: digest, app, release, revision) and each actor's own ledger is a section ("index"); 7: the session row carries its kind (Kind: live or replay); 6: the session row carries its successor's links (Successor, Predecessor); 5: the session pins its partition mode (Definition.PartitionMode); 4: a release is its semver version
)

// MaxLine bounds one line a reader accepts (a large ledger entry included).
const MaxLine = 64 << 20

// Line kinds, in the order they appear.
const (
	KindHeader  = "header"
	KindActor   = "actor"
	KindBinding = "binding"
	KindEntry   = "entry"
	KindIndex   = "index"
	KindOutside = "outside"
	KindModule  = "module"
	KindState   = "state"
)

var order = map[string]int{KindHeader: 0, KindActor: 1, KindBinding: 2, KindEntry: 3, KindIndex: 4, KindOutside: 5, KindModule: 6, KindState: 7}

// Header is the first line.
type Header struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	// Definition is the origin's pinned definition by reference: an import
	// runs it by default (the build's code by its digest) and checks a
	// revision it is named against it (docs/model.md §2.13 "Import").
	Definition Definition     `json:"definition"`
	Head       int64          `json:"head"`
	Session    domain.Session `json:"session"`
}

// Definition is the origin's definition as the header names it: the
// build's digest, the app, the release (its version) and the revision.
type Definition struct {
	Digest   string `json:"digest"`
	App      string `json:"app"`
	Release  string `json:"release"`
	Revision int    `json:"revision"`
}

// DefinitionOf is session s's definition as a header names it.
func DefinitionOf(s domain.Session) Definition {
	return Definition{Digest: s.Build, App: s.App, Release: s.Release, Revision: s.Revision}
}

// line is one line as written: its kind and exactly one record.
type line struct {
	Kind    string                `json:"kind"`
	Header  *Header               `json:"header,omitempty"`
	Actor   *domain.Agent         `json:"actor,omitempty"`
	Binding *domain.Binding       `json:"binding,omitempty"`
	Entry   *domain.LedgerEntry   `json:"entry,omitempty"`
	Index   *domain.ActorIndexRow `json:"index,omitempty"`
	Outside *domain.OutsideEntry  `json:"outside,omitempty"`
	Module  *domain.ModuleExport  `json:"module,omitempty"`
	State   *domain.StateDoc      `json:"state,omitempty"`
}

// Writer streams an archive: NewWriter writes the header, each call one
// line, Close the gzip trailer. Sections go in order; a line of an earlier
// section after a later one is refused.
type Writer struct {
	gz   *gzip.Writer
	enc  *json.Encoder
	last int
	err  error
}

// NewWriter starts an archive of session s read at head on w.
func NewWriter(w io.Writer, s domain.Session, head int64) (*Writer, error) {
	gz, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	out := &Writer{gz: gz, enc: json.NewEncoder(gz)}
	out.enc.SetEscapeHTML(false)
	return out, out.write(line{Kind: KindHeader, Header: &Header{Format: Format, Version: Version, Definition: DefinitionOf(s), Head: head, Session: s}})
}

func (w *Writer) write(l line) error {
	if w.err != nil {
		return w.err
	}
	if o := order[l.Kind]; o < w.last {
		w.err = fmt.Errorf("archive: a %s line after the %s section", l.Kind, kindAt(w.last))
		return w.err
	} else {
		w.last = o
	}
	if err := w.enc.Encode(l); err != nil {
		w.err = err
	}
	return w.err
}

func kindAt(o int) string {
	for k, v := range order {
		if v == o {
			return k
		}
	}
	return "?"
}

// Actor writes an actor as it ended.
func (w *Writer) Actor(a domain.Agent) error { return w.write(line{Kind: KindActor, Actor: &a}) }

// Binding writes a binding.
func (w *Writer) Binding(b domain.Binding) error {
	return w.write(line{Kind: KindBinding, Binding: &b})
}

// Entry writes a ledger row (in position order).
func (w *Writer) Entry(e domain.LedgerEntry) error { return w.write(line{Kind: KindEntry, Entry: &e}) }

// Index writes a row of an actor's own ledger (by actor, in index order).
func (w *Writer) Index(r domain.ActorIndexRow) error {
	return w.write(line{Kind: KindIndex, Index: &r})
}

// Outside writes a row of the exchange with the outside (in position order).
func (w *Writer) Outside(o domain.OutsideEntry) error {
	return w.write(line{Kind: KindOutside, Outside: &o})
}

// Module writes what one module kept for the session.
func (w *Writer) Module(m domain.ModuleExport) error {
	return w.write(line{Kind: KindModule, Module: &m})
}

// State writes a state document its steps name.
func (w *Writer) State(d domain.StateDoc) error {
	return w.write(line{Kind: KindState, State: &d})
}

// Close ends the archive (the gzip trailer); the underlying writer stays
// open.
func (w *Writer) Close() error {
	if w.err != nil {
		_ = w.gz.Close()
		return w.err
	}
	return w.gz.Close()
}

// Reader streams an archive back: the header at once, then a line at a
// time.
type Reader struct {
	gz     *gzip.Reader
	sc     *bufio.Scanner
	header Header
	last   int
}

// Record is one line after the header: its kind and its record (the one of
// Actor, Binding, Entry, Index, Outside, Module and State its kind names).
type Record struct {
	Kind    string
	Actor   domain.Agent
	Binding domain.Binding
	Entry   domain.LedgerEntry
	Index   domain.ActorIndexRow
	Outside domain.OutsideEntry
	Module  domain.ModuleExport
	State   domain.StateDoc
}

// errFormat is a file that is not an archive this package reads.
var errFormat = errors.New("archive: not an archive this node reads")

// VersionError is domain.ArchiveVersionError: a file of this format at another
// version than this package reads, told from any other refusal by its type
// (errors.As), not by its text. It is also an errFormat, as every refusal of a
// file is.
type VersionError = domain.ArchiveVersionError

// NewReader reads the header of the archive on r: a file that is not gzip,
// whose first line is not a header, or whose format or version this package
// does not read is refused.
func NewReader(r io.Reader) (*Reader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	gz.Multistream(false)
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLine)
	out := &Reader{gz: gz, sc: sc}
	l, err := out.line()
	if errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: empty", errFormat)
	}
	if err != nil {
		return nil, err
	}
	if l.Kind != KindHeader || l.Header == nil {
		return nil, fmt.Errorf("%w: the first line is %q, not the header", errFormat, l.Kind)
	}
	if l.Header.Format != Format {
		return nil, fmt.Errorf("%w: format %q (this node reads %s)", errFormat, l.Header.Format, Format)
	}
	if l.Header.Version != Version {
		return nil, fmt.Errorf("%w: %w", errFormat, &VersionError{Found: l.Header.Version, Reads: Version})
	}
	out.header = *l.Header
	return out, nil
}

func (r *Reader) line() (line, error) {
	if !r.sc.Scan() {
		if err := r.sc.Err(); err != nil {
			return line{}, fmt.Errorf("archive: %w", err)
		}
		return line{}, io.EOF
	}
	var l line
	if err := json.Unmarshal(r.sc.Bytes(), &l); err != nil {
		return line{}, fmt.Errorf("archive: a line that is not JSON: %w", err)
	}
	unNull(reflect.ValueOf(&l).Elem())
	return l, nil
}

// rawType is json.RawMessage's type.
var rawType = reflect.TypeOf(json.RawMessage(nil))

// unNull sets every json.RawMessage in v that decoded from JSON null back to
// nil, as it was written (encoding/json writes a nil one as null and reads
// null as the four bytes): a record reads back as the store read it.
func unNull(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			unNull(v.Elem())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				unNull(v.Field(i))
			}
		}
	case reflect.Slice:
		if v.Type() == rawType {
			if v.CanSet() && string(v.Bytes()) == "null" {
				v.SetBytes(nil)
			}
			return
		}
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < v.Len(); i++ {
			unNull(v.Index(i))
		}
	case reflect.Map:
		if v.Type().Elem() == rawType {
			for _, k := range v.MapKeys() {
				if string(v.MapIndex(k).Bytes()) == "null" {
					v.SetMapIndex(k, reflect.Zero(rawType))
				}
			}
		}
	}
}

// Header is the archive's header.
func (r *Reader) Header() Header { return r.header }

// Next is the next record; io.EOF after the last.
func (r *Reader) Next() (Record, error) {
	l, err := r.line()
	if err != nil {
		return Record{}, err
	}
	o, known := order[l.Kind]
	if !known || l.Kind == KindHeader {
		return Record{}, fmt.Errorf("archive: a %q line", l.Kind)
	}
	if o < r.last {
		return Record{}, fmt.Errorf("archive: a %s line after the %s section", l.Kind, kindAt(r.last))
	}
	r.last = o
	rec := Record{Kind: l.Kind}
	missing := false
	switch l.Kind {
	case KindActor:
		missing = l.Actor == nil
		if !missing {
			rec.Actor = *l.Actor
		}
	case KindBinding:
		missing = l.Binding == nil
		if !missing {
			rec.Binding = *l.Binding
		}
	case KindEntry:
		missing = l.Entry == nil
		if !missing {
			rec.Entry = *l.Entry
		}
	case KindIndex:
		missing = l.Index == nil
		if !missing {
			rec.Index = *l.Index
		}
	case KindOutside:
		missing = l.Outside == nil
		if !missing {
			rec.Outside = *l.Outside
		}
	case KindModule:
		missing = l.Module == nil
		if !missing {
			rec.Module = *l.Module
		}
	case KindState:
		missing = l.State == nil
		if !missing {
			rec.State = *l.State
		}
	}
	if missing {
		return Record{}, fmt.Errorf("archive: a %s line without its record", l.Kind)
	}
	return rec, nil
}

// Write streams a whole to w.
func Write(w io.Writer, a domain.Archive) error {
	aw, err := NewWriter(w, a.Session, a.Head)
	if err != nil {
		return err
	}
	for _, x := range a.Actors {
		_ = aw.Actor(x)
	}
	for _, x := range a.Bindings {
		_ = aw.Binding(x)
	}
	for _, x := range a.Entries {
		_ = aw.Entry(x)
	}
	for _, x := range a.Index {
		_ = aw.Index(x)
	}
	for _, x := range a.Outside {
		_ = aw.Outside(x)
	}
	for _, x := range a.Modules {
		_ = aw.Module(x)
	}
	for _, x := range a.States {
		_ = aw.State(x)
	}
	return aw.Close()
}

// Read reads a whole archive from r.
func Read(r io.Reader) (domain.Archive, error) {
	ar, err := NewReader(r)
	if err != nil {
		return domain.Archive{}, err
	}
	h := ar.Header()
	out := domain.Archive{Version: h.Version, Session: h.Session, Head: h.Head}
	// a session row that leaves its definition out (a transcript written
	// outside) runs the header's
	if out.Session.Build == "" && out.Session.App == "" {
		d := h.Definition
		out.Session.Build, out.Session.App, out.Session.Release, out.Session.Revision = d.Digest, d.App, d.Release, d.Revision
	}
	for {
		rec, err := ar.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return domain.Archive{}, err
		}
		switch rec.Kind {
		case KindActor:
			out.Actors = append(out.Actors, rec.Actor)
		case KindBinding:
			out.Bindings = append(out.Bindings, rec.Binding)
		case KindEntry:
			out.Entries = append(out.Entries, rec.Entry)
		case KindIndex:
			out.Index = append(out.Index, rec.Index)
		case KindOutside:
			out.Outside = append(out.Outside, rec.Outside)
		case KindModule:
			out.Modules = append(out.Modules, rec.Module)
		case KindState:
			out.States = append(out.States, rec.State)
		}
	}
}

// ActorIDs is the ids of the actors a stored archive names, read from any
// version of the format: the file must be gzip whose first line is a header
// of this format (its version is not looked at), and the ids are those of
// its actor lines, which follow the header. An actor row has carried its id
// in every version, so what an older file holds of an actor beyond its id,
// which this package does not read, does not matter here: it is what a purge
// asks of a file Read refuses as outdated, to remove the actors' keys.
func ActorIDs(r io.Reader) ([]string, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	gz.Multistream(false)
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLine)
	var ids []string
	sawHeader := false
	for first := true; sc.Scan(); first = false {
		var l struct {
			Kind   string `json:"kind"`
			Header *struct {
				Format string `json:"format"`
			} `json:"header"`
			Actor *struct {
				ID string `json:"ID"`
			} `json:"actor"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("archive: a line that is not JSON: %w", err)
		}
		if first {
			if l.Kind != KindHeader || l.Header == nil {
				return nil, fmt.Errorf("%w: the first line is %q, not the header", errFormat, l.Kind)
			}
			if l.Header.Format != Format {
				return nil, fmt.Errorf("%w: format %q (this node reads %s)", errFormat, l.Header.Format, Format)
			}
			sawHeader = true
			continue
		}
		if order[l.Kind] > order[KindActor] {
			break // the actors come first, right after the header
		}
		if l.Kind == KindActor && l.Actor != nil && l.Actor.ID != "" {
			ids = append(ids, l.Actor.ID)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("archive: %w", err)
	}
	if !sawHeader {
		return nil, fmt.Errorf("%w: empty", errFormat)
	}
	return ids, nil
}

// Codec is domain.ArchiveCodec over this package.
type Codec struct{}

// Encode implements domain.ArchiveCodec.
func (Codec) Encode(w io.Writer, a domain.Archive) error { return Write(w, a) }

// Decode implements domain.ArchiveCodec.
func (Codec) Decode(r io.Reader) (domain.Archive, error) { return Read(r) }

// ActorIDs implements domain.ArchiveCodec.
func (Codec) ActorIDs(r io.Reader) ([]string, error) { return ActorIDs(r) }

var _ domain.ArchiveCodec = Codec{}
