package price

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
)

// Sheet is a table of prices: dollars per million tokens for each of the
// buckets a call is billed in, per model, from a date; and dollars per call
// for tools that do not report their own cost.
type Sheet struct {
	version string
	entries []entry
	tools   []toolEntry
}

type toolEntry struct {
	match   string // found anywhere in the tool's name, case-insensitive
	perCall float64
}

type entry struct {
	provider  string // "" matches any
	match     string // found anywhere in the model name, case-insensitive
	exact     bool   // match is the whole model name (SheetOf)
	validFrom time.Time
	input     float64
	output    float64
	cacheRead float64
	cacheWrit float64
	efforts   []string // the reasoning levels the model accepts; nil: unknown
	// serverTools is the price of one of the provider's own tools' use,
	// dollars per 1,000 uses by the tool's versionless name; a tool the
	// entry does not list is unpriced.
	serverTools map[string]float64
}

type sheetDoc struct {
	Version string `yaml:"version"`
	Models  []struct {
		Provider  string     `yaml:"provider"`
		Match     string     `yaml:"match"`
		ValidFrom *time.Time `yaml:"valid_from"`
		// Efforts are the reasoning levels the model accepts (none, low,
		// medium, high, xhigh, max), when its provider documents them; none
		// listed is unknown, and a level goes to the model as it is.
		Efforts *[]string `yaml:"efforts"`
		// PerThousand is the price of the provider's own tools' uses
		// (web_search, web_fetch), dollars per 1,000 uses by tool.
		PerThousand map[string]*float64 `yaml:"per_thousand"`
		PerMillion  struct {
			Input      *float64 `yaml:"input"`
			Output     *float64 `yaml:"output"`
			CacheRead  *float64 `yaml:"cache_read"`
			CacheWrite *float64 `yaml:"cache_write"`
		} `yaml:"per_million"`
	} `yaml:"models"`
	Tools []struct {
		Match   string   `yaml:"match"`
		PerCall *float64 `yaml:"per_call"`
	} `yaml:"tools"`
}

// ParseSheet reads a sheet from YAML (or JSON, which is YAML). Every entry
// must price input and output (0 when free); a cache bucket left out is
// billed at the entry's input rate (domain.ModelPrice.Effective; owner,
// 2026-10-28), and EffectiveSheet writes that rate into the sheet the node
// serves.
func ParseSheet(raw []byte) (*Sheet, error) {
	var doc sheetDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, domain.Invalid("the price sheet is not readable", domain.FieldDetail("sheet", "format.yaml", err.Error()))
	}
	var ds []domain.Detail
	if strings.TrimSpace(doc.Version) == "" {
		ds = append(ds, domain.FieldDetail("version", "required", "a sheet names its version: every cost records the sheet that priced it"))
	}
	s := &Sheet{version: doc.Version}
	seen := map[string]bool{}
	for i, m := range doc.Models {
		at := fmt.Sprintf("models[%d]", i)
		if strings.TrimSpace(m.Match) == "" {
			ds = append(ds, domain.FieldDetail(at+".match", "required", "an entry names the model it prices"))
		}
		e := entry{provider: strings.ToLower(m.Provider), match: strings.ToLower(m.Match)}
		if m.ValidFrom != nil {
			e.validFrom = *m.ValidFrom
		}
		if m.Efforts != nil {
			if d, ok := effortsDetail(at+".efforts", *m.Efforts); ok {
				ds = append(ds, d)
			} else {
				e.efforts = slices.Clone(*m.Efforts)
			}
		}
		pm := domain.ModelPrice{Input: m.PerMillion.Input, Output: m.PerMillion.Output,
			CacheRead: m.PerMillion.CacheRead, CacheWrite: m.PerMillion.CacheWrite}.Effective()
		for name, p := range map[string]struct {
			in  *float64
			out *float64
		}{
			"input": {pm.Input, &e.input}, "output": {pm.Output, &e.output},
			"cache_read": {pm.CacheRead, &e.cacheRead}, "cache_write": {pm.CacheWrite, &e.cacheWrit},
		} {
			switch {
			case p.in == nil && (name == "cache_read" || name == "cache_write"):
				// absent only when input is: the input's detail says it
			case p.in == nil:
				ds = append(ds, domain.FieldDetail(at+".per_million."+name, "required", name+" must be priced, as 0 when it is free"))
			case *p.in < 0 || math.IsNaN(*p.in) || math.IsInf(*p.in, 0):
				ds = append(ds, domain.FieldDetail(at+".per_million."+name, "range", name+" must be a price of 0 or more"))
			default:
				*p.out = *p.in
			}
		}
		for name, v := range m.PerThousand {
			switch {
			case v == nil || *v < 0 || math.IsNaN(*v) || math.IsInf(*v, 0):
				ds = append(ds, domain.FieldDetail(at+".per_thousand."+name, "range", name+" must be a price of 0 or more, in dollars per 1,000 uses"))
			default:
				if e.serverTools == nil {
					e.serverTools = map[string]float64{}
				}
				e.serverTools[name] = *v
			}
		}
		key := e.provider + "|" + e.match + "|" + e.validFrom.UTC().Format(time.RFC3339)
		if seen[key] {
			ds = append(ds, domain.FieldDetail(at, "duplicate", "another entry prices the same model from the same date"))
		}
		seen[key] = true
		s.entries = append(s.entries, e)
	}
	for i, t := range doc.Tools {
		at := fmt.Sprintf("tools[%d]", i)
		if strings.TrimSpace(t.Match) == "" {
			ds = append(ds, domain.FieldDetail(at+".match", "required", "an entry names the tool it prices"))
		}
		switch {
		case t.PerCall == nil:
			ds = append(ds, domain.FieldDetail(at+".per_call", "required", "per_call must be priced, as 0 when the tool is free"))
		case *t.PerCall < 0 || math.IsNaN(*t.PerCall) || math.IsInf(*t.PerCall, 0):
			ds = append(ds, domain.FieldDetail(at+".per_call", "range", "per_call must be a price of 0 or more"))
		default:
			s.tools = append(s.tools, toolEntry{match: strings.ToLower(t.Match), perCall: *t.PerCall})
		}
	}
	if len(ds) > 0 {
		return nil, domain.Invalid("invalid price sheet", ds...)
	}
	return s, nil
}

// effortsDetail is the refusal of an efforts list that is empty, names a
// level Arbor lacks or names one twice (ok false when the list is fine).
func effortsDetail(field string, list []string) (domain.Detail, bool) {
	known := domain.ModelReasoningEfforts()
	switch {
	case len(list) == 0:
		return domain.FieldDetail(field, "required", "efforts lists at least one level, or is left out when the model's levels are not known"), true
	}
	seen := map[string]bool{}
	for _, l := range list {
		if !slices.Contains(known, l) {
			return domain.FieldDetail(field, "enum", fmt.Sprintf("efforts names %q, which is not one of %s", l, strings.Join(known, ", "))), true
		}
		if seen[l] {
			return domain.FieldDetail(field, "duplicate", fmt.Sprintf("efforts names %q twice", l)), true
		}
		seen[l] = true
	}
	return domain.Detail{}, false
}

// Profiler is a source of what a model's provider documents of it: the
// reasoning levels it accepts. ok is false when it does not know (no entry
// lists any), and a caller then sends a level as it is.
type Profiler interface {
	Efforts(ctx context.Context, req Request) (efforts []string, ok bool)
	// EffortsOf is Efforts for a model alone, by whatever API serves it.
	EffortsOf(ctx context.Context, model string) (efforts []string, ok bool)
}

// Efforts implements Profiler: the levels the best entry for the model
// lists (found as a price is: the longest match, the API's own entry over a
// general one), and ok false when that entry lists none.
func (s *Sheet) Efforts(_ context.Context, req Request) ([]string, bool) {
	e, ok := s.find(req)
	if !ok || e.efforts == nil {
		return nil, false
	}
	return slices.Clone(e.efforts), true
}

// EffortsOf is Efforts for a model alone, by whatever API serves it: what
// a configuration's check knows before a session names the API.
func (s *Sheet) EffortsOf(_ context.Context, modelName string) ([]string, bool) {
	e, ok := s.findIn(Request{Model: modelName}, true)
	if !ok || e.efforts == nil {
		return nil, false
	}
	return slices.Clone(e.efforts), true
}

// ModelsWithEfforts lists, sorted, the match of every entry that lists
// efforts.
func (s *Sheet) ModelsWithEfforts() []string {
	var out []string
	for _, e := range s.entries {
		if e.efforts != nil {
			out = append(out, e.match)
		}
	}
	slices.Sort(out)
	return out
}

// PriceTool implements ToolPricer: dollars per call, the longest match on
// the tool's name winning.
func (s *Sheet) PriceTool(_ context.Context, req ToolRequest) (domain.Cost, error) {
	name := strings.ToLower(req.Tool)
	var best toolEntry
	found := false
	for _, t := range s.tools {
		if t.match == "" || !strings.Contains(name, t.match) {
			continue
		}
		if !found || len(t.match) > len(best.match) {
			best, found = t, true
		}
	}
	if !found {
		return domain.Unpriced(), nil
	}
	return domain.Priced(int64(math.Round(best.perCall*1_000_000)), domain.CostFromSheet, s.version), nil
}

// Version is the sheet's version.
func (s *Sheet) Version() string { return s.version }

// Price implements Pricer.
func (s *Sheet) Price(_ context.Context, req Request) (domain.Cost, error) {
	e, ok := s.find(req)
	if !ok {
		return domain.Unpriced(), nil
	}
	u := req.Usage
	c := domain.Cost{
		Priced: true, Source: domain.CostFromSheet, SheetVersion: s.version,
		Input: micros(u.Input, e.input), Output: micros(u.Output, e.output),
		CacheRead: micros(u.CacheRead, e.cacheRead), CacheWrite: micros(u.CacheWrite, e.cacheWrit),
		Reasoning: micros(u.Reasoning, e.output),
	}
	tools, ok := domain.ServerToolMicros(u.ServerTools, e.serverTools)
	if !ok {
		return domain.Unpriced(), nil // a tool used with no price: unknown, never free
	}
	c.Tools = tools
	c.Total = c.Input + c.Output + c.CacheRead + c.CacheWrite + c.Tools
	return c, nil
}

// PerMillion is the sheet's price for a model, dollars per million tokens
// by bucket, as a settings price is written (domain.ModelPrice), when the
// sheet names it: the price a provider's model list shows from the sheet
// (docs/2026-10-08-design-providers.md §1).
func (s *Sheet) PerMillion(req Request) (domain.ModelPrice, bool) {
	e, ok := s.find(req)
	if !ok {
		return domain.ModelPrice{}, false
	}
	in, out, cr, cw := e.input, e.output, e.cacheRead, e.cacheWrit
	return domain.ModelPrice{Input: &in, Output: &out, CacheRead: &cr, CacheWrite: &cw, Tools: maps.Clone(e.serverTools)}, true
}

// Entry is one model's price for SheetOf: the API that serves it (""
// matches any), its exact id, and the price.
type Entry struct {
	Provider string
	Model    string
	Price    domain.ModelPrice
}

// SheetOf is a sheet of exact entries: each prices only the model id it
// names (not every name containing it, as a parsed sheet's match does). An
// absent cache bucket is the input rate (domain.ModelPrice.Effective), any
// other unpriced bucket free. It is how the prices operators typed on a
// provider's models price a call the sheets do not (docs/2026-10-08-design-providers.md
// §1).
func SheetOf(version string, entries []Entry) *Sheet {
	at := func(v *float64) float64 {
		if v == nil {
			return 0
		}
		return *v
	}
	s := &Sheet{version: version}
	for _, e := range entries {
		if e.Model == "" {
			continue
		}
		e.Price = e.Price.Effective()
		s.entries = append(s.entries, entry{provider: strings.ToLower(e.Provider), match: strings.ToLower(e.Model), exact: true,
			input: at(e.Price.Input), output: at(e.Price.Output), cacheRead: at(e.Price.CacheRead), cacheWrit: at(e.Price.CacheWrite),
			serverTools: maps.Clone(e.Price.Tools)})
	}
	return s
}

// micros is tokens at dollars per million, in micro-dollars: a million
// tokens at one dollar is a million micro-dollars.
func micros(tokens int64, perMillion float64) int64 {
	return int64(math.Round(float64(tokens) * perMillion))
}

// find picks the entry for a call: in force at the time, naming the
// provider or any, with the longest match (so claude-opus-5-5 is not priced
// as claude-opus-5), a provider's own entry over a general one, and the
// latest date among equals.
func (s *Sheet) find(req Request) (entry, bool) { return s.findIn(req, false) }

// findIn is find, with anyAPI ignoring the entries' provider.
func (s *Sheet) findIn(req Request, anyAPI bool) (entry, bool) {
	provider, name := strings.ToLower(req.Provider), strings.ToLower(req.Model)
	var best entry
	found := false
	better := func(e entry) bool {
		if !found {
			return true
		}
		if len(e.match) != len(best.match) {
			return len(e.match) > len(best.match)
		}
		if (e.provider != "") != (best.provider != "") {
			return e.provider != ""
		}
		return e.validFrom.After(best.validFrom)
	}
	for _, e := range s.entries {
		if e.match == "" || !strings.Contains(name, e.match) || (e.exact && name != e.match) {
			continue
		}
		if !anyAPI && e.provider != "" && e.provider != provider {
			continue
		}
		if !req.At.IsZero() && e.validFrom.After(req.At) {
			continue
		}
		if better(e) {
			best, found = e, true
		}
	}
	return best, found
}

//go:embed builtin.yaml
var builtinYAML []byte

// BuiltInYAML is the built-in sheet as it ships (a copy).
func BuiltInYAML() []byte { return append([]byte(nil), builtinYAML...) }

// assumedComment marks a cache rate EffectiveSheet wrote in.
const assumedComment = "assumed: the input rate"

// EffectiveSheet is the sheet raw (valid, ParseSheet) as the node bills by
// it, and its version: the YAML as written, comments and all, with each
// absent cache bucket written in at its entry's input rate and marked
// "# assumed: the input rate", so a reader of the served sheet never sees a
// blank where a price is billed. An entry the rate is written into is
// printed in block style.
func EffectiveSheet(raw []byte) ([]byte, string, error) {
	s, err := ParseSheet(raw)
	if err != nil {
		return nil, "", err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, "", domain.Invalid("the price sheet is not readable", domain.FieldDetail("sheet", "format.yaml", err.Error()))
	}
	changed := false
	if len(doc.Content) == 1 {
		if models := mapValue(doc.Content[0], "models"); models != nil && models.Kind == yaml.SequenceNode {
			for _, m := range models.Content {
				pm := mapValue(m, "per_million")
				if pm == nil || pm.Kind != yaml.MappingNode {
					continue
				}
				in := mapValue(pm, "input")
				if in == nil {
					continue
				}
				for _, bucket := range []string{"cache_read", "cache_write"} {
					if mapValue(pm, bucket) != nil {
						continue
					}
					v := &yaml.Node{Kind: yaml.ScalarNode, Tag: in.Tag, Value: in.Value, LineComment: "# " + assumedComment}
					pm.Content = append(pm.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: bucket}, v)
					pm.Style &^= yaml.FlowStyle
					m.Style &^= yaml.FlowStyle
					changed = true
				}
			}
		}
	}
	if !changed {
		return append([]byte(nil), raw...), s.Version(), nil
	}
	if len(doc.Content) == 1 {
		doc.Content[0].Style &^= yaml.FlowStyle
		if models := mapValue(doc.Content[0], "models"); models != nil {
			models.Style &^= yaml.FlowStyle
		}
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, "", domain.Internal("encode the effective price sheet", err)
	}
	if err := enc.Close(); err != nil {
		return nil, "", domain.Internal("encode the effective price sheet", err)
	}
	return []byte(b.String()), s.Version(), nil
}

// mapValue is the value node under key in mapping n (nil when n is not a
// mapping or has no such key).
func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// BuiltIn is the sheet shipped in the binary: the floor behind any other
// pricer. It carries only prices with a published source; a model it does
// not list is unpriced until a sheet that lists it is configured.
func BuiltIn() *Sheet {
	s, err := ParseSheet(builtinYAML)
	if err != nil {
		panic("price: the built-in sheet is invalid: " + err.Error()) // a build-time fact, covered by TestBuiltInSheet
	}
	return s
}
