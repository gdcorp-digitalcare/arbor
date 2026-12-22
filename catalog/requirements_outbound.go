package catalog

import (
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// IngressWarnings are what an operator should look at of an ingress's
// outbound target (docs/2026-10-04-design-resource.md §5), each field prefixed with
// prefix (e.g. "ingresses.prod."): a webhook whose URL is a private or
// loopback address (the node's address guard refuses it unless
// --http-allow allows it: the static check an arbor:http endpoint gets; a
// reference is checked at use), and a target of a kind the node does not
// deliver (it is refused at use, unavailable.outbound_kind). Nothing for
// an ingress that pushes nothing.
func IngressWarnings(prefix string, in Ingress) []domain.Detail {
	t := in.Outbound
	if t == nil {
		return nil
	}
	f := prefix + "outbound"
	if !t.Built() {
		return []domain.Detail{domain.FieldDetail(f+".kind", "not_built", fmt.Sprintf("ingress %s pushes to a %s target, which this version of Arbor does not deliver (only webhook)", in.Name, t.Kind))}
	}
	if t.URL != "" && !domain.IsSecretRef(t.URL) && privateHost(t.URL) {
		return []domain.Detail{domain.FieldDetail(f+".url", "private_host", fmt.Sprintf("ingress %s's webhook points at a private or loopback address; the node refuses it unless the operator allows it (--http-allow)", in.Name))}
	}
	return nil
}
