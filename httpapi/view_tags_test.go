package httpapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Every view's body is snake_case on the wire (docs/2026-11-08-design-console-views.md §1):
// each exported field of every struct a view returns, at any depth, names
// itself with a json tag, so a field added without one (Go's own name,
// "Blocking") fails here before a console reads it.
func TestEveryViewFieldIsTagged(t *testing.T) {
	var roots []reflect.Type
	results := func(iface reflect.Type) {
		for i := 0; i < iface.NumMethod(); i++ {
			m := iface.Method(i).Type
			if m.NumOut() > 0 {
				roots = append(roots, m.Out(0))
			}
		}
	}
	cv := reflect.TypeOf(ConsoleViews{})
	for i := 0; i < cv.NumField(); i++ {
		results(cv.Field(i).Type)
	}
	cat := reflect.TypeOf(CatalogViews{})
	for i := 0; i < cat.NumField(); i++ {
		results(cat.Field(i).Type)
	}
	if len(roots) < 20 {
		t.Fatalf("found %d views: the walk is broken", len(roots))
	}
	seen := map[reflect.Type]bool{}
	marshaler := reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	skip := map[reflect.Type]bool{reflect.TypeOf(time.Time{}): true, reflect.TypeOf(json.RawMessage{}): true}
	var walk func(t reflect.Type, path string)
	var missing []string
	walk = func(ty reflect.Type, path string) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Array || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] || skip[ty] || ty.Implements(marshaler) || reflect.PointerTo(ty).Implements(marshaler) {
			return // a type that writes itself names its own fields
		}
		seen[ty] = true
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			if !f.IsExported() {
				continue
			}
			tag := f.Tag.Get("json")
			switch {
			case f.Anonymous && tag == "":
				walk(f.Type, path)
				continue
			case tag == "-":
				continue
			case tag == "" || strings.HasPrefix(tag, ","):
				missing = append(missing, ty.String()+"."+f.Name)
			}
			walk(f.Type, path+"."+f.Name)
		}
	}
	for _, r := range roots {
		walk(r, r.String())
	}
	assert.Empty(t, missing, "view fields without a json tag")
}
