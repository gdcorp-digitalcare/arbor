package usecase

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// PartitionNotes is how many notes each partition of an app holds and when
// one was last written: the memory module's, when the node has it
// (docs/2026-10-04-design-resource.md §3). The root package adapts the module to it;
// the use cases never import a module.
type PartitionNotes interface {
	PartitionNotes(ctx context.Context, app string) ([]PartitionNoteCount, error)
}

// PartitionNoteCount is one partition's notes.
type PartitionNoteCount struct {
	Partition string
	Notes     int
	LastAt    time.Time
}

// ListPartitions is an app's partitions as an operator lists them (model.md
// §2 "The hierarchy"): every value a session or a note names, with its
// session counts, last activity, and note count. A partition with notes
// and no session yet is listed too.
type ListPartitions struct {
	Coord domain.Sessions
	Notes PartitionNotes // nil: no note counts
	// Catalog is where Mode reads the latest release's manifest; nil:
	// no mode.
	Catalog catalog.Store
}

// Do runs the query.
func (u ListPartitions) Do(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	if strings.TrimSpace(app) == "" {
		return nil, domain.Invalid("app is required", domain.FieldDetail("app", "required", "app is required"))
	}
	parts, err := u.Coord.ListPartitions(ctx, app)
	if err != nil {
		return nil, err
	}
	if u.Notes == nil {
		return claimed(ctx, parts), nil
	}
	notes, err := u.Notes.PartitionNotes(ctx, app)
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	for i, p := range parts {
		at[p.Partition] = i
	}
	for _, n := range notes {
		if n.Partition == "" {
			continue
		}
		i, ok := at[n.Partition]
		if !ok {
			parts = append(parts, domain.PartitionSummary{Partition: n.Partition})
			i = len(parts) - 1
			at[n.Partition] = i
		}
		parts[i].Notes += n.Notes
		if n.LastAt.After(parts[i].LastActivity) {
			parts[i].LastActivity = n.LastAt
		}
	}
	return claimed(ctx, parts), nil
}

// claimed is the listing sorted, narrowed to the caller's partition when
// its token carries a partition claim (domain.Identity.StandsIn): an
// operator bound to a partition lists that one alone.
func claimed(ctx context.Context, parts []domain.PartitionSummary) []domain.PartitionSummary {
	if id := domain.IdentityFrom(ctx); id.Partition != "" {
		out := parts[:0]
		for _, p := range parts {
			if id.StandsIn(p.Partition) == nil {
				out = append(out, p)
			}
		}
		parts = out
	}
	sortPartitions(parts)
	return parts
}

// Mode is the partition mode the app's latest release declares (many,
// one, once; model.md §2.1), "" when it declares no partition or has no
// release: what an operator's listing shows beside the partitions.
func (u ListPartitions) Mode(ctx context.Context, app string) (domain.PartitionMode, error) {
	if u.Catalog == nil {
		return "", nil
	}
	release, ok, err := latestRelease(ctx, u.Catalog, app)
	if err != nil || !ok {
		return "", err
	}
	_, b, err := releaseBuild(ctx, u.Catalog, app, release)
	if err != nil {
		return "", err
	}
	m, err := domain.ParseManifest(b.Manifest)
	if err != nil {
		return "", err
	}
	return m.PartitionModeOf(), nil
}

func sortPartitions(ps []domain.PartitionSummary) {
	sort.Slice(ps, func(i, j int) bool { return ps[i].Partition < ps[j].Partition })
}
