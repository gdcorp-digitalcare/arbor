package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// session_purged and session_deleted neither supersede nor are superseded by
// each other: whichever order they are owed in, both stay.
func TestPurgedAndDeletedNeitherSupersedeTheOther(t *testing.T) {
	s := NewCoordinationStore()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "care", Params: []byte(`{"uses":{"memory":{}}}`)}}

	s.mu.Lock()
	s.oweCalls([]domain.LifecycleCall{domain.PurgedCallOf(ses)})
	s.owe(ses, domain.ModuleSessionDeleted, nil)
	s.mu.Unlock()
	var calls []string
	for _, c := range s.owed {
		calls = append(calls, c.Call)
	}
	assert.ElementsMatch(t, []string{domain.ModuleSessionPurged, domain.ModuleSessionDeleted}, calls, "a deleted row does not remove the purged one")

	s.mu.Lock()
	s.owe(ses, domain.ModuleSessionClosed, nil)
	s.mu.Unlock()
	n := 0
	for _, c := range s.owed {
		if c.Call == domain.ModuleSessionDeleted || c.Call == domain.ModuleSessionPurged {
			n++
		}
	}
	assert.Equal(t, 2, n, "a purged row does not remove the others, nor they it")
}
