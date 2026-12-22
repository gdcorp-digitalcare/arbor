package script

import (
	"github.com/grafana/sobek"
)

// Handles holds the Go values one VM hands to JS as opaque objects: a key a
// host module may use but a script may not read, a connection, a stream. JS
// sees an object whose String() and JSON form are a tag and nothing else;
// Go recovers the value by the object's pointer identity, so a forged object
// of the same shape resolves to nothing. One Handles per VM, owned by the
// activation; there is no package-level registry. The shape follows TLDR's
// internal/infra/runtime/sobek/shims/handles.go.
//
// Handles is used from the VM's goroutine only, like the VM itself.
type Handles struct {
	m map[*sobek.Object]any
}

// NewHandles returns an empty registry.
func NewHandles() *Handles { return &Handles{m: map[*sobek.Object]any{}} }

// Wrap registers v and returns the opaque object that stands for it in JS.
// tag is what String(obj) and JSON.stringify(obj) show, e.g. "[key:hmac]".
func (h *Handles) Wrap(vm *sobek.Runtime, tag string, v any) *sobek.Object {
	obj := vm.NewObject()
	show := vm.ToValue(func(sobek.FunctionCall) sobek.Value { return vm.ToValue(tag) })
	// Not writable, not configurable, not enumerable: a script cannot swap
	// the tag functions for ones that read the object, and the object has no
	// own keys to enumerate.
	_ = obj.DefineDataProperty("toString", show, sobek.FLAG_FALSE, sobek.FLAG_FALSE, sobek.FLAG_FALSE)
	_ = obj.DefineDataProperty("toJSON", show, sobek.FLAG_FALSE, sobek.FLAG_FALSE, sobek.FLAG_FALSE)
	if h.m == nil {
		h.m = map[*sobek.Object]any{}
	}
	h.m[obj] = v
	return obj
}

// Lookup returns the value behind a JS value, if it is a handle of this
// registry.
func (h *Handles) Lookup(vm *sobek.Runtime, v sobek.Value) (any, bool) {
	if v == nil || sobek.IsUndefined(v) || sobek.IsNull(v) {
		return nil, false
	}
	obj, ok := v.(*sobek.Object)
	if !ok {
		return nil, false
	}
	got, ok := h.m[obj]
	return got, ok
}

// Drop releases every handle. The activation calls it when it closes.
func (h *Handles) Drop() { h.m = nil }

// HandleAs is Lookup with a type: it reports false when v is not a handle or
// the value behind it is not a T.
func HandleAs[T any](h *Handles, vm *sobek.Runtime, v sobek.Value) (T, bool) {
	var zero T
	got, ok := h.Lookup(vm, v)
	if !ok {
		return zero, false
	}
	t, ok := got.(T)
	if !ok {
		return zero, false
	}
	return t, true
}
