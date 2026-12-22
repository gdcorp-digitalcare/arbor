package quality

// ProjectRunForTest is a run's view from its replays and cases, its
// summary as the replays make it.
func ProjectRunForTest(r Run, replays []Replay, cases map[string]*Case) RunView {
	return projectRun(summarized{run: r, sum: Summarize(r, cases, replays)}, replays, cases, nil)
}

// HoldSettledForTest makes Settled(id) an open channel, as a run
// executing on this node has until its goroutine stops; the returned
// function closes it.
func HoldSettledForTest(m *Module, id string) func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch := make(chan struct{})
	m.settled[id] = ch
	return func() { close(ch) }
}
