package coding

import (
	"context"
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/provision"
)

// How a host is reached is the provisioner's to say (provision.Access) and
// the row's to keep: the row's endpoint field holds the endpoint as a bare URL
// for a host whose Access is the zero value (a local Docker host, as it always
// was) and the transport as one JSON object otherwise (provision.Transport).
// It holds no secret: the daemon's token is derived on demand, and a signer
// is looked up on the node by its kind. Nothing but a provisioner's answer is
// ever written to it, so an application's settings cannot reach it.

// hostAddressUnreadable is why a host whose row holds an address this node cannot read is lost.
const hostAddressUnreadable = "the host's address in the workspace's row could not be read (it is not a URL or a transport this node wrote), so no node can reach this host; the next operation builds another from the branch the last save pushed, and what was not saved is not in it"

// transportOf is the transport w's row holds, parsed strictly (a bare URL, or
// one JSON object of the fields the node writes, the signer kind from its closed
// set) and judged. A row that holds none, or one that does not parse, is not a
// host to reach: the refusal is readable and final, never an internal error,
// and the sweep loses the host (advance).
func transportOf(w Workspace) (provision.Transport, error) {
	t, err := provision.DecodeTransport(w.Host.Endpoint)
	if err == nil {
		err = t.Validate()
	}
	if err != nil {
		return provision.Transport{}, provision.Unavailable("the workspace host's address in its row could not be read: "+domain.As(err).Reason, nil).WithRetryable(false)
	}
	return t, nil
}

// addressOf is the address the node calls the host's daemon at, with the
// token; path is "" for the control routes' base and "/mcp" for the MCP URL.
func addressOf(t provision.Transport, token, path string) DaemonAddress {
	return DaemonAddress{
		Endpoint: t.Endpoint + path, Token: token, TokenHeader: t.TokenHeader,
		Signer: t.Signer, Provisioned: t.Local,
	}
}

// controlOf is the control client of w's host: its endpoint, the header its
// token rides in, and an HTTP client that is the root's (the address guard and
// the host's signer) where the node has one.
func (m *Module) controlOf(ctx context.Context, w Workspace, token string) (*control.Client, error) {
	t, err := transportOf(w)
	if err != nil {
		return nil, err
	}
	var hc *http.Client
	switch {
	case m.d.HostClient != nil:
		if hc, err = m.d.HostClient(ctx, addressOf(t, token, "")); err != nil {
			return nil, err
		}
	case !t.Local:
		return nil, domain.New(CodeRemote, "this node cannot reach a workspace's host that is not on this machine (no guarded, signing client)").WithRetryable(false)
	default:
		hc = m.d.ControlHTTP
	}
	return control.New(control.Config{Endpoint: t.Endpoint, Token: token, TokenHeader: t.TokenHeader, HTTP: hc})
}

// hostFieldOf is what the row keeps of a host a provisioner answered with, judged
// first: an answer that does not fit (a bad header, a signed host called local, http for a host
// that is not local) is refused here, with what it was, and nothing is written to be lost a pass
// later for a reason that hides this one.
func hostFieldOf(t provision.Transport) (string, error) {
	if t.Endpoint == "" {
		return "", nil
	}
	if err := t.Validate(); err != nil {
		return "", provision.Unavailable("the host backend answered an address that does not fit: "+domain.As(err).Reason, nil).WithRetryable(false)
	}
	return t.Encode(), nil
}
