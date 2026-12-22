package domain_test

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// RedactSettings hides exactly what the arbor tags mark secret: every string
// leaf of a configuration filled with a literal, then redacted, changes where
// KeyPolicy says Secret and nowhere else (docs/configuration-model.md §7: the
// tag's secret fact is what every surface checks).
func TestRedactSettingsHidesWhatTheTagsMarkSecret(t *testing.T) {
	var s domain.AppSettings
	fillLiterals(reflect.ValueOf(&s).Elem(), 0)
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	before, err := domain.Flatten(raw)
	require.NoError(t, err)
	red, err := json.Marshal(domain.RedactSettings(s))
	require.NoError(t, err)
	after, err := domain.Flatten(red)
	require.NoError(t, err)

	var changed, secret []string
	for k, v := range before {
		if strings.HasSuffix(k, ".fallbacks") {
			continue // a list of model configs, one key: below
		}
		if string(after[k]) != string(v) {
			changed = append(changed, schemaPathOf(k))
		}
		if pol, ok := domain.KernelSettings().KeyPolicy(k); ok && pol.Secret && strings.HasPrefix(string(v), `"`) {
			secret = append(secret, schemaPathOf(k))
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			changed = append(changed, schemaPathOf(k))
		}
	}
	sort.Strings(changed)
	sort.Strings(secret)
	assert.Equal(t, dedupe(secret), dedupe(changed))
	// (a component's credential, coding.repo.*.auth, is the module's
	// section: a reference only, refused as a literal where a document is
	// written, SettingsWalk.SectionDetails)
	assert.Contains(t, secret, "http.*.credential")
	assert.Contains(t, secret, "app.model.api_key")

	// a fallback is a model config: its secrets are its parent's
	fb := domain.RedactSettings(s).Model.Fallbacks[0]
	assert.Empty(t, fb.APIKey)
	assert.Equal(t, domain.Redacted, fb.Headers["k"])
	assert.Equal(t, "literal", fb.Model)
}

// fillLiterals sets every string of v to a literal, every map to one entry and
// every list to one item, through pointers, depth-bounded (a model config's
// fallbacks are model configs).
func fillLiterals(v reflect.Value, depth int) {
	if depth > 6 {
		return
	}
	switch v.Kind() {
	case reflect.Ptr:
		if v.Type().Elem().Kind() == reflect.Struct || v.Type().Elem().Kind() == reflect.String {
			v.Set(reflect.New(v.Type().Elem()))
			fillLiterals(v.Elem(), depth+1)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if f.PkgPath != "" || f.Tag.Get("json") == "" || f.Tag.Get("json") == "-" {
				continue
			}
			if f.Type == reflect.TypeOf(domain.PromptValue{}) {
				continue
			}
			fillLiterals(v.Field(i), depth+1)
		}
	case reflect.String:
		v.SetString("literal")
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return
		}
		m := reflect.MakeMap(v.Type())
		e := reflect.New(v.Type().Elem()).Elem()
		fillLiterals(e, depth+1)
		m.SetMapIndex(reflect.ValueOf("k").Convert(v.Type().Key()), e)
		v.Set(m)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return // raw JSON
		}
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillLiterals(s.Index(0), depth+1)
		v.Set(s)
	}
}

// schemaPathOf is a concrete key's schema path for the entries fillLiterals
// makes (every map entry is "k").
func schemaPathOf(key string) string {
	segs, _ := domain.SplitKey(key)
	for i, s := range segs {
		if s == "k" {
			segs[i] = "*"
		}
	}
	return strings.Join(segs, ".")
}

func dedupe(in []string) []string {
	out := []string{}
	for i, s := range in {
		if i == 0 || in[i-1] != s {
			out = append(out, s)
		}
	}
	return out
}
