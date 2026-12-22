package script

import (
	"fmt"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// arbor:prompt reads the prompts the session pinned at creation
// (SessionParams.Prompts; docs/scripting.md "Prompts"):
//
//	import { loadPrompt } from 'arbor:prompt';
//	loadPrompt(id, { source?, ref? }) -> string
//
// A lookup, never a fetch: the session resolved every declared prompt once,
// so a running conversation never sees a prompt change. It reads by the
// declared id: the shipped default, or what a settings override pinned in
// its place (SessionParams.PromptByID). A source, when given, names the
// declaration ("<source>:<id>", for an id declared from two sources); a
// ref, when given, must be the one the bundle declared for that source
// and id (a session pins one version of each). It needs no grant: it reads
// the app's own pinned data. While the build evaluates the bundle there is
// no session, so a top-level call fails the build.
const promptModule = ModulePrefix + "prompt"

func promptExports(h *ModuleHost) (map[string]any, error) {
	vm := h.VM
	return map[string]any{
		"loadPrompt": func(call sobek.FunctionCall) sobek.Value {
			idArg := call.Argument(0)
			if sobek.IsUndefined(idArg) || sobek.IsNull(idArg) {
				panic(vm.NewTypeError("loadPrompt: id is required"))
			}
			id := idArg.String()
			var opts struct{ Source, Ref string }
			if o := call.Argument(1); !sobek.IsUndefined(o) && !sobek.IsNull(o) {
				obj := o.ToObject(vm)
				opts.Source = optString(obj.Get("source"))
				opts.Ref = optString(obj.Get("ref"))
			}
			if opts.Source != "" && !domain.ValidPromptSource(opts.Source) {
				panic(vm.NewTypeError("loadPrompt: source %q is not one of store, file, service", opts.Source))
			}
			if !domain.ValidPromptID(id) {
				panic(vm.NewTypeError("loadPrompt: %q is not a prompt id", id))
			}
			if opts.Ref != "" && !domain.ValidPromptRef(opts.Ref) {
				panic(vm.NewTypeError("loadPrompt: %q is not a prompt ref (latest, a tag, or v<N>)", opts.Ref))
			}
			if h.Session == nil {
				panic(vm.NewGoError(fmt.Errorf("loadPrompt reads the session's pinned prompts: call it in a hook or a tool, not while the bundle loads")))
			}
			params := sessionParams(*h.Session)
			if opts.Source == "" {
				pin, found, ambiguous := params.PromptByID(id)
				switch {
				case ambiguous:
					panic(vm.NewGoError(fmt.Errorf("prompt %q is pinned from more than one source; say which: loadPrompt('%s', { source: 'file' })", id, id)))
				case !found:
					panic(vm.NewGoError(fmt.Errorf("prompt %q is not pinned for this session: declare it with .prompts('%s')", id, id)))
				}
				return vm.ToValue(pin.Text)
			}
			key := domain.PromptKey(opts.Source, id)
			if opts.Ref != "" && h.Manifest != nil {
				for _, d := range h.Manifest.PromptDecls() {
					if d.Key() == key && promptRefOf(d.Source, d.Ref) != promptRefOf(opts.Source, opts.Ref) {
						panic(vm.NewGoError(fmt.Errorf("prompt %s is declared at %s, not %s: a session pins one version of each", key, promptRefOf(d.Source, d.Ref), opts.Ref)))
					}
				}
			}
			pin, ok := params.PinnedFor(domain.PromptDecl{ID: id, Source: opts.Source})
			if !ok {
				panic(vm.NewGoError(fmt.Errorf("prompt %s is not pinned for this session: declare it with .prompts('%s')", key, key)))
			}
			return vm.ToValue(pin.Text)
		},
	}, nil
}

// promptRefOf spells a ref one way: latest for none, nothing for a file.
func promptRefOf(source, ref string) string {
	switch {
	case source == domain.PromptFromFile:
		return ""
	case ref == "":
		return domain.PromptTagLatest
	}
	return ref
}

// optString is an optional string property: "" when absent.
func optString(v sobek.Value) string {
	if v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) {
		return ""
	}
	return v.String()
}
