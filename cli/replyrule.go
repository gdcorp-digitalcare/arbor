package cli

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// replyPoll is how often a wait reads the post's message, and the root's
// state, while it waits for its answer.
const replyPoll = 250 * time.Millisecond

// replyRule is the one rule by which a wait for "the reply to my post" ends,
// for `session follow --until reply`, `session chat` and `run`: the first
// final reply of the entry root past the position at which a turn consumed
// the post (the message's consumed_pos, GET …/messages/{id}), or the root
// closed (the caller checks that).
//
// A reply that lands before the post was consumed is an earlier turn's: one
// already running when the post arrived (the turn a join woke) ends after
// the post, and a reply's time or its place on the stream says nothing of
// which post it answers. Its position does: the step that consumed the post
// was committed at consumed_pos, and every reply of a later step lies past
// it. A reply may arrive before the consumed position is known, so replies
// are kept until it is.
type replyRule struct {
	mu       sync.Mutex
	message  string // the post being waited for
	consumed int64  // 0: not known yet
	replies  []replyAt
}

// replyAt is a final reply of the root, by its ledger position.
type replyAt struct {
	pos  int64
	text string
}

// Post starts the wait for a new post.
func (r *replyRule) Post(messageID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.message, r.consumed = messageID, 0
}

// Message is the post being waited for ("" before the first).
func (r *replyRule) Message() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.message
}

// Consumed notes the position at which a turn consumed the post.
func (r *replyRule) Consumed(pos int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pos > 0 {
		r.consumed = pos
	}
}

// Known says whether the post's consumed position is known.
func (r *replyRule) Known() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.consumed > 0
}

// Reply notes a final reply of the entry root at pos.
func (r *replyRule) Reply(pos int64, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replies = append(r.replies, replyAt{pos, text})
}

// Answer is the first final reply past the post's consumed position.
func (r *replyRule) Answer() (replyAt, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.consumed == 0 {
		return replyAt{}, false
	}
	for _, a := range r.replies {
		if a.pos > r.consumed {
			return a, true
		}
	}
	return replyAt{}, false
}

// messageConsumedPos reads the post's message (GET …/messages/{id}, asked
// as its sender): the ledger position of the step that consumed it, 0 until
// one has. agent names the actor it was sent to ("": any).
func messageConsumedPos(ctx context.Context, cl *client, ref sessionRef, agent, messageID string) (int64, error) {
	path := ref.path("/messages/" + url.PathEscape(messageID))
	if agent != "" {
		path += "?agent=" + url.QueryEscape(agent)
	}
	var m struct {
		ConsumedPos int64 `json:"consumed_pos"`
	}
	if err := cl.do(ctx, "GET", path, nil, &m); err != nil {
		return 0, err
	}
	return m.ConsumedPos, nil
}

// rootClosed reads the root's row (GET …/roots/{name}) and says whether its
// actor is closed: the other end of a wait.
func rootClosed(ctx context.Context, cl *client, ref sessionRef, root string) bool {
	var r struct {
		Agent *struct {
			Status string `json:"status"`
		} `json:"agent"`
	}
	if err := cl.do(ctx, "GET", ref.path("/roots/"+url.PathEscape(root)), nil, &r); err != nil {
		return false
	}
	return r.Agent != nil && r.Agent.Status == string(domain.AgentClosed)
}

// streamPos is the ledger position a stream frame's id names ("{pos}-0").
func streamPos(id string) int64 {
	major, _, _ := strings.Cut(id, "-")
	n, _ := strconv.ParseInt(major, 10, 64)
	return n
}
