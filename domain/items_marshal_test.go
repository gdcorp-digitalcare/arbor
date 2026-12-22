package domain

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The item's bytes are hashed (the digest, the state's reference, the archive,
// the context cache, the exchange record), so the one-pass encoder must write
// what the three-pass one wrote. The reference below is that encoder as it was
// (marshal, decode into a map, drop an absent content, write the keys in
// order), over a struct with the tags it had.

// legacyItemShape is Item as it was tagged: content always written, then
// dropped by the map pass when the item had none.
type legacyItemShape struct {
	Type             ItemType                   `json:"type,omitempty"`
	ID               string                     `json:"id,omitempty"`
	ProviderData     json.RawMessage            `json:"providerData,omitempty"`
	Role             Role                       `json:"role,omitempty"`
	Status           string                     `json:"status,omitempty"`
	Phase            string                     `json:"phase,omitempty"`
	Content          Content                    `json:"content"`
	CallID           string                     `json:"callId,omitempty"`
	Name             string                     `json:"name,omitempty"`
	Namespace        string                     `json:"namespace,omitempty"`
	Arguments        string                     `json:"arguments,omitempty"`
	Output           json.RawMessage            `json:"output,omitempty"`
	RawContent       []Part                     `json:"rawContent,omitempty"`
	EncryptedContent string                     `json:"encrypted_content,omitempty"`
	CreatedBy        string                     `json:"created_by,omitempty"`
	Arbor            *ItemMeta                  `json:"arbor,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

func legacyMarshalItem(i Item) ([]byte, error) {
	a := legacyItemShape(i)
	return legacyMerged(a, i.Extra, func(m map[string]json.RawMessage) {
		if !i.Content.present() {
			delete(m, "content")
		}
	})
}

func legacyMarshalPart(p Part) ([]byte, error) {
	return legacyMerged(partAlias(p), p.Extra, nil)
}

func legacyMerged(v any, extra map[string]json.RawMessage, fix func(map[string]json.RawMessage)) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 && fix == nil {
		return raw, nil
	}
	var own map[string]json.RawMessage
	if err := json.Unmarshal(raw, &own); err != nil {
		return nil, err
	}
	if fix != nil {
		fix(own)
	}
	order := keysInOrder(raw, own)
	names := make([]string, 0, len(extra))
	for k := range extra {
		if _, taken := own[k]; !taken {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var b bytes.Buffer
	b.WriteByte('{')
	n := 0
	write := func(k string, v json.RawMessage) {
		if n > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		b.Write(v)
		n++
	}
	for _, k := range order {
		write(k, own[k])
	}
	for _, k := range names {
		write(k, extra[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// legacyItemShape must stay the Item's fields: a field added to Item is
// a field the reference conversion refuses to compile.
var _ = legacyItemShape(Item{})

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func rawExtras(kv ...string) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	for n := 0; n < len(kv); n += 2 {
		m[kv[n]] = raw(kv[n+1])
	}
	return m
}

func marshalCorpus() []Item {
	meta := &ItemMeta{Kind: "message", From: "a/b", Seq: 7,
		Served: &Served{Provider: "responses", Record: "r", Model: "m", Rank: 1},
		Usage:  &Usage{Input: 1, Output: 2, CacheRead: 3, CacheWrite: 4, Reasoning: 5},
		Cost:   &Cost{}, Attempts: []ToolAttempt{{}},
		Exchange: "ref", Intercepted: "stub", Handled: raw(`{"a" : 1}`), ActedFor: "u", DurationMS: 12}
	parts := []Part{
		{Type: PartInputText, Text: "hi <b>&</b>   é \xff bad"},
		{Type: PartInputImage, Image: raw(`"data:image/png;base64,AAAA"`), Detail: "high"},
		{Type: PartOutputText, Text: "ok", ProviderData: raw(`{"x": [1, 2]}`)},
		{Type: PartRefusal, Refusal: "no"},
		{Type: PartInputFile, File: raw(`{"id":"f"}`), Filename: "f.txt"},
		{Type: PartAudio, Audio: raw(`{"data":"au"}`)},
		{Type: "future", Extra: rawExtras("zeta", `1`, "alpha", ` {"k" : "<v>"} `, "type2", `null`)},
		{Type: PartText, Text: "x", Extra: rawExtras("text", `"shadowed"`)},
		{Extra: rawExtras("type", `"late"`)},
		{},
	}
	items := []Item{
		{},
		{Type: ItemMessage, Role: RoleUser, Content: Content{IsString: true, Text: "hello <&>  "}},
		{Type: ItemMessage, Role: RoleUser, Content: Content{IsString: true}},
		{Type: ItemMessage, Role: RoleUser, Content: Content{set: true}},
		{Type: ItemMessage, Role: RoleAssistant, Status: StatusCompleted, Content: Content{Parts: parts}},
		{Type: ItemMessage, Role: RoleAssistant, Status: StatusCompleted, Content: Content{Parts: []Part{}}},
		{Type: ItemMessage, Role: RoleAssistant, Status: StatusCompleted, Content: Content{Parts: nil, set: true}},
		{Type: ItemMessage, Role: RoleSystem, Phase: "commentary", Content: Content{IsString: true, Text: "s"}, Arbor: meta},
		{Type: ItemFunctionCall, CallID: "c1", Name: "t", Namespace: "ns", Arguments: `{"a":"<x>"}`, Status: StatusCompleted},
		{Type: ItemFunctionCall, CallID: "c1", Name: "t", Arguments: "{}", Arbor: &ItemMeta{}},
		{Type: ItemFunctionCallResult, CallID: "c1", Name: "t", Status: StatusCompleted, Output: raw(`"out <&>"`), Arbor: meta},
		{Type: ItemFunctionCallResult, CallID: "c1", Name: "t", Output: raw(` { "type" : "text", "text":"x" } `)},
		{Type: ItemFunctionCallResult, CallID: "c1", Output: raw(`[{"type":"input_text","text":"a"}]`)},
		{Type: ItemReasoning, ID: "rs", ProviderData: raw("{\"sig\" :\"é\"}"), Content: Content{Parts: parts[:3]}, RawContent: parts[:2]},
		{Type: ItemReasoning, RawContent: []Part{}},
		{Type: ItemCompaction, EncryptedContent: "enc", CreatedBy: "me", Arbor: &ItemMeta{Compaction: &Compaction{}}},
		{Type: ItemUnknown, Extra: rawExtras("b", `2`, "a", `{ "z":1 , "y":[ ] }`, "<k>&", `"v"`, "é", `true`)},
		{Type: "web_search_call", ID: "w", Extra: rawExtras("action", `{"q":"x"}`)},
		{Type: ItemMessage, Role: RoleUser, Extra: rawExtras("content", `"extra content"`)},
		{Type: ItemMessage, Role: RoleUser, Content: Content{IsString: true, Text: "c"}, Extra: rawExtras("content", `"extra content"`)},
		{Extra: rawExtras("type", `"extra type"`, "role", `"r"`, "arbor", `{}`)},
		{Type: ItemFunctionCall, Extra: rawExtras("name", `"extra name"`, "z", `1`)},
		{ID: "only extras empty map", Extra: map[string]json.RawMessage{}},
	}
	return items
}

func TestItemMarshalIsByteIdenticalToTheReference(t *testing.T) {
	corpus := marshalCorpus()
	corpus = append(corpus, fixtureItems(t)...)
	require.Greater(t, len(corpus), 50)
	t.Logf("corpus: %d items (%d hand-built, %d from fixtures)", len(corpus), len(marshalCorpus()), len(corpus)-len(marshalCorpus()))
	for n, it := range corpus {
		want, werr := legacyMarshalItem(it)
		got, gerr := it.MarshalJSON()
		require.Equal(t, werr == nil, gerr == nil, "item %d error", n)
		require.Equal(t, string(want), string(got), "item %d", n)
		for k, p := range it.Content.Parts {
			pw, _ := legacyMarshalPart(p)
			pg, _ := p.MarshalJSON()
			require.Equal(t, string(pw), string(pg), "item %d part %d", n, k)
		}
	}
	for n, p := range marshalCorpusParts() {
		pw, perr := legacyMarshalPart(p)
		pg, gerr := p.MarshalJSON()
		require.Equal(t, perr == nil, gerr == nil)
		require.Equal(t, string(pw), string(pg), "part %d", n)
	}
}

func TestItemMarshalRefusesWhatTheReferenceRefuses(t *testing.T) {
	for _, it := range []Item{
		{Type: ItemFunctionCallResult, Output: raw(`{bad`)},
		{ProviderData: raw(`nope`), Extra: rawExtras("a", `1`)},
		{Content: Content{Parts: []Part{{ProviderData: raw(`{`)}}}},
	} {
		_, werr := legacyMarshalItem(it)
		_, gerr := it.MarshalJSON()
		require.Error(t, werr)
		require.Error(t, gerr)
	}
}

func marshalCorpusParts() []Part {
	var ps []Part
	for _, it := range marshalCorpus() {
		ps = append(ps, it.Content.Parts...)
		ps = append(ps, it.RawContent...)
	}
	return ps
}

// fixtureItems reads the items the repository's JSON fixtures held when the
// corpus was made (one fuzz seed each, testdata/fuzz/FuzzItemMarshal), so the
// test reads nothing outside its package.
func fixtureItems(t *testing.T) []Item {
	t.Helper()
	dir := filepath.Join("testdata", "fuzz", "FuzzItemMarshal")
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []Item
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		require.NoError(t, err)
		_, rest, _ := strings.Cut(string(data), "\n")
		rest = strings.TrimSpace(rest)
		require.True(t, strings.HasPrefix(rest, "[]byte(") && strings.HasSuffix(rest, ")"), f.Name())
		doc, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(rest, "[]byte("), ")"))
		require.NoError(t, err, f.Name())
		var it Item
		require.NoError(t, json.Unmarshal([]byte(doc), &it), f.Name())
		out = append(out, it)
	}
	return out
}

func FuzzItemMarshal(f *testing.F) {
	for _, it := range marshalCorpus() {
		b, err := json.Marshal(it)
		if err == nil {
			f.Add(b)
		}
	}
	f.Fuzz(func(t *testing.T, doc []byte) {
		var it Item
		if json.Unmarshal(doc, &it) != nil {
			return
		}
		want, werr := legacyMarshalItem(it)
		got, gerr := it.MarshalJSON()
		if (werr == nil) != (gerr == nil) {
			t.Fatalf("errors differ: %v vs %v", werr, gerr)
		}
		if !bytes.Equal(want, got) {
			t.Fatalf("bytes differ:\nwant %s\n got %s", want, got)
		}
		for _, p := range it.Content.Parts {
			pw, _ := legacyMarshalPart(p)
			pg, _ := p.MarshalJSON()
			if !bytes.Equal(pw, pg) {
				t.Fatalf("part bytes differ:\nwant %s\n got %s", pw, pg)
			}
		}
	})
}

func BenchmarkItemMarshal(b *testing.B) {
	corpus := marshalCorpus()
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		for _, it := range corpus {
			_, _ = it.MarshalJSON()
		}
	}
}

func BenchmarkItemMarshalReference(b *testing.B) {
	corpus := marshalCorpus()
	b.ReportAllocs()
	for n := 0; n < b.N; n++ {
		for _, it := range corpus {
			_, _ = legacyMarshalItem(it)
		}
	}
}
