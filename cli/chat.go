package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
)

// newChatCmd is `arbor session chat`: the owner's fix for "cool but too hard
// to watch live needing multiple commands". One command posts the message
// and tails the agent's own event stream (GET .../events, the same route
// `session follow --root` reads) until the reply for that message lands, printing
// streamed text as it arrives — the same send-then-tail round trip `arbor
// run`'s follower (cli/run.go) does against the local stores,
// done here over HTTP against a running node. Without --text it opens a
// minimal REPL: read a line, send, tail, repeat, until EOF.
func newChatCmd(cfg *cliConfig) *cobra.Command {
	var session, app, agent, text, until string
	var timeout time.Duration
	var asJSON bool
	c := &cobra.Command{
		Use:   "chat --session <id> [--agent <id>] [--text <message>] [--until reply|closed] [--json]",
		Short: "Send a message and watch the reply arrive live, in one command; a REPL without --text",
		Long: `Posts a message to the session's entry root (or --agent) and tails the
agent's event stream (GET …/agents/{id}/events) until the reply to it lands
(the first final reply past the step that consumed the message, GET
…/messages/{id}, consumed_pos: never a reply of a turn already running when
it was sent) or, with --until closed, the session closes, printing streamed text as it
arrives. Without --text it reads messages from stdin, a line each, until
EOF: a REPL, whose "> " marker shows only when stdin is a terminal. --json
prints the stream's rows as NDJSON, one object per line as it arrives.

  arbor session chat --session s-1 --text "what can you do?"
  arbor session chat --session s-1 --text "hi" --json | jq -c 'select(.event == "reply")'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if until != "reply" && until != "closed" {
				return domain.Invalid("unknown --until", domain.FieldDetail("until", "enum", until+" (reply|closed)"))
			}
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			ref, cl, err := resolveSessionCmd(cmd, cl, app, session)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if agent == "" {
				// GET /v1/apps/{app}/sessions/{id} is {session: {...}, agents: [...]}
				var got struct {
					Session struct {
						EntryAgent string `json:"entry_agent"`
					} `json:"session"`
				}
				if err := cl.do(ctx, "GET", ref.path(""), nil, &got); err != nil {
					return err
				}
				if got.Session.EntryAgent == "" {
					return domain.Invalid("session has no entry agent; pass --agent", domain.FieldDetail("agent", "required", "--agent is required"))
				}
				agent = got.Session.EntryAgent
			}
			cs := &chatSession{cl: cl, session: ref, agent: agent, out: cmd.OutOrStdout(), json: asJSON, until: until, timeout: timeout}
			sctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if err := cs.start(sctx); err != nil {
				return err
			}
			if text != "" {
				return cs.exchange(ctx, text)
			}
			return cs.repl(ctx, cmd.InOrStdin(), cmd.ErrOrStderr())
		},
	}
	c.Flags().StringVar(&session, "session", "", "session id (required)")
	addAppFlag(c, &app)
	c.Flags().StringVar(&agent, "agent", "", "agent id (default: the session's entry root, GET /v1/apps/{app}/sessions/{id}'s entry_agent)")
	c.Flags().StringVar(&text, "text", "", "the message text; without it, opens a REPL (read a line, send, tail, repeat, until EOF/Ctrl-D)")
	c.Flags().StringVar(&until, "until", "reply", "when one send is done waiting: reply (the agent's next reply) | closed (the session closes)")
	c.Flags().DurationVar(&timeout, "timeout", 2*time.Minute, "give up waiting on one send after this long")
	c.Flags().BoolVar(&asJSON, "json", false, "print the ledger rows as NDJSON instead of rendered text")
	_ = c.MarkFlagRequired("session")
	return c
}

// chatEvent is one SSE frame off the agent's event stream.
type chatEvent struct{ event, id, data string }

// chatSession holds the one long-lived connection to .../events that a
// one-shot send or a whole REPL tails: every message waits on the same
// channel, so a REPL's second message is never confused by the first's
// backlog.
type chatSession struct {
	cl      *client
	session sessionRef
	agent   string
	out     io.Writer
	json    bool
	until   string
	timeout time.Duration

	events    chan chatEvent
	streamErr chan error

	// streamed is what the open turn has printed so far (not yet closed by
	// a reply row); open says whether the cursor sits mid-line.
	streamed string
	open     bool
}

// start opens the event stream in the background and drains whatever is
// already on it (a resumed conversation's history) before anything is
// sent, so that backlog is never mistaken for the reply to a message this
// process is about to post. The drain is quiet: only events from here on
// are rendered.
func (c *chatSession) start(ctx context.Context) error {
	c.events = make(chan chatEvent, 256)
	c.streamErr = make(chan error, 1)
	path := c.session.path("/agents/" + url.PathEscape(c.agent) + "/events")
	go func() {
		err := c.cl.stream(ctx, path, func(event, id, data string) {
			select {
			case c.events <- chatEvent{event, id, data}:
			case <-ctx.Done():
			}
		})
		c.streamErr <- err
	}()
	// Quiet period: an idle gap of 250ms with nothing arriving means the
	// backlog (served from a local store, effectively instant) is drained
	// and the stream is caught up to live.
	idle := time.NewTimer(250 * time.Millisecond)
	defer idle.Stop()
	maxWait := time.NewTimer(3 * time.Second)
	defer maxWait.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-c.streamErr:
			return err
		case <-c.events:
			idle.Reset(250 * time.Millisecond)
		case <-idle.C:
			return nil
		case <-maxWait.C:
			return nil
		}
	}
}

// exchange posts one message and waits for it to be answered, rendering
// every event in between.
func (c *chatSession) exchange(ctx context.Context, text string) error {
	body := map[string]any{"payload": map[string]string{"text": text}}
	var out map[string]any
	// each message under a key of its own: a message is never stored twice
	cl, _ := withKey(c.cl, "")
	if err := cl.do(ctx, "POST", c.session.path("/agents/"+url.PathEscape(c.agent)+"/messages"), body, &out); err != nil {
		return err
	}
	id, _ := out["message_id"].(string)
	return c.wait(ctx, id)
}

// wait blocks until the agent's reply to the message posted under messageID
// (the one rule, replyRule: its first final reply past the step that
// consumed the message; or, with --until closed, the session closes), or the
// timeout elapses.
func (c *chatSession) wait(ctx context.Context, messageID string) error {
	var rule replyRule
	rule.Post(messageID)
	poll := time.NewTicker(replyPoll)
	defer poll.Stop()
	deadline := time.NewTimer(c.timeout)
	defer deadline.Stop()
	var statusTick *time.Ticker
	if c.until == "closed" {
		statusTick = time.NewTicker(500 * time.Millisecond)
		defer statusTick.Stop()
	}
	statusChan := func() <-chan time.Time {
		if statusTick == nil {
			return nil
		}
		return statusTick.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return domain.Unavailable("chat", fmt.Errorf("timed out after %s waiting for a reply", c.timeout))
		case err := <-c.streamErr:
			if err != nil {
				return err
			}
			return fmt.Errorf("event stream ended")
		case ev := <-c.events:
			c.render(ev)
			if ev.event == "reply" {
				rule.Reply(streamPos(ev.id), "")
			}
			if _, ok := rule.Answer(); ok && c.until != "closed" {
				return nil
			}
		case <-poll.C:
			if c.until == "closed" || rule.Known() || messageID == "" {
				continue
			}
			pos, err := messageConsumedPos(ctx, c.cl, c.session, c.agent, messageID)
			if err != nil {
				continue // the stream says what is wrong, or the timeout ends it
			}
			rule.Consumed(pos)
			if _, ok := rule.Answer(); ok {
				return nil
			}
		case <-statusChan():
			// the session read's body is {"session": {...}, "agents": [...]}
			var s struct {
				Session struct {
					Status string `json:"status"`
				} `json:"session"`
			}
			if err := c.cl.do(ctx, "GET", c.session.path(""), nil, &s); err == nil && s.Session.Status == string(domain.SessionClosed) {
				return nil
			}
		}
	}
}

// repl reads one line at a time, sends it, tails until it is answered,
// and prompts again; it ends at EOF (Ctrl-D) or when the session closes.
func (c *chatSession) repl(ctx context.Context, in io.Reader, prompt io.Writer) error {
	scan := bufio.NewScanner(in)
	for {
		if isTerminal(in) {
			fmt.Fprint(prompt, "> ")
		}
		if !scan.Scan() {
			return scan.Err()
		}
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		if err := c.exchange(ctx, line); err != nil {
			return err
		}
	}
}

// render prints one event, either as NDJSON (--json) or in the same style
// `session follow` once used for an agent: deltas print inline, a reply closes what streamed (or
// prints whole when nothing streamed), retract and fallback get their own
// line.
//
// A reply's own delta frames carry no epoch (the node does not stamp one on
// this route), so dedup cannot match the reply's text against exactly what
// streamed: a redirect or retry can leave deltas on screen whose text is not
// even a prefix of the turn's eventual reply. The rule is simpler and does
// not depend on the two matching: once any deltas printed for this reply
// (c.streamed is non-empty), the reply only closes the line; it is never
// printed again, whatever its text says. Only a reply with nothing streamed
// ahead of it prints its own text.
func (c *chatSession) render(ev chatEvent) {
	if c.json {
		c.renderJSON(ev)
		return
	}
	switch ev.event {
	case "delta":
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(ev.data), &p)
		fmt.Fprint(c.out, p.Text)
		c.streamed += p.Text
		c.open = true
	case "reply":
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(ev.data), &p)
		streamed := c.streamed != ""
		c.newline()
		if !streamed && p.Text != "" {
			fmt.Fprintln(c.out, p.Text)
		}
		c.streamed = ""
	case "retract":
		var p struct {
			Chars  int    `json:"chars"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal([]byte(ev.data), &p)
		c.newline()
		fmt.Fprintf(c.out, "[retracted %d chars: %s]\n", p.Chars, p.Reason)
		c.streamed = ""
	case "fallback":
		var p struct {
			From struct {
				Provider string `json:"provider"`
				Model    string `json:"model"`
			} `json:"from"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal([]byte(ev.data), &p)
		c.newline()
		fmt.Fprintf(c.out, "[fallback from %s/%s: %s]\n", p.From.Provider, p.From.Model, p.Reason)
	case "status":
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(ev.data), &p)
		c.newline()
		fmt.Fprintf(c.out, "[%s]\n", p.Text)
	default:
		c.newline()
		if ev.id != "" {
			fmt.Fprintf(c.out, "[%s %s] %s\n", ev.event, ev.id, ev.data)
		} else {
			fmt.Fprintf(c.out, "[%s] %s\n", ev.event, ev.data)
		}
	}
}

func (c *chatSession) newline() {
	if c.open {
		fmt.Fprintln(c.out)
		c.open = false
	}
}

func (c *chatSession) renderJSON(ev chatEvent) {
	rec := map[string]any{"event": ev.event}
	if ev.id != "" {
		rec["id"] = ev.id
	}
	if json.Valid([]byte(ev.data)) {
		rec["data"] = json.RawMessage(ev.data)
	} else {
		rec["data"] = ev.data
	}
	b, _ := json.Marshal(rec)
	fmt.Fprintln(c.out, string(b))
}
