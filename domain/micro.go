package domain

import (
	"reflect"
	"time"
)

var timeType = reflect.TypeFor[time.Time]()

// Micro is t cut to the microsecond (truncated, as the kernel's stores cut
// every instant): the finest time Postgres keeps. An instant a node makes
// that is not its clock's own (a send's at from actor code, now plus a
// delay, an actor's lifetime end, the rows of an imported archive) is cut
// where it is made, so every store reads back the time that was written.
// The zero time stays zero.
func Micro(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

// MicroRows is v with every time it holds, however deep (a field, a pointer,
// a slice or map element, an interface's value), cut to the microsecond. It
// copies what it changes; v itself is never written. Only exported fields
// are reached, as encoding/json reaches them.
func MicroRows[T any](v T) T {
	out := micro(reflect.ValueOf(&v).Elem())
	return out.Interface().(T)
}

func micro(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Struct:
		if v.Type() == timeType {
			t := v.Interface().(time.Time)
			return reflect.ValueOf(t.Truncate(time.Microsecond))
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if f := out.Field(i); f.CanSet() {
				f.Set(micro(v.Field(i)))
			}
		}
		return out
	case reflect.Pointer:
		if v.IsNil() || !holdsTime(v.Type().Elem()) {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(micro(v.Elem()))
		return out
	case reflect.Slice:
		if v.IsNil() || !holdsTime(v.Type().Elem()) {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(micro(v.Index(i)))
		}
		return out
	case reflect.Array:
		if !holdsTime(v.Type().Elem()) {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(micro(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() || !holdsTime(v.Type().Elem()) {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), micro(it.Value()))
		}
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(micro(v.Elem()))
		return out
	}
	return v
}

// holdsTime says a value of type t may hold a time (so a []byte or a
// map[string]int is passed by without a copy). An interface may hold any.
func holdsTime(t reflect.Type) bool {
	return holdsTimeSeen(t, map[reflect.Type]bool{})
}

func holdsTimeSeen(t reflect.Type, seen map[reflect.Type]bool) bool {
	if t == timeType {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return holdsTimeSeen(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			if f := t.Field(i); f.IsExported() && holdsTimeSeen(f.Type, seen) {
				return true
			}
		}
	}
	return false
}
