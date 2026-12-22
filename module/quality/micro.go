package quality

import (
	"reflect"
	"time"
)

var timeType = reflect.TypeFor[time.Time]()

// Micro is v with every time it holds, however deep (a field, a pointer, a
// slice or map element, an interface's value), cut to the microsecond: the
// finest time Postgres keeps, and the one time the stores of every plane and
// module keep and read back (docs/2026-11-20-plan-store-branch.md). Each store calls it
// on a record at the top of a write, so the record, its JSON document and
// its time columns say one time, and what a write returns is what a read
// gives. It copies what it changes; v itself is never written. Only exported
// fields are reached, as encoding/json reaches them.
func Micro[T any](v T) T {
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

// MicroUntil is t, the exclusive upper bound of a read ("before t"), at the
// microsecond: cut up, not down. A stored time is cut down, so a time
// written at X is read back as X cut; a read of what came before X + 1ns
// (the way a caller says "up to and including X") must still hold it, and
// cutting the bound down to X would drop it. The zero time (no bound) stays.
func MicroUntil(t time.Time) time.Time {
	c := t.Truncate(time.Microsecond)
	if c.Before(t) {
		c = c.Add(time.Microsecond)
	}
	return c
}

// AtMicro is f with its times at the microsecond, its exclusive Until cut up
// (MicroUntil), the way a store's stored times are cut.
func (f GradeFilter) AtMicro() GradeFilter {
	until := f.Until
	f = Micro(f)
	f.Until = MicroUntil(until)
	return f
}

// AtMicro is f with its times at the microsecond, its exclusive Until cut up
// (MicroUntil).
func (f MatchFilter) AtMicro() MatchFilter {
	until := f.Until
	f = Micro(f)
	f.Until = MicroUntil(until)
	return f
}
