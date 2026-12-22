package model

import (
	"encoding/hex"
	"fmt"
	"iter"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Tool names on the wire (model.md §6). Arbor names tools by a dotted
// convention (`<server>.<tool>` for MCP, `supervisor.inspect`, a bundle's
// `x.count`) that the journal, the ledger, guardrails and exchanges rely on.
// Providers do not accept it: OpenAI-compatible APIs hold a function name to
// ^[a-zA-Z0-9_-]+$ and Anthropic to ^[a-zA-Z0-9_-]{1,64}$. So the name is
// mapped at the wire only, by every provider (WireNamed), and nowhere else.

// MaxWireName is domain.MaxWireToolName, kept here so a caller that already
// imports model need not import domain just for the constant.
const MaxWireName = domain.MaxWireToolName

// WireName is domain.WireToolName (moved there so script/build's linter,
// which may not import model, can warn on a wire collision too).
func WireName(name string) string { return domain.WireToolName(name) }

// ArborName reverses WireName's escapes: `__` becomes `.` and `_` with two
// lowercase hex digits the byte they spell. It is exact for a name WireName
// produced from an Arbor name without underscores of its own and no longer
// than MaxWireName; it is for reading a wire name, not for decoding a reply
// (WireNames.Arbor does that).
func ArborName(wire string) string {
	var b strings.Builder
	for i := 0; i < len(wire); i++ {
		c := wire[i]
		if c != '_' {
			b.WriteByte(c)
			continue
		}
		if i+1 < len(wire) && wire[i+1] == '_' {
			b.WriteByte('.')
			i++
			continue
		}
		if i+2 < len(wire) && isLowerHex(wire[i+1]) && isLowerHex(wire[i+2]) {
			v, _ := hex.DecodeString(wire[i+1 : i+3])
			b.Write(v)
			i += 2
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func isLowerHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

// WireNames is one request's tool names both ways: the offered tools' (and
// the names of calls in its history), so a reply's calls decode to the
// Arbor names they were offered under.
type WireNames struct {
	toArbor map[string]string
}

// NewWireNames builds the table for the offered tools. Two tools whose wire
// names collide cannot both be offered, since a call to either would be a
// call to both: that is an invalid request, naming both.
func NewWireNames(provider string, tools []Tool) (*WireNames, error) {
	w := &WireNames{toArbor: make(map[string]string, len(tools))}
	for _, t := range tools {
		wire := WireName(t.Name)
		if prior, ok := w.toArbor[wire]; ok && prior != t.Name {
			return nil, Invalid(provider, fmt.Sprintf("tools %q and %q have the same name on the wire (%q); rename one", prior, t.Name, wire))
		}
		w.toArbor[wire] = t.Name
	}
	return w, nil
}

// Wire is name's wire name.
func (w *WireNames) Wire(name string) string { return WireName(name) }

// Arbor is the Arbor name of a wire name: the offered tool's, or the wire
// name as the model said it when nothing offered goes by it.
func (w *WireNames) Arbor(wire string) string {
	if name, ok := w.toArbor[wire]; ok {
		return name
	}
	return wire
}

// Request is req as the provider must see it: tools, and the calls and
// results in its history, under their wire names. req is not changed.
func (w *WireNames) Request(req Request) Request {
	if len(req.Tools) > 0 {
		tools := make([]Tool, len(req.Tools))
		for i, t := range req.Tools {
			t.Name = WireName(t.Name)
			tools[i] = t
		}
		req.Tools = tools
	}
	var items []domain.Item
	for i, it := range req.Items {
		if k := it.Kind(); it.Name == "" || k != domain.ItemFunctionCall && k != domain.ItemFunctionCallResult {
			continue
		}
		wire := WireName(it.Name)
		if wire == it.Name {
			continue
		}
		if items == nil {
			items = append([]domain.Item(nil), req.Items...)
		}
		items[i].Name = wire
		if _, ok := w.toArbor[wire]; !ok {
			// a call to a tool no longer offered still decodes
			w.toArbor[wire] = it.Name
		}
	}
	if items != nil {
		req.Items = items
	}
	return req
}

// Response puts resp's calls back under their Arbor names.
func (w *WireNames) Response(resp *Response) {
	if resp == nil {
		return
	}
	for i := range resp.Output {
		if resp.Output[i].Kind() == domain.ItemFunctionCall {
			resp.Output[i].Name = w.Arbor(resp.Output[i].Name)
		}
	}
}

// WireNamed runs generate on req with its tool names mapped to the wire and
// maps the names in the response back. Every provider's Generate goes
// through it, so a provider is handed and returns Arbor's names and only
// the wire sees the other. A request whose tools collide on the wire fails
// as invalid without being sent.
func WireNamed(provider string, req Request, generate func(Request) iter.Seq2[Event, error]) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		names, err := NewWireNames(provider, req.Tools)
		if err != nil {
			yield(Event{}, err)
			return
		}
		for ev, err := range generate(names.Request(req)) {
			if err == nil && ev.Type == EventDone {
				names.Response(ev.Response)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}
