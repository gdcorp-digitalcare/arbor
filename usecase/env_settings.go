package usecase

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/directory"
	"github.com/loaapp/arbor/domain"
)

// The environment's Settings page (docs/2026-11-08-design-console-views.md §3, §6.1
// "Environment Settings"): views/settings, one read of where the
// configuration came from, the providers with their models priced and
// their circuits, the price sheet resolved per model, the access (the
// audiences and their scopes, the authenticator chain, the directory's
// identities and pending invites), the tunables, and the reference.
// Operators only (the route's). Each part is a read the root hands it; a
// nil read leaves its part empty.

// EnvAccessConfig is how the node's authorizer was configured: the
// operator audiences, the explicit audience → scope rows, and the table
// it resolves (every audience's scopes, the defaults included).
type EnvAccessConfig struct {
	OperatorAudiences []domain.Audience
	Flagged           map[domain.Audience][]string
	Resolved          map[domain.Audience][]string
	Operators         []domain.Audience
	BuiltIn           bool // the node issues its own tokens (the directory is on)
}

// EnvSettingsReads are the reads views/settings composes.
type EnvSettingsReads struct {
	Providers    func(ctx context.Context) ([]ProviderView, error)
	PriceSheet   func(ctx context.Context) (PriceSheetResult, error)
	Config       func(ctx context.Context) (ConfigView, error)
	Identities   func(ctx context.Context) ([]directory.ManagedIdentity, error) // nil: the directory is off
	Capabilities func(ctx context.Context) domain.Capabilities
	Access       EnvAccessConfig
	SettingsFile []string // the app settings files the node booted with
	HTTPAllow    []string
	SchemaKeys   func() int
}

// EnvSettingsSource is where the configuration came from: the settings
// files the nodes booted with, the oldest boot, and the newest put across
// the providers, the price sheet and the tunables.
type EnvSettingsSource struct {
	Files    []string        `json:"files"`
	BootedAt *time.Time      `json:"booted_at,omitempty"`
	Changed  *EnvSettingsPut `json:"changed,omitempty"`
	// PublicURL is the node's public origin (--public-url); absent when
	// unset (the request's own host is used).
	PublicURL string `json:"public_url,omitempty"`
}

// EnvSettingsPut is one put: when, who, what (provider:<name>,
// price_sheet, tunable:<key>).
type EnvSettingsPut struct {
	At   time.Time `json:"at"`
	By   string    `json:"by,omitempty"`
	What string    `json:"what"`
}

// EnvProvider is a provider as read with the circuits whose model it
// serves open on a node (matched by model id).
type EnvProvider struct {
	ProviderView
	Circuits []EnvCircuit `json:"circuits"`
}

// EnvCircuit is a model circuit not closed on the fresh nodes: its key
// (an endpoint hash and the model), state, since, the nodes.
type EnvCircuit struct {
	Key   string    `json:"key"`
	Model string    `json:"model"`
	State string    `json:"state"`
	Since time.Time `json:"since"`
	Nodes []string  `json:"nodes"`
}

// EnvPriceRow is one provider model's price and where it comes from:
// sheet (the price sheet put), built-in (the sheet the node ships),
// provider (the price the operator typed on the record), unpriced.
type EnvPriceRow struct {
	Provider string             `json:"provider"`
	Model    string             `json:"model"`
	Price    *domain.ModelPrice `json:"price,omitempty"`
	From     string             `json:"from"`
}

// EnvPrices is the price sheet's put and the rows.
type EnvPrices struct {
	Version string          `json:"version"`
	Put     *EnvSettingsPut `json:"put,omitempty"`
	BuiltIn bool            `json:"built_in"`
	Rows    []EnvPriceRow   `json:"rows"`
}

// EnvAudience is one audience: its scopes, whether it is an operator, and
// where its row comes from (default, flag, reserved).
type EnvAudience struct {
	Audience domain.Audience `json:"audience"`
	Scopes   []string        `json:"scopes"`
	Operator bool            `json:"operator"`
	From     string          `json:"from"`
}

// EnvIdentity is a managed identity as the page lists it.
type EnvIdentity struct {
	Subject    string            `json:"subject"`
	Name       string            `json:"name,omitempty"`
	Audience   domain.Audience   `json:"audience"`
	Attributes map[string]string `json:"attributes,omitempty"`
	CreatedBy  string            `json:"created_by,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	InvitedAt  time.Time         `json:"invited_at"`
	RedeemedAt *time.Time        `json:"redeemed_at,omitempty"`
	RevokedAt  *time.Time        `json:"revoked_at,omitempty"`
	// InviteExpiresAt is when an invite lapses (the identity's open
	// invite's expiry); absent once redeemed or revoked.
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
}

// EnvAccess is the access part.
type EnvAccess struct {
	OperatorAudiences []domain.Audience `json:"operator_audiences"`
	Audiences         []EnvAudience     `json:"audiences"`
	Issuer            EnvIssuer         `json:"issuer"`
	Identities        []EnvIdentity     `json:"identities"`
	Invites           []EnvIdentity     `json:"invites"`
}

// EnvIssuer is the authenticator chain and whether the node issues its
// own tokens.
type EnvIssuer struct {
	BuiltIn bool     `json:"built_in"`
	Chain   []string `json:"chain"`
	Tiers   []string `json:"tiers"`
}

// EnvTunable is a tunable as config.read gives it.
type EnvTunable struct {
	Key         string            `json:"key"`
	Type        string            `json:"type"`
	Default     string            `json:"default"`
	Description string            `json:"description"`
	Enum        []string          `json:"enum,omitempty"`
	Live        bool              `json:"live"`
	Value       string            `json:"value"`
	Set         bool              `json:"set"`
	UpdatedAt   *time.Time        `json:"updated_at,omitempty"`
	By          string            `json:"by,omitempty"`
	Nodes       map[string]string `json:"nodes"`
	Drift       bool              `json:"drift"`
}

// EnvTunables is the tunables and whether they may be written.
type EnvTunables struct {
	Writable bool         `json:"writable"`
	Rows     []EnvTunable `json:"rows"`
}

// EnvReference is the reference: the modules the node offers, its
// features, what arbor:http may reach beyond the internet, the settings
// schema's key count.
type EnvReference struct {
	Modules    []EnvModule `json:"modules"`
	Features   []string    `json:"features"`
	HTTPAllow  []string    `json:"http_allow"`
	SchemaKeys int         `json:"schema_keys"`
}

// EnvModule is a resource module the node offers.
type EnvModule struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // resource
}

// EnvSettings is views/settings.
type EnvSettings struct {
	AsOf      time.Time         `json:"as_of"`
	Head      EnvListHead       `json:"head"`
	Source    EnvSettingsSource `json:"source"`
	Providers []EnvProvider     `json:"providers"`
	Circuits  []EnvCircuit      `json:"circuits"`
	Prices    EnvPrices         `json:"prices"`
	Access    EnvAccess         `json:"access"`
	Tunables  EnvTunables       `json:"tunables"`
	Reference EnvReference      `json:"reference"`
}

// SettingsView runs views/settings.
func (u EnvViews) SettingsView(ctx context.Context) (EnvSettings, error) {
	r := u.Settings
	now := u.Clock.Now()
	out := EnvSettings{AsOf: now, Source: EnvSettingsSource{Files: append([]string{}, r.SettingsFile...), PublicURL: u.origin()}, Providers: []EnvProvider{}, Circuits: []EnvCircuit{},
		Prices:    EnvPrices{Rows: []EnvPriceRow{}},
		Access:    EnvAccess{OperatorAudiences: []domain.Audience{}, Audiences: []EnvAudience{}, Identities: []EnvIdentity{}, Invites: []EnvIdentity{}, Issuer: EnvIssuer{BuiltIn: r.Access.BuiltIn, Chain: []string{}, Tiers: []string{}}},
		Tunables:  EnvTunables{Rows: []EnvTunable{}},
		Reference: EnvReference{Modules: []EnvModule{}, Features: []string{}, HTTPAllow: append([]string{}, r.HTTPAllow...)}}
	newest := func(at time.Time, by, what string) {
		if at.IsZero() {
			return
		}
		if out.Source.Changed == nil || at.After(out.Source.Changed.At) {
			out.Source.Changed = &EnvSettingsPut{At: at, By: by, What: what}
		}
	}
	if u.Nodes != nil {
		nodes, err := u.Nodes(ctx)
		if err != nil {
			return EnvSettings{}, err
		}
		h := envHead(nodes)
		out.Head = EnvListHead{Name: u.Name, Version: h.Version, Health: h.Health}
		out.Source.BootedAt = h.StartedAt
		idx := map[string]int{}
		for _, it := range nodeItems(nodes) {
			if it.Kind != "provider" {
				continue
			}
			model := it.Circuit
			if i := strings.LastIndexByte(model, '|'); i >= 0 {
				model = model[i+1:]
			}
			idx[it.Circuit] = len(out.Circuits)
			out.Circuits = append(out.Circuits, EnvCircuit{Key: it.Circuit, Model: model, State: it.State, Since: it.Since, Nodes: it.Nodes})
		}
	}
	var sheet PriceSheetResult
	if r.PriceSheet != nil {
		var err error
		if sheet, err = r.PriceSheet(ctx); err != nil {
			return EnvSettings{}, err
		}
		out.Prices.Version, out.Prices.BuiltIn = sheet.Version, sheet.BuiltIn
		if !sheet.BuiltIn && !sheet.UpdatedAt.IsZero() {
			out.Prices.Put = &EnvSettingsPut{At: sheet.UpdatedAt, By: sheet.By, What: "price_sheet"}
			newest(sheet.UpdatedAt, sheet.By, "price_sheet")
		}
	}
	if r.Providers != nil {
		ps, err := r.Providers(ctx)
		if err != nil {
			return EnvSettings{}, err
		}
		for _, p := range ps {
			ep := EnvProvider{ProviderView: p, Circuits: []EnvCircuit{}}
			for _, m := range p.Models {
				for _, c := range out.Circuits {
					if c.Model == m.ID {
						ep.Circuits = append(ep.Circuits, c)
					}
				}
				row := EnvPriceRow{Provider: p.Name, Model: m.ID, From: "unpriced"}
				switch {
				case m.SheetPrice != nil:
					row.Price, row.From = m.SheetPrice, "sheet"
					if sheet.BuiltIn {
						row.From = "built-in"
					}
				case m.Price != nil:
					row.Price, row.From = m.Price, "provider"
				}
				out.Prices.Rows = append(out.Prices.Rows, row)
			}
			out.Providers = append(out.Providers, ep)
			newest(p.UpdatedAt, p.UpdatedBy, "provider:"+p.Name)
		}
	}
	// access
	a := r.Access
	out.Access.OperatorAudiences = append(out.Access.OperatorAudiences, a.Operators...)
	for aud, scopes := range a.Resolved {
		from := "default"
		if _, ok := a.Flagged[aud]; ok {
			from = "flag"
		}
		if aud == domain.AudienceAnonymous || aud == domain.AudienceService {
			from = "reserved"
		}
		op := false
		for _, o := range a.Operators {
			op = op || o == aud
		}
		out.Access.Audiences = append(out.Access.Audiences, EnvAudience{Audience: aud, Scopes: append([]string{}, scopes...), Operator: op, From: from})
	}
	sort.Slice(out.Access.Audiences, func(i, j int) bool { return out.Access.Audiences[i].Audience < out.Access.Audiences[j].Audience })
	if r.Capabilities != nil {
		caps := r.Capabilities(ctx)
		out.Access.Issuer.Chain = append(out.Access.Issuer.Chain, caps.Auth.Chain...)
		out.Access.Issuer.Tiers = append(out.Access.Issuer.Tiers, caps.Auth.Tiers...)
		for _, f := range caps.Features {
			out.Reference.Features = append(out.Reference.Features, f.Name)
		}
		for _, m := range caps.Modules {
			out.Reference.Modules = append(out.Reference.Modules, EnvModule{Name: m.Name, Kind: "resource"})
		}
	}
	if r.Identities != nil {
		ids, err := r.Identities(ctx)
		if err != nil {
			return EnvSettings{}, err
		}
		for _, m := range ids {
			e := EnvIdentity{Subject: m.Subject, Name: m.Name, Audience: m.Audience, Attributes: m.Attributes, CreatedBy: m.CreatedBy, CreatedAt: m.CreatedAt,
				InvitedAt: m.InvitedAt, RedeemedAt: m.RedeemedAt, RevokedAt: m.RevokedAt, InviteExpiresAt: m.InviteExpiresAt}
			if m.RedeemedAt == nil && !m.Revoked() {
				out.Access.Invites = append(out.Access.Invites, e)
			} else {
				out.Access.Identities = append(out.Access.Identities, e)
			}
		}
	}
	if r.Config != nil {
		cv, err := r.Config(ctx)
		if err != nil {
			return EnvSettings{}, err
		}
		out.Tunables.Writable = cv.Writable
		for _, k := range cv.Keys {
			t := EnvTunable{Key: k.Key, Type: k.Type, Default: k.Default, Description: k.Description, Enum: k.Enum, Live: k.Live, Value: k.Value, Set: k.Set,
				By: k.By, Nodes: k.Nodes, Drift: k.Drift}
			if t.Nodes == nil {
				t.Nodes = map[string]string{}
			}
			if !k.UpdatedAt.IsZero() {
				at := k.UpdatedAt
				t.UpdatedAt = &at
				newest(at, k.By, "tunable:"+k.Key)
			}
			out.Tunables.Rows = append(out.Tunables.Rows, t)
		}
	}
	if r.SchemaKeys != nil {
		out.Reference.SchemaKeys = r.SchemaKeys()
	}
	return out, nil
}
