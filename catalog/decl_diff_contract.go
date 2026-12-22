package catalog

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The declaration diff's contract sections (DeclarationDiff.Peers …
// HTTP), described from the manifest or its canonical contract.

// peerDecls is the peer edges, "<from> -> <to>".
func peerDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for _, e := range m.Peers {
		out[e.From+" -> "+e.To] = declared{desc: "peer edge"}
	}
	return out
}

func partitionDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	if by := m.PartitionInput(); by != "" {
		desc := "partition input"
		if mode := m.PartitionModeOf(); mode.Exclusive() {
			desc += ", mode " + string(mode)
		}
		out[by] = declared{desc: desc}
	}
	return out
}

// exposedDecls is the exposed roots, each described by its place in the
// list (the order is the contract's) and its signals when it sets any.
func exposedDecls(c domain.Contract) map[string]declared {
	out := map[string]declared{}
	for i, e := range c.Exposed {
		desc := fmt.Sprintf("exposed, %d of %d", i+1, len(c.Exposed))
		if e.Events != nil {
			raw, _ := json.Marshal(e.Events)
			desc += ", events " + string(raw)
		}
		out[e.Root] = declared{desc: desc}
	}
	return out
}

// rawDecls describes each entry by its canonical JSON (a kind's
// declaration, a definition's clientEvents subscription).
func rawDecls(m map[string]json.RawMessage) map[string]declared {
	out := map[string]declared{}
	for k, v := range m {
		out[k] = declared{desc: string(v)}
	}
	return out
}

// clientToolDecls is the client tools, "<definition>.<tool>".
func clientToolDecls(c domain.Contract) map[string]declared {
	out := map[string]declared{}
	for _, t := range c.ClientTools {
		out[t.Agent+"."+t.Name] = declared{desc: t.Description + "; params " + string(t.Params)}
	}
	return out
}

// httpDecls is the outbound endpoints by their methods.
func httpDecls(c domain.Contract) map[string]declared {
	out := map[string]declared{}
	for name, methods := range c.Settings.HTTP {
		out[name] = declared{desc: strings.Join(methods, ", ")}
	}
	return out
}

// describeDecls is each definition's describe, by its JSON.
func describeDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for name, def := range m.Agents {
		if def.Describe == nil {
			continue
		}
		raw, _ := json.Marshal(def.Describe)
		out[name] = declared{desc: string(raw)}
	}
	return out
}

// annotationDecls is each exposed root's annotations, "<root>.<key>", by
// the value's canonical JSON.
func annotationDecls(m domain.Manifest) map[string]declared {
	out := map[string]declared{}
	for _, e := range m.Session.Exposed {
		for k, v := range e.Annotations {
			out[e.Root+"."+k] = declared{desc: canonicalJSON(v)}
		}
	}
	return out
}

// canonicalJSON is raw re-encoded with sorted keys (raw as given when it
// does not parse).
func canonicalJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}
