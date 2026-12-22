package memory

import (
	"context"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- labels -----------------------------------------------------------------

func (s *Store) PutLabel(ctx context.Context, l catalog.Label) error {
	l = catalog.MicroLabel(l)
	if err := s.enter(ctx, "PutLabel"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	s.labels[l.App+"/"+l.Label] = l
	return nil
}

func (s *Store) DeleteLabel(ctx context.Context, app, label string) (bool, error) {
	if err := s.enter(ctx, "DeleteLabel"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	key := app + "/" + label
	_, ok := s.labels[key]
	delete(s.labels, key)
	return ok, nil
}

func (s *Store) GetLabel(ctx context.Context, app, label string) (catalog.Label, error) {
	if err := s.enter(ctx, "GetLabel"); err != nil {
		return catalog.Label{}, err
	}
	defer s.mu.Unlock()
	l, ok := s.labels[app+"/"+label]
	if !ok {
		return catalog.Label{}, domain.NotFound("label", app+"/"+label)
	}
	return l, nil
}

func (s *Store) ListLabels(ctx context.Context, app string) ([]catalog.Label, error) {
	if err := s.enter(ctx, "ListLabels"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.Label{}
	for _, l := range s.labels {
		if app == "" || l.App == app {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}
