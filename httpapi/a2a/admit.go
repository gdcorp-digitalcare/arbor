package a2a

import (
	"encoding/json"

	"slices"

	"github.com/loaapp/arbor/domain"
)

// The composition's annotations (docs/2026-11-07-design-a2a.md §2.1), written by the
// SDK's a2a() builder on the exposed entries.
const (
	AnnotationRole = "a2a.role"
	AnnotationTask = "a2a.task"
	RoleContext    = "context"
	RoleTask       = "task"
)

// NoAgents is the admission's refusal: the app has no A2A agent.
const NoAgents = "no A2A agents in this app: declare one with the a2a builder"

// Agent is one A2A agent of a manifest: a context root and its task root.
type Agent struct {
	Context, Task string
}

// annotation is the string an exposed root's annotation holds, "" for none.
func annotation(e domain.ExposedRoot, key string) string {
	var s string
	if raw, ok := e.Annotations[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

// Agents is every A2A agent of m (docs/2026-11-07-design-a2a.md §2.3): an exposed
// root annotated a2a.role context naming in a2a.task an exposed root
// annotated a2a.role task, instanced by a key, with a peer edge from the
// task to the context. In the order the session declaration exposes them.
func Agents(m domain.Manifest) []Agent {
	var out []Agent
	for _, e := range m.Session.Exposed {
		if annotation(e, AnnotationRole) != RoleContext {
			continue
		}
		if a, ok := agentAt(m, e.Root); ok {
			out = append(out, a)
		}
	}
	return out
}

// AgentAt is the A2A agent whose context root is root, if root is one.
func AgentAt(m domain.Manifest, root string) (Agent, bool) { return agentAt(m, root) }

func agentAt(m domain.Manifest, root string) (Agent, bool) {
	ctx, ok := m.Exposure(root)
	if !ok || annotation(ctx, AnnotationRole) != RoleContext || !slices.Contains(m.Roots, root) {
		return Agent{}, false
	}
	if def, ok := m.Agents[root]; !ok || def.InstanceMode() != domain.InstanceSingleton {
		return Agent{}, false
	}
	task := annotation(ctx, AnnotationTask)
	te, ok := m.Exposure(task)
	if !ok || annotation(te, AnnotationRole) != RoleTask || !slices.Contains(m.Roots, task) {
		return Agent{}, false
	}
	if def, ok := m.Agents[task]; !ok || def.InstanceMode() != domain.InstanceKeyed {
		return Agent{}, false
	}
	if !slices.ContainsFunc(m.Peers, func(p domain.PeerEdge) bool { return p.From == task && p.To == root }) {
		return Agent{}, false
	}
	return Agent{Context: root, Task: task}, true
}

// Admits is the a2a ingress kind's admission (catalog.IngressKindAdmits):
// nothing for a manifest with at least one A2A agent, the refusal's detail
// otherwise, under field.
func Admits(m domain.Manifest, field string) []domain.Detail {
	if len(Agents(m)) > 0 {
		return nil
	}
	return []domain.Detail{domain.FieldDetail(field, "no_a2a_agents", NoAgents)}
}
