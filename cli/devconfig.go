package cli

import (
	"bytes"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// The dev block of arbor.yaml (docs/2026-10-10-design-application.md §7): what arbor
// dev watch runs the project's local node with when neither the command
// line nor the environment says otherwise. It holds non-secret values only:
// a credential belongs in .env, which is never committed.
//
//	dev:
//	  port: 8787                      # the local node's port
//	  ui: http://localhost:5173       # proxy the console (/ui/) to this Vite dev server
//	  model:
//	    name: '@cf/qwen/qwen3.8-27b'
//	    api: chat                     # responses | chat | anthropic
//	    base_url: https://…/v1
//	    idle_timeout: 4m
//	  cors: [http://localhost:3000]   # origins a browser app may call the node from

// devBlock is arbor.yaml's dev block; every key is optional.
type devBlock struct {
	Port  int      `yaml:"port"`
	UI    string   `yaml:"ui"`
	Model devModel `yaml:"model"`
	// CORS are the origins a browser app on another origin may call the
	// local node from (--cors-origins): origins, or "*" (the local node
	// is a development node).
	CORS []string `yaml:"cors"`
}

// devModel is the dev block's base model.
type devModel struct {
	Name        string `yaml:"name"`
	API         string `yaml:"api"`
	BaseURL     string `yaml:"base_url"`
	IdleTimeout string `yaml:"idle_timeout"`
}

// devSecretReason is why a credential under dev: is refused.
const devSecretReason = "a secret belongs in .env (ARBOR_MODEL_API_KEY, ARBOR_MODEL_HEADERS), never in arbor.yaml"

// devSecretKey reports whether a key under dev: names a credential.
func devSecretKey(k string) bool {
	switch k {
	case "api_key", "headers", "header", "token", "secret":
		return true
	}
	return false
}

// parseDevBlock reads arbor.yaml's dev block from its node (the zero block
// when there is none). A key naming a credential anywhere under it is
// refused first, then any key the block does not know (strict decoding),
// then a value out of range.
func parseDevBlock(node *yaml.Node) (devBlock, error) {
	if node == nil || node.Kind == 0 || node.Tag == "!!null" {
		return devBlock{}, nil
	}
	if field := devSecretPath(node, "dev"); field != "" {
		return devBlock{}, domain.Invalid(devSecretReason, domain.FieldDetail(field, "secret", devSecretReason))
	}
	var buf bytes.Buffer
	if err := yaml.NewEncoder(&buf).Encode(node); err != nil {
		return devBlock{}, domain.Internal("read "+usecase.ProjectFile+"'s dev block", err)
	}
	dec := yaml.NewDecoder(&buf)
	dec.KnownFields(true)
	var d devBlock
	if err := dec.Decode(&d); err != nil {
		return devBlock{}, domain.Invalid(usecase.ProjectFile+"'s dev block has a key it does not know, or a value of the wrong type",
			domain.FieldDetail("dev", "format", err.Error()+" (dev takes port, ui, model.name, model.api, model.base_url, model.timeout, cors)"))
	}
	if err := d.validate(); err != nil {
		return devBlock{}, err
	}
	return d, nil
}

// devSecretPath is the dotted path of the first key under n that names a
// credential ("" when none), at any depth.
func devSecretPath(n *yaml.Node, path string) string {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if devSecretKey(k) {
				return path + "." + k
			}
			if p := devSecretPath(n.Content[i+1], path+"."+k); p != "" {
				return p
			}
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			if p := devSecretPath(c, path+"."+strconv.Itoa(i)); p != "" {
				return p
			}
		}
	}
	return ""
}

// validate checks the block's values.
func (d devBlock) validate() error {
	invalid := func(field, code, msg string) error {
		return domain.Invalid(usecase.ProjectFile+"'s dev block has a value out of range", domain.FieldDetail(field, code, msg))
	}
	if d.Port < 0 || d.Port > 65535 {
		return invalid("dev.port", "range", strconv.Itoa(d.Port)+": a port is 1 to 65535")
	}
	if d.UI != "" {
		if u, err := url.Parse(d.UI); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return invalid("dev.ui", "format.url", d.UI+": the Vite dev server's base URL, e.g. http://localhost:5173")
		}
	}
	if err := httpapi.ValidateCORSOrigins(d.CORS, true); err != nil {
		de := domain.As(err)
		return invalid("dev.cors", de.Details[0].Code, de.Details[0].Message)
	}
	switch d.Model.API {
	case "", "responses", "chat", "anthropic":
	default:
		return invalid("dev.model.api", "one_of", d.Model.API+": responses | chat | anthropic")
	}
	if d.Model.IdleTimeout != "" {
		if v, err := time.ParseDuration(d.Model.IdleTimeout); err != nil || v < 0 {
			return invalid("dev.model.idle_timeout", "format.duration", d.Model.IdleTimeout+": a duration, e.g. 4m")
		}
	}
	return nil
}

// ---- the precedence ------------------------------------------------------------

// devPick is one dev setting by arbor dev watch's precedence, highest first:
// the flag when the command line set it, the ARBOR_* variable (which .env
// fills) when set, the dev block's value when it names one, the built-in
// default.
func devPick(flag string, flagSet bool, env, block, def string) string {
	switch {
	case flagSet:
		return flag
	case env != "":
		return env
	case block != "":
		return block
	default:
		return def
	}
}

// devKey is one setting arbor dev watch takes from the dev block: its flag,
// its variable and the block's value.
type devKey struct {
	Flag  string
	Env   string
	Block func(devBlock) string
}

// devKeys is every setting the dev block feeds, by flag. dev watch's port
// is one of them (it never reads .arbor/port; the other commands do, through
// project.localPort).
func devKeys() []devKey {
	return []devKey{
		{Flag: "port", Env: devPortEnv, Block: devBlockPort},
		{Flag: "ui-dev", Env: "ARBOR_UI_DEV", Block: func(d devBlock) string { return d.UI }},
		{Flag: "model", Env: "ARBOR_MODEL", Block: func(d devBlock) string { return d.Model.Name }},
		{Flag: "model-api", Env: "ARBOR_MODEL_API", Block: func(d devBlock) string { return d.Model.API }},
		{Flag: "model-base-url", Env: "ARBOR_MODEL_BASE_URL", Block: func(d devBlock) string { return d.Model.BaseURL }},
		{Flag: "model-idle-timeout", Env: "ARBOR_MODEL_IDLE_TIMEOUT", Block: func(d devBlock) string { return d.Model.IdleTimeout }},
		{Flag: "cors-origins", Env: "ARBOR_CORS_ORIGINS", Block: func(d devBlock) string { return strings.Join(d.CORS, ",") }},
	}
}

// devBlockPort is the block's port as a flag value ("" when it names none).
func devBlockPort(d devBlock) string {
	if d.Port == 0 {
		return ""
	}
	return strconv.Itoa(d.Port)
}

// devPortEnv is the variable that names the local node's port.
const devPortEnv = "ARBOR_DEV_PORT"

// devFlag is a flag as the resolver reads it: its value, whether the
// command line set it, and its built-in default.
type devFlag struct {
	Value   string
	Changed bool
	Default string
}

// resolveDev is the value of every dev key by devPick's precedence, by
// flag name. A flag lookup that names no flag leaves that key out.
func resolveDev(d devBlock, flag func(name string) (devFlag, bool), getenv func(string) string) map[string]string {
	out := map[string]string{}
	for _, k := range devKeys() {
		f, ok := flag(k.Flag)
		if !ok {
			continue
		}
		out[k.Flag] = devPick(f.Value, f.Changed, strings.TrimSpace(getenv(k.Env)), k.Block(d), f.Default)
	}
	return out
}

// applyDevBlock sets each of cmd's dev flags the command line did not set to
// its value by resolveDev, the port included. Cobra computed the flags' defaults when it registered
// them (dotenv.go), so the block can only be applied here, once the
// command line is parsed.
func applyDevBlock(cmd *cobra.Command, d devBlock) error {
	flags := cmd.Flags()
	lookup := func(name string) (devFlag, bool) {
		f := flags.Lookup(name)
		if f == nil {
			return devFlag{}, false
		}
		return devFlag{Value: f.Value.String(), Changed: f.Changed, Default: f.DefValue}, true
	}
	values := resolveDev(d, lookup, os.Getenv)
	for _, name := range sortedMapKeys(values) {
		f, v := flags.Lookup(name), values[name]
		if f.Changed || v == f.Value.String() {
			continue
		}
		if err := f.Value.Set(v); err != nil {
			return domain.Invalid("not a value for --"+name, domain.FieldDetail(name, "format", v+": "+err.Error()))
		}
	}
	return nil
}
