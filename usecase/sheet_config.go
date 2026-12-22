package usecase

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The configuration part of the sheet (docs/2026-10-07-design-drafter.md §2): the
// fields the configuration sets, a sentence each, written from the field's
// description in catalog.SettingsSchema where no plainer sentence is
// written here; then one line, everything else is the node's default. A
// credential is never on it: the configuration is redacted first, and no
// sentence prints a key or a header's value.

// configuration is the configuration section.
func configuration(f sheetFacts) SheetSection {
	sec := SheetSection{Key: SheetConfiguration, Title: "Configuration", Text: f.cfgFrom, Rows: []SheetRow{}}
	if f.cfgSet {
		sec.Rows = configRows(f.cfg, schemaIndex())
	}
	sec.Rows = append(sec.Rows, SheetRow{Label: "everything else", Text: "is the node's default"})
	return sec
}

// schemaIndex is every schema field by its path, its flat key
// ("app.budget.soft_pct", "model.*.model", "schedule.*.overlap").
func schemaIndex() map[string]catalog.SchemaField {
	out := map[string]catalog.SchemaField{}
	var walk func([]catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			out[f.Path] = f
			walk(f.Fields)
		}
	}
	// the kernel's tree: the sheet's rows are the kernel's sections (a
	// component's section is the reference's and the schema's)
	walk(catalog.SettingsSchema(nil))
	return out
}

// configRows is a row per field the configuration sets, in the schema's
// order.
func configRows(s domain.AppSettings, idx map[string]catalog.SchemaField) []SheetRow {
	var rows []SheetRow
	row := func(label, text string) { rows = append(rows, SheetRow{Label: label, Text: text}) }
	for _, r := range sortedKeys(s.Roles) {
		row("role."+r, "the role "+r+" is held by "+admitList(s.Roles[r]))
	}
	for _, k := range sortedKeys(s.Vars) {
		row("var."+k, fmt.Sprintf("%s is %q", k, s.Vars[k]))
	}
	if s.Lifetime != nil {
		rows = append(rows, lifetimeRows("app.lifetime", *s.Lifetime, idx)...)
	}
	if b := s.Budget; b != nil {
		if b.SessionMicros > 0 {
			row("app.budget.session_micros", "sessions may spend "+dollars(b.SessionMicros))
		}
		rest := *b
		rest.SessionMicros = 0
		rows = append(rows, genericRows("app.budget", rest, idx)...)
	}
	for i, c := range s.Caps {
		row(fmt.Sprintf("app.caps[%d]", i), capSentence(c))
	}
	if s.Model != nil {
		row("app.model", "agents on no mapped role run "+modelSentence(*s.Model))
	}
	for _, role := range sortedKeys(s.Models) {
		row("model."+role, "the "+role+" role runs "+modelSentence(s.Models[role]))
	}
	for _, name := range sortedKeys(s.Actors) {
		row("actor."+name, "agent "+name+" "+tuningSentence(s.Actors[name]))
	}
	for _, name := range sortedKeys(s.Capabilities) {
		row("capability."+name, capabilitySentence(name, s.Capabilities[name]))
	}
	for _, name := range sortedKeys(s.HTTP) {
		row("http."+name, "endpoint "+name+" "+httpSentence(s.HTTP[name]))
	}
	if s.Guardrails != nil {
		row("app.guardrails", guardrailsSentence(*s.Guardrails))
	}
	if s.Supervisor != nil && s.Supervisor.Mode != "" {
		row("app.supervisor.mode", "the supervisor may "+string(s.Supervisor.Mode))
	}
	if s.Loop != nil {
		rows = append(rows, genericRows("app.loop", *s.Loop, idx)...)
	}
	if s.ToolPolicy != nil {
		rows = append(rows, genericRows("app.tools", *s.ToolPolicy, idx)...)
	}
	for _, id := range sortedKeys(s.Prompts) {
		if v := s.Prompts[id]; v.Inline() {
			row("prompt."+id, "given inline")
		} else {
			row("prompt."+id, "read from "+v.Pointer)
		}
	}
	for _, name := range sortedKeys(s.Tools) {
		row("tool."+name, "what the model is shown of tool "+name+" is tuned")
	}
	for _, kind := range sortedKeys(s.Artifacts) {
		l := s.Artifacts[kind]
		var parts []string
		if l.MaxBytes > 0 {
			parts = append(parts, fmt.Sprintf("a version holds at most %d bytes", l.MaxBytes))
		}
		if l.MaxCount > 0 {
			parts = append(parts, fmt.Sprintf("at most %d live in one scope", l.MaxCount))
		}
		if len(parts) > 0 {
			row("app.artifacts."+kind, kind+": "+strings.Join(parts, "; "))
		}
	}
	if r := s.Retention; r != nil {
		if r.ArchiveAfter != 0 {
			row("app.retention.archive_after", retainSentence(r.ArchiveAfter, "closed sessions are archived after ", "closed sessions are never archived"))
		}
		if r.PurgeAfter != 0 {
			row("app.retention.purge_after", retainSentence(r.PurgeAfter, "archived sessions are purged after ", "archived sessions are kept for good"))
		}
	}
	return rows
}

// genericRows is a row per field v sets (v's JSON, flattened one level
// under prefix), each its value and the schema's description of it.
func genericRows(prefix string, v any, idx map[string]catalog.SchemaField) []SheetRow {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var rows []SheetRow
	for _, k := range schemaOrder(prefix, fields, idx) {
		val := fields[k]
		if isEmptyJSON(val) {
			continue
		}
		path := prefix + "." + k
		text := plainJSON(val)
		if d := idx[path].Description; d != "" {
			text += ": " + d
		}
		rows = append(rows, SheetRow{Label: path, Text: text})
	}
	return rows
}

// schemaOrder is fields' keys in the order the schema lists them under
// prefix, then any it does not list, by name.
func schemaOrder(prefix string, fields map[string]json.RawMessage, idx map[string]catalog.SchemaField) []string {
	order := map[string]int{}
	var walk func([]catalog.SchemaField)
	n := 0
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			order[f.Path] = n
			n++
			walk(f.Fields)
		}
	}
	walk(catalog.SettingsSchema(nil))
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		oi, iok := order[prefix+"."+keys[i]]
		oj, jok := order[prefix+"."+keys[j]]
		switch {
		case iok && jok:
			return oi < oj
		case iok != jok:
			return iok
		}
		return keys[i] < keys[j]
	})
	return keys
}

func isEmptyJSON(v json.RawMessage) bool {
	switch strings.TrimSpace(string(v)) {
	case "", "null", "0", `""`, "false", "[]", "{}":
		return true
	}
	return false
}

// plainJSON is a JSON value as a person writes it: a string bare,
// anything else as JSON.
func plainJSON(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return string(v)
}

func lifetimeRows(prefix string, l domain.LifetimeConfig, idx map[string]catalog.SchemaField) []SheetRow {
	var rows []SheetRow
	if l.Max > 0 {
		rows = append(rows, SheetRow{Label: prefix + ".max", Text: "an agent lives at most " + humanDuration(time.Duration(l.Max))})
	}
	if l.Idle > 0 {
		rows = append(rows, SheetRow{Label: prefix + ".idle", Text: "an agent idle for " + humanDuration(time.Duration(l.Idle)) + " is closed"})
	}
	rest := l
	rest.Max, rest.Idle = 0, 0
	return append(rows, genericRows(prefix, rest, idx)...)
}

// modelSentence is a model config in words: the model, its API and the
// host it is reached through, and the other things it sets (never a key's
// or a header's value).
func modelSentence(m domain.ModelConfig) string {
	s := "the node's model"
	if m.Provider != "" {
		s = "the provider's model"
	}
	if m.Model != "" {
		s = m.Model
	}
	if m.Provider != "" {
		s += " on " + m.Provider // the provider is the endpoint; the fields below override it
	}
	if m.API != "" {
		s += " (" + m.API + ")"
	}
	if m.Provider == "" || m.BaseURL != "" {
		s += " through " + hostOf(m.BaseURL)
	}
	var also []string
	if len(m.Headers) > 0 {
		also = append(also, "headers "+strings.Join(sortedKeys(m.Headers), ", "))
	}
	if m.Temperature != nil {
		also = append(also, "temperature "+strconv.FormatFloat(*m.Temperature, 'f', -1, 64))
	}
	if m.MaxTokens > 0 {
		also = append(also, fmt.Sprintf("at most %d tokens", m.MaxTokens))
	}
	if m.Reasoning != "" {
		also = append(also, "reasoning "+m.Reasoning)
	}
	if m.Structured != "" {
		also = append(also, "structured "+m.Structured)
	}
	if len(m.Fallbacks) > 0 {
		var fb []string
		for _, f := range m.Fallbacks {
			if f.Model != "" {
				fb = append(fb, f.Model)
			}
		}
		if len(fb) > 0 {
			also = append(also, "falling back to "+strings.Join(fb, ", "))
		} else {
			also = append(also, fmt.Sprintf("%d fallbacks", len(m.Fallbacks)))
		}
	}
	if m.Price != nil {
		also = append(also, "a price")
	}
	if len(also) > 0 {
		s += ", with " + strings.Join(also, ", ")
	}
	return s
}

// hostOf is the host a base URL names; a reference ("${NAME}") as written;
// none, the node's endpoint.
func hostOf(base string) string {
	if base == "" {
		return "the node's endpoint"
	}
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		return u.Host
	}
	return base
}

// capSentence is a cap in words: "a subtree cap on cost_micros: stop at 500000".
func capSentence(c domain.Cap) string {
	th := make([]string, len(c.Thresholds))
	for i, t := range c.Thresholds {
		th[i] = fmt.Sprintf("%s at %d", t.Action, t.At)
	}
	return fmt.Sprintf("a %s cap on %s: %s", c.Scope, c.Counter, strings.Join(th, ", "))
}

func tuningSentence(t domain.ActorTuning) string {
	var parts []string
	if t.Model != nil {
		parts = append(parts, "runs "+modelSentence(*t.Model))
	}
	if t.Lifetime != nil {
		var l []string
		if t.Lifetime.Max > 0 {
			l = append(l, "lives at most "+humanDuration(time.Duration(t.Lifetime.Max)))
		}
		if t.Lifetime.Idle > 0 {
			l = append(l, "closes after "+humanDuration(time.Duration(t.Lifetime.Idle))+" idle")
		}
		if len(l) == 0 {
			l = append(l, "has its own lifetime")
		}
		parts = append(parts, strings.Join(l, ", "))
	}
	if t.Guardrails != nil {
		parts = append(parts, "has its own tool policy ("+guardrailsSentence(*t.Guardrails)+")")
	}
	if len(t.Caps) > 0 {
		caps := make([]string, len(t.Caps))
		for i, c := range t.Caps {
			caps[i] = capSentence(c)
		}
		parts = append(parts, "is capped: "+strings.Join(caps, "; "))
	}
	if len(parts) == 0 {
		return "is named with nothing set"
	}
	return strings.Join(parts, "; ")
}

func guardrailsSentence(g domain.GuardrailsConfig) string {
	var parts []string
	for _, r := range g.Rules {
		p := r.Match + " → " + r.Action
		if r.Reason != "" {
			p += " (" + r.Reason + ")"
		}
		parts = append(parts, p)
	}
	for _, tool := range sortedKeys(g.PerTurnCap) {
		parts = append(parts, fmt.Sprintf("%s at most %d a turn", tool, g.PerTurnCap[tool]))
	}
	if g.MaxRepeatCalls > 0 {
		parts = append(parts, fmt.Sprintf("an identical call at most %d times a turn", g.MaxRepeatCalls))
	}
	if g.PinSignatures {
		parts = append(parts, "registry tool signatures pinned")
	}
	if g.Cycles != nil {
		parts = append(parts, "its own cycle guard")
	}
	if g.LeakedCalls != "" {
		parts = append(parts, "a printed tool call: "+g.LeakedCalls)
	}
	if len(parts) == 0 {
		return "the default tool policy"
	}
	return "tool policy: " + strings.Join(parts, "; ")
}

func retainSentence(r domain.Retain, after, never string) string {
	if r == domain.RetainNever {
		return never
	}
	return after + humanDuration(time.Duration(r))
}

// humanDuration is a duration as a person says it: "14 days", "2h",
// "30m".
func humanDuration(d time.Duration) string {
	day := 24 * time.Hour
	if d >= day && d%day == 0 {
		if d == day {
			return "1 day"
		}
		return strconv.Itoa(int(d/day)) + " days"
	}
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// dollars is micro-dollars as money: $0.10, $2.00, $0.0005.
func dollars(micros int64) string {
	whole := float64(micros) / 1e6
	if micros%10_000 == 0 {
		return fmt.Sprintf("$%.2f", whole)
	}
	return "$" + strconv.FormatFloat(whole, 'f', -1, 64)
}

// httpSentence is one endpoint's settings in words: where it points, what
// credential it carries (the settings are redacted: a reference shows, a
// literal is [redacted]), its headers by name, its timeout.
func httpSentence(h domain.HTTPEndpointSettings) string {
	var parts []string
	if h.URL != "" {
		parts = append(parts, "points at "+h.URL)
	}
	if h.Credential != "" {
		parts = append(parts, "carries the credential "+h.Credential)
	}
	if len(h.Headers) > 0 {
		parts = append(parts, "sends "+strings.Join(sortedKeys(h.Headers), ", "))
	}
	if h.Timeout != nil {
		parts = append(parts, "times out after "+humanDuration(h.Timeout.D()))
	}
	if len(parts) == 0 {
		return "takes the bundle's declaration as it is"
	}
	return strings.Join(parts, "; ")
}

// capabilitySentence says what the environment's capabilities setting
// does to one module.
func capabilitySentence(name string, p domain.CapabilityPolicy) string {
	switch {
	case p.Refused():
		return "the environment refuses " + name
	case p.NoServerTools:
		return "the environment refuses every " + name + " server tool"
	case p.ServerTools != nil:
		return "the environment allows only these " + name + " server tools: " + strings.Join(p.ServerTools, ", ")
	case p.Hosts != nil && len(p.Hosts) == 0:
		return name + " may reach no host"
	case p.Hosts != nil:
		return name + " may reach only " + strings.Join(p.Hosts, ", ")
	case name == domain.NodeModule:
		np, ok := domain.NodePolicyOf(p)
		if !ok {
			return name + " has no policy (scopes and apps), so it is refused"
		}
		apps := "no app"
		if len(np.Apps) > 0 {
			apps = strings.Join(np.Apps, ", ")
		}
		return name + " acts with " + strings.Join(np.Scopes, ", ") + " on " + apps
	}
	return name + " is allowed"
}
