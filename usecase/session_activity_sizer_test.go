package usecase

import (
	"reflect"
	"unsafe"
)

// sizer is a deterministic size of what a value keeps alive: the sum of the
// sizes of every allocation reachable from it, a shared one (a pointer, a
// slice's array, a string's bytes, a map) counted once however many ways it is
// reached. It reads struct sizes (unsafe.Sizeof) and lengths, never the heap,
// so it gives the same figure on every run; the GC-based figures of the
// measure tests are its cross-check. A map is len x (key + value + 8 bytes)
// and 48 for its header; a func, a chan and an unsafe pointer count nothing.
type sizer struct {
	ptrs    map[uintptr]bool
	arrays  map[uintptr]int64 // an array's base -> the bytes counted for it
	strings map[uintptr]int64
	total   int64
}

func newSizer() *sizer {
	return &sizer{ptrs: map[uintptr]bool{}, arrays: map[uintptr]int64{}, strings: map[uintptr]int64{}}
}

// add counts what v (held by value in something already counted) keeps
// alive beyond its own inline bytes; it returns the sizer for chaining.
func (z *sizer) add(v any) *sizer {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer && !rv.IsNil() {
		z.pointer(rv)
		return z
	}
	z.refs(rv)
	return z
}

// Bytes is the size counted so far.
func (z *sizer) Bytes() int64 { return z.total }

func (z *sizer) pointer(v reflect.Value) {
	if v.IsNil() {
		return
	}
	p := v.Pointer()
	if z.ptrs[p] {
		return
	}
	z.ptrs[p] = true
	z.total += int64(v.Type().Elem().Size())
	z.refs(v.Elem())
}

func (z *sizer) refs(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		z.pointer(v)
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		e := v.Elem()
		if e.Kind() == reflect.Pointer {
			z.pointer(e)
			return
		}
		z.total += int64(e.Type().Size())
		z.refs(e)
	case reflect.String:
		n := int64(v.Len())
		if n == 0 {
			return
		}
		p := uintptr(unsafe.Pointer(unsafe.StringData(v.String())))
		if had := z.strings[p]; n > had {
			z.total += n - had
			z.strings[p] = n
		}
	case reflect.Slice:
		if v.IsNil() || v.Cap() == 0 {
			return
		}
		p := v.Pointer()
		n := int64(v.Cap()) * int64(v.Type().Elem().Size())
		if had := z.arrays[p]; n > had {
			z.total += n - had
			z.arrays[p] = n
		}
		if hasRefs(v.Type().Elem()) {
			for i := 0; i < v.Len(); i++ {
				z.refs(v.Index(i))
			}
		}
	case reflect.Array:
		if hasRefs(v.Type().Elem()) {
			for i := 0; i < v.Len(); i++ {
				z.refs(v.Index(i))
			}
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		p := v.Pointer()
		if z.ptrs[p] {
			return
		}
		z.ptrs[p] = true
		kt, vt := v.Type().Key(), v.Type().Elem()
		z.total += 48 + int64(v.Len())*(int64(kt.Size())+int64(vt.Size())+8)
		it := v.MapRange()
		for it.Next() {
			z.refs(it.Key())
			z.refs(it.Value())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			z.refs(v.Field(i))
		}
	}
}

// hasRefs says a value of t can keep something else alive.
func hasRefs(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.String, reflect.Slice, reflect.Map:
		return true
	case reflect.Array:
		return t.Len() > 0 && hasRefs(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if hasRefs(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}
