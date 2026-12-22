package outbound

import "github.com/loaapp/arbor/domain"

// ReadBatchForTest is readBatch: a pass's bound on a read's entries and on
// its quiet cursors' ledger catch-ups.
const ReadBatchForTest = readBatch

// CheckedForTest is how many cursors the module remembers a catch-up for.
func (m *Module) CheckedForTest() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.checked)
}

// WaitSetForTest is the reads the delivery loop waits on apart, by
// session, once the stream store refused a wait across sessions.
func (m *Module) WaitSetForTest(reads []domain.StreamRead) [][]domain.StreamRead {
	return m.waitSet(reads)
}
