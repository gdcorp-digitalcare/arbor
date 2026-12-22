package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

// Contract is what the layer above an app binds to (docs/2026-10-10-design-application.md
// §4): the surface a client, a generated package or another app sees, and
// nothing of how the app does its work. A release whose contract differs from
// the line's latest must raise the major (below 1.0, the minor). It is
// canonical: maps serialize sorted, lists are sorted, raw JSON (schemas,
// declarations) is re-encoded with sorted keys, so two spellings of one
// contract hash the same.
//
// In it: the roots and the exposed ones with their signals (each root's route mode, the roles it
// admits, whether it may end its session), the participant roles, the peer
// edges, the inputs and the partition input and its mode, the artifact kinds and their
// declarations, the client tools and the client events, and the settings
// the bundle asks of the environment (vars, labels, model roles, imports,
// the http endpoints' names and methods, the audiences), and each typed
// reply's schema (not its retries). Not in it: prompt
// text, instructions, definitions that are not roots, doc files, skills.
type Contract struct {
	// Exposed is the roots the session declaration exposes, in declared
	// order, each with the platform signals its clients are shown: what a
	// client may reach and what it is sent.
	Exposed      []ExposedRoot              `json:"exposed"`
	Roots        []ContractRoot             `json:"roots"`
	Participants map[string]ParticipantRole `json:"participants"`
	Peers        []PeerEdge                 `json:"peers"`
	Inputs       map[string]LabelSpec       `json:"inputs"`
	Partition    string                     `json:"partition"`
	// PartitionMode is the partition's mode when it is not many (the
	// default): many, declared or not, is the same contract.
	PartitionMode PartitionMode `json:"partition_mode,omitempty"`
	// Kinds is uses.artifacts' kinds, each declaration as given.
	Kinds       map[string]json.RawMessage `json:"kinds"`
	ClientTools []ContractClientTool       `json:"client_tools"`
	// ClientEvents is each definition's clientEvents module config, by
	// definition name.
	ClientEvents map[string]json.RawMessage `json:"client_events"`
	Settings     ContractSettings           `json:"settings"`
	// Replies is each typed reply's schema (AgentDef.Reply), by definition
	// name, as a client tool's schema is there: what a client (or a
	// parent) reads in a reply's value. Omitted when no definition
	// declares one, so an app without a typed reply hashes as it did.
	Replies map[string]json.RawMessage `json:"replies,omitempty"`
}

// ContractRoot is one root as the contract sees it.
type ContractRoot struct {
	Name        string   `json:"name"`
	Instance    string   `json:"instance"`
	Admits      []string `json:"admits"`
	EndsSession bool     `json:"ends_session"`
}

// ContractClientTool is a client tool of a definition (AgentDef.ClientTools).
type ContractClientTool struct {
	Agent       string          `json:"agent"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Params      json.RawMessage `json:"params"`
	// Output is the result's JSON Schema when the tool declares one: what
	// the client's answer is held to.
	Output json.RawMessage `json:"output,omitempty"`
}

// ContractSettings is what the bundle asks of the environment's settings.
type ContractSettings struct {
	Vars    map[string]LabelSpec `json:"vars"`
	Labels  map[string]LabelSpec `json:"labels"`
	Models  map[string]string    `json:"models"` // role -> the role it falls back to
	Imports []string             `json:"imports"`
	HTTP    map[string][]string  `json:"http"` // endpoint -> methods, sorted
}

// exclusiveMode is m's partition mode when it is not many, else "".
func exclusiveMode(m Manifest) PartitionMode {
	if mode := m.PartitionModeOf(); mode.Exclusive() {
		return mode
	}
	return ""
}

// ContractOf is m's contract.
func ContractOf(m Manifest) Contract {
	c := Contract{
		Exposed:       []ExposedRoot{},
		Roots:         []ContractRoot{},
		Participants:  map[string]ParticipantRole{},
		Peers:         append([]PeerEdge{}, m.Peers...),
		Inputs:        specsOf(m.Inputs),
		Partition:     m.PartitionInput(),
		PartitionMode: exclusiveMode(m),
		Kinds:         map[string]json.RawMessage{},
		ClientTools:   []ContractClientTool{},
		ClientEvents:  map[string]json.RawMessage{},
		Settings: ContractSettings{
			Vars:    specsOf(m.Vars),
			Labels:  specsOf(m.Labels),
			Models:  map[string]string{},
			Imports: sortedCopy(m.Imports),
			HTTP:    map[string][]string{},
		},
	}
	for _, e := range m.Session.Exposed {
		c.Exposed = append(c.Exposed, ExposedRoot{Root: e.Root, Events: e.Events})
	}
	for _, r := range sortedCopy(m.Roots) {
		def := m.Agents[r]
		c.Roots = append(c.Roots, ContractRoot{Name: r, Instance: string(def.InstanceMode()),
			Admits: sortedCopy(m.AdmittedRoles(r)), EndsSession: def.EndsSession})
	}
	for name, role := range m.ParticipantRoles() {
		role.May = sortedCopy(role.May)
		role.Join = role.JoinMode()
		c.Participants[name] = role
	}
	sort.Slice(c.Peers, func(i, j int) bool {
		if c.Peers[i].From != c.Peers[j].From {
			return c.Peers[i].From < c.Peers[j].From
		}
		return c.Peers[i].To < c.Peers[j].To
	})
	if raw, ok := m.Uses["artifacts"]; ok {
		var decl struct {
			Kinds map[string]json.RawMessage `json:"kinds"`
		}
		if json.Unmarshal(raw, &decl) == nil {
			for k, v := range decl.Kinds {
				c.Kinds[k] = canonicalJSON(v)
			}
		}
	}
	for name, def := range m.Agents {
		for _, t := range def.ClientTools {
			ct := ContractClientTool{Agent: name, Name: t.Name, Description: t.Description, Params: canonicalJSON(t.Params)}
			if len(t.Output) > 0 {
				ct.Output = canonicalJSON(t.Output)
			}
			c.ClientTools = append(c.ClientTools, ct)
		}
		if raw, ok := def.Modules[ModuleClientEvents]; ok {
			c.ClientEvents[name] = canonicalJSON(raw)
		}
		if def.Reply != nil {
			if c.Replies == nil {
				c.Replies = map[string]json.RawMessage{}
			}
			c.Replies[name] = canonicalJSON(def.Reply.Schema)
		}
	}
	sort.Slice(c.ClientTools, func(i, j int) bool {
		if c.ClientTools[i].Agent != c.ClientTools[j].Agent {
			return c.ClientTools[i].Agent < c.ClientTools[j].Agent
		}
		return c.ClientTools[i].Name < c.ClientTools[j].Name
	})
	for name, r := range m.Models {
		c.Settings.Models[name] = r.Default
	}
	for name, e := range m.HTTP {
		c.Settings.HTTP[name] = sortedCopy(e.Methods)
	}
	return c
}

// JSON is the contract's canonical encoding.
func (c Contract) JSON() []byte {
	b, err := json.Marshal(c)
	if err != nil { // every part is plain data or canonical JSON
		panic("domain: encode contract: " + err.Error())
	}
	return b
}

// Hash is the sha256 (hex) of the contract's canonical encoding.
func (c Contract) Hash() string {
	sum := sha256.Sum256(c.JSON())
	return hex.EncodeToString(sum[:])
}

// specsOf copies specs without what only documents them (Description),
// with enums kept as declared (their order is the declaration's).
func specsOf(specs map[string]LabelSpec) map[string]LabelSpec {
	out := make(map[string]LabelSpec, len(specs))
	for k, s := range specs {
		out[k] = LabelSpec{Type: s.Type, Enum: s.Enum, Pattern: s.Pattern, MaxLength: s.MaxLength,
			Mutable: s.Mutable, Required: s.Required, Default: s.Default}
	}
	return out
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

// canonicalJSON re-encodes raw with sorted keys and no insignificant
// space; raw that is not JSON is kept as a JSON string of itself, and empty
// raw is null.
func canonicalJSON(raw json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage("null")
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		b, _ := json.Marshal(string(raw))
		return b
	}
	b, err := json.Marshal(v)
	if err != nil {
		bs, _ := json.Marshal(string(raw))
		return bs
	}
	return b
}
