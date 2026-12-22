package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// CodeAppSettingsConflict says the app's settings no longer satisfy the
// bundle a session would pin in a way that is not catalog.CheckCrashRisk's
// job: a release renamed a root an agent tuning names, or the
// settings' model config no longer resolves to a usable policy. A missing
// required var or an ungranted import is domain.CodeInvalidSettings
// instead (CheckCrashRisk), since those are the operator's settings being
// incomplete, not a state conflict between two things that used to agree.
const CodeAppSettingsConflict = "conflict.app_settings"

// CreateSession instantiates an app's forest at the revision its ingress
// gives (docs/2026-10-23-design-ingress.md §3.3; docs/model.md §7.1, §6 "Builds,
// releases, revisions"), or at an explicit revision. It resolves the
// ingress to a revision (resolveIngress), takes the revision's release and
// its settings snapshot (never the live settings row), enforces the open
// rule (the role map puts the caller in a role an exposed root admits,
// docs/2026-11-06-design-exposure.md D1), validates inputs and labels, computes grants
// (minting a session token for anonymous callers), builds the root rows
// with wiretap sources resolved to agent ids and the exposed roots stamped
// with the http module (IsExposed), and asks the store to create
// everything atomically.
//
// The session is created from its pinned definition (domain.Definition,
// docs/2026-10-04-design-catalog.md §2), which this use case produces from the
// catalog: the revision's release and the build it tags (the code by
// digest, the manifest as the tree), and the revision's settings snapshot,
// which decide the role map, exposure, grants, var values, lifetimes and
// caps; session.Params is the domain.SessionParams snapshot. A revision
// without settings runs on catalog.DefaultSettings: employees in every role,
// the bundle's exposed roots as declared. The v1 manifest's audiences and grants are not read. The catalog
// is read first and the kernel written once, after: no catalog write and no
// kernel write share a transaction, and a retry reads the catalog again.
//
// Every creator holds session.read and session.terminate on the whole
// session, and post and tail on the root it talks to; each exposed root's
// gate (its participants) grants its roles post and tail on it. There is
// no settings knob for the creator's defaults yet.
//
// The model config each agent will use is resolved here and pinned by agent
// name (SessionParams.Models) so a conversation never switches models:
// BaseModel, then settings.model, then settings.models[role] when the agent
// names a model role (the first role down its declared default chain that
// settings map), then the bundle's agent defaults, then
// settings.agents.<name>.model, each layer overriding the previous
// (domain.ModelConfig.Merge). Roots and every template reachable through
// subagents modules are pinned, so spawned children are covered too.
type CreateSession struct {
	Coord interface {
		domain.Sessions
		domain.Actors
	}
	// Catalog is where the pinned definition comes from: the labels and
	// the ingresses, the revision, its release and build, the store's
	// prompts.
	Catalog interface {
		catalog.Labels
		catalog.Ingresses
		catalog.Revisions
		catalog.Releases
		catalog.Builds
		catalog.Prompts
		// the fleet's providers, which settings' model configs may name
		// (docs/2026-10-08-design-providers.md §2): read only when they name one
		catalog.Providers
	}
	Clock domain.Clock
	IDs   domain.IDGen
	// Placer places a new session (docs/2026-11-07-design-placement.md): its answer
	// for the app and the partition is the id's prefix (domain.PlacedID).
	// nil: domain.PlaceByApp. A successor takes its predecessor's placement.
	Placer domain.Placer
	Tokens domain.TokenIssuer
	// Ramp draws the caller's cohort in [0, 100) for an ingress whose
	// target splits (catalog.Ingress.Pick). Nil means every caller draws
	// 0: the first eligible share.
	Ramp func() int
	// BaseModel is the node's model config (flags): the lowest layer.
	BaseModel domain.ModelConfig
	// Tools resolves an agent's tool selectors against the node's
	// registry: a session whose guardrails pin signatures pins the schema
	// hash of every tool its agents resolve (SessionParams.Tools). Nil
	// pins none.
	Tools ToolResolver
	// ModelAPIs lists the model APIs the node has a provider for (its
	// registry, arbor.WithProviders): what a resolved model config may
	// name. Nil, or an empty list: domain.BuiltinModelAPIs.
	ModelAPIs func() []string
	// Modules is the node's resource modules: the session pins the
	// declarations they accept and what each role may do
	// (SessionParams.Uses, .May). Nil: the node has none, and a bundle
	// declaring one cannot open a session here.
	Modules domain.ModuleCatalog
	// Opening is told of the session before it is written (the resource
	// modules' SessionOpening); nil tells no one.
	Opening SessionOpening
	// Following asks the modules no bundle declares whether they follow
	// the session (module.SessionFollower), before Opening: what they
	// answer the session pins; nil asks no one.
	Following SessionFollowing
	// Capabilities lists the node's host modules and resource modules by
	// name: a release that imports or uses one the node lacks is refused
	// (unavailable.capability). Nil: unknown, none absent.
	Capabilities func() []string
	// Dev is the node's development mode (--dev): only there does a live
	// session take an overlay or an until (a replay takes them anywhere).
	Dev bool
	// Faults arms a session's kernel rows (kernel:<fault>) with the node's
	// chaos decorator before it is written; nil (a node not --dev) refuses
	// a kernel row unavailable.intercept.
	Faults domain.KernelFaults
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone): what the session level and an
	// overlay's keys are checked against.
	Settings *domain.SettingsWalk
}

// modelAPIs is the list from f, or nil (the built-ins) when there is none.
func modelAPIs(f func() []string) []string {
	if f == nil {
		return nil
	}
	return f()
}

// ToolResolver resolves tool selectors for an agent (the node's tool
// registry satisfies it).
type ToolResolver interface {
	Tools(ctx context.Context, agent domain.Agent, selectors []string) ([]domain.LoopTool, error)
}

// creatorDefaults are the session-wide actions every creator gets when the
// app has settings; creatorEntry is what the creator may do with the
// session's root, the root it was opened at (cmd.Root, else the first
// exposed): talk to it. Admitting a creator and not letting them post to
// the root they came to speak with would be no session at all.
var (
	creatorDefaults = []domain.Action{domain.ActionRead, domain.ActionTerminate}
	creatorEntry    = []domain.Action{domain.ActionPost, domain.ActionTail}
)

// sessionRoot is the root a session talks to: the one the open named
// (root), else the first the session declaration exposes, instanced or
// not.
func sessionRoot(m domain.Manifest, root string) string {
	if root != "" {
		return root
	}
	if exposed := m.ExposedRoots(); len(exposed) > 0 {
		return exposed[0]
	}
	return ""
}

// entryRootOf is the definition name of s's entry root (Session.EntryAgent),
// "" when it has none or its row is gone (an archived session's).
func (u CreateSession) entryRootOf(ctx context.Context, s domain.Session) (string, error) {
	if s.EntryAgent == "" {
		return "", nil
	}
	a, err := u.Coord.GetAgent(ctx, s.EntryAgent)
	if domain.HasCode(err, "not_found") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return a.Template(), nil
}

// rootRefusal is the refusal of an open naming root in the revision of m:
// nil when it may (a root of m, and an exposed one unless the caller is
// Arbor's own machinery or an operator on a development node: inside, D3);
// an internal root is refused as the caller's identity is refused where
// anonymous callers are supported or not (domain.Identity.Refusal).
func rootRefusal(m domain.Manifest, rev int, root string, inside bool, id domain.Identity, anonymousSupported bool) error {
	if root == "" {
		return nil
	}
	name := catalog.RevisionName(rev)
	if !slices.Contains(m.Roots, root) {
		return domain.NotFound("root", m.App+"/"+root).
			WithDetails(domain.Detail{Field: "root", Code: "not_defined", Message: fmt.Sprintf("%s has no root %q", name, root), Value: root})
	}
	if !inside && !m.IsExposedRoot(root) {
		return domain.As(id.Refusal(anonymousSupported, fmt.Sprintf("root %q of app %q is internal: only Arbor's own machinery reaches it (session.exposed lists the roots the outside may)", root, m.App))).
			WithDetails(domain.Detail{Field: "root", Code: "internal", Message: "the root is not exposed", Value: root})
	}
	return nil
}

// Do runs the use case.
func (u CreateSession) Do(ctx context.Context, cmd CreateSessionCmd) (CreateSessionResult, error) {
	o, err := u.prepare(ctx, cmd)
	if err != nil {
		return CreateSessionResult{}, err
	}
	return u.open(ctx, o)
}

// addressed is the inputs of an open at a partition address (cmd.Partition):
// from the input, the partition input set to the address (an input naming
// another partition is req.invalid.params); from the identity, the inputs
// as sent (ResolvePartition derives the value, and prepare compares it).
// A malformed address is req.invalid.params on partition; an app with no
// partition has no partition address (req.invalid.partition).
func addressed(m domain.Manifest, src domain.PartitionSource, cmd CreateSessionCmd) (json.RawMessage, error) {
	input := m.PartitionInput()
	if input == "" {
		return nil, domain.New(domain.CodeInvalidPartition, fmt.Sprintf("app %q declares no partition, so it has no partition address", cmd.App))
	}
	if !domain.ValidPartition(cmd.Partition) {
		return nil, domain.Invalid(fmt.Sprintf("partition %q is malformed", cmd.Partition), domain.FieldDetail("partition", "format.partition", "a partition matches "+domain.PartitionPattern))
	}
	if src.FromIdentity() {
		return cmd.Params, nil
	}
	fields := map[string]json.RawMessage{}
	if len(cmd.Params) > 0 && string(cmd.Params) != "null" {
		if err := json.Unmarshal(cmd.Params, &fields); err != nil {
			return nil, domain.Invalid("inputs must be a JSON object", domain.FieldDetail("params", "format.json", "inputs must be a JSON object"))
		}
	}
	key, _ := json.Marshal(cmd.Partition)
	if given, ok := fields[input]; ok && string(given) != "null" {
		var v string
		if json.Unmarshal(given, &v) != nil || v != cmd.Partition {
			return nil, domain.Invalid(fmt.Sprintf("input %q names another partition than the address, %q", input, cmd.Partition),
				domain.FieldDetail("params."+input, "partition_address", "the partition input is the address; leave it out"))
		}
	}
	fields[input] = key
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode inputs", err)
	}
	return out, nil
}

// partitionRefusal is the refusal the store would give an open of s in
// its partition (domain.PartitionRefusal), read before anything is built:
// the running sessions of the partition and, under once, the ended ones.
// The store decides again in the transaction that creates s.
func partitionRefusal(ctx context.Context, coord domain.Sessions, s domain.Session) error {
	if s.Partition == "" || !s.PartitionMode.Exclusive() {
		return nil
	}
	filters := []domain.SessionFilter{{App: s.App, Partition: s.Partition, Status: domain.SessionRunning}}
	if s.PartitionMode == domain.PartitionOnce {
		filters = append(filters, domain.SessionFilter{App: s.App, Partition: s.Partition, Limit: 1},
			domain.SessionFilter{App: s.App, Partition: s.Partition, Status: domain.SessionArchived, Limit: 1})
	}
	var in []domain.Session
	for _, f := range filters {
		found, err := coord.FindSessions(ctx, f)
		if err != nil {
			return err
		}
		in = append(in, found...)
	}
	return domain.PartitionRefusal(s, in, nil)
}

// opening is what prepare decided of a session before anything is built:
// the caller, the pinned revision and its settings, the root it talks to,
// and the partition with its mode. open builds and writes the session
// from it; a post to a partition (PostToPartition) looks for the
// partition's running session in between.
type opening struct {
	cmd      CreateSessionCmd
	identity domain.Identity
	pin      pinned
	settings domain.AppSettings
	budget   int64
	// root is the root the session talks to (sessionRoot): its entry.
	root string
	// role is the role the creator takes: the first of the roles an
	// exposed root admits that the role map admits them to
	// (domain.AppSettings.OpenRole).
	role      string
	partition string
	mode      domain.PartitionMode
}

// prepare decides whether the caller may open a session of the app and in
// which revision and partition: everything up to building the rows, with
// no write. A partition address (cmd.Partition) must be the partition the
// caller opens in.
func (u CreateSession) prepare(ctx context.Context, cmd CreateSessionCmd) (opening, error) {
	// The caller at the app's door: an app's caller is its identity at the
	// app, nothing a store resolves (domain.AppCaller), so the use case
	// judges the one in ctx; a session's use cases take theirs resolved.
	identity := domain.IdentityFrom(ctx)
	caller := domain.AppCaller(identity, cmd.App)
	if !cmd.scheduled && !cmd.nodeID {
		if err := refuseExternalID(identity, cmd.ExternalID); err != nil {
			return opening{}, err
		}
		if cmd.ExternalID == "" && cmd.Key != "" {
			if identity.IsAnonymous() && len(cmd.Key) < AnonymousKeyFloor {
				return opening{}, domain.Invalid("an anonymous open takes a key of at least 32 characters",
					domain.FieldDetail(domain.IdempotencyKeyHeader, "too_short", "the key answers with the session's token: mint it randomly (a UUID), at least 32 characters"))
			}
			cmd.ExternalID = KeyedExternalID(identity, cmd.App, cmd.Ingress, strconv.Itoa(cmd.Revision), cmd.Partition, cmd.Root, cmd.Key)
		}
	}
	if _, err := domain.ParseSessionKind(string(cmd.Kind)); err != nil {
		return opening{}, err
	}
	if d := cmd.Until.Details(); len(d) > 0 {
		return opening{}, domain.Invalid("invalid until", d...)
	}
	// the session level: only keys tagged session (SettingsWalk.KeyPolicy)
	if err := u.Settings.CheckSession(cmd.Settings); err != nil {
		return opening{}, err
	}
	replayish := !cmd.Overlay.Empty() || cmd.Until.Set() || len(cmd.Intercepts) > 0 || cmd.Seed != nil || cmd.Scenario != ""
	if replayish && cmd.Kind.OrLive() != domain.SessionReplay && !u.Dev {
		return opening{}, domain.New(domain.CodeForbidden, "an overlay, an until or intercepts on a session are a development and evaluation feature (--dev), or a replay's")
	}

	// The session runs what was published (model.md §6 "Builds, releases,
	// revisions"): the revision's release and the settings snapshot it
	// took, never the live settings row; the ingress chose it among the
	// revisions with the root named, or the operator named it.
	pin, err := u.resolveIngress(ctx, caller, cmd)
	if err != nil {
		return opening{}, err
	}
	revision, manifest := pin.revision, pin.manifest
	if cmd.BudgetMicros < 0 {
		return opening{}, domain.Invalid("budget_micros must be 0 or more", domain.FieldDetail("budget_micros", "range", "a budget is a whole number of micro-dollars, 0 or more"))
	}
	// A freshly published app runs on DefaultSettings: usable by the
	// operators who published it until someone puts settings that expose
	// it to anyone else.
	settings := settingsOf(cmd.App, revision, manifest)
	budget := cmd.BudgetMicros
	if budget == 0 && settings.Budget != nil {
		budget = settings.Budget.SessionMicros
	}

	// The root the session talks to: the one named (resolveIngress chose
	// a revision that has it, and refused an internal one to anyone but
	// Arbor's own machinery), else the first exposed.
	root := sessionRoot(manifest, cmd.Root)

	// Who may open a session is decided before anything about the app's
	// configuration is: a caller the role map puts in no role an exposed
	// root admits learns nothing of its settings or its bundle
	// (docs/2026-11-06-design-exposure.md D1, the open rule). A schedule's firing is
	// the app's own and is not judged, nor is a replay on an explicit
	// revision (the quality host's, a privileged caller's: resolveIngress
	// refused anyone else): the role map says who of the deployment may
	// open the app, and an evaluation is none of them, so a fresh case runs
	// on an app that admits only its users (walkthrough 2026-10-25 §1
	// item 1). Either takes the role the map gives, else the principal role.
	replay := cmd.Kind.OrLive() == domain.SessionReplay && cmd.Revision > 0 && caller.Privileged()
	role := settings.CreatorRole(manifest, root, identity)
	if !cmd.scheduled && !replay {
		if role, err = settings.OpenRole(manifest, root, identity); err != nil {
			return opening{}, err
		}
	}

	// A capability the release uses that this node lacks
	// (unavailable.capability) or the environment refuses
	// (auth.forbidden.capability) refuses the session before anything else
	// about its configuration: the import is the grant, so a session that
	// opens pins every module its bundle imports.
	if err := catalog.CheckCapabilities(u.Settings, manifest, settings, capabilitiesOf(u.Capabilities)); err != nil {
		return opening{}, err
	}

	// What would crash every turn (an unresolved var an agent reads, an
	// endpoint without its URL) is refused now, before any row is written,
	// rather than at the first turn (catalog.CheckCrashRisk): the same gap
	// PutAppSettings only warned about, since the operator may have been
	// mid-edit, or putting settings before the release that added it.
	if err := catalog.CheckCrashRisk(manifest, settings); err != nil {
		return opening{}, err
	}

	if err := refuseForkKey(cmd.Params); err != nil {
		return opening{}, err
	}
	// The partition (model.md §2 "The hierarchy"): the session
	// declaration names the input and where its value comes from. Only an
	// operator or a service chooses one from the input; from the identity,
	// the derived value replaces whatever the caller sent.
	partitionSrc := manifest.PartitionFrom()
	if cmd.Partition != "" && !cmd.scheduled {
		if cmd.Params, err = addressed(manifest, partitionSrc, cmd); err != nil {
			return opening{}, err
		}
	}
	var partition string
	var params json.RawMessage
	switch {
	case cmd.successorOf != nil:
		// a successor is in its predecessor's partition (model.md §2.1)
		partition, params, err = successorPartition(manifest, *cmd.successorOf, cmd.Params)
	case cmd.scheduled:
		// a schedule's partition is the schedule's (docs/2026-10-04-design-resource.md §6)
		partition, params, err = scheduledPartition(manifest, cmd.App, cmd.Partition, cmd.Params)
	default:
		partition, params, err = domain.ResolvePartition(manifest, partitionSrc, caller, cmd.Params)
	}
	if err != nil {
		return opening{}, err
	}
	if cmd.Partition != "" && partition != cmd.Partition {
		return opening{}, identity.Refusal(settings.AdmitsAnonymous(manifest), fmt.Sprintf("the partition comes from the caller's identity (%s), and %q is not the caller's", partitionSrc.OrDefault(), cmd.Partition))
	}
	cmd.Params = params
	return opening{cmd: cmd, identity: identity, pin: pin, settings: settings, budget: budget,
		root: root, role: role, partition: partition, mode: manifest.PartitionModeOf()}, nil
}

// open builds the session prepare decided on and writes it: the store
// applies the partition's mode (domain.PartitionRefusal) in the same
// transaction, after a read here refuses what it can before anything is
// built.
func (u CreateSession) open(ctx context.Context, o opening) (CreateSessionResult, error) {
	cmd, identity, pin, settings, budget := o.cmd, o.identity, o.pin, o.settings, o.budget
	revision, build, manifest, version := pin.revision, pin.build, pin.manifest, pin.release.Version
	partition := o.partition
	// One resolution path (docs/2026-10-23-design-overlay.md §3.7): the revision's
	// document with the replay's overlay over it is the one document every
	// pin below is resolved from.
	plan, effective, err := u.plan(ctx, manifest, settings, cmd.Overlay, cmd.Settings, o.root, cmd.Params, nil)
	if err != nil {
		return CreateSessionResult{}, err
	}
	if err := validateLabels(manifest.Labels, cmd.Labels, cmd.Kind == domain.SessionReplay); err != nil {
		return CreateSessionResult{}, err
	}
	if err := cmd.Steps.Validate(); err != nil {
		return CreateSessionResult{}, err
	}
	if _, ok := cmd.Labels[domain.LabelIngress]; ok {
		return CreateSessionResult{}, domain.Invalid("invalid labels", domain.FieldDetail("labels."+domain.LabelIngress, "reserved",
			"the ingress a session came through is stamped by Arbor, never given"))
	}
	if cmd.ExternalID != "" {
		// The key may already name a session: answer with it and build
		// nothing. The store's uniqueness check below catches the race.
		if res, ok, err := u.existing(ctx, identity, cmd); err != nil {
			return CreateSessionResult{}, err
		} else if ok {
			return u.withDrift(ctx, cmd, res, build)
		}
	}
	// The partition's mode (model.md §2.1) refuses what it can before
	// anything is built; the store decides again as it writes.
	var predecessor string
	if cmd.successorOf != nil {
		predecessor = cmd.successorOf.ID
	}
	if err := partitionRefusal(ctx, u.Coord, domain.Session{Definition: domain.Definition{App: cmd.App, Partition: partition, PartitionMode: o.mode}, Predecessor: predecessor, Kind: cmd.Kind}); err != nil {
		return CreateSessionResult{}, err
	}

	now := u.Clock.Now()
	// placed before the id is minted (docs/2026-11-07-design-placement.md §2): the
	// placer's answer for the app and the partition, or, for a successor,
	// its predecessor's (domain.PlacedWith)
	placement := domain.PlacementOf(predecessor)
	if predecessor == "" {
		placement = u.Placer.Place(cmd.App, partition)
	}
	sessionID, err := domain.PlacedID(placement, u.IDs.NewID())
	if err != nil {
		return CreateSessionResult{}, err
	}
	if plan.params, err = u.pinSignatures(ctx, manifest, cmd.App, version, sessionID, plan.params, nil); err != nil {
		return CreateSessionResult{}, err
	}
	if plan.params, err = u.pinPrompts(ctx, manifest, cmd.App, effective.Prompts, cmd.Resolutions, plan.params); err != nil {
		return CreateSessionResult{}, err
	}
	if plan.params, err = pinUses(u.Modules, manifest, plan.params); err != nil {
		return CreateSessionResult{}, err
	}
	// the overlay and the until are recorded beside what they pinned
	// (model.md §2.12 "An overlay")
	if plan.params, err = recordOverlay(cmd.Overlay, cmd.Until, plan.params); err != nil {
		return CreateSessionResult{}, err
	}
	// the table, the seed and the scenario (model.md §2.12 "Intercepts"):
	// a fresh session has no origin, so no row may be recorded
	if err := domain.CheckIntercepts(cmd.Intercepts, manifest, false, u.Faults != nil); err != nil {
		return CreateSessionResult{}, err
	}
	if len(cmd.Intercepts) > 0 || cmd.Seed != nil || cmd.Scenario != "" {
		if plan.params, err = interceptParams(plan.params, cmd.Intercepts, cmd.Seed, cmd.Scenario); err != nil {
			return CreateSessionResult{}, err
		}
	}
	// The budget policy as caps (docs/2026-10-04-design-kernel.md §7): the session's
	// pool is pinned with the policy (BudgetConfig.Pool), and the policy's
	// lines become the session's caps on cost_micros, beside the settings'.
	if plan.params, err = pinPool(plan.params, budget); err != nil {
		return CreateSessionResult{}, err
	}
	sessionCaps := append(domain.BudgetOf(domain.Session{Definition: domain.Definition{Params: plan.params}}).Caps(budget), plan.sessionCaps...)
	// the steps cap (model.md §2.7): the settings', the open's over it
	var steps domain.StepsConfig
	if settings.Steps != nil {
		steps = *settings.Steps
	}
	sessionCaps = append(sessionCaps, steps.Over(cmd.Steps).Caps()...)
	// the until (model.md §2.12 "An until"): a stop that many steps from
	// the start, beside the steps cap
	if cmd.Until.Set() {
		sessionCaps = append(sessionCaps, cmd.Until.Cap(0))
	}

	// Root ids first, so wiretap sources and agent-scoped grants can
	// resolve. Only the singleton roots get rows now; an instanced root's
	// rows are made on demand (OpenRoot, model.md §4 "Route modes").
	singletons := manifest.SingletonRoots()
	rootIDs := make(map[string]string, len(singletons))
	// the session's actors and bindings carry its placement (domain.PlacedID)
	placed := domain.PlacedIDs(u.IDs, sessionID)
	for _, name := range singletons {
		rootIDs[name] = placed.NewID()
	}

	// the ingress's outbound target, following the root the session
	// talks to
	if plan.params, err = pinOutbound(u.Modules, pin.ingress, pin.outbound, o.root, rootIDs, plan.params); err != nil {
		return CreateSessionResult{}, err
	}

	// The creator joins as p1 (model.md §4 "Participants"): in the role the
	// open rule gave them (the first of the roles an exposed root admits
	// that the role map admits them to), else the principal role.
	creatorRole := o.role
	// The row keeps the creator's scopes (model.md §4.1 "The identity a
	// turn runs as"); an anonymous creator holds none of its own.
	// Its name is the identity's (docs/2026-11-11-design-identity.md §4.6: an outside
	// token's name claim, a development token's, a managed identity's row),
	// since an open names none.
	creator := domain.Participant{ID: "p1", Role: creatorRole, Subject: identity.Subject, Audience: identity.Audience,
		Name: identity.Name, Scopes: domain.NormalizeScopes(identity.Scopes), JoinedAt: now}
	creator.Subject, creator.Audience = domain.OpenerSeat(identity, sessionID)
	if identity.IsAnonymous() {
		creator.Scopes, creator.Name = nil, ""
	}
	// an opener root acts for the creator, unless no participant's arrival
	// made the session: a schedule's or a service's open (the app)
	opener := &creator
	if cmd.scheduled || identity.Audience == domain.AudienceService {
		opener = nil
	}
	roots := make([]domain.Agent, 0, len(singletons))
	boots := make([]domain.Message, 0, len(singletons))
	var binds []domain.Binding
	traceContext := domain.TraceContextFrom(ctx)
	for _, name := range singletons {
		modules, wiretap, err := resolveModules(name, manifest.Agents[name].Modules, rootIDs, manifest)
		if err != nil {
			return CreateSessionResult{}, err
		}
		binds = append(binds, definitionBindings(placed, manifest, name, rootIDs[name], wiretap)...)
		agent, boot, err := rootRow(rootSpec{app: cmd.App, version: version, sessionID: sessionID, id: rootIDs[name], name: name,
			def: manifest.Agents[name], modules: modules, plan: plan, now: now, trace: traceContext, bootID: u.IDs.NewID(), creator: opener})
		if err != nil {
			return CreateSessionResult{}, err
		}
		// the bundle's peer edges from this root: an address grant on its
		// row for each root definition it may send to (model.md §2.1)
		agent.Granted = append(agent.Granted, manifest.PeerGrants(name)...)
		roots = append(roots, agent)
		boots = append(boots, boot)
	}

	grants, token, err := u.resolveGrants(ctx, identity, sessionID, plan.policies, rootIDs, manifest)
	if err != nil {
		return CreateSessionResult{}, err
	}
	grants = append(grants, participantGrants(manifest, plan.policies, grants, creatorRole, rootIDs)...)

	// A session's entry is the root it talks to (o.root). An instanced
	// root has no row yet, so the session has no entry row until it names
	// one: "" (every store then takes the first root for the session's
	// outcome, as before).
	session := domain.Session{
		ID:         sessionID,
		Placement:  placement,
		ExternalID: cmd.ExternalID,
		EntryAgent: rootIDs[o.root],
		Definition: domain.Definition{App: cmd.App, Release: version, Revision: revision.Number, Partition: partition, PartitionMode: o.mode,
			Build: build.Digest, Manifest: build.Manifest, Params: plan.params},
		Status:       domain.SessionRunning,
		Kind:         cmd.Kind.OrLive(),
		Grants:       grants,
		Labels:       stampIngress(copyLabels(cmd.Labels), pin.ingress),
		Caps:         sessionCaps,
		CreatedAt:    now,
		Participants: append([]domain.Participant{creator}, carriedParticipants(manifest, cmd.successorOf, now)...),
		Predecessor:  predecessor,
	}
	// the modules no bundle declares that follow it (the quality module's
	// monitors) pin themselves, so they hear it as a declared one
	if u.Following != nil {
		more, err := u.Following.Following(ctx, session)
		if err != nil {
			return CreateSessionResult{}, err
		}
		if session.Definition.Params, err = addUses(session.Definition.Params, more); err != nil {
			return CreateSessionResult{}, err
		}
	}
	// the modules that keep something from the session's start have it
	// before anything the session writes (the outbound module's cursors)
	if u.Opening != nil {
		if err := u.Opening.Opening(ctx, session); err != nil {
			return CreateSessionResult{}, err
		}
	}
	disarm := armKernel(u.Faults, session.ID, cmd.Intercepts)
	if err := u.Coord.CreateSession(ctx, session, roots, boots, binds); err != nil {
		disarm()
		if cmd.ExternalID != "" && domain.HasCode(err, domain.CodeDuplicate) {
			// A concurrent create with the same key won: that one is the
			// answer (§7.1).
			stored := err
			res, ok, err := u.existing(ctx, identity, cmd)
			if err != nil {
				return CreateSessionResult{}, err
			}
			if ok {
				return u.withDrift(ctx, cmd, res, build)
			}
			// the store's refusal of an id names the session that holds
			// it: the caller is told only that it is taken
			for _, d := range domain.As(stored).Details {
				if d.Field == "external_id" {
					return CreateSessionResult{}, domain.ErrExternalIDTaken()
				}
			}
			return CreateSessionResult{}, stored
		}
		return CreateSessionResult{}, err
	}
	res := CreateSessionResult{Session: session, Roots: rootIDs, Instances: instanceListing(manifest, nil), Token: token}
	return u.withDrift(ctx, cmd, res.outsideView(manifest, domain.AppCaller(identity, cmd.App)), build)
}

// outsideView is the result as the caller sees it: an internal root is
// unreachable from outside (docs/2026-11-06-design-exposure.md D3), so its id is not
// handed out either, as the session read hides its row; a caller who sees
// internal actors (domain.Caller.SeesInternal) gets every root.
func (r CreateSessionResult) outsideView(m domain.Manifest, c domain.Caller) CreateSessionResult {
	if c.SeesInternal() {
		return r
	}
	roots := make(map[string]string, len(r.Roots))
	for name, id := range r.Roots {
		if m.IsExposedRoot(name) {
			roots[name] = id
		}
	}
	r.Roots = roots
	if r.Instances != nil {
		instances := make(map[string][]InstanceRef, len(r.Instances))
		for name, rows := range r.Instances {
			if m.IsExposedRoot(name) {
				instances[name] = rows
			}
		}
		r.Instances = instances
	}
	return r
}

// withDrift is res with a contract_drift warning when the caller named a
// contract (cmd.Contract) other than the one of the build res's session
// runs: pinned, the build this open resolved, or, for a session that
// existed, the build it pinned then. A build that records no contract (a
// fixture's) is not judged.
func (u CreateSession) withDrift(ctx context.Context, cmd CreateSessionCmd, res CreateSessionResult, pinned catalog.Build) (CreateSessionResult, error) {
	if cmd.Contract == "" {
		return res, nil
	}
	served := pinned
	if res.Session.Build != pinned.Digest {
		b, err := u.Catalog.GetBuild(ctx, res.Session.App, res.Session.Build)
		if err != nil {
			return CreateSessionResult{}, err
		}
		served = b
	}
	if served.Contract == "" || served.Contract == cmd.Contract {
		return res, nil
	}
	res.Warnings = append(res.Warnings, Warning{
		Code:    WarningContractDrift,
		Reason:  "the client was built against another contract than the one this session runs; regenerate it from the app's package",
		Details: []domain.Detail{{Field: "contract", Code: "served", Message: "the contract this session runs", Value: served.Contract}},
	})
	return res, nil
}

// definitionBindings are the bindings a root's definition makes for it
// (docs/2026-10-04-design-kernel.md §5; the store makes an exposed root's stream
// binding): what
// its wiretap module declares it watches, and the session's facts of the
// roles it admits (who joins, leaves, is identified: what reached it as a
// client_event before; a join of a role it does not admit is not its to
// hear). w is the resolved wiretap (resolveModules), nil for none.
func definitionBindings(ids domain.IDGen, m domain.Manifest, name, id string, w *domain.WiretapConfig) []domain.Binding {
	var out []domain.Binding
	if w != nil {
		out = append(out, wiretapBinding(ids.NewID(), id, w, m))
	}
	if roles := m.AdmittedRoles(name); len(roles) > 0 {
		out = append(out, domain.Binding{ID: ids.NewID(), Source: domain.BindingSource{Kind: domain.BindSession, Roles: roles},
			Types: append([]string(nil), domain.SessionFactTypes()...), Target: domain.BindingTarget{Actor: id}, Made: domain.MadeByDefinition, StartNow: true})
	}
	return out
}

// wiretapBinding is the binding a wiretap module declares for the root id
// (resolved by resolveModules): "*" is the forest but the root's own tree;
// an instanced root's name, every instance of that definition; anything
// else, the root it names. Outbound kinds and event kinds are the types it
// matches (one outbox); inbound kinds are what the source emits as heard
// entries (domain.Manifest.HeardKinds: the source's agent emits each
// inbound message of those kinds it consumed), so the binding also takes
// the heard entries of those kinds (domain.HeardType each), never another
// listener's.
func wiretapBinding(bindingID, id string, w *domain.WiretapConfig, m domain.Manifest) domain.Binding {
	src := domain.BindingSource{Kind: domain.BindActor, Actor: w.Source, Descendants: w.Descendants}
	switch {
	case w.Source == domain.WiretapSourceForest:
		src = domain.BindingSource{Kind: domain.BindForest, Actor: id, Descendants: w.Descendants}
	case m.IsInstanced(w.Source):
		src = domain.BindingSource{Kind: domain.BindDefinition, Definition: w.Source, Descendants: w.Descendants}
	}
	types := append(append([]string(nil), w.Outbound...), w.Events...)
	for _, k := range w.Inbound {
		types = append(types, domain.HeardType(string(k)))
	}
	return domain.Binding{ID: bindingID, Source: src, Types: types, Target: domain.BindingTarget{Actor: id}, Made: domain.MadeByDefinition}
}

// rootSpec is what a root's row is built from (rootRow).
type rootSpec struct {
	app       string
	version   string
	sessionID string
	id        string
	name      string // the definition's name
	key       string // an instance's key; "" for a singleton
	// creator is the participant whose arrival made the session (p1),
	// nil when none did (a schedule's or a service's open): an opener
	// singleton acts for them (domain.RootPrincipal)
	creator *domain.Participant
	def     domain.AgentDef
	modules map[string]json.RawMessage // resolved (resolveModules)
	plan    sessionPlan                // the host modules settings stamp (exposure, lifetimes)
	now     time.Time
	trace   string
	bootID  string
}

// rootRow is a root's row and its boot message, the one way a session's
// roots are made: a singleton at creation (CreateSession) and an instance
// on demand (OpenRoot) alike (model.md §4 "Route modes"). Settings stamp
// the http and lifetime modules; the lifetime sets the row's deadline and
// idle; an instance is named "<definition>[<key>]" and carries its key.
func rootRow(r rootSpec) (domain.Agent, domain.Message, error) {
	if err := r.plan.stamp(r.name, r.modules); err != nil {
		return domain.Agent{}, domain.Message{}, err
	}
	agent := domain.Agent{
		ID:            r.id,
		Name:          r.name, // a root is addressed by its definition's name
		SessionID:     r.sessionID,
		DefinitionURN: domain.DefinitionURN(r.app, r.name, r.version),
		Modules:       r.modules,
		Status:        domain.AgentInitializing,
		State:         initialState(r.def),
		CreatedAt:     r.now,
		Principal:     domain.RootPrincipal(r.def, r.key, r.creator),
	}
	if r.key != "" {
		agent.Name, agent.InstanceKey = domain.InstanceName(r.name, r.key), r.key
	}
	agent.Granted = domain.RootGrants(agent, r.def) // what the definition grants a root: the supervisor's reach (§7.8), ending its session (§7.5)
	// the app-wide actor and subtree caps, then the definition's own
	// (agents.<name>.caps), the finer one last
	agent.Caps = append(domain.CloneCaps(r.plan.rootCaps), domain.CloneCaps(r.plan.agentCaps[r.name])...)
	lifetime, err := domain.LifetimeOf(agent)
	if err != nil {
		return domain.Agent{}, domain.Message{}, err
	}
	agent.MaxLifetimeAt = r.now.Add(lifetime.Max.D())
	agent.Idle = lifetime.Idle
	boot := domain.Message{
		ID:           r.bootID,
		SessionID:    r.sessionID,
		ToAgent:      agent.ID,
		Kind:         domain.KindBoot,
		Payload:      json.RawMessage(`{}`),
		DeliverAt:    r.now,
		TraceContext: r.trace,
		CreatedAt:    r.now,
	}
	return agent, boot, nil
}

// existing answers a repeated create: the session the caller's key already
// names (ok=false when none does), its roots by name, and a fresh session
// token for an anonymous caller (the key is what identifies them). An
// archived session is answered the same way, its row being the archive's
// index: the roots are empty (its actors left the kernel's tables with the
// archive), and the token is still minted, for the session's reads (the
// outbox and ledger an anonymous participant reads are served from the
// archive file) are what the key's holder came back for.
func (u CreateSession) existing(ctx context.Context, identity domain.Identity, cmd CreateSessionCmd) (CreateSessionResult, bool, error) {
	f := domain.SessionFilter{App: cmd.App, ExternalID: cmd.ExternalID, Kind: cmd.Kind.OrLive(), Limit: 1}
	found, err := u.Coord.FindSessions(ctx, f)
	if err != nil {
		return CreateSessionResult{}, false, err
	}
	if len(found) == 0 {
		// An open retried after the first session was archived: the row
		// stays as the archive's index, and the key still names it (an
		// empty status skips an archived session). It is read only when
		// no live or closed one holds the key (K-63).
		f.Status = domain.SessionArchived
		if found, err = u.Coord.FindSessions(ctx, f); err != nil {
			return CreateSessionResult{}, false, err
		}
	}
	if len(found) == 0 {
		return CreateSessionResult{}, false, nil
	}
	session := found[0]
	// An open is answered only to its opener, and to an operator (who is
	// handed no token): the id is not a key to someone else's session
	// (docs/model.md §7.1, K-65). The refusal names nothing of it.
	if !domain.AppCaller(identity, cmd.App).SeesExternalID(session) {
		return CreateSessionResult{}, false, domain.ErrExternalIDTaken()
	}
	if identity.IsAnonymous() && strings.HasPrefix(session.ExternalID, KeyedExternalPrefix) && u.Clock.Now().Sub(session.CreatedAt) > AnonymousKeyWindow {
		// the key was a bearer secret for the window: the token is not handed again
		return CreateSessionResult{}, false, domain.ErrIdempotencyKeyExpired()
	}
	agents, err := u.Coord.ListAgents(ctx, session.ID)
	if err != nil {
		return CreateSessionResult{}, false, err
	}
	roots := map[string]string{}
	for _, a := range agents {
		if a.ParentID != "" || a.InstanceKey != "" {
			continue
		}
		if _, name, _, err := domain.ParseDefinitionURN(a.DefinitionURN); err == nil {
			roots[name] = a.ID
		}
	}
	var token string
	if identity.IsAnonymous() {
		if token, err = u.Tokens.MintSessionToken(ctx, session.ID); err != nil {
			return CreateSessionResult{}, false, domain.Internal("mint session token", err)
		}
	}
	res := CreateSessionResult{Session: session, Roots: roots, Token: token, Existing: true}
	if m, err := sessionManifest(session); err == nil {
		res.Instances = instanceListing(m, domain.SessionCaller(identity, session).ReadFilter(agents).Instances(agents))
		res = res.outsideView(m, domain.AppCaller(identity, cmd.App))
	}
	return res, true, nil
}

// sessionPlan is what the app's shape (settings, or the v1 manifest)
// decided before any row is built.
type sessionPlan struct {
	policies []domain.GrantPolicy
	params   json.RawMessage
	// exposure is the http module of each exposed root, by its name
	// (docs/2026-11-06-design-exposure.md D3): an exposed root carries it, an
	// internal one never (whatever the bundle's modules say).
	exposure map[string]domain.HTTPConfig
	// lifetimes is the settings' lifetime per agent name, when overridden
	// (the session pins the same map; stamp applies it to roots).
	lifetimes map[string]domain.LifetimeConfig
	// sessionCaps and rootCaps are the settings' caps (AppSettings.Caps):
	// the session's own, and each root's (docs/2026-10-04-design-kernel.md §7).
	sessionCaps, rootCaps []domain.Cap
	// agentCaps are the settings' caps by definition name
	// (agents.<name>.caps), a root's after rootCaps; the session pins the
	// same map (SessionParams.AgentCaps) for the children spawned later.
	agentCaps map[string][]domain.Cap
}

// planCaps splits the settings' caps by the row they go on.
func (p *sessionPlan) planCaps(caps []domain.Cap) {
	p.sessionCaps = domain.CapsOf(caps, domain.CapSession)
	p.rootCaps = rootCaps(caps)
}

// stamp applies the plan's host modules to a root's resolved modules: the
// http module on an exposed root only (the exposure is the declaration's,
// never the bundle's modules), and the lifetime.
func (p sessionPlan) stamp(name string, modules map[string]json.RawMessage) error {
	delete(modules, domain.ModuleHTTP)
	if cfg, ok := p.exposure[name]; ok {
		raw, err := json.Marshal(cfg)
		if err != nil {
			return domain.Internal("encode http module", err)
		}
		modules[domain.ModuleHTTP] = raw
	}
	if cfg, ok := p.lifetimes[name]; ok {
		return domain.StampLifetimeModule(modules, cfg)
	}
	return nil
}

// refuseForkKey refuses caller params that carry params.fork on either
// path: only ForkSession writes it (domain.ForkOf reads it to run a
// session's tools as a fork's, model.md §20), and a v1 app keeps the
// caller's object as its params.
func refuseForkKey(params json.RawMessage) error {
	var fields map[string]json.RawMessage
	if len(params) == 0 || json.Unmarshal(params, &fields) != nil {
		return nil // not an object: the plan reports it
	}
	if _, ok := fields[forkParamsKey]; ok {
		return domain.Invalid("params may not set fork",
			domain.FieldDetail("params.fork", "forbidden", "fork is set by ForkSession, not by a caller"))
	}
	if _, ok := fields[domain.ParamImport]; ok {
		return domain.Invalid("params may not set import",
			domain.FieldDetail("params.import", "forbidden", "import is set by ImportSession, not by a caller"))
	}
	// a replay's table is the command's (Intercepts, Seed, Scenario),
	// checked against the definition, never the caller's params
	for _, k := range []string{domain.ParamIntercepts, domain.ParamSeed, domain.ParamScenario} {
		if _, ok := fields[k]; ok {
			return domain.Invalid("params may not set "+k,
				domain.FieldDetail("params."+k, "forbidden", k+" is the open's own field, not a param"))
		}
	}
	return nil
}

// plan is the session's plan from the revision's document s with the
// overlay o over it (domain.Overlay.Effective, after o.Check against m):
// planFromSettings over the effective document, which it returns too. An
// effective document that does not plan where s alone does is the
// overlay's fault: req.invalid.overlay with the plan's details (a model
// the overlay names that does not resolve). What the plan read beyond s
// (the node's base model, the providers the effective document names) is
// pinned with it (domain.PlanSources); src, when given, is a plan's pinned
// sources to read instead (an overlay over the origin's own revision): its
// base model, and its providers over the fleet's (the fleet is read only
// for a provider the overlay names that the origin's plan did not).
//
// session is the session level (CreateSessionCmd.Settings, a fork's origin's
// pinned ones): read through domain.Resolve over the effective document, and
// pinned.
func (u CreateSession) plan(ctx context.Context, m domain.Manifest, s domain.AppSettings, o domain.Overlay, session domain.SessionSettings, root string, params json.RawMessage, src *domain.PlanSources) (sessionPlan, domain.AppSettings, error) {
	if err := o.Check(m, u.Settings); err != nil {
		return sessionPlan{}, domain.AppSettings{}, err
	}
	effective, err := o.Effective(s)
	if err != nil {
		return sessionPlan{}, domain.AppSettings{}, err
	}
	base := u.BaseModel
	if src != nil && src.Base != nil {
		base = *src.Base
	}
	providers, err := u.providersFor(ctx, effective, src)
	if err != nil {
		return sessionPlan{}, domain.AppSettings{}, err
	}
	plan, err := planFromSettings(m, effective, session, root, params, base, modelAPIs(u.ModelAPIs), providers)
	if err != nil && !o.Empty() {
		if _, baseErr := planFromSettings(m, s, session, root, params, base, modelAPIs(u.ModelAPIs), providers); baseErr == nil {
			return sessionPlan{}, domain.AppSettings{}, domain.New(domain.CodeInvalidOverlay, "the overlay does not resolve to a usable definition").
				WithDetails(domain.As(err).Details...).WithRetryable(false).WithCause(err)
		}
	}
	if err != nil {
		return sessionPlan{}, domain.AppSettings{}, err
	}
	sources := domain.PlanSources{Settings: domain.SettingsDigest(s)}
	if !isEmptyModel(base) {
		b := base
		sources.Base = &b
	}
	for _, r := range catalog.ProviderRefs(effective) {
		if p, ok := providers[r.Provider]; ok {
			if sources.Providers == nil {
				sources.Providers = map[string]domain.PinnedProvider{}
			}
			sources.Providers[r.Provider] = p.Pin()
		}
	}
	if plan.params, err = withParam(plan.params, paramSources, sources); err != nil {
		return sessionPlan{}, domain.AppSettings{}, err
	}
	return plan, effective, nil
}

// paramSources is the params' key of the plan's sources
// (domain.SessionParams.Sources).
const paramSources = "sources"

// providersFor is the providers a plan of s reads, by name: none when s
// names none; with src, its pinned ones, the fleet's only for a name src
// lacks.
func (u CreateSession) providersFor(ctx context.Context, s domain.AppSettings, src *domain.PlanSources) (map[string]catalog.Provider, error) {
	refs := catalog.ProviderRefs(s)
	if len(refs) == 0 {
		return nil, nil
	}
	out := map[string]catalog.Provider{}
	missing := false
	for _, r := range refs {
		if src == nil {
			missing = true
			break
		}
		pin, ok := src.Providers[r.Provider]
		if !ok {
			missing = true
			continue
		}
		out[r.Provider] = catalog.ProviderOfPin(r.Provider, pin)
	}
	if !missing {
		return out, nil
	}
	live, err := namedProviders(ctx, u.Catalog, s)
	if err != nil {
		return nil, err
	}
	for name, p := range live {
		if _, pinned := out[name]; !pinned {
			out[name] = p
		}
	}
	return out, nil
}

// planFromSettings is the app's shape: settings decide exposure,
// grants, lifetimes and caps; the caller's params are inputs checked against the
// bundle's declarations; the session pins {vars, inputs, models}. root is
// the root the session talks to ("" none): the creator's post and tail are
// on it. Settings that no longer satisfy the bundle are a conflict, not a
// caller error.
func planFromSettings(m domain.Manifest, s domain.AppSettings, session domain.SessionSettings, root string, params json.RawMessage, base domain.ModelConfig, apis []string, providers map[string]catalog.Provider) (sessionPlan, error) {
	if err := domain.ValidateSettings(s, m, apis...); err != nil {
		return sessionPlan{}, domain.Conflict(CodeAppSettingsConflict, "app settings do not satisfy the current bundle; put settings again").
			WithDetails(domain.As(err).Details...).WithRetryable(false).WithCause(err)
	}
	// A model config that names a provider is resolved against it first
	// (docs/2026-10-08-design-providers.md §2): the provider's endpoint, the config's
	// own fields as overrides; the layering below then runs on resolved
	// configs, and the session pins the result, so a provider changed or
	// deleted later never touches it. A provider the fleet lacks refuses
	// the session as it refuses a publish (req.invalid.settings).
	s, err := catalog.ResolveProviders(s, providers)
	if err != nil {
		return sessionPlan{}, err
	}
	inputs, err := jsonObject(params, "inputs")
	if err != nil {
		return sessionPlan{}, err
	}
	// the caps a session runs: the session level's when given, else the
	// configuration's (domain.Resolve, app.caps)
	caps, err := sessionCaps(&s, session)
	if err != nil {
		return sessionPlan{}, err
	}
	if err := validateInputs(m.Inputs, inputs); err != nil {
		return sessionPlan{}, err
	}
	vars := domain.ResolveVars(m, s)
	models, err := resolveModels(m, s, base, apis)
	if err != nil {
		return sessionPlan{}, err
	}
	lifetimes, err := resolveLifetimes(m, s)
	if err != nil {
		return sessionPlan{}, err
	}
	guardrails, err := resolveGuardrails(m, s)
	if err != nil {
		return sessionPlan{}, err
	}
	// the import is the grant: every module the bundle imports is pinned
	// (a refused one never reaches here: CheckCapabilities)
	var imports []string
	if len(m.Imports) > 0 {
		imports = append(imports, m.Imports...)
		sort.Strings(imports)
	}
	// arbor:node's policy is pinned with the import (docs/2026-10-11-design-node.md
	// §1); one without a policy never reaches here (CheckCapabilities)
	var node *domain.NodePolicy
	if slices.Contains(m.Imports, domain.NodeModule) {
		if p, ok := domain.NodePolicyOf(s.Capabilities[domain.NodeModule]); ok {
			node = &p
		}
	}
	// The budget policy is pinned beside the models: the loop and the
	// door read the session's (domain.BudgetOf), never the live settings.
	// So is the supervisor's mode, when the bundle has a supervisor (§7.8):
	// observe unless the settings say heal.
	var supervisor *domain.SupervisorConfig
	if hasSupervisor(m) {
		r := domain.SupervisorConfig{Mode: domain.SupervisorObserve}
		if s.Supervisor != nil {
			r.Mode = s.Supervisor.ModeOrDefault()
		}
		supervisor = &r
	}
	pinned, err := json.Marshal(domain.SessionParams{Vars: vars, Inputs: inputs, Models: models, Lifetimes: lifetimes, Imports: imports, Guardrails: guardrails, Budget: s.Budget, Supervisor: supervisor,
		Loop: s.Loop, Roles: s.RoleAdmits(m), Artifacts: s.Artifacts, Exposure: instanceExposure(m, s), RootCaps: instanceCaps(m, caps),
		AgentCaps: agentCaps(s), Anonymous: s.AdmitsAnonymous(m), HTTP: domain.PinHTTP(m.HTTP, s.HTTP), Node: node,
		ToolDefs: toolDefs(m, s), ActorTools: actorTools(m, s), Settings: session})
	if err != nil {
		return sessionPlan{}, domain.Internal("encode session params", err)
	}

	plan := sessionPlan{
		params:    pinned,
		exposure:  map[string]domain.HTTPConfig{},
		lifetimes: lifetimes, // stamped on the roots here; spawn stamps the templates' from the snapshot
		policies:  []domain.GrantPolicy{{Principal: domain.PolicyCreator, Actions: creatorDefaults}},
	}
	if root != "" && !m.IsInstanced(root) {
		plan.policies = append(plan.policies, domain.GrantPolicy{Principal: domain.PolicyCreator, Actions: creatorEntry, Agent: root})
	}
	plan.planCaps(caps)
	plan.agentCaps = agentCaps(s)
	for _, name := range m.ExposedRoots() {
		if cfg, ok := s.ExposureOf(m, name); ok {
			plan.exposure[name] = cfg
		}
	}
	return plan, nil
}

// sessionCaps is app.caps as a session reads it (domain.Resolve): the
// session level's value when the open gave one, checked as the
// configuration's caps are (settings.app.caps), else the configuration's.
func sessionCaps(s *domain.AppSettings, session domain.SessionSettings) ([]domain.Cap, error) {
	var caps []domain.Cap
	from, err := domain.KernelSettings().ResolveInto(s, "", session, domain.KeyAppCaps, &caps)
	if err != nil {
		return nil, domain.Invalid("the session's app.caps are not caps", domain.FieldDetail("settings."+domain.KeyAppCaps, "format.json", err.Error()))
	}
	if from == domain.LevelSession {
		var details []domain.Detail
		for i, c := range caps {
			details = append(details, c.Validate(fmt.Sprintf("settings.%s[%d]", domain.KeyAppCaps, i))...)
		}
		if len(details) > 0 {
			return nil, domain.Invalid("the session's app.caps are not caps", details...)
		}
	}
	return caps, nil
}

// toolDefs is the document's tool.{name} for the bundle's own tools
// (Manifest.BundleTools; a name the bundle lacks is the review's unused,
// nothing to pin), nil when it tunes none.
func toolDefs(m domain.Manifest, s domain.AppSettings) map[string]domain.ToolTuning {
	bundle := m.BundleTools()
	var out map[string]domain.ToolTuning
	for name, t := range s.Tools {
		if _, ok := bundle[name]; !ok || domain.ReservedToolName(name) {
			continue
		}
		if out == nil {
			out = map[string]domain.ToolTuning{}
		}
		out[name] = t
	}
	return out
}

// actorTools is the document's actor.{name}.tools for the definitions the
// manifest has, nil when it sets none.
func actorTools(m domain.Manifest, s domain.AppSettings) map[string]map[string]bool {
	var out map[string]map[string]bool
	for name, t := range s.Actors {
		if _, ok := m.Agents[name]; !ok || len(t.Tools) == 0 {
			continue
		}
		if out == nil {
			out = map[string]map[string]bool{}
		}
		out[name] = maps.Clone(t.Tools)
	}
	return out
}

// instanceExposure is the exposure of each exposed instanced root, as the
// http module its instances carry, by the root's name: an instance opens
// after creation, from what the session pinned (OpenRoot). A singleton's
// is stamped on its row at creation; an internal root has none.
func instanceExposure(m domain.Manifest, s domain.AppSettings) map[string]domain.HTTPConfig {
	var out map[string]domain.HTTPConfig
	for _, name := range m.ExposedRoots() {
		if !m.IsInstanced(name) {
			continue
		}
		cfg, ok := s.ExposureOf(m, name)
		if !ok {
			continue
		}
		if out == nil {
			out = map[string]domain.HTTPConfig{}
		}
		out[name] = cfg
	}
	return out
}

// instanceCaps is the roots' caps an instance takes, pinned when the
// bundle has instanced roots.
func instanceCaps(m domain.Manifest, caps []domain.Cap) []domain.Cap {
	if len(m.InstancedRoots()) == 0 {
		return nil
	}
	return rootCaps(caps)
}

// agentCaps is the settings' caps by definition name (agents.<name>.caps),
// nil when no definition has any.
func agentCaps(s domain.AppSettings) map[string][]domain.Cap {
	var out map[string][]domain.Cap
	for name, tuning := range s.Actors {
		if len(tuning.Caps) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]domain.Cap{}
		}
		out[name] = domain.CloneCaps(tuning.Caps)
	}
	return out
}

// rootCaps is the settings' caps every root takes: actor and subtree.
func rootCaps(caps []domain.Cap) []domain.Cap {
	return append(domain.CapsOf(caps, domain.CapActor), domain.CapsOf(caps, domain.CapSubtree)...)
}

// resolveGuardrails pins the settings' tool policy per agent the session
// may run: settings.agents.<name>.guardrails resolved over the app-wide
// settings.guardrails key by key (GuardrailsConfig.Over: rules as one key).
// The result is nil when nothing is pinned.
func resolveGuardrails(m domain.Manifest, s domain.AppSettings) (map[string]domain.GuardrailsConfig, error) {
	names, err := reachableAgents(m)
	if err != nil {
		return nil, err
	}
	var out map[string]domain.GuardrailsConfig
	for _, name := range names {
		g := s.Guardrails
		if tuning, ok := s.Actors[name]; ok && tuning.Guardrails != nil {
			var base domain.GuardrailsConfig
			if s.Guardrails != nil {
				base = *s.Guardrails
			}
			own := tuning.Guardrails.Over(base)
			g = &own
		}
		if g == nil {
			continue
		}
		if out == nil {
			out = make(map[string]domain.GuardrailsConfig, len(names))
		}
		out[name] = *g
	}
	return out, nil
}

// pinSignatures adds to the pinned params the schema hash of every registry
// tool resolved by the agents whose pinned policy pins signatures: what the
// loop compares each activation's tools against. known is hashes pinned
// already (an overlay over the origin's own revision carries the origin's):
// a tool it names keeps that hash, whatever its schema is now. Without a
// resolver, or with no such agent, params are returned as they are.
func (u CreateSession) pinSignatures(ctx context.Context, m domain.Manifest, app string, version string, sessionID string, params json.RawMessage, known map[string]string) (json.RawMessage, error) {
	if u.Tools == nil {
		return params, nil
	}
	var p domain.SessionParams
	if err := json.Unmarshal(params, &p); err != nil || len(p.Guardrails) == 0 {
		return params, nil
	}
	names := make([]string, 0, len(p.Guardrails))
	for name, g := range p.Guardrails {
		if g.PinSignatures {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	pins := map[string]string{}
	for _, name := range names {
		def := m.Agents[name]
		cfg, ok, err := domain.ModuleConfig[domain.ToolsConfig](def.Modules, domain.ModuleTools)
		if err != nil || !ok || len(cfg.Select) == 0 {
			continue
		}
		agent := domain.Agent{SessionID: sessionID, DefinitionURN: domain.DefinitionURN(app, name, version), Modules: def.Modules}
		tools, err := u.Tools.Tools(ctx, agent, cfg.Select)
		if err != nil {
			return nil, domain.Unavailable("cannot resolve tools to pin their signatures", err)
		}
		for _, t := range tools {
			pins[t.Name] = domain.SchemaHash(t.Parameters)
		}
	}
	for name, h := range known {
		pins[name] = h
	}
	if len(pins) == 0 {
		return params, nil
	}
	p.Tools = pins
	out, err := json.Marshal(p)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// pinPrompts resolves every prompt the bundle declares (Manifest.PromptDecls)
// once and pins the text (model.md §6 "Prompts"): without a configuration
// value, through the declaration's own source — file → the bundle's
// prompt_files text (version 0, the shipped default); store →
// ResolvePrompt — and with one (domain.ChoosePrompt, prompt.<id>), the
// inline text it gives or the source its pointer names
// ("store:style@stable", "file:prompts/style.md"). The pin's key is the
// declaration's "<source>:<id>"; it records the pointer as written that
// chose it (From) and the store version it resolved to. A prompt that does
// not resolve fails the creation (not_found.prompt, or
// not_found.prompt_tag), as a missing var does. The params' "prompts" key
// is always the platform's: a caller's (a v1 app keeps the caller's
// object) is replaced or removed. A pointer resolved holds (an evals
// run's resolution, a fork's origin's pin) is pinned as resolved, and the
// store is not read for it.
func (u CreateSession) pinPrompts(ctx context.Context, m domain.Manifest, app string, values map[string]domain.PromptValue, resolved domain.PromptResolutions, params json.RawMessage) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, domain.Internal("decode session params", err)
	}
	decls := m.PromptDecls()
	if len(decls) == 0 {
		if _, ok := fields["prompts"]; !ok {
			return params, nil
		}
		delete(fields, "prompts")
	} else {
		pins := make(map[string]domain.PinnedPrompt, len(decls))
		for _, d := range decls {
			choice := domain.ChoosePrompt(d, values)
			if choice.Inline {
				pins[d.Key()] = domain.PinnedPrompt{Text: choice.Text, From: choice.From}
				continue
			}
			if pin, ok := resolved[choice.From]; ok {
				pin.From = choice.From
				pins[d.Key()] = pin
				continue
			}
			pin, err := u.resolvePrompt(ctx, app, choice.Target, m.PromptFiles)
			if err != nil {
				return nil, err
			}
			pin.From = choice.From
			pins[d.Key()] = pin
		}
		raw, err := json.Marshal(pins)
		if err != nil {
			return nil, domain.Internal("encode session prompts", err)
		}
		fields["prompts"] = raw
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}

// resolvePrompt resolves one declaration through its source.
func (u CreateSession) resolvePrompt(ctx context.Context, app string, d domain.PromptDecl, files map[string]string) (domain.PinnedPrompt, error) {
	ref := d.Ref
	if ref == "" && d.Source != domain.PromptFromFile {
		ref = domain.PromptTagLatest
	}
	switch d.Source {
	case domain.PromptFromFile:
		text, ok := files[d.ID]
		if !ok {
			return domain.PinnedPrompt{}, domain.New(domain.CodePromptNotFound, fmt.Sprintf("prompt file:%s is not shipped with the bundle (prompts/%s.md)", d.ID, d.ID))
		}
		return domain.PinnedPrompt{Text: text}, nil
	case domain.PromptFromStore:
		p, err := u.Catalog.ResolvePrompt(ctx, app, d.ID, ref)
		if err != nil {
			return domain.PinnedPrompt{}, err
		}
		return domain.PinnedPrompt{Version: p.Version, Text: p.Text}, nil
	}
	return domain.PinnedPrompt{}, catalog.PromptNotFound(app, d.Key(), ref)
}

// resolveLifetimes pins the settings' lifetime per agent the session may
// run, the same set resolveModels covers: settings.agents.<name>.lifetime,
// else the app-wide settings.lifetime, whose idle only a root takes
// (domain.AppSettings.LifetimeFor; a child template's idle defaults at
// spawn, domain.ChildLifetime). An agent with neither is not pinned and
// keeps its bundle module or the platform default, and a pinned agent its
// bundle module's keys the settings do not give. The result is nil when
// nothing is pinned.
func resolveLifetimes(m domain.Manifest, s domain.AppSettings) (map[string]domain.LifetimeConfig, error) {
	names, err := reachableAgents(m)
	if err != nil {
		return nil, err
	}
	var lifetimes map[string]domain.LifetimeConfig
	for _, name := range names {
		life, ok := s.LifetimeFor(name, slices.Contains(m.Roots, name))
		if !ok {
			continue
		}
		if lifetimes == nil {
			lifetimes = make(map[string]domain.LifetimeConfig, len(names))
		}
		// only the keys the settings give: the rest stay the bundle's
		// module's, the stamp merging these over it key by key (K-41)
		lifetimes[name] = life
	}
	return lifetimes, nil
}

// resolveModels pins one model config per agent the session may run: the
// roots and every template reachable through subagents modules. Layers,
// lowest first: base (node flags), settings.model, settings.models[role]
// for an agent on a model role (AppSettings.ModelForRole: the role, else
// the first role down its default chain settings map; none mapped adds
// nothing), the bundle's agent defaults, settings.agents.<name>.model. An agent whose resolved config is
// empty is not pinned: there is nothing to pin, and the adapter falls back
// to its base at activation. The result is nil when nothing is pinned.
func resolveModels(m domain.Manifest, s domain.AppSettings, base domain.ModelConfig, apis []string) (map[string]domain.ModelConfig, error) {
	names, err := reachableAgents(m)
	if err != nil {
		return nil, err
	}
	app := base
	if s.Model != nil {
		app = app.Merge(*s.Model)
	}
	var models map[string]domain.ModelConfig
	for _, name := range names {
		defaults, err := m.Agents[name].ModelDefaults()
		if err != nil {
			return nil, domain.Invalid("malformed model defaults", domain.FieldDetail("agents."+name+".defaults", "format.json", domain.As(err).Details[0].Message))
		}
		cfg := app
		if role := m.Agents[name].Model; role != "" {
			if rc, _, ok := s.ModelForRole(m, role); ok {
				cfg = cfg.Merge(rc)
			}
		}
		cfg = cfg.Merge(defaults)
		if tuning, ok := s.Actors[name]; ok && tuning.Model != nil {
			cfg = cfg.Merge(*tuning.Model)
		}
		if isEmptyModel(cfg) {
			continue
		}
		if err := cfg.CheckResolved("actor."+name+".model", apis...); err != nil {
			return nil, domain.Conflict(CodeAppSettingsConflict, "the app's settings do not resolve to a usable model policy for agent "+name).
				WithDetails(domain.As(err).Details...)
		}
		if models == nil {
			models = make(map[string]domain.ModelConfig, len(names))
		}
		models[name] = cfg
	}
	return models, nil
}

// reachableAgents lists the roots and, transitively, every template their
// subagents modules name, each once, in discovery order. A template the
// bundle does not define is skipped: spawn reports it when it matters.
func reachableAgents(m domain.Manifest) ([]string, error) {
	var names []string
	seen := make(map[string]bool, len(m.Agents))
	queue := append([]string(nil), m.Roots...)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		def, defined := m.Agents[name]
		if seen[name] || !defined {
			continue
		}
		seen[name] = true
		names = append(names, name)
		cfg, ok, err := domain.ModuleConfig[domain.SubagentsConfig](def.Modules, domain.ModuleSubagents)
		if err != nil {
			return nil, domain.Invalid("malformed subagents module", domain.FieldDetail("agents."+name+".modules.subagents", "format.json", domain.As(err).Details[0].Message))
		}
		if ok {
			for _, t := range cfg.Templates {
				queue = append(queue, t.Template)
			}
		}
	}
	return names, nil
}

// namedProviders is the fleet's providers by name when s names any (nil
// when it names none: the catalog is not read).
func namedProviders(ctx context.Context, store catalog.Providers, s domain.AppSettings) (map[string]catalog.Provider, error) {
	if len(catalog.ProviderRefs(s)) == 0 {
		return nil, nil
	}
	all, err := store.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]catalog.Provider, len(all))
	for _, p := range all {
		out[p.Name] = p
	}
	return out, nil
}

// isEmptyModel reports a config with nothing set.
func isEmptyModel(c domain.ModelConfig) bool {
	return c.Provider == "" && c.Model == "" && c.API == "" && c.BaseURL == "" && c.APIKey == "" &&
		c.Temperature == nil && c.TopP == nil && c.MaxTokens == 0 && c.ContextWindow == 0 && c.Reasoning == "" && c.Structured == "" && len(c.Options) == 0 &&
		len(c.Headers) == 0 && len(c.Fallbacks) == 0 && c.Strategy == nil && c.Limits == nil && c.Price == nil
}

// pinned is what a new session runs and where it came from: the revision,
// its release and the build that tags, the parsed manifest, and the
// ingress ("" for the explicit open) with its outbound target (nil: it
// pushes nothing).
type pinned struct {
	revision catalog.Revision
	release  catalog.Release
	build    catalog.Build
	manifest domain.Manifest
	ingress  string
	outbound *domain.OutboundTarget
}

// load reads rev's release, build and manifest.
func (u CreateSession) load(ctx context.Context, app string, rev catalog.Revision) (pinned, error) {
	release, build, err := releaseBuild(ctx, u.Catalog, app, rev.ReleaseVersion)
	if err != nil {
		return pinned{}, err
	}
	manifest, err := domain.ParseManifest(build.Manifest)
	if err != nil {
		return pinned{}, err
	}
	return pinned{revision: rev, release: release, build: build, manifest: manifest}, nil
}

// settingsOf is the settings a revision runs (DefaultSettings of its
// manifest m when it snapshotted none).
func settingsOf(app string, rev catalog.Revision, m domain.Manifest) domain.AppSettings {
	if !rev.HasSettings() {
		return catalog.DefaultSettings(app, m)
	}
	return rev.Settings
}

// resolveIngress picks the revision of a new session, once
// (docs/2026-10-23-design-ingress.md §3.3), in the order of the address:
//
//   - The explicit open (cmd.Revision): only an operator or a service
//     (auth.forbidden otherwise, telling the ingress path; a successor of
//     an explicit open continues on it whoever its creator is), never with
//     an ingress (req.invalid.params), at a root that revision has
//     (not_found.root naming the revision) and, for anyone but Arbor's own
//     machinery, exposes (auth.forbidden, detail root).
//   - Else the ingress (cmd.Ingress, "" is latest): read
//     (not_found.ingress); a private one refuses a caller who is not
//     privileged (auth.forbidden, detail ingress; a schedule's firing is the
//     app's service identity). The revision is chosen from its target
//     among the revisions with the root named (every one when it names
//     none: each exposes one; catalog.Ingress.Pick: a label resolves, a
//     fixed revision is itself, a split draws the caller's cohort, Ramp,
//     over the eligible shares renormalized, §3.4); none eligible is
//     conflict.ingress_root (details ingress, root; not retryable); an
//     internal root refuses anyone but Arbor's own machinery
//     (auth.forbidden, detail root).
//
// The pin carries the ingress the session is stamped with (arbor.ingress;
// the explicit open has none) and its outbound target.
func (u CreateSession) resolveIngress(ctx context.Context, caller domain.Caller, cmd CreateSessionCmd) (pinned, error) {
	app := cmd.App
	latest, err := u.Catalog.GetLabel(ctx, app, catalog.LabelLatest)
	if err != nil {
		if domain.HasCode(err, "not_found") {
			return pinned{}, domain.NotFound("app", app)
		}
		return pinned{}, err
	}
	loaded := map[int]pinned{}
	load := func(n int) (pinned, error) {
		if p, ok := loaded[n]; ok {
			return p, nil
		}
		rev, err := u.Catalog.GetRevision(ctx, app, n)
		if err != nil {
			return pinned{}, err
		}
		p, err := u.load(ctx, app, rev)
		if err != nil {
			return pinned{}, err
		}
		loaded[n] = p
		return p, nil
	}
	base, err := load(latest.Revision)
	if err != nil {
		return pinned{}, err
	}
	anonymousSupported := settingsOf(app, base.revision, base.manifest).AdmitsAnonymous(base.manifest)
	inside := caller.ReachesInternal(u.Dev) || cmd.scheduled
	root := cmd.Root
	// a revision the open may run: one with the root named, exposed unless
	// the caller is Arbor's own (inside)
	has := func(p pinned) bool {
		switch {
		case root == "":
			return true
		case inside:
			return slices.Contains(p.manifest.Roots, root)
		}
		return p.manifest.IsExposedRoot(root)
	}
	var internalOn *pinned // a target revision that has the root, internal

	if cmd.Explicit {
		if !caller.Privileged() && cmd.successorOf == nil {
			why := fmt.Sprintf("only an operator or a service opens a session on an explicit revision; open through an ingress: POST /v1/apps/%s/ingress/{ingress}/sessions", app)
			return pinned{}, domain.As(caller.Identity.Refusal(anonymousSupported, why)).
				WithDetails(domain.Detail{Field: "revision", Code: "privileged", Message: why})
		}
		if cmd.Revision == 0 {
			return pinned{}, domain.Invalid("the explicit open names its revision",
				domain.FieldDetail("revision", "required", "the explicit open names a revision"))
		}
	}
	switch {
	case cmd.Revision < 0:
		return pinned{}, domain.Invalid("invalid revision", domain.FieldDetail("revision", "range", "a revision is a positive integer"))
	case cmd.Revision > 0:
		if cmd.Ingress != "" {
			return pinned{}, domain.Invalid("an open names an ingress or a revision, not both",
				domain.FieldDetail("revision", "one_of", "the ingress chooses the revision; the explicit open names one and no ingress"))
		}
		if !caller.Privileged() && cmd.successorOf == nil {
			why := fmt.Sprintf("only an operator or a service opens a session on an explicit revision; open through an ingress: POST /v1/apps/%s/ingress/{ingress}/sessions", app)
			return pinned{}, domain.As(caller.Identity.Refusal(anonymousSupported, why)).
				WithDetails(domain.Detail{Field: "revision", Code: "privileged", Message: why})
		}
		out, err := load(cmd.Revision)
		if err != nil {
			return pinned{}, err
		}
		if err := rootRefusal(out.manifest, out.revision.Number, root, inside, caller.Identity, anonymousSupported); err != nil {
			return pinned{}, err
		}
		return out, nil
	}

	name := cmd.Ingress
	if name == "" {
		name = catalog.IngressLatest
	}
	ingress, err := u.Catalog.GetIngress(ctx, app, name)
	if err != nil {
		return pinned{}, err
	}
	// the open runs the ingress's target, so its revisions' settings say
	// whether anonymous callers are supported here, as the edge's caller
	// (usecase.Callers.Ingress) says
	if caller.Identity.IsAnonymous() {
		if anonymousSupported, _, err = ingressAdmitsAnonymous(ctx, u.Catalog, app, name); err != nil {
			return pinned{}, err
		}
	}
	ingressDetail := domain.Detail{Field: "ingress", Code: "ingress", Message: "the ingress opened through", Value: name}
	if !caller.OpensThrough(ingress.Public) && !cmd.scheduled {
		why := fmt.Sprintf("ingress %q of app %q is private: only an operator or a service opens through it", name, app)
		return pinned{}, domain.As(caller.Identity.Refusal(anonymousSupported, why)).
			WithDetails(domain.Detail{Field: "ingress", Code: "private", Message: why, Value: name})
	}

	// the revisions the target can yield, labels resolved now; the ones
	// with the root named are eligible
	labels := map[string]int{}
	var eligible []catalog.Revision
	for _, ref := range ingress.Targets() {
		n := ref.Revision
		if ref.Label != "" {
			l, err := u.Catalog.GetLabel(ctx, app, ref.Label)
			switch {
			case domain.HasCode(err, "not_found"):
				continue
			case err != nil:
				return pinned{}, err
			}
			labels[ref.Label], n = l.Revision, l.Revision
		}
		p, err := load(n)
		switch {
		case domain.HasCode(err, "not_found"):
			continue
		case err != nil:
			return pinned{}, err
		}
		if has(p) && !slices.ContainsFunc(eligible, func(r catalog.Revision) bool { return r.Number == n }) {
			eligible = append(eligible, p.revision)
		} else if internalOn == nil && slices.Contains(p.manifest.Roots, root) {
			internalOn = &p
		}
	}
	draw := 0
	if ingress.Normalized().Target.Kind == catalog.IngressSplit {
		draw = u.draw()
	}
	rev, ok := ingress.Pick(draw, labels, eligible)
	if !ok && internalOn != nil {
		// the root is there, internal: the outside's refusal, not a conflict
		return pinned{}, rootRefusal(internalOn.manifest, internalOn.revision.Number, root, inside, caller.Identity, anonymousSupported)
	}
	if !ok {
		why := fmt.Sprintf("ingress %q of app %q yields no revision", name, app)
		if root != "" {
			why = fmt.Sprintf("ingress %q of app %q yields no revision with root %q", name, app, root)
		}
		return pinned{}, domain.Conflict(CodeIngressRoot, why).
			WithDetails(ingressDetail, domain.Detail{Field: "root", Code: "not_defined", Message: "the root named", Value: root}).WithRetryable(false)
	}
	out, err := load(rev.Number)
	if err != nil {
		return pinned{}, err
	}
	if err := rootRefusal(out.manifest, out.revision.Number, root, inside, caller.Identity, anonymousSupported); err != nil {
		return pinned{}, err
	}
	out.ingress, out.outbound = name, ingress.Outbound
	return out, nil
}

// CodeIngressRoot is the refusal of an open through an ingress none of
// whose target revisions has the root named (docs/2026-10-23-design-ingress.md §3.4).
const CodeIngressRoot = "conflict.ingress_root"

// revisionOrLabel reads the revision named (revision > 0), or the one the
// label names now (not_found.revision, not_found.label).
func revisionOrLabel(ctx context.Context, coord interface {
	catalog.Labels
	catalog.Revisions
}, app string, revision int, label string) (catalog.Revision, error) {
	if label != "" {
		l, err := coord.GetLabel(ctx, app, label)
		if err != nil {
			return catalog.Revision{}, err
		}
		revision = l.Revision
	}
	return coord.GetRevision(ctx, app, revision)
}

func (u CreateSession) draw() int {
	if u.Ramp == nil {
		return 0
	}
	return u.Ramp()
}

// Wiretap defaults when the module names no inbound or outbound kinds: the
// source's conversation, seen from both sides; over a subtree, the chatter
// between its children too (§7.3b; inbound: domain.WiretapConfig.InboundKinds).
func defaultWiretapOutbound() []string {
	return []string{"reply", string(domain.KindChildReport)}
}

// resolveModules copies a definition's modules, rewriting the wiretap source
// from an agent name to the root's id and filling in the wiretap defaults.
// The returned config, when non-nil, is the subscription to create. A wiretap
// may only point at a root (nothing else exists when the session is
// created), or at "*": every other root. A source that is an instanced root
// keeps its name (rootIDs has none for it): every instance of it is tapped
// as it opens.
func resolveModules(agent string, defs map[string]json.RawMessage, rootIDs map[string]string, m domain.Manifest) (map[string]json.RawMessage, *domain.WiretapConfig, error) {
	modules := make(map[string]json.RawMessage, len(defs))
	for k, v := range defs {
		modules[k] = append(json.RawMessage(nil), v...)
	}
	cfg, ok, err := domain.ModuleConfig[domain.WiretapConfig](modules, domain.ModuleWiretap)
	if err != nil || !ok {
		return modules, nil, err
	}
	field := "agents." + agent + ".modules.wiretap.source"
	// An instanced source keeps its name: it is resolved to each instance
	// as the instance opens (model.md §4 "Route modes").
	if cfg.Source != domain.WiretapSourceForest && !m.IsInstanced(cfg.Source) {
		id, isRoot := rootIDs[cfg.Source]
		if !isRoot {
			return nil, nil, domain.Invalid("wiretap source must be a root agent",
				domain.FieldDetail(field, "not_root", fmt.Sprintf("wiretap source %q is not a root of this app", cfg.Source)))
		}
		cfg.Source = id
	}
	// An events tap asks for exactly what it lists: no message defaults.
	if len(cfg.Events) == 0 {
		if len(cfg.Outbound) == 0 {
			cfg.Outbound = defaultWiretapOutbound()
		}
		if len(cfg.Inbound) == 0 {
			cfg.Inbound = cfg.InboundKinds()
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, nil, domain.Internal("encode wiretap config", err)
	}
	modules[domain.ModuleWiretap] = raw
	return modules, &cfg, nil
}

func initialState(def domain.AgentDef) json.RawMessage {
	if len(def.InitialState) == 0 {
		return json.RawMessage(`{}`)
	}
	return append(json.RawMessage(nil), def.InitialState...)
}

// resolveGrants turns grant policies into session grants. The creator
// principal is the caller's subject, or for anonymous callers the subject of
// a freshly minted session token, which is returned once.
func (u CreateSession) resolveGrants(ctx context.Context, identity domain.Identity, sessionID string, policies []domain.GrantPolicy, rootIDs map[string]string, m domain.Manifest) ([]domain.Grant, string, error) {
	var token string
	creator := domain.Principal{Kind: domain.PrincipalSubject, Value: identity.Subject}
	if identity.IsAnonymous() {
		minted, err := u.Tokens.MintSessionToken(ctx, sessionID)
		if err != nil {
			return nil, "", domain.Internal("mint session token", err)
		}
		token = minted
		creator.Value = domain.SessionTokenSubject(sessionID)
	}

	grants := make([]domain.Grant, 0, len(policies))
	for i, p := range policies {
		g := domain.Grant{Actions: append([]domain.Action(nil), p.Actions...)}
		switch {
		case p.Principal == domain.PolicyCreator:
			g.Principal = creator
		case domain.IsRolePrincipal(p.Principal):
			g.Principal = domain.Principal{Kind: domain.PrincipalRole, Value: domain.RoleOfPrincipal(p.Principal)}
		default:
			g.Principal = domain.Principal{Kind: domain.PrincipalAudience, Value: string(domain.AudienceOf(p.Principal))}
		}
		if p.Agent != "" && m.IsInstanced(p.Agent) {
			// An instanced root has no id yet: the grant covers its
			// instances, each only for the caller its key names.
			g.Definition, g.Instance = p.Agent, m.Agents[p.Agent].InstanceMode()
		} else if p.Agent != "" {
			id, ok := rootIDs[p.Agent]
			if !ok {
				return nil, "", domain.Invalid("grant must target a root agent",
					domain.FieldDetail(fmt.Sprintf("grants[%d].agent", i), "not_root", fmt.Sprintf("grant target %q is not a root of this app", p.Agent)))
			}
			g.AgentID = id
		}
		grants = append(grants, g)
	}
	return grants, token, nil
}

func copyLabels(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// stampIngress is labels with the ingress the session came through
// (domain.LabelIngress), when it came through one.
func stampIngress(labels map[string]string, ingress string) map[string]string {
	if ingress == "" {
		return labels
	}
	if labels == nil {
		labels = map[string]string{}
	}
	labels[domain.LabelIngress] = ingress
	return labels
}

// hasSupervisor says whether a root of the bundle carries the supervisor module.
func hasSupervisor(m domain.Manifest) bool {
	for _, name := range m.Roots {
		if _, ok := m.Agents[name].Modules[domain.ModuleSupervisor]; ok {
			return true
		}
	}
	return false
}

// participantGrants are the role grants participation implies (model.md §4
// "Participants"; domain.Caller gives every present participant read on
// its own). An app that declares roles: post and tail on each exposed root
// for every role its gate admits (docs/2026-11-06-design-exposure.md D1); an internal
// root grants no one. An app that declares none has one participant, the
// creator, in the implicit role, which every root's gate admits: the role
// holds the creator's session-wide grants (resolved as creatorGrants), so
// the creator's participant — and the identity it is later identified as —
// reads and ends the session as the creator does, and post and tail on
// each exposed root, as an app with roles grants them.
func participantGrants(m domain.Manifest, policies []domain.GrantPolicy, resolved []domain.Grant, creatorRole string, rootIDs map[string]string) []domain.Grant {
	role := func(r string) domain.Principal { return domain.Principal{Kind: domain.PrincipalRole, Value: r} }
	var out []domain.Grant
	if len(m.Session.Roles) == 0 {
		for i, p := range policies {
			if p.Principal != domain.PolicyCreator || i >= len(resolved) || resolved[i].AgentID != "" || resolved[i].Definition != "" {
				continue
			}
			g := resolved[i]
			g.Principal = role(creatorRole)
			g.Actions = append([]domain.Action(nil), g.Actions...)
			out = append(out, g)
		}
	}
	for _, name := range m.ExposedRoots() {
		for _, r := range m.AdmittedRoles(name) {
			g := domain.Grant{Principal: role(r), Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, AgentID: rootIDs[name]}
			if m.IsInstanced(name) {
				// Its instances, each only to the participant its key names
				// (model.md §4 "Route modes").
				g.AgentID, g.Definition, g.Instance = "", name, m.Agents[name].InstanceMode()
			}
			out = append(out, g)
		}
	}
	// A relay a parent spawns is a place people talk (model.md §3 "The
	// relay"): the roles it admits post to and tail every exposed child of
	// its definition.
	names := make([]string, 0, len(m.Agents))
	for name := range m.Agents {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		def := m.Agents[name]
		if !def.Relay || slices.Contains(m.Roots, name) {
			continue
		}
		for _, r := range def.Participants {
			out = append(out, domain.Grant{Principal: role(r), Actions: []domain.Action{domain.ActionPost, domain.ActionTail}, Definition: name})
		}
	}
	return out
}

// recordOverlay is params with the open's overlay and until recorded
// (params.overlay, params.until): what they changed is already pinned
// (plan, pinPrompts); params unchanged when the open has neither.
func recordOverlay(o domain.Overlay, until domain.Until, params json.RawMessage) (json.RawMessage, error) {
	var err error
	if !o.Empty() {
		if params, err = withParam(params, "overlay", o); err != nil {
			return nil, err
		}
	}
	if until.Set() {
		if params, err = withParam(params, "until", until); err != nil {
			return nil, err
		}
	}
	return params, nil
}

// pinPool pins the session's pool on its budget policy (params.budget.
// session_micros): the creator's budget, else the settings' default, which
// the loop and the door read back as BudgetConfig.Pool. No pool and no
// policy pin nothing; params that are not an object are left alone.
func pinPool(params json.RawMessage, pool int64) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(params) > 0 && json.Unmarshal(params, &obj) != nil {
		return params, nil
	}
	var cfg domain.BudgetConfig
	raw, had := obj["budget"]
	if had && json.Unmarshal(raw, &cfg) != nil {
		return params, nil
	}
	if !had && pool <= 0 {
		return params, nil
	}
	cfg.SessionMicros = pool
	enc, err := json.Marshal(cfg)
	if err != nil {
		return nil, domain.Internal("encode the pinned budget", err)
	}
	obj["budget"] = enc
	out, err := json.Marshal(obj)
	if err != nil {
		return nil, domain.Internal("encode session params", err)
	}
	return out, nil
}
