package usecase_test

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/usecase"
)

// A list on a console view is [] when it is empty, present, never left out
// (docs/2026-11-08-design-console-views.md §1: the console counts entries): no list field of
// the third pass's views is tagged omitempty but the few below, each a
// part that is absent for a reason a list's emptiness would not say.
func TestTheViewsListsAreNeverLeftOut(t *testing.T) {
	roots := []any{usecase.SessionLedgerView{}, usecase.SessionActivityView{}, usecase.SessionChat{}, usecase.SessionDiagnostics{}, usecase.DiagTrace{}, usecase.SessionActorView{},
		usecase.SessionQualityView{}, usecase.AppSessionsView{}, usecase.EnvApps{}, usecase.EnvNodes{}, usecase.EnvSpend{}, usecase.EnvSettings{},
		usecase.AppDeployments{}, usecase.AppSpend{}, usecase.RevisionsView{}, usecase.RevisionCompareView{}, usecase.AppSettingsView{}}
	allowed := map[string]string{
		"LedgerGrade.Actors":      "absent: the grade's slice is the whole session, not a slice of no actors",
		"ActorInbox.Messages":     "absent on the tree's row, whose inbox is its count only; [] on the actor's page",
		"ActorInbox.Refuses":      "absent on the tree's row, whose inbox is its count only; [] on the actor's page",
		"SessionActorView.Series": "a ledger reader's part: absent for anyone else, [] for a reader",
		"SessionActorView.Caps":   "a ledger reader's part: absent for anyone else, [] for a reader",
		"EnvIdentity.Attributes":  "a map of the identity's attributes, not a list",
		"EnvTunable.Enum":         "absent: the tunable is not an enum (an empty enum would admit nothing)",
		"SessionActor.Steps":      "view/topology's part (recent): absent on the views that do not read the steps",
		"ActorSays.WaitingOn":     "absent: the actor waits on no join (a join's children is a list that is never empty)",
		"AttentionItem.Nodes":     "a node's, a provider's or a store's item's part: absent on the other kinds",
		"AttentionItem.Values":    "a tunable_drift item's part, every node's value: absent on the other kinds",
		"AttentionItem.Models":    "an unpriced item's part, never empty (no calls counted, no item): absent on the other kinds",
		"Act.Output":              "an asked act's part, the served call's output lines: absent on every other act and a call with no output",
		"Act.Children":            "a waited act's part: absent on the other kinds",
		"Act.Missing":             "a waited act's part when it timed out: absent on the other kinds and a join that was met",
		"ActRefs.HTTP":            "absent when the act's step made no HTTP call",
		"Act.Timers":              "the act whose step set a timer of its own: absent on every other act",
		"Activity.Expecting":      "a replied activity still open on a child's report or an actor's call: absent on every other activity",
		"Act.Calls":               "a said act's part, the tools its model call chose: absent on every other act and on a response that chose none",
		"Act.Batch":               "a crashed act's part, the batch its turn held: absent on every other act and a crash recorded by the resuming turn",
		"ActivityFailure.Details": "a limit at the edge's part, the provider's details: absent on every other failure",
		"ActorPark.Details":       "a limit at the edge's part, the provider's details: absent on every other park",
		"SessionNeed.Details":     "a limit at the edge's part, the provider's details: absent on every other need",
	}
	pkg := reflect.TypeOf(usecase.SessionLedgerView{}).PkgPath()
	seen := map[reflect.Type]bool{}
	var found []string
	var walk func(ty reflect.Type)
	walk = func(ty reflect.Type) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || ty.PkgPath() != pkg || seen[ty] {
			return
		}
		seen[ty] = true
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			if !f.IsExported() {
				continue
			}
			k := f.Type.Kind()
			if (k == reflect.Slice || k == reflect.Map) && f.Type.Elem().Kind() != reflect.Uint8 && strings.Contains(f.Tag.Get("json"), ",omitempty") {
				name := ty.Name() + "." + f.Name
				if _, ok := allowed[name]; !ok {
					found = append(found, name)
				}
			}
			walk(f.Type)
		}
	}
	for _, r := range roots {
		walk(reflect.TypeOf(r))
	}
	sort.Strings(found)
	assert.Empty(t, found, "a list left out when empty")
}
