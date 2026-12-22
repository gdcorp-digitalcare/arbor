package memory

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Drafts (catalog.Drafts) and PublishDraft under the store's one lock: the
// publish reads, decides (catalog.PlanDraftPublish), checks each internal
// write's stage, and applies nothing until every stage has passed.

// cloneDraft deep-copies a draft through JSON, as the SQL stores keep it.
func cloneDraft(d catalog.Draft) catalog.Draft {
	raw, err := json.Marshal(d)
	if err != nil {
		panic(fmt.Sprintf("catalog memory: encode draft: %v", err)) // plain data
	}
	var out catalog.Draft
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("catalog memory: decode draft: %v", err))
	}
	return out
}

// newest is the app's newest revision; ok false when it has none. The
// caller holds the lock.
func (s *Store) newest(app string) (catalog.Revision, bool) {
	n := 0
	for k := range s.revisions[app] {
		n = max(n, k)
	}
	r, ok := s.revisions[app][n]
	return r, ok
}

func (s *Store) GetDraft(ctx context.Context, app string) (catalog.Draft, error) {
	if err := s.enter(ctx, "GetDraft"); err != nil {
		return catalog.Draft{}, err
	}
	defer s.mu.Unlock()
	d, ok := s.drafts[app]
	if !ok {
		return catalog.Draft{}, catalog.DraftNotFound(app)
	}
	return cloneDraft(d), nil
}

func (s *Store) PutDraft(ctx context.Context, d catalog.Draft) (catalog.Draft, error) {
	d = catalog.MicroDraft(d)
	if err := s.enter(ctx, "PutDraft"); err != nil {
		return catalog.Draft{}, err
	}
	defer s.mu.Unlock()
	newest, _ := s.newest(d.App)
	if err := catalog.CheckDraftBase(d, s.settingsVersion(d.App), newest.Number); err != nil {
		return catalog.Draft{}, err
	}
	d.Version = s.drafts[d.App].Version + 1
	if s.drafts == nil {
		s.drafts = map[string]catalog.Draft{}
	}
	s.drafts[d.App] = cloneDraft(d)
	return cloneDraft(d), nil
}

func (s *Store) DeleteDraft(ctx context.Context, app string) (bool, error) {
	if err := s.enter(ctx, "DeleteDraft"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	_, ok := s.drafts[app]
	delete(s.drafts, app)
	return ok, nil
}

func (s *Store) PublishDraft(ctx context.Context, cmd catalog.PublishDraftCmd) (catalog.Revision, error) {
	cmd.CreatedAt = catalog.Micro(cmd.CreatedAt)
	const op = "PublishDraft"
	if err := s.enter(ctx, op); err != nil {
		return catalog.Revision{}, err
	}
	defer s.mu.Unlock()
	app := cmd.Draft.App
	read := catalog.PublishRead{RevisionExists: func(n int) bool { _, ok := s.revisions[app][n]; return ok }, Ingresses: s.appIngresses(app)}
	if d, ok := s.drafts[app]; ok {
		c := cloneDraft(d)
		read.Stored = &c
	}
	docs := make([]catalog.SettingsDoc, 0, len(s.settings[app]))
	for _, d := range s.settings[app] {
		docs = append(docs, d)
	}
	read, err := catalog.ReadSettingsForPublish(read, app, docs)
	if err != nil {
		return catalog.Revision{}, err
	}
	if r, ok := s.newest(app); ok {
		read.Newest = &r
	}
	_, read.HasRelease = s.releases[app][cmd.Release]
	plan, err := catalog.PlanDraftPublish(cmd, read)
	if err != nil {
		return catalog.Revision{}, err
	}

	if plan.WriteSettings {
		if err := s.stage(ctx, op, catalog.StageSettings); err != nil {
			return catalog.Revision{}, err
		}
	}
	var rev catalog.Revision
	if plan.Mint {
		if err := s.stage(ctx, op, catalog.StageRevision); err != nil {
			return catalog.Revision{}, err
		}
		if cmd.Key != "" {
			for _, held := range s.revisions[app] {
				if held.PublishKey == cmd.Key {
					return catalog.Revision{}, domain.ErrIdempotencyKey()
				}
			}
		}
		var reqs []domain.Detail
		if len(cmd.Requirements) > 0 {
			reqs = append(reqs, cmd.Requirements...)
		}
		rev = catalog.Revision{App: app, Number: plan.Number, ReleaseVersion: cmd.Release, SettingsVersion: plan.Settings.Version,
			Settings: cloneSettings(plan.Settings), Requirements: reqs, Note: cmd.Note, CreatedAt: cmd.CreatedAt, CreatedBy: cmd.CreatedBy, PublishKey: cmd.Key}
	} else {
		rev = copyRevision(s.revisions[app][plan.Number])
	}
	if len(plan.Moves)+len(plan.Removes) > 0 {
		if err := s.stage(ctx, op, catalog.StageLabel); err != nil {
			return catalog.Revision{}, err
		}
	}
	if len(plan.Ingresses) > 0 {
		if err := s.stage(ctx, op, catalog.StageIngress); err != nil {
			return catalog.Revision{}, err
		}
	}
	if err := s.stage(ctx, op, catalog.StageDraft); err != nil {
		return catalog.Revision{}, err
	}

	if plan.WriteSettings {
		s.putDoc(plan.Overrides)
	}
	if plan.Mint {
		if s.revisions[app] == nil {
			s.revisions[app] = map[int]catalog.Revision{}
		}
		s.revisions[app][rev.Number] = copyRevision(rev)
		s.bringLatest(app, rev.CreatedBy, rev.CreatedAt)
	}
	for _, l := range plan.Moves {
		s.labels[app+"/"+l.Label] = l
	}
	for _, label := range plan.Removes {
		delete(s.labels, app+"/"+label)
	}
	for _, w := range plan.Ingresses {
		s.writeIngress(w)
	}
	delete(s.drafts, app)
	return copyRevision(rev), nil
}
