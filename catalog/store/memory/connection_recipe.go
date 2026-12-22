package memory

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ---- connection recipes -----------------------------------------------------

// Recipes are kept as their JSON body, as the SQL stores keep them.

func (s *Store) PutConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) error {
	r = catalog.MicroRecipe(r)
	if err := s.enter(ctx, "PutConnectionRecipe"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	body, err := json.Marshal(r)
	if err != nil {
		return domain.Internal("encode connection recipe", err)
	}
	s.recipes[r.Name] = body
	return nil
}

func (s *Store) AddConnectionRecipe(ctx context.Context, r catalog.ConnectionRecipe) (bool, error) {
	r = catalog.MicroRecipe(r)
	if err := s.enter(ctx, "AddConnectionRecipe"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	if _, ok := s.recipes[r.Name]; ok {
		return false, nil
	}
	body, err := json.Marshal(r)
	if err != nil {
		return false, domain.Internal("encode connection recipe", err)
	}
	s.recipes[r.Name] = body
	return true, nil
}

func (s *Store) GetConnectionRecipe(ctx context.Context, name string) (catalog.ConnectionRecipe, error) {
	if err := s.enter(ctx, "GetConnectionRecipe"); err != nil {
		return catalog.ConnectionRecipe{}, err
	}
	defer s.mu.Unlock()
	body, ok := s.recipes[name]
	if !ok {
		return catalog.ConnectionRecipe{}, domain.RecipeNotFound(name)
	}
	return decodeRecipe(body)
}

func (s *Store) ListConnectionRecipes(ctx context.Context) ([]catalog.ConnectionRecipe, error) {
	if err := s.enter(ctx, "ListConnectionRecipes"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.recipes))
	for name := range s.recipes {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]catalog.ConnectionRecipe, 0, len(names))
	for _, name := range names {
		r, err := decodeRecipe(s.recipes[name])
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Store) DeleteConnectionRecipe(ctx context.Context, name string) (bool, error) {
	if err := s.enter(ctx, "DeleteConnectionRecipe"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	_, ok := s.recipes[name]
	delete(s.recipes, name)
	return ok, nil
}

func decodeRecipe(body []byte) (catalog.ConnectionRecipe, error) {
	var r catalog.ConnectionRecipe
	if err := json.Unmarshal(body, &r); err != nil {
		return catalog.ConnectionRecipe{}, domain.Internal("decode connection recipe", err)
	}
	return r, nil
}
