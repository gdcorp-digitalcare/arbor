package runtime

import "github.com/loaapp/arbor/domain"

// ingressLabel is the session label that names the ingress a session was
// opened through (stamped at creation; docs/2026-10-23-design-ingress.md §3.3); the
// turn's telemetry carries it as the session.ingress facet so the stats
// can group by ingress.
const ingressLabel = domain.LabelIngress
