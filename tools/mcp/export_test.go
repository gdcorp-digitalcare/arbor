package mcp

import "net/http"

// UsesNoEnvironmentProxy says the transport a Remote built for itself reads
// no proxy from the environment.
func UsesNoEnvironmentProxy(r *Remote) bool {
	t, ok := r.client.Transport.(remoteTransport)
	if !ok {
		return false
	}
	base, ok := t.base.(*http.Transport)
	return ok && base.Proxy == nil
}

// MaxResponseBytes is the bound on one response, for the test that goes past it.
const MaxResponseBytes = maxResponseBytes

// NewDisconnected is a Remote with no session, as one is after its host went
// away: its first call connects.
func NewDisconnected(cfg RemoteConfig) *Remote {
	return &Remote{cfg: cfg, client: remoteClient(cfg)}
}

// RetireSession makes the Remote's session a retired one, as a transport
// failure does, so the next call connects another.
func RetireSession(r *Remote) {
	r.mu.Lock()
	cur := r.session
	r.mu.Unlock()
	if cur != nil {
		r.retire(cur)
	}
}

// OpenSessions is how many sessions the Remote holds open: the current one
// and the retired ones that still have a call on them.
func OpenSessions(r *Remote) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.open)
}
