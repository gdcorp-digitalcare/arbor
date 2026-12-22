package catalog

import (
	"fmt"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// ScheduleRequirement is one schedule the bundle declares
// (Manifest.Schedules) against the environment's setting
// (AppSettings.Schedules, docs/2026-10-04-design-resource.md §6): its spec, where it
// posts (PartitionSource "bundle" or "settings"; "" for an app with no
// partition, or none yet), the overlap rule, paused, and whether it is
// armed. An unarmed schedule is the environment's choice, never a block:
// Reason says why, Missing names the setting it lacks ("spec",
// "partition"; "" when it is the node's module it lacks).
type ScheduleRequirement struct {
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	Spec            string `json:"spec,omitempty"`
	Partition       string `json:"partition,omitempty"`
	PartitionSource string `json:"partition_source,omitempty"`
	Overlap         string `json:"overlap"`
	Paused          bool   `json:"paused"`
	Armed           bool   `json:"armed"`
	Reason          string `json:"reason,omitempty"`
	Missing         string `json:"missing,omitempty"`
}

// scheduleRequirements is every declared schedule against s; caps is the
// node's modules (nil: unknown, none absent).
func scheduleRequirements(m domain.Manifest, s domain.AppSettings, caps []string) []ScheduleRequirement {
	scheds := domain.SchedulesOf(m, s)
	out := make([]ScheduleRequirement, 0, len(scheds))
	absent := caps != nil && !slices.Contains(caps, domain.SchedulesModule)
	for _, sc := range scheds {
		r := ScheduleRequirement{Name: sc.Name, Description: sc.Description, Spec: sc.Spec, Partition: sc.Partition, PartitionSource: sc.PartitionSource,
			Overlap: sc.Overlap, Paused: sc.Paused, Armed: sc.Armed, Reason: sc.Reason, Missing: sc.Missing}
		if absent && r.Armed {
			r.Armed, r.Reason = false, "this node has no schedules module: nothing here fires it"
		}
		out = append(out, r)
	}
	return out
}

// scheduleMissingDetails are the schedules the environment gave a spec but
// that cannot fire: a partitioned app's schedule with no partition. A
// warning (RequirementWarnings, CheckRevision), never a block: a session
// runs without it. A schedule with no spec is the environment's choice and
// warns nothing.
func scheduleMissingDetails(reqs []ScheduleRequirement) []domain.Detail {
	var out []domain.Detail
	for _, r := range reqs {
		if r.Missing == "partition" {
			out = append(out, domain.FieldDetail("schedule."+r.Name+".partition", "required",
				fmt.Sprintf("schedule %s has a spec but no partition: the app is partitioned and the declaration leaves it to the environment", r.Name)))
		}
	}
	return out
}

// scheduleWarnings are what an operator should look at of the schedules
// (CheckRevision): a setting for a schedule the release does not declare,
// and one that has a spec but cannot fire.
func scheduleWarnings(m domain.Manifest, s domain.AppSettings, reqs []ScheduleRequirement) []domain.Detail {
	var out []domain.Detail
	for _, name := range sortedKeys(s.Schedules) {
		if _, ok := m.Schedules[name]; !ok {
			out = append(out, domain.FieldDetail("schedule."+name, CodeUnused, fmt.Sprintf("schedule %q has a setting but the release declares no such schedule", name)))
		}
	}
	return append(out, scheduleMissingDetails(reqs)...)
}
