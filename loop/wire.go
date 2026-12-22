package loop

import (
	"encoding/json"

	"github.com/loaapp/arbor/domain"
)

// itemWire is the JSON of the items of the turn's last request, kept so that
// the digest (digestWith) and the exchange record (requestViewOf) of one call
// marshal each item once. Nothing carries to the next call: its request is
// built again and its items marshalled again.
type itemWire struct {
	raw []json.RawMessage // the JSON of the items marshal was last given
	src *domain.Item      // the first of that slice
}

// marshal is the JSON of each of items, in order.
func (w *itemWire) marshal(items []domain.Item) []json.RawMessage {
	raw := make([]json.RawMessage, len(items))
	for i := range items {
		raw[i] = mustJSON(items[i])
	}
	w.raw, w.src = raw, nil
	if len(items) > 0 {
		w.src = &items[0]
	}
	return raw
}

// lookup is the JSON marshal made of items, nil unless items is the very
// slice it was last given (another request's items, a fold's among them, are
// marshalled by the caller).
func (w *itemWire) lookup(items []domain.Item) []json.RawMessage {
	if len(items) == 0 || len(items) != len(w.raw) || &items[0] != w.src {
		return nil
	}
	return w.raw
}
