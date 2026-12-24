package boundaries

import (
	"reflect"
	"testing"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/connections"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/schedules"
)

// Placement (docs/2026-11-07-design-placement.md §3): what a store that routes by
// placement needs of every store interface, pinned as the import rules
// are.
//
// §3.1. Every method of the kernel's store (domain.CoordinationStore's
// eight interfaces), the catalog's, the directory's and each module's
// store is in one class below; a method in none (a new one) fails the
// test, and so does a listed name that is no method (a removed one):
//
//   - routed: its arguments name its placement. Every id the kernel mints
//     for a session carries the session's placement (domain.PlacedID): the
//     session's own, its actors' and its bindings', so a session id, an
//     actor id, a binding id, or a struct carrying one (a Session, a
//     Message, a fork's origin, an import's new id, a stream query, a
//     snapshot query, an instance's agent, a commit's actor) routes; a
//     lifecycle call is named by its session and its row id; a module row
//     by its session, or its app and partition;
//   - loop: a per-handle loop or a scatter read, run on every handle and
//     merged (the written list of §3.1; §3.5, §3.6);
//   - central: a plane read whole and never placed: the catalog, the
//     directory, the schedules' and the quality module's rows (an app's, §2).
//
// §3.5 (a statement, for now). The per-handle loops are correct when run
// once per handle: the sweep, the due-claim scan and the watches hold no
// cross-handle state, and a node runs one of each per handle it serves
// (store/routed runs them so under coordtest and the runtime's fault
// tests).
//
// §3.6 (a statement, for now). A read that spans placements is a scatter
// and a merge at the use case or the router, never a join: the session
// listing, stats by app, the partition listing, the operator's session read.
const (
	routedClass  = "routed"
	loopClass    = "loop"
	centralClass = "central"
)

// kernelClasses classes domain.CoordinationStore's 45 methods (and the
// embedded ActorLedgers').
var kernelClasses = map[string]string{
	// Sessions
	"CreateSession": routedClass, "GetSession": routedClass, "ForkSession": routedClass, "ImportSession": routedClass,
	"FindSessions": loopClass, "TallySessions": loopClass, "ListPartitions": loopClass, "SetCaps": routedClass, "TerminateSession": routedClass,
	"ArchiveSession": routedClass, "DeleteSession": routedClass,
	"OwedLifecycleCalls": routedClass, // a session's; "" (every session's) is a loop
	"DeferLifecycleCall": routedClass, "AckLifecycleCall": routedClass, "AdvanceClock": routedClass,
	"MarkPartitionErasing": loopClass, // every handle: the router holds no placer, a partition's placement is not its own to derive
	// Actors
	"ListAgents": routedClass, "GetAgent": routedClass, "EnsureRootInstance": routedClass,
	"TerminateSubtree": routedClass, "KillSubtree": routedClass, "Sweep": loopClass,
	// Participants
	"JoinParticipant": routedClass, "LeaveParticipant": routedClass, "IdentifyParticipant": routedClass,
	// Inbox
	"InsertMessage": routedClass, "PeekDue": routedClass, "MessageByID": routedClass,
	// Bindings
	"ListBindings": routedClass, "StreamBacklog": routedClass, // a session's; "" (the re-pump's) is a loop
	"MarkDelivered": routedClass, "OutsideSince": routedClass,
	// Claims
	"ClaimAgent": routedClass, "ClaimDue": loopClass, "RenewLeases": routedClass, "ReleaseLease": routedClass,
	"WatchWork": loopClass, "WatchEvict": loopClass,
	// Steps
	"CommitStep": routedClass, "AppendEvents": routedClass, "LoadSteps": routedClass,
	// Ledger
	"LedgerSince": routedClass, "LedgerEvents": routedClass, "SessionSnapshot": routedClass,
	"ActorLedger": routedClass,
}

// sessionCarriers are the argument types that carry a session (a routed kernel
// method's first argument after the context, when it is not the id).
var sessionCarriers = map[reflect.Type]bool{
	reflect.TypeOf(domain.Session{}): true, reflect.TypeOf(domain.ForkCmd{}): true, reflect.TypeOf(domain.ImportCmd{}): true,
	reflect.TypeOf(domain.Message{}): true, reflect.TypeOf(domain.StreamQuery{}): true, reflect.TypeOf(domain.SnapshotQuery{}): true,
	reflect.TypeOf(domain.RootInstance{}): true, reflect.TypeOf(domain.StepCommit{}): true,
}

func centralAll(t reflect.Type) map[string]string {
	out := map[string]string{}
	for i := 0; i < t.NumMethod(); i++ {
		out[t.Method(i).Name] = centralClass
	}
	return out
}

func TestEveryStoreMethodIsRoutedLoopedOrCentral(t *testing.T) {
	type storeClasses struct {
		name  string
		typ   reflect.Type
		class map[string]string
	}
	stores := []storeClasses{
		{"domain.CoordinationStore", reflect.TypeOf((*domain.CoordinationStore)(nil)).Elem(), kernelClasses},
		{"memory.Store", reflect.TypeOf((*memory.Store)(nil)).Elem(), map[string]string{
			"Put": routedClass, "Delete": routedClass, "Get": routedClass, // a Ref: its session, or its app and partition
			"List":          loopClass,                               // a Filter over sessions, partitions and the app
			"DeleteSession": routedClass, "CopySession": routedClass, // a fork's: its origin's placement
			"DeletePartition": routedClass, // its app and partition, as artifacts' DeleteScope
			// the consistency checker's sweep (the (app, session) pairs, in order, past a
			// cursor: a router merges the handles' pages) and read (a session's)
			"SessionsAfter": loopClass, "SessionRows": routedClass,
		}},
		{"artifacts.Store", reflect.TypeOf((*artifacts.Store)(nil)).Elem(), map[string]string{
			"Put": routedClass, "Delete": routedClass, "Get": routedClass, "Versions": routedClass, // an ID: its scope's session, or the app and partition
			"List":          loopClass, // a Filter over scopes
			"DeleteSession": routedClass, "DeleteScope": routedClass, "CopySession": routedClass,
			// the consistency checker's sweep (the session scopes, in order, past a
			// cursor: a router merges the handles' pages) and read (a session's)
			"SessionScopesAfter": loopClass, "SessionRows": routedClass,
		}},
		{"outbound.Store", reflect.TypeOf((*outbound.Store)(nil)).Elem(), map[string]string{
			"Open": routedClass, "Claim": routedClass, "Advance": routedClass, "Fail": routedClass, "Close": routedClass,
			"Finish": routedClass, "Attempts": routedClass, "DeleteSession": routedClass, "Remove": routedClass,
			"Cursors": loopClass, // every cursor not done (Session ""), the delivery loop's
			// across sessions, grouped by app and ingress (views/attention): a
			// scatter whose groups a router merges by summing
			"DeadLetters": loopClass,
			// the consistency checker's sweep: the sessions that hold a cursor, in
			// session order, past a cursor; a router merges the handles' pages
			"SessionsAfter": loopClass,
		}},
		{"coding.Store", reflect.TypeOf((*coding.Store)(nil)).Elem(), map[string]string{
			// a workspace's row is its actor's (the actor id carries the
			// session's placement), and a Workspace carries its actor
			"Create": routedClass, "Get": routedClass, "Materialize": routedClass, "SetHead": routedClass, "SetLeftOut": routedClass,
			"Close": routedClass, "Prune": routedClass, "Delete": routedClass,
			"List": routedClass, "DeleteSession": routedClass, // a session's
			// a host's placement and its lease are the workspace actor's row
			"SetHost": routedClass, "Attend": routedClass, "Release": routedClass,
			"Hosts":  loopClass, // the sweep: every host due, on every handle
			"Closed": loopClass, // the prune pass: every closed row, on every handle
			"Held":   loopClass, // a node's start: the rows it holds, on every handle
			// an approval is its session's
			"RememberApproval": routedClass, "Approval": routedClass,
			// the environment is the deployment's: one id, not any placement's
			"Environment": centralClass,
			// a held wait is its workspace actor's (host.Store)
			"AddWait": routedClass, "ListWaits": routedClass, "RemoveWaits": routedClass, "DeleteActor": routedClass,
			"RecordCall": routedClass,                                                                                                             // a call is its actor's: the record is kept where the actor's rows are
			"EndCall":    routedClass,                                                                                                             // by the actor, as the record is
			"OweDestroy": loopClass, "DueDestroys": loopClass, "DestroyAttempted": loopClass, "DestroyDone": loopClass, "OwedDestroys": loopClass, // a debt is the node's: asked on every handle, cleared on every handle
			"ForgetCalls": loopClass, // the prune's pass: every record past its keep, on every handle
			"DueWaits":    loopClass, // the watcher's tick: every wait past its deadline, on every handle
			// the consistency checker's sweep and read: the sessions the rows name, in
			// session order, past a cursor (a router merges the handles' pages); a
			// session's rows are its own
			"SessionsAfter": loopClass, "SessionRows": routedClass,
		}},
		// central: an app's rows (docs/2026-11-07-design-placement.md §2), and the planes
		{"schedules.Store", reflect.TypeOf((*schedules.Store)(nil)).Elem(), centralAll(reflect.TypeOf((*schedules.Store)(nil)).Elem())},
		{"quality.Store", reflect.TypeOf((*quality.Store)(nil)).Elem(), centralAll(reflect.TypeOf((*quality.Store)(nil)).Elem())},
		// a holder's (an app's, a partition's, a person's across sessions)
		{"connections.Store", reflect.TypeOf((*connections.Store)(nil)).Elem(), centralAll(reflect.TypeOf((*connections.Store)(nil)).Elem())},
		{"catalog.Store", reflect.TypeOf((*catalog.Store)(nil)).Elem(), centralAll(reflect.TypeOf((*catalog.Store)(nil)).Elem())},
		{"directory.Store", reflect.TypeOf((*directory.Store)(nil)).Elem(), centralAll(reflect.TypeOf((*directory.Store)(nil)).Elem())},
	}
	for _, s := range stores {
		methods := map[string]reflect.Method{}
		for i := 0; i < s.typ.NumMethod(); i++ {
			m := s.typ.Method(i)
			methods[m.Name] = m
			switch s.class[m.Name] {
			case routedClass, loopClass, centralClass:
			default:
				t.Errorf("%s.%s is in no class: say how a store routing by placement routes it (routed, loop or central; docs/2026-11-07-design-placement.md §3.1)", s.name, m.Name)
			}
		}
		for name := range s.class {
			if _, ok := methods[name]; !ok {
				t.Errorf("%s has no method %s: take it off the list", s.name, name)
			}
		}
		if s.name != "domain.CoordinationStore" {
			continue
		}
		// a routed kernel method names its placement first: an id (a
		// session's, an actor's, a binding's) or a struct carrying one
		for name, m := range methods {
			if s.class[name] != routedClass {
				continue
			}
			arg := m.Type.In(1) // In(0) is the context
			if arg.Kind() != reflect.String && !sessionCarriers[arg] {
				t.Errorf("%s.%s is routed, but its first argument (%s) is neither an id nor a type that carries one", s.name, name, arg)
			}
		}
	}

}
