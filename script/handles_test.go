package script_test

import (
	"testing"

	"github.com/grafana/sobek"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/script"
)

type secretKey []byte

func TestHandlesResolveByPointerIdentityOnly(t *testing.T) {
	vm := sobek.New()
	h := script.NewHandles()
	obj := h.Wrap(vm, "[key:k1]", secretKey("hunter2"))

	got, ok := h.Lookup(vm, obj)
	require.True(t, ok)
	assert.Equal(t, secretKey("hunter2"), got)

	// A forged object with the same visible shape is not a handle.
	forged := vm.NewObject()
	require.NoError(t, forged.Set("toString", obj.Get("toString")))
	_, ok = h.Lookup(vm, forged)
	assert.False(t, ok)

	key, ok := script.HandleAs[secretKey](h, vm, obj)
	require.True(t, ok)
	assert.Equal(t, secretKey("hunter2"), key)
	_, ok = script.HandleAs[string](h, vm, obj)
	assert.False(t, ok, "a typed lookup checks the Go type")
}

func TestHandlesAreOpaqueToJS(t *testing.T) {
	vm := sobek.New()
	h := script.NewHandles()
	require.NoError(t, vm.Set("k", h.Wrap(vm, "[key:k1]", secretKey("hunter2"))))
	v, err := vm.RunString(`[String(k), JSON.stringify(k), JSON.stringify({k}), Object.keys(k).length].join('|')`)
	require.NoError(t, err)
	assert.Equal(t, `[key:k1]|"[key:k1]"|{"k":"[key:k1]"}|0`, v.String())
	v, err = vm.RunString(`k.toString = () => 'leak'; k.toJSON = () => 'leak'; String(k) + JSON.stringify(k)`)
	require.NoError(t, err)
	assert.Equal(t, `[key:k1]"[key:k1]"`, v.String(), "the tag functions are not writable")
	_, err = vm.RunString(`'use strict'; k.toString = () => 'leak'`)
	assert.Error(t, err, "and strict code is told so")
}

func TestHandlesLookupOfNonObjectsAndDroppedRegistry(t *testing.T) {
	vm := sobek.New()
	h := script.NewHandles()
	for _, v := range []sobek.Value{nil, sobek.Undefined(), sobek.Null(), vm.ToValue("x"), vm.ToValue(1)} {
		_, ok := h.Lookup(vm, v)
		assert.False(t, ok)
	}
	obj := h.Wrap(vm, "[x]", 1)
	h.Drop()
	_, ok := h.Lookup(vm, obj)
	assert.False(t, ok, "Drop releases every handle")
}
