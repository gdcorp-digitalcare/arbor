package catalog_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// TestSettingsSchemaCoversAppSettings walks domain.AppSettings (and every
// nested struct it references) by reflection and checks every json-tagged
// field appears in catalog.SettingsSchema(shipped()) at the matching path with a
// compatible type, so the hand-written schema cannot silently drift from
// the struct it describes.
func TestSettingsSchemaCoversAppSettings(t *testing.T) {
	index := map[string]catalog.SchemaField{}
	var indexAll func(fields []catalog.SchemaField)
	indexAll = func(fields []catalog.SchemaField) {
		for _, f := range fields {
			index[f.Path] = f
			indexAll(f.Fields)
		}
	}
	indexAll(catalog.SettingsSchema(shipped()))

	w := &schemaWalk{t: t, index: index}
	w.walkStruct("", reflect.TypeOf(domain.AppSettings{}), map[reflect.Type]bool{})
	require.NotEmpty(t, w.checked, "the walk should have checked at least one field")
}

type schemaWalk struct {
	t       *testing.T
	index   map[string]catalog.SchemaField
	checked int
}

var (
	durationType = reflect.TypeOf(domain.Duration(0))
	retainType   = reflect.TypeOf(domain.Retain(0)) // a duration or "never"
	timeType     = reflect.TypeOf(time.Time{})
)

// walkStruct checks every exported, json-tagged field of typ (a struct)
// against w.index at the given path prefix, recursing into nested objects,
// list items, and map values. stack guards against a type (ModelConfig,
// via Fallbacks) referencing itself: a type already being walked is not
// walked again, so the schema need not unroll a cycle forever — it is
// enough that the field itself (e.g. "model.fallbacks") is present with the
// right shape.
func (w *schemaWalk) walkStruct(prefix string, typ reflect.Type, stack map[reflect.Type]bool) {
	if stack[typ] {
		return
	}
	stack[typ] = true
	defer delete(stack, typ)

	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.PkgPath != "" { // unexported
			continue
		}
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "" || name == "-" {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		w.checked++
		sf, ok := w.index[path]
		if !ok {
			w.t.Errorf("settings schema: field %s (%s) has no schema entry; add one to catalog.SettingsSchema (or its helper for this type)", path, f.Type)
			continue
		}
		w.checkField(path, f.Type, sf, stack)
	}
}

func (w *schemaWalk) checkField(path string, ft reflect.Type, sf catalog.SchemaField, stack map[reflect.Type]bool) {
	for ft.Kind() == reflect.Ptr {
		ft = ft.Elem()
	}
	switch ft.Kind() {
	case reflect.Struct:
		if ft == timeType {
			w.wantType(path, sf, catalog.SchemaString)
			return
		}
		w.wantType(path, sf, catalog.SchemaObject)
		w.walkStruct(path, ft, stack)

	case reflect.Slice, reflect.Array:
		elem := ft.Elem()
		for elem.Kind() == reflect.Ptr {
			elem = elem.Elem()
		}
		w.wantType(path, sf, catalog.SchemaList)
		if elem.Kind() == reflect.Struct && elem != timeType {
			w.walkStruct(path+"[]", elem, stack)
		}

	case reflect.Map:
		val := ft.Elem()
		for val.Kind() == reflect.Ptr {
			val = val.Elem()
		}
		w.wantType(path, sf, catalog.SchemaMap)
		if val.Kind() == reflect.Struct && val != timeType {
			w.walkStruct(path+".*", val, stack)
		}

	case reflect.Bool:
		w.wantType(path, sf, catalog.SchemaBool)

	case reflect.String:
		w.wantOneOf(path, sf, catalog.SchemaString, catalog.SchemaEnum, catalog.SchemaSecretRef)

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if ft == retainType {
			// a duration or "never": validated text, since a duration field refuses "never"
			w.wantType(path, sf, catalog.SchemaString)
		} else if ft == durationType {
			w.wantType(path, sf, catalog.SchemaDuration)
		} else {
			w.wantType(path, sf, catalog.SchemaInt)
		}

	case reflect.Float32, reflect.Float64:
		// The schema's closed type vocabulary has no float type; a
		// fractional field (temperature, top_p, conserve_child_fraction) is
		// rendered as validated text, like a duration.
		w.wantType(path, sf, catalog.SchemaString)

	default:
		w.t.Errorf("settings schema: field %s has unhandled kind %s", path, ft.Kind())
	}
}

func (w *schemaWalk) wantType(path string, sf catalog.SchemaField, want catalog.SchemaType) {
	if sf.Type != want {
		w.t.Errorf("settings schema: field %s is %s in catalog.SettingsSchema, want %s", path, sf.Type, want)
	}
}

func (w *schemaWalk) wantOneOf(path string, sf catalog.SchemaField, want ...catalog.SchemaType) {
	for _, ty := range want {
		if sf.Type == ty {
			return
		}
	}
	w.t.Errorf("settings schema: field %s is %s in catalog.SettingsSchema, want one of %v", path, sf.Type, want)
}

// The schema is the walk of the tags joined with the side table of words: a
// path in the table that is no field, and a field with no description, fail
// (docs/configuration-model.md §5). The record's own fields are described too.
func TestSettingsSchemaTextCoversTheWalk(t *testing.T) {
	fields := map[string]bool{}
	var walk func([]domain.SettingsField)
	walk = func(fs []domain.SettingsField) {
		for _, f := range fs {
			fields[f.Path] = true
			walk(f.Fields)
		}
	}
	walk(domain.KernelSettings().Fields())
	require.NotEmpty(t, fields)
	for _, p := range catalog.SchemaTextPaths() {
		assert.True(t, fields[p], "the schema's text describes %s, which is no field of the configuration", p)
	}
	var check func([]catalog.SchemaField)
	check = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			assert.NotEmpty(t, f.Description, "%s has no description: add one to the schema's text (catalog/settings_schema_text.go)", f.Path)
			check(f.Fields)
		}
	}
	check(catalog.SettingsSchema(shipped()))
}

// The tree carries each field's policy as KeyPolicy answers it, and Home is a
// view of the scopes: environment where they leave out app and the field
// above's do not.
func TestSettingsSchemaCarriesThePolicy(t *testing.T) {
	var walk func([]catalog.SchemaField, domain.Scopes)
	n := 0
	walk = func(fs []catalog.SchemaField, parent domain.Scopes) {
		for _, f := range fs {
			pol, ok := shipped().KeyPolicy(f.Path)
			if assert.True(t, ok, f.Path) {
				n++
				assert.Equal(t, pol.Scopes, f.Scopes, f.Path)
				assert.Equal(t, pol.Live, f.Live, f.Path)
				assert.Equal(t, pol.Secret, f.Secret, f.Path)
			}
			wantHome := catalog.HomeAny
			if !f.Scopes.Allows(domain.LevelApp) && parent.Allows(domain.LevelApp) {
				wantHome = catalog.HomeEnvironment
			}
			assert.Equal(t, wantHome, f.HomeOf(), f.Path)
			walk(f.Fields, f.Scopes)
		}
	}
	walk(catalog.SettingsSchema(shipped()), domain.Scopes{domain.LevelApp})
	assert.Greater(t, n, 150)
}
