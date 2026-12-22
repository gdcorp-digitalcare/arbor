package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ArtifactStore is the in-memory domain.ArtifactStore.
type ArtifactStore struct {
	mu    sync.Mutex
	items map[string]map[string]*artifact // session -> ref -> artifact

	// Fault injection (tests): down fails every call; faults are armed
	// one-shot failures by method name (FailNext).
	down   bool
	faults map[string][]error
}

// Unavailable makes every call fail as an unreachable blob store does
// (domain.Unavailable, retryable) and change nothing, until called again
// with false; what was stored before is there after. For tests of what
// callers do when an artifact cannot be written or read (an exchange
// record, a large tool result, a compaction's covered span).
func (s *ArtifactStore) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// FailNext makes the next call of the named method ("Put", "Get", "Stat", "Copy",
// "SetDescription", "List", "Delete", "DeleteSession") fail with err (nil: the
// store's unavailable error), changing nothing. One shot; several may be
// armed per method and are spent in order.
func (s *ArtifactStore) FailNext(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = errArtifactsDown(op)
	}
	if s.faults == nil {
		s.faults = map[string][]error{}
	}
	s.faults[op] = append(s.faults[op], err)
}

func errArtifactsDown(op string) error {
	return domain.Unavailable("artifact store unavailable: "+op+" (injected)", nil)
}

// fault is the injected failure for op, if any; caller holds the lock.
func (s *ArtifactStore) fault(op string) error {
	if q := s.faults[op]; len(q) > 0 {
		s.faults[op] = q[1:]
		return q[0]
	}
	if s.down {
		return errArtifactsDown(op)
	}
	return nil
}

type artifact struct {
	meta domain.Artifact
	data []byte
}

// NewArtifactStore returns an empty store.
func NewArtifactStore() *ArtifactStore {
	return &ArtifactStore{items: map[string]map[string]*artifact{}}
}

var _ domain.ArtifactStore = (*ArtifactStore)(nil)

func (s *ArtifactStore) Put(_ context.Context, sessionID, mime string, data []byte, createdBy string, now time.Time) (domain.Artifact, error) {
	if err := domain.ValidateArtifactPut(sessionID, mime, data); err != nil {
		return domain.Artifact{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Put"); err != nil {
		return domain.Artifact{}, err
	}
	ref := domain.ArtifactRef(data)
	sess := s.items[sessionID]
	if sess == nil {
		sess = map[string]*artifact{}
		s.items[sessionID] = sess
	}
	if existing, ok := sess[ref]; ok {
		return existing.meta, nil
	}
	a := &artifact{
		meta: domain.Artifact{Ref: ref, SessionID: sessionID, Mime: mime, Bytes: int64(len(data)), CreatedBy: createdBy, CreatedAt: now},
		data: append([]byte(nil), data...),
	}
	sess[ref] = a
	return a.meta, nil
}

func (s *ArtifactStore) find(sessionID, ref string) (*artifact, error) {
	if a, ok := s.items[sessionID][ref]; ok {
		return a, nil
	}
	return nil, domain.NotFound("artifact", sessionID+"/"+ref)
}

func (s *ArtifactStore) Get(_ context.Context, sessionID, ref string) (domain.Artifact, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Get"); err != nil {
		return domain.Artifact{}, nil, err
	}
	a, err := s.find(sessionID, ref)
	if err != nil {
		return domain.Artifact{}, nil, err
	}
	return a.meta, append([]byte(nil), a.data...), nil
}

// Copy is domain.ArtifactStore.Copy.
func (s *ArtifactStore) Copy(ctx context.Context, from, to, ref string) error {
	if err := domain.ValidateArtifactCopy(from, to); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("artifact copy canceled", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Copy"); err != nil {
		return err
	}
	src, err := s.find(from, ref)
	if err != nil {
		return err
	}
	dst := s.items[to]
	if dst == nil {
		dst = map[string]*artifact{}
		s.items[to] = dst
	}
	c := &artifact{meta: src.meta, data: append([]byte(nil), src.data...)}
	c.meta.SessionID = to
	dst[ref] = c
	return nil
}

func (s *ArtifactStore) Stat(_ context.Context, sessionID, ref string) (domain.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Stat"); err != nil {
		return domain.Artifact{}, err
	}
	a, err := s.find(sessionID, ref)
	if err != nil {
		return domain.Artifact{}, err
	}
	return a.meta, nil
}

func (s *ArtifactStore) SetDescription(_ context.Context, sessionID, ref, description string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("SetDescription"); err != nil {
		return err
	}
	a, err := s.find(sessionID, ref)
	if err != nil {
		return err
	}
	a.meta.Description = description
	return nil
}

func (s *ArtifactStore) List(_ context.Context, sessionID string) ([]domain.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("List"); err != nil {
		return nil, err
	}
	var out []domain.Artifact
	for _, a := range s.items[sessionID] {
		out = append(out, a.meta)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

func (s *ArtifactStore) Delete(_ context.Context, sessionID, ref string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("Delete"); err != nil {
		return false, err
	}
	if _, ok := s.items[sessionID][ref]; !ok {
		return false, nil
	}
	delete(s.items[sessionID], ref)
	return true, nil
}

func (s *ArtifactStore) DeleteSession(_ context.Context, sessionID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.fault("DeleteSession"); err != nil {
		return 0, err
	}
	n := len(s.items[sessionID])
	delete(s.items, sessionID)
	return n, nil
}
