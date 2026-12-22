package usecase

import (
	"context"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// EnvProbe says which of the references in a settings value of app this
// node's environment lacks: the names of the "${NAME}" variables it does
// not have, or the ref of a "secret:<ref>" its secret resolver cannot
// resolve in the app's context (its records and the environment's; a
// partition's record is not probed); none for a literal. The root injects it (the one read of the environment
// is the secrets package's); a missing one is a warning (missing_env), not
// a block, since another node of the fleet may have it.
type EnvProbe func(ctx context.Context, app, value string) []string

// probeHTTP fills each endpoint requirement's MissingEnv: what its
// settings' URL, credential and headers reference and this node lacks.
// s may be redacted: a reference is shown as it is, and a literal needs
// no probe.
func probeHTTP(ctx context.Context, probe EnvProbe, app string, s domain.AppSettings, reqs []catalog.HTTPRequirement) {
	if probe == nil {
		return
	}
	for i := range reqs {
		h := s.HTTP[reqs[i].Endpoint]
		values := []string{h.URL, h.Credential}
		for _, k := range sortedKeys(h.Headers) {
			values = append(values, h.Headers[k])
		}
		if reqs[i].URLSource == domain.HTTPFromBundle {
			values[0] = ""
		}
		var missing []string
		for _, v := range values {
			if v == "" || !domain.IsSecretRef(v) {
				continue
			}
			missing = append(missing, probe(ctx, app, v)...)
		}
		reqs[i].MissingEnv = missing
	}
}

// httpNeedText is an endpoint's line on the sheet's Needs: where its URL
// comes from, its credential (a reference, [redacted], or missing), and
// what this node lacks of what it references.
func httpNeedText(h catalog.HTTPRequirement) string {
	var parts []string
	switch {
	case h.URL == "":
		parts = append(parts, "no URL: set http."+h.Endpoint+".url")
	case h.URLSource == domain.HTTPFromSettings:
		parts = append(parts, h.URL+" (from the configuration)")
	default:
		parts = append(parts, h.URL+" (from the bundle)")
	}
	switch {
	case h.NeedsCredential && h.Credential == "":
		parts = append(parts, "needs a credential: set http."+h.Endpoint+".credential")
	case h.Credential != "":
		parts = append(parts, "credential "+h.Credential)
	}
	if len(h.MissingEnv) > 0 {
		parts = append(parts, "this node lacks "+strings.Join(h.MissingEnv, ", ")+" (missing_env)")
	}
	return strings.Join(parts, "; ")
}
