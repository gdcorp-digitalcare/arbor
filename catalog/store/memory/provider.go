package memory

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- providers --------------------------------------------------------------

// Providers are kept as their JSON body, as the SQL stores keep them: a
// caller's later edit never reaches the store, and a reader's copy is its
// own.

func (s *Store) PutProvider(ctx context.Context, p catalog.Provider) error {
	p = catalog.MicroProvider(p)
	if err := s.enter(ctx, "PutProvider"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	body, err := json.Marshal(p)
	if err != nil {
		return domain.Internal("encode provider", err)
	}
	s.providers[p.Name] = body
	return nil
}

func (s *Store) GetProvider(ctx context.Context, name string) (catalog.Provider, error) {
	if err := s.enter(ctx, "GetProvider"); err != nil {
		return catalog.Provider{}, err
	}
	defer s.mu.Unlock()
	body, ok := s.providers[name]
	if !ok {
		return catalog.Provider{}, catalog.ProviderNotFound(name)
	}
	return decodeProvider(body)
}

func (s *Store) ListProviders(ctx context.Context) ([]catalog.Provider, error) {
	if err := s.enter(ctx, "ListProviders"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.providers))
	for name := range s.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]catalog.Provider, 0, len(names))
	for _, name := range names {
		p, err := decodeProvider(s.providers[name])
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Store) DeleteProvider(ctx context.Context, name string) (bool, error) {
	if err := s.enter(ctx, "DeleteProvider"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	_, ok := s.providers[name]
	delete(s.providers, name)
	return ok, nil
}

func decodeProvider(body []byte) (catalog.Provider, error) {
	var p catalog.Provider
	if err := json.Unmarshal(body, &p); err != nil {
		return catalog.Provider{}, domain.Internal("decode provider", err)
	}
	return p, nil
}
