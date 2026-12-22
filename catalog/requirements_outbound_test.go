package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An ingress warns of a webhook the node's address guard would refuse (a
// private or loopback address, unless --http-allow allows it: the static
// check arbor:http's endpoints get) and of a target of a kind the node
// does not deliver.
func TestIngressWarnsOfItsOutbound(t *testing.T) {
	in := func(name string, t domain.OutboundTarget) catalog.Ingress {
		return catalog.Ingress{App: "support", Name: name, Kind: catalog.IngressHTTP, Outbound: &t}
	}
	warnings := map[string]string{}
	for _, i := range []catalog.Ingress{
		in("front", domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "http://127.0.0.1:9000/hook"}),
		in("queue", domain.OutboundTarget{Kind: domain.OutboundSQS}),
		in("public", domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x"}),
		in("ref", domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "${HOOK}"}),
		{App: "support", Name: "plain", Kind: catalog.IngressHTTP},
	} {
		for k, v := range detailFields(catalog.IngressWarnings("ingresses."+i.Name+".", i)) {
			warnings[k] = v
		}
	}
	assert.Equal(t, map[string]string{
		"ingresses.front.outbound.url":  "private_host",
		"ingresses.queue.outbound.kind": "not_built",
	}, warnings, "a public URL, a reference (checked at use) and an ingress that pushes nothing warn of nothing")
}
