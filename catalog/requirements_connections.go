package catalog

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// ConnectionRequirement is one connection the bundle declares
// (uses.connections, docs/2026-11-10-design-connections.md §2): its recipe, the scopes
// it asks for, who holds it. Recipe is how the environment's recipe for it
// stands (RecipePresent, RecipeAbsent, RecipeIncomplete: a shipped template
// with no client), "" when the recipes were not read; NotOffered the
// scopes the recipe does not list.
type ConnectionRequirement struct {
	Name       string                    `json:"name"`
	Provider   string                    `json:"provider"`
	Scopes     []string                  `json:"scopes"`
	As         []domain.ConnectionHolder `json:"as"`
	Role       string                    `json:"role,omitempty"`
	Recipe     string                    `json:"recipe,omitempty"`
	NotOffered []string                  `json:"not_offered,omitempty"`
}

// How a declared connection's recipe stands.
const (
	RecipePresent    = "present"
	RecipeAbsent     = "absent"
	RecipeIncomplete = "incomplete"
)

// ScopesNone is the warning's code for a connection that declares no
// scopes.
const ScopesNone = "none"

// connectionRequirements is m's declared connections by name; none when it
// declares none (or a declaration ParseManifest refuses).
func connectionRequirements(m domain.Manifest) []ConnectionRequirement {
	decls, err := m.Connections()
	out := []ConnectionRequirement{}
	if err != nil {
		return out
	}
	for _, name := range sortedKeys(decls) {
		d := decls[name]
		scopes := slices.Clone(d.Scopes)
		if scopes == nil {
			scopes = []string{}
		}
		out = append(out, ConnectionRequirement{Name: name, Provider: d.Provider, Scopes: scopes, As: d.Holders(), Role: d.Role})
	}
	return out
}

// WithRecipes is reqs with how each one's recipe stands among recipes.
func WithRecipes(reqs []ConnectionRequirement, recipes []ConnectionRecipe) []ConnectionRequirement {
	byName := make(map[string]ConnectionRecipe, len(recipes))
	for _, r := range recipes {
		byName[r.Name] = r
	}
	out := slices.Clone(reqs)
	for i, c := range out {
		r, ok := byName[c.Provider]
		switch {
		case !ok:
			out[i].Recipe = RecipeAbsent
			continue
		case !r.Complete():
			out[i].Recipe = RecipeIncomplete
		default:
			out[i].Recipe = RecipePresent
		}
		out[i].NotOffered = nil
		for _, s := range c.Scopes {
			if !r.Offers(s) {
				out[i].NotOffered = append(out[i].NotOffered, s)
			}
		}
	}
	return out
}

// CheckConnections is the publish-time check of m's declared connections
// against the environment's recipes: a recipe the environment does not
// have blocks (connections.<name>.provider "absent"), and so does a shipped
// template no admin completed ("incomplete"); a scope the recipe does not
// list warns (connections.<name>.scopes "not_offered"), never blocks, since
// a provider may offer more than the admin listed; and a connection that
// declares no scopes warns (connections.<name>.scopes "none"): the
// provider's defaults apply, which at Atlassian were twenty scopes, write
// among them (docs/live/connections-atlassian-2026-11-10.md §8).
func CheckConnections(m domain.Manifest, recipes []ConnectionRecipe) (blocking, warnings []domain.Detail) {
	for _, c := range WithRecipes(connectionRequirements(m), recipes) {
		f := "connections." + c.Name
		switch c.Recipe {
		case RecipeAbsent:
			blocking = append(blocking, domain.FieldDetail(f+".provider", RecipeAbsent,
				fmt.Sprintf("connection %q names recipe %q, which the environment does not have: set it (arbor admin recipe set %s)", c.Name, c.Provider, c.Provider)))
		case RecipeIncomplete:
			blocking = append(blocking, domain.FieldDetail(f+".provider", RecipeIncomplete,
				fmt.Sprintf("connection %q names recipe %q, which has no client yet: complete it with the client registered at the provider (arbor admin recipe set %s --client-id … --client-secret secret:…)", c.Name, c.Provider, c.Provider)))
		}
		if len(c.Scopes) == 0 {
			warnings = append(warnings, domain.FieldDetail(f+".scopes", ScopesNone,
				fmt.Sprintf("connection %q declares no scopes: the provider's defaults apply; declare what the app needs (uses.connections.%s.scopes)", c.Name, c.Name)))
		}
		if len(c.NotOffered) > 0 {
			warnings = append(warnings, domain.FieldDetail(f+".scopes", "not_offered",
				fmt.Sprintf("connection %q asks for %s, which recipe %q does not list", c.Name, strings.Join(c.NotOffered, ", "), c.Provider)))
		}
	}
	sort.SliceStable(blocking, func(i, j int) bool { return blocking[i].Field < blocking[j].Field })
	return blocking, warnings
}
