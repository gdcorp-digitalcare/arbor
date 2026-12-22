package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/loaapp/arbor/domain"
)

// CodeInvalidArchive refuses an import of a file that is not an archive
// this node reads (not gzip, no header, a format or version it does not
// read, a line that is not a record), or one that holds no position or no
// definition to run.
const CodeInvalidArchive = domain.CodeInvalidArchive

// ImportSession creates a session from an archive file (docs/model.md
// §2.13 "Import"): the inverse of archive. The file's rows up to its head
// become a session of the app the caller names, with fresh ids (every
// actor's, every binding's, the session's), as a fork at the head would
// copy them (domain.PlanImport), with no origin on this node: its
// ForkedFrom is nil and params.import records where it came from
// (domain.ImportParams: the origin's build digest, the head, the time of
// the archive's entry there). A case's prefix (an archive written up to
// its point) becomes a forkable session on any node, a CI node with no
// production session among them; a transcript from outside, written in
// the archive's shape, becomes one too.
//
// It runs the archived pin (the session row's definition as the file
// holds it), which needs the build's code on this node (CodeSource by
// digest: not_found.build, the digest in the detail, otherwise). With a
// revision or a label named it runs that revision of the app, pinned as a
// fork onto one is (Pins), admitted when every actor it imports still has
// its definition there (forkCompatible: conflict.fork_incompatible with the
// same details). What it carries is a fork's: an overlay (after the
// compatibility check), an until (a stop at the archive's steps plus N),
// intercepts (checked against the definition it runs; recorded, a fork's,
// is refused: there is no origin to answer from), a seed and a scenario,
// and labels over the archive's. A live import is a development node's
// (Dev); a replay is admitted anywhere. Only operators import (the route
// table's declaration); the importing subject replaces every subject
// grant. The resource modules are told once it stands (Lifecycle.Imported):
// each owed call carries what that module exported into the archive.
type ImportSession struct {
	Coord domain.Sessions
	Codec domain.ArchiveCodec
	// Code resolves the archived pin's build by digest; nil: an import of
	// the archived pin is unavailable (name a revision).
	Code  domain.CodeSource
	Pins  ForkPinner
	Clock domain.Clock
	IDs   domain.IDGen
	// Placer places the imported session (docs/2026-11-07-design-placement.md §6: an
	// import is re-placed on the importing node, by its app); nil:
	// domain.PlaceByApp.
	Placer    domain.Placer
	Dev       bool
	Lifecycle SessionLifecycle
	// Artifacts is the blob store the archive's state documents are put
	// into (the new session's home, before its rows are written: a step's
	// state is read by its hash, StateDocs); nil restores none.
	Artifacts domain.ArtifactStore
	// ModelAPIs lists the model APIs the node has a provider for: what an
	// overlaid model may name (nil, or empty: domain.BuiltinModelAPIs).
	ModelAPIs func() []string
	// Faults arms the import's kernel rows (kernel:<fault>) with the
	// node's chaos decorator before it is written; nil (a node not --dev)
	// refuses a kernel row unavailable.intercept.
	Faults domain.KernelFaults
}

// ImportSessionCmd is one import: the app it is a session of, the archive
// file, and what a fork would carry.
type ImportSessionCmd struct {
	App string
	// File is the archive file (archive.Read's gzip JSON Lines).
	File io.Reader
	// Kind is live or replay ("" live); a live import is --dev only.
	Kind domain.SessionKind
	// Revision or Label (at most one) names the revision of App the import
	// runs; neither: the archived pin.
	Revision int
	Label    string
	// Overlay is put over the document of the revision the import runs
	// (the named one, or the archived pin's own, which must run the
	// archive's build: its pointers keep the archive's pins), and the
	// import pins what that resolves to (CreateSession.PinFork).
	Overlay domain.Overlay
	// Resolutions is prompt pointers resolved before the import (an evals
	// run's): pinned as given, never read again.
	Resolutions domain.PromptResolutions
	Until       domain.Until
	Intercepts  []domain.Intercept
	Seed        *int64
	Scenario    string
	// Labels are put over the archive's labels; each must be declared by
	// the definition the import runs, but on a replay the harness's marks
	// (domain.HarnessLabel).
	Labels map[string]string
}

// ImportSessionResult is the imported session and how it renamed the
// archive's actors (archived id → new id).
type ImportSessionResult struct {
	Session domain.Session
	Agents  map[string]string
}

// importDevOnly is why a live import is refused outside development mode.
const importDevOnly = "importing a live session is a development feature (--dev); import a replay anywhere"

// Do runs the use case.
func (u ImportSession) Do(ctx context.Context, cmd ImportSessionCmd) (ImportSessionResult, error) {
	kind, err := domain.ParseSessionKind(string(cmd.Kind))
	if err != nil {
		return ImportSessionResult{}, err
	}
	kind = kind.OrLive()
	if kind == domain.SessionKindAny {
		return ImportSessionResult{}, domain.Invalid("invalid import", domain.FieldDetail("kind", "enum", "live or replay"))
	}
	if !u.Dev && kind != domain.SessionReplay {
		return ImportSessionResult{}, domain.New(domain.CodeForbidden, importDevOnly)
	}
	var details []domain.Detail
	if cmd.App == "" {
		details = append(details, domain.FieldDetail("app", "required", "the app the session is imported into"))
	}
	if cmd.Revision < 0 {
		details = append(details, domain.FieldDetail("revision", "range", "a revision is a positive integer"))
	}
	if cmd.Revision > 0 && cmd.Label != "" {
		details = append(details, domain.FieldDetail("label", "exclusive", "name a revision or a label, not both"))
	}
	if d := labelDetail(cmd.Label); d != nil {
		details = append(details, *d)
	}
	details = append(details, cmd.Until.Details()...)
	if cmd.File == nil {
		details = append(details, domain.FieldDetail("file", "required", "the archive file"))
	}
	if len(details) > 0 {
		return ImportSessionResult{}, domain.Invalid("invalid import", details...)
	}
	if u.Codec == nil {
		return ImportSessionResult{}, domain.New("unavailable.import", "this node reads no archives")
	}
	arc, err := u.Codec.Decode(cmd.File)
	if err != nil {
		return ImportSessionResult{}, InvalidArchive(err)
	}
	if arc.Head <= 0 {
		return ImportSessionResult{}, domain.New(CodeInvalidArchive, "the archive holds no ledger position to import at").
			WithDetails(domain.FieldDetail("file", "head", "the archive's head is a ledger position (> 0)"))
	}
	if len(arc.Session.Manifest) == 0 || arc.Session.Build == "" {
		return ImportSessionResult{}, domain.New(CodeInvalidArchive, "the archive names no definition (a build digest and a manifest) to run").
			WithDetails(domain.FieldDetail("file", "definition", "the header's definition or the session row's"))
	}

	id := domain.IdentityFrom(ctx)
	// re-placed here, by the app it is imported into, as a new session of
	// it is placed; an import has no partition (domain.PlanImport)
	newID, err := domain.PlacedID(u.Placer.Place(cmd.App, ""), u.IDs.NewID())
	if err != nil {
		return ImportSessionResult{}, err
	}
	ic := domain.ImportCmd{Archive: arc, NewID: newID, AgentIDs: map[string]string{}, BindingIDs: map[string]string{},
		App: cmd.App, Kind: kind, By: id.Subject}
	if ic.By == "" {
		ic.By = string(id.Audience)
	}
	for _, a := range arc.Actors {
		ic.AgentIDs[a.ID] = domain.PlacedIDs(u.IDs, newID).NewID()
	}
	for _, b := range arc.Bindings {
		ic.BindingIDs[b.ID] = domain.PlacedIDs(u.IDs, newID).NewID()
	}
	// which actors the import writes: the roots and every child spawned at
	// or before the head (domain.ForkCopies), as a fork reads them
	spawns := map[string]int64{}
	var carried int64 // the steps the import carries (its meter's)
	at := arc.Session.CreatedAt
	for _, e := range arc.Entries {
		if e.Pos > arc.Head {
			continue
		}
		at = e.At
		if e.Entry == domain.EntryEvent {
			if child := domain.CreatedAgent(string(e.Kind), e.Payload); child != "" {
				spawns[child] = e.Pos
			}
		}
		if e.Entry == domain.EntryStep && e.Step != nil {
			carried++ // each step counts one, whatever its meter says (a transcript from outside has none)
		}
	}
	copied := domain.ForkCopies(arc.Actors, spawns, arc.Head)

	mark := domain.ImportParams{Digest: arc.Session.Build, Head: arc.Head, At: at.UTC(), Label: cmd.Label, Replay: kind == domain.SessionReplay,
		OriginSession: domain.ImportOriginOf(arc.Session).Session}
	origin := arc.Session
	origin.App, origin.Partition, origin.PartitionMode = cmd.App, "", ""
	base, manifest := arc.Session.Params, arc.Session.Manifest
	if cmd.Revision > 0 || cmd.Label != "" {
		if u.Pins == nil {
			return ImportSessionResult{}, domain.New("unavailable.import_revision", "this node does not import onto a revision")
		}
		pin, err := pinFork(ctx, u.Pins, origin, ForkPinCmd{Revision: cmd.Revision, Label: cmd.Label, ForkID: ic.NewID,
			Overlay: cmd.Overlay, Resolutions: cmd.Resolutions})
		if err != nil {
			return ImportSessionResult{}, err
		}
		if err := forkCompatible(origin, pin.Definition, arc.Actors, copied); err != nil {
			return ImportSessionResult{}, err
		}
		def := pin.Definition
		ic.Definition, base, mark.Revision, manifest = &def, def.Params, pin.Revision, def.Manifest
	} else {
		if arc.Session.App != cmd.App {
			return ImportSessionResult{}, domain.Invalid(fmt.Sprintf("the archive is a session of app %q: its pin runs there, or name a revision of %q", arc.Session.App, cmd.App),
				domain.FieldDetail("app", "archive_app", arc.Session.App))
		}
		if u.Code == nil {
			return ImportSessionResult{}, domain.New("unavailable.import", "this node resolves no builds: name a revision")
		}
		if _, err := u.Code.Code(ctx, cmd.App, arc.Session.Build); err != nil {
			if domain.HasCode(err, "not_found") {
				return ImportSessionResult{}, domain.NotFound("build", arc.Session.Build).
					WithDetails(domain.Detail{Field: "digest", Code: "not_found", Message: "the archived pin's build is not on this node: publish it, or name a revision", Value: arc.Session.Build})
			}
			return ImportSessionResult{}, err
		}
	}
	m, err := domain.ParseManifest(manifest)
	if err != nil {
		return ImportSessionResult{}, err
	}
	if err := domain.CheckIntercepts(cmd.Intercepts, m, false, u.Faults != nil); err != nil {
		return ImportSessionResult{}, err
	}
	if d := checkDeclared("labels", "unknown_label", m.Labels, undeclaredHarness(m.Labels, cmd.Labels, kind == domain.SessionReplay)); len(d) > 0 {
		return ImportSessionResult{}, domain.Invalid("invalid labels", d...)
	}
	ic.Labels = cmd.Labels
	if !cmd.Overlay.Empty() && ic.Definition == nil {
		// the archived pin's own revision is the document the overlay goes
		// over (pinFork: its pointers keep the archive's pins); it must run
		// the archived build
		if u.Pins == nil {
			return ImportSessionResult{}, domain.New("unavailable.import_revision", "this node does not import onto a revision")
		}
		pin, err := pinFork(ctx, u.Pins, origin, ForkPinCmd{ForkID: ic.NewID, Overlay: cmd.Overlay, Resolutions: cmd.Resolutions})
		if err != nil {
			return ImportSessionResult{}, err
		}
		if pin.Definition.Build != arc.Session.Build {
			return ImportSessionResult{}, domain.Invalid(fmt.Sprintf("an overlay goes over a revision's document, and revision r%d of %q here runs another build than the archive's: name a revision", origin.Revision, cmd.App),
				domain.FieldDetail("revision", "required", "the archived pin's revision is not this node's"))
		}
		def := pin.Definition
		ic.Definition, base = &def, def.Params
	}
	if !cmd.Overlay.Empty() {
		mark.Overlay = cmd.Overlay
	}
	if cmd.Until.Set() {
		ic.Caps = []domain.Cap{cmd.Until.Cap(carried)}
		until := cmd.Until
		mark.Until = &until
	}
	// the archive's own marks are its node's: an imported fork is no fork
	// here, and an import of an import records this import
	if base, err = withoutParams(base, forkParamsKey, domain.ParamImport); err != nil {
		return ImportSessionResult{}, err
	}
	if ic.Params, err = withParam(base, domain.ParamImport, mark); err != nil {
		return ImportSessionResult{}, err
	}
	if ic.Params, err = interceptParams(ic.Params, cmd.Intercepts, cmd.Seed, cmd.Scenario); err != nil {
		return ImportSessionResult{}, err
	}
	// the state documents its steps name, re-keyed to the new ids as the
	// actors' own states are: the notes name them
	renames := map[string]string{}
	for old, n := range ic.AgentIDs {
		if copied[old] {
			renames[old] = n
		}
	}
	if ic.StateHashes, err = u.restoreStates(ctx, arc, ic.NewID, renames); err != nil {
		return ImportSessionResult{}, err
	}
	disarm := armKernel(u.Faults, ic.NewID, cmd.Intercepts)
	ses, err := u.Coord.ImportSession(ctx, ic, u.Clock.Now())
	if err != nil {
		disarm()
		if u.Artifacts != nil {
			// the documents put for a session that was not written: its
			// home goes with them (best effort; a home no session names is
			// read by nothing)
			_, _ = u.Artifacts.DeleteSession(ctx, ic.NewID)
		}
		return ImportSessionResult{}, err
	}
	res := ImportSessionResult{Session: ses, Agents: map[string]string{}}
	for old, n := range ic.AgentIDs {
		if copied[old] {
			res.Agents[old] = n
		}
	}
	if u.Lifecycle != nil {
		u.Lifecycle.Imported(ctx, ses)
	}
	return res, nil
}

// restoreStates puts the archive's state documents that its rows up to
// the head name into the new session's home: each must be the document of
// the hash it is filed under (CodeInvalidArchive otherwise). A document
// the renaming changes (ids, the rename of the actors it names) is put
// re-keyed, under its own hash, and the result maps the archive's hash to
// it (ImportCmd.StateHashes); the origin's is never put.
func (u ImportSession) restoreStates(ctx context.Context, arc domain.Archive, sessionID string, ids map[string]string) (map[string]string, error) {
	if u.Artifacts == nil || len(arc.States) == 0 {
		return nil, nil
	}
	var kept []domain.LedgerEntry
	for _, e := range arc.Entries {
		if e.Pos <= arc.Head {
			kept = append(kept, e)
		}
	}
	named := map[string]bool{}
	for _, h := range domain.StateHashesOf(kept) {
		named[h] = true
	}
	var hashes map[string]string
	for _, d := range arc.States {
		if !named[d.SHA256] {
			continue
		}
		if domain.StateHash(d.Document) != d.SHA256 {
			return nil, domain.New(CodeInvalidArchive, "a state document of the archive is not the document of its hash").
				WithDetails(domain.FieldDetail("file", "state", d.SHA256))
		}
		doc := d.Document
		if re := domain.RekeyJSON(doc, ids); domain.StateHash(re) != d.SHA256 {
			if hashes == nil {
				hashes = map[string]string{}
			}
			hashes[d.SHA256] = domain.StateHash(re)
			doc = re
		}
		if _, err := u.Artifacts.Put(ctx, sessionID, domain.StateMIME, domain.StateDocument(doc), domain.StateDocCreatedBy, u.Clock.Now()); err != nil {
			return nil, err
		}
	}
	return hashes, nil
}

// withoutParams is params with keys removed; params that are not an object
// start from {}.
func withoutParams(params json.RawMessage, keys ...string) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(params) > 0 && json.Unmarshal(params, &obj) != nil || obj == nil {
		obj = map[string]json.RawMessage{}
	}
	for _, k := range keys {
		delete(obj, k)
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// InvalidArchive is the refusal of a file archive.Read does not read:
// req.invalid.archive, its detail the archive package's account, its Reason
// naming both versions when the file is another version of the format.
func InvalidArchive(err error) *domain.Error {
	reason := "the file is not an archive this node reads"
	var ve *domain.ArchiveVersionError
	if errors.As(err, &ve) {
		reason = fmt.Sprintf("the archive is version %d; this node reads version %d", ve.Found, ve.Reads)
	}
	return domain.New(CodeInvalidArchive, reason).WithDetails(domain.FieldDetail("file", "format.archive", err.Error())).WithCause(err)
}
