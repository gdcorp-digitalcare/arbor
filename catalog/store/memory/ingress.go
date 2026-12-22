package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
)

// ---- ingresses ----------------------------------------------------------------

// clone is a deep copy through JSON, as the SQL stores keep a row: a
// caller's later edit of what it put or read never reaches the store.
func clone[T any](v T) T {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("catalog memory: encode %T: %v", v, err)) // plain data
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("catalog memory: decode %T: %v", v, err))
	}
	return out
}

func ingressKey(app, name string) string { return app + "/" + name }

// writeIngress applies one ingress write and appends its log row, its Seq
// one past the ingress's last; the caller holds the lock.
func (s *Store) writeIngress(w catalog.IngressWrite) {
	key := ingressKey(w.Move.App, w.Move.Name)
	if w.After != nil {
		s.ingresses[key] = clone(*w.After)
	} else {
		delete(s.ingresses, key)
	}
	m := clone(w.Move)
	m.Seq = len(s.ingressLog[key]) + 1
	s.ingressLog[key] = append(s.ingressLog[key], m)
}

// bringLatest writes app's latest ingress when it has none: the rule of a
// minted revision (catalog.Ingresses). The caller holds the lock.
func (s *Store) bringLatest(app, by string, at time.Time) {
	if _, ok := s.ingresses[ingressKey(app, catalog.IngressLatest)]; ok {
		return
	}
	s.writeIngress(catalog.LatestIngressWrite(app, by, at))
}

// appIngresses is app's stored ingresses by name; the caller holds the
// lock.
func (s *Store) appIngresses(app string) map[string]catalog.Ingress {
	out := map[string]catalog.Ingress{}
	for _, in := range s.ingresses {
		if in.App == app {
			out[in.Name] = clone(in)
		}
	}
	return out
}

func (s *Store) PutIngress(ctx context.Context, in catalog.Ingress) error {
	in = catalog.MicroIngress(in)
	if err := in.Validate(); err != nil {
		return err
	}
	if err := s.enter(ctx, "PutIngress"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	var stored *catalog.Ingress
	if cur, ok := s.ingresses[ingressKey(in.App, in.Name)]; ok {
		stored = &cur
	}
	if w, ok := catalog.PlanIngressPut(stored, in); ok {
		s.writeIngress(w)
	}
	return nil
}

func (s *Store) GetIngress(ctx context.Context, app, name string) (catalog.Ingress, error) {
	if err := s.enter(ctx, "GetIngress"); err != nil {
		return catalog.Ingress{}, err
	}
	defer s.mu.Unlock()
	in, ok := s.ingresses[ingressKey(app, name)]
	if !ok {
		return catalog.Ingress{}, catalog.IngressNotFound(app, name)
	}
	return clone(in), nil
}

func (s *Store) ListIngresses(ctx context.Context, app string) ([]catalog.Ingress, error) {
	if err := s.enter(ctx, "ListIngresses"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.Ingress{}
	for _, in := range s.ingresses {
		if app == "" || in.App == app {
			out = append(out, clone(in))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Store) DeleteIngress(ctx context.Context, app, name, by string, at time.Time) (bool, error) {
	at = catalog.Micro(at)
	if err := s.enter(ctx, "DeleteIngress"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	if err := catalog.CheckIngressDelete(app, name); err != nil {
		return false, err
	}
	cur, ok := s.ingresses[ingressKey(app, name)]
	if !ok {
		return false, nil
	}
	s.writeIngress(catalog.PlanIngressDelete(cur, by, at))
	return true, nil
}

func (s *Store) IngressLog(ctx context.Context, app, name string) ([]catalog.IngressMove, error) {
	if err := s.enter(ctx, "IngressLog"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.IngressMove{}
	for _, m := range s.ingressLog[ingressKey(app, name)] {
		out = append(out, clone(m))
	}
	return out, nil
}

var _ catalog.Ingresses = (*Store)(nil)
