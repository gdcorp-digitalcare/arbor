package script

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/grafana/sobek"
)

// arbor:crypto is the first host module, and the proof of the registry:
//
//	import { sha256, hmacSha256, randomUUID } from 'arbor:crypto';
//	sha256(data)          -> hex; data is a string (UTF-8) or a Uint8Array
//	hmacSha256(key, data) -> hex; key is a string, a Uint8Array, or a key
//	                         handle a Go-side module minted with HMACKey,
//	                         whose bytes never enter the JS heap
//	randomUUID()          -> an identifier from the node's generator
//	                         (a UUID in production, deterministic in tests)
//
// The shape follows TLDR's internal/infra/runtime/sobek/shims/crypto.go;
// plain keys are allowed here because Arbor has no secrets module yet.
const cryptoModule = ModulePrefix + "crypto"

// hmacKey is the value behind a key handle.
type hmacKey []byte

// HMACKey mints a key handle for arbor:crypto's hmacSha256: JS can pass it
// around and use it, but not read it. A module holding secrets would hand
// these to scripts instead of the bytes.
func HMACKey(h *ModuleHost, name string, key []byte) *sobek.Object {
	return h.Handles.Wrap(h.VM, "[key:"+name+"]", hmacKey(append([]byte(nil), key...)))
}

func cryptoExports(h *ModuleHost) (map[string]any, error) {
	vm := h.VM
	return map[string]any{
		"sha256": func(call sobek.FunctionCall) sobek.Value {
			sum := sha256.Sum256(bytesArg(vm, call, 0, "sha256", "data"))
			return vm.ToValue(hex.EncodeToString(sum[:]))
		},
		"hmacSha256": func(call sobek.FunctionCall) sobek.Value {
			var key []byte
			if k, ok := HandleAs[hmacKey](h.Handles, vm, call.Argument(0)); ok {
				key = k
			} else {
				key = bytesArg(vm, call, 0, "hmacSha256", "key")
			}
			mac := hmac.New(sha256.New, key)
			mac.Write(bytesArg(vm, call, 1, "hmacSha256", "data"))
			return vm.ToValue(hex.EncodeToString(mac.Sum(nil)))
		},
		"randomUUID": func(sobek.FunctionCall) sobek.Value {
			return vm.ToValue(h.IDs.NewID())
		},
	}, nil
}

// bytesArg reads argument i as bytes: a string (UTF-8) or a Uint8Array.
// Anything else is a TypeError.
func bytesArg(vm *sobek.Runtime, call sobek.FunctionCall, i int, fn, name string) []byte {
	if len(call.Arguments) <= i {
		panic(vm.NewTypeError("crypto.%s: %s is required", fn, name))
	}
	arg := call.Arguments[i]
	if arg == nil || sobek.IsUndefined(arg) || sobek.IsNull(arg) {
		panic(vm.NewTypeError("crypto.%s: %s is required", fn, name))
	}
	switch v := arg.Export().(type) {
	case string:
		return []byte(v)
	case []byte:
		// The export aliases the ArrayBuffer; copy so the hash reads a
		// stable view.
		return append([]byte(nil), v...)
	}
	panic(vm.NewTypeError("crypto.%s: %s must be a string or a Uint8Array", fn, name))
}
