package uplink

import "fmt"

// Side is who sent a frame: the edge (the request's half) or the node (the
// response's half).
type Side int

const (
	FromEdge Side = iota
	FromNode
)

func (s Side) String() string {
	if s == FromNode {
		return "node"
	}
	return "edge"
}

// The halves' states (§3.2).
type (
	RequestState  int
	ResponseState int
)

const (
	RequestOpen     RequestState = iota // the edge may send data and end
	RequestComplete                     // the edge has sent end, or open said end: true
)

const (
	ResponseNotBegun ResponseState = iota // no head yet
	ResponseOpen                          // head said end: false; the node may send data and end
	ResponseComplete                      // the node has sent end, or head said end: true
)

// StreamState is one stream's state machine (§3.2), the same on both sides:
// Begin it with the edge's open, then Apply every later frame of the
// stream. A frame the state does not admit is a *Violation (CloseViolation);
// after a reset, or once both halves are complete, the stream is closed and
// every frame for it is discarded, never a violation.
type StreamState struct {
	ID       uint64
	Request  RequestState
	Response ResponseState
	reset    bool
}

// Begin is the stream an open starts.
func Begin(o Open) *StreamState {
	s := &StreamState{ID: o.S}
	if o.End {
		s.Request = RequestComplete
	}
	return s
}

// Closed says no frame for the stream is wanted any more: it was reset, or
// both halves are complete.
func (s *StreamState) Closed() bool {
	return s.reset || (s.Request == RequestComplete && s.Response == ResponseComplete)
}

// WasReset says the stream ended by a reset.
func (s *StreamState) WasReset() bool { return s.reset }

// Apply moves the stream by f, sent by from. It answers whether the frame
// is the stream's (false: discarded, the stream was closed) and a
// *Violation when the state does not admit it.
func (s *StreamState) Apply(from Side, f Frame) (bool, error) {
	if s.Closed() {
		return false, nil
	}
	bad := func(why string) (bool, error) {
		return false, &Violation{Close: CloseViolation, Frame: f.Name(), Reason: fmt.Sprintf("stream %d: %s", s.ID, why)}
	}
	if _, ok := f.(Reset); ok {
		s.reset = true
		return true, nil
	}
	switch x := f.(type) {
	case Open:
		return bad("an open for an id already seen")
	case Data:
		if from == FromEdge {
			if s.Request != RequestOpen {
				return bad("request data after the edge's end")
			}
			return true, nil
		}
		switch s.Response {
		case ResponseNotBegun:
			return bad("response data before head")
		case ResponseComplete:
			return bad("response data after the node's end")
		}
		return true, nil
	case End:
		if from == FromEdge {
			if s.Request != RequestOpen {
				return bad("a second end of the request")
			}
			s.Request = RequestComplete
			return true, nil
		}
		if s.Response != ResponseOpen {
			if s.Response == ResponseNotBegun {
				return bad("the node's end before head")
			}
			return bad("a second end of the response")
		}
		s.Response = ResponseComplete
		return true, nil
	case Head:
		if from == FromEdge {
			return bad("a head from the edge")
		}
		if s.Response != ResponseNotBegun {
			return bad("a second head")
		}
		s.Response = ResponseOpen
		if x.End {
			s.Response = ResponseComplete
		}
		return true, nil
	}
	return bad("a " + f.Name() + " frame is not a stream's")
}

// Table is one socket's streams as one side sees them (§4.2): the open
// ones, and every id seen, so that an open for an id seen before is a
// violation and a late frame of a closed stream is discarded.
type Table struct {
	open map[uint64]*StreamState
	seen map[uint64]bool
}

// NewTable is an empty table.
func NewTable() *Table {
	return &Table{open: map[uint64]*StreamState{}, seen: map[uint64]bool{}}
}

// Begin opens o's stream; an id seen before is a *Violation.
func (t *Table) Begin(o Open) (*StreamState, error) {
	if t.seen[o.S] {
		return nil, &Violation{Close: CloseViolation, Frame: "open", Reason: fmt.Sprintf("stream %d: an open for an id already seen on this socket", o.S)}
	}
	t.seen[o.S] = true
	s := Begin(o)
	if !s.Closed() {
		t.open[o.S] = s
	}
	return s, nil
}

// Apply moves the stream f names: the stream (nil when none is open, the
// frame discarded) and a *Violation when its state does not admit f. A
// stream that closes leaves the open set.
func (t *Table) Apply(from Side, f Frame) (*StreamState, error) {
	if o, ok := f.(Open); ok {
		return t.Begin(o)
	}
	id, ok := Stream(f)
	if !ok {
		return nil, &Violation{Close: CloseViolation, Frame: f.Name(), Reason: "not a stream's frame"}
	}
	s := t.open[id]
	if s == nil {
		return nil, nil
	}
	if _, err := s.Apply(from, f); err != nil {
		return s, err
	}
	if s.Closed() {
		delete(t.open, id)
	}
	return s, nil
}

// Get is the open stream id, or nil.
func (t *Table) Get(id uint64) *StreamState { return t.open[id] }

// Open is how many streams are open.
func (t *Table) Open() int { return len(t.open) }

// Seen says id was opened on this socket.
func (t *Table) Seen(id uint64) bool { return t.seen[id] }

// Drop forgets an open stream (it was lost or reset by this side).
func (t *Table) Drop(id uint64) { delete(t.open, id) }
