package oidc

// AwaitFetch waits for the key set's fetch in flight, if any, to land: the
// tests' way to see a refetch a caller did not wait for (past max-age)
// swap the set.
func AwaitFetch(p *Provider) {
	p.keys.mu.Lock()
	f := p.keys.flight
	p.keys.mu.Unlock()
	if f != nil {
		<-f.done
	}
}
