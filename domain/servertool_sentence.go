package domain

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// A provider's own tool's use and its result are items of the API's own
// types (server_tool_use, web_search_tool_result, web_fetch_tool_result),
// each kept whole as the provider sent it in providerData
// ({provider, model, raw}). A model that reads a session through the
// ledger (the supervisor, the judge) never reads those blocks: it reads the
// plain sentence ServerToolSentences gives, which every reader of items for
// a model goes through (ModelFacingEntries).

// IsServerToolItem reports whether an item is a block the provider ran
// itself: a server tool's use, or the result of one.
func IsServerToolItem(it Item) bool {
	t := string(it.Type)
	return t == "server_tool_use" || (strings.HasSuffix(t, "_tool_result") && t != "tool_result" && t != string(ItemFunctionCallResult))
}

// sentenceLimit bounds a query or a URL in a sentence, in runes.
const sentenceLimit = 200

// ServerToolSentences is the sentence of each server tool item among items
// (its place in the list, its text); every other item is left out. A result
// is told with its use's URL for a fetch, found by the block's id. A block
// that is malformed, or of a tool this does not know, gets the generic
// sentence "used the provider's <type> tool", never its raw JSON.
func ServerToolSentences(items []Item) map[int]string {
	out := map[int]string{}
	fetched := map[string]string{} // a fetch's use id → its URL
	for i, it := range items {
		if !IsServerToolItem(it) {
			continue
		}
		raw := serverToolRaw(it)
		typ := string(it.Type)
		var b struct {
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
		}
		if raw == nil || json.Unmarshal(raw, &b) != nil {
			out[i] = genericServerSentence(typ)
			continue
		}
		switch {
		case typ == "server_tool_use" && b.Name == "web_search":
			var in struct {
				Query string `json:"query"`
			}
			if json.Unmarshal(b.Input, &in) == nil && strings.TrimSpace(in.Query) != "" {
				out[i] = `searched the web for "` + plain(in.Query) + `"`
				continue
			}
		case typ == "server_tool_use" && b.Name == "web_fetch":
			var in struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(b.Input, &in) == nil && strings.TrimSpace(in.URL) != "" {
				fetched[b.ID] = plain(in.URL)
				out[i] = "fetched " + plain(in.URL)
				continue
			}
		case typ == "web_search_tool_result":
			if code, ok := errorCode(b.Content); ok {
				out[i] = "the search failed: " + code
				continue
			}
			var results []json.RawMessage
			if json.Unmarshal(b.Content, &results) == nil && b.Content != nil {
				out[i] = fmt.Sprintf("%d results", len(results))
				continue
			}
		case typ == "web_fetch_tool_result":
			url := fetched[b.ToolUseID]
			var ok struct {
				Content struct {
					URL string `json:"url"`
				} `json:"content"`
			}
			if json.Unmarshal(raw, &ok) == nil && ok.Content.URL != "" {
				url = plain(ok.Content.URL)
			}
			if code, isErr := errorCode(b.Content); isErr && url != "" {
				out[i] = "fetched " + url + ": failed (" + code + ")"
				continue
			} else if !isErr && url != "" {
				out[i] = "fetched " + url + ": ok"
				continue
			}
		case typ == "server_tool_use" && b.Name != "":
			out[i] = genericServerSentence(plain(b.Name))
			continue
		}
		out[i] = genericServerSentence(typ)
	}
	return out
}

// serverToolRaw is the block a server tool item came from, whole; nil when
// the item carries none.
func serverToolRaw(it Item) json.RawMessage {
	var s struct {
		Raw json.RawMessage `json:"raw"`
	}
	if len(it.ProviderData) == 0 || json.Unmarshal(it.ProviderData, &s) != nil || len(s.Raw) == 0 {
		return nil
	}
	return s.Raw
}

// errorCode is the error_code of a server tool's error result (its content
// is an object with one), and whether it is one.
func errorCode(content json.RawMessage) (string, bool) {
	var e struct {
		Type string `json:"type"`
		Code string `json:"error_code"`
	}
	if len(content) == 0 || content[0] != '{' || json.Unmarshal(content, &e) != nil {
		return "", false
	}
	if e.Code == "" && !strings.HasSuffix(e.Type, "_error") {
		return "", false
	}
	if e.Code == "" {
		e.Code = "unknown"
	}
	return plain(e.Code), true
}

func genericServerSentence(what string) string {
	return "used the provider's " + plain(what) + " tool"
}

// plain is s on one line, with no double quote, cut to sentenceLimit runes.
func plain(s string) string {
	s = strings.ReplaceAll(strings.Join(strings.Fields(s), " "), `"`, `'`)
	if utf8.RuneCountInString(s) > sentenceLimit {
		s = string([]rune(s)[:sentenceLimit]) + "..."
	}
	return s
}

// serverToolFacing is items with each server tool item as its sentence: the
// item keeps its type and its place, loses its providerData, and carries
// the sentence as its text. changed is false when there is none.
func serverToolFacing(items []Item) (out []Item, changed bool) {
	sentences := ServerToolSentences(items)
	if len(sentences) == 0 {
		return items, false
	}
	for i, s := range sentences {
		items[i].ProviderData = nil
		items[i].Extra = nil
		items[i].Content = Parts(Part{Type: PartOutputText, Text: s})
	}
	return items, true
}
