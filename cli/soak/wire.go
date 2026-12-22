package soak

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// The node's JSON as the soak reads it: only the fields the driver and the
// analysis use. Snapshots keep the raw documents, so nothing read here
// limits what lands on disk.

// Entry is one ledger row (GET /v1/apps/{app}/sessions/{id}/ledger).
type Entry struct {
	Pos       int64           `json:"pos"`
	Entry     string          `json:"entry"` // message | processed | step | event | outbox
	Kind      string          `json:"kind"`
	FromAgent string          `json:"from_agent,omitempty"`
	ToAgent   string          `json:"to_agent,omitempty"`
	Seq       int64           `json:"seq,omitempty"`
	Payload   json.RawMessage `json:"payload"`
	At        time.Time       `json:"at"`
	Epoch     int64           `json:"epoch,omitempty"`
	Step      *Step           `json:"step,omitempty"`
}

// Step is a committed step as the ledger carries it.
type Step struct {
	AgentID string          `json:"agent_id"`
	Epoch   int64           `json:"epoch"`
	Step    int             `json:"step"`
	Entries json.RawMessage `json:"entries"`
	Cost    *StepCost       `json:"cost,omitempty"`
	Final   bool            `json:"final"`
}

// StepCost is a step's priced calls.
type StepCost struct {
	LLMMicros  int64      `json:"llm_micros"`
	ToolMicros int64      `json:"tool_micros"`
	Calls      []CostCall `json:"calls"`
}

// CostCall is one model or tool call on a step.
type CostCall struct {
	Kind     string `json:"kind"` // llm | tool
	Name     string `json:"name"`
	Exchange string `json:"exchange,omitempty"`
	Cost     struct {
		TotalMicros int64 `json:"total_micros"`
	} `json:"cost"`
}

// Exchange is one recorded model call (GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}).
type Exchange struct {
	Ref       string `json:"ref"`
	AgentID   string `json:"agent_id"`
	Epoch     int64  `json:"epoch"`
	Step      int    `json:"step"`
	Purpose   string `json:"purpose"`
	LatencyMS int64  `json:"latency_ms"`
	Request   struct {
		Instructions string          `json:"instructions"`
		Items        json.RawMessage `json:"items"`
		Tools        json.RawMessage `json:"tools"`
	} `json:"request"`
	// Bytes is the size of the request as recorded (set by the reader).
	Bytes int `json:"-"`
}

// Ledger is a whole session ledger, every page merged.
type Ledger struct {
	Session    json.RawMessage   `json:"session"`
	Agents     []json.RawMessage `json:"agents"`
	Entries    []json.RawMessage `json:"entries"`
	EntryAgent string            `json:"-"`
	Rows       []Entry           `json:"-"`
}

type ledgerPage struct {
	Session json.RawMessage   `json:"session"`
	Agents  []json.RawMessage `json:"agents"`
	Entries []json.RawMessage `json:"entries"`
	Next    struct {
		After int64 `json:"after"`
	} `json:"next"`
}

const ledgerPageSize = 800

// sessionPath is a session route under its app (/v1/apps/{app}/sessions/{id}…;
// rest "" is the session itself).
func sessionPath(app, sid, rest string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/sessions/" + url.PathEscape(sid) + rest
}

// readLedgerPage reads the rows after pos.
func readLedgerPage(ctx context.Context, api API, app, sid string, after int64, limit int) (ledgerPage, []Entry, error) {
	q := url.Values{"limit": {fmt.Sprint(limit)}}
	if after > 0 {
		q.Set("after", fmt.Sprint(after))
	}
	raw, err := api.Get(ctx, sessionPath(app, sid, "/ledger?"+q.Encode()))
	if err != nil {
		return ledgerPage{}, nil, err
	}
	var page ledgerPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return ledgerPage{}, nil, fmt.Errorf("decode ledger: %w", err)
	}
	rows := make([]Entry, 0, len(page.Entries))
	for _, r := range page.Entries {
		var e Entry
		if err := json.Unmarshal(r, &e); err != nil {
			return ledgerPage{}, nil, fmt.Errorf("decode ledger row: %w", err)
		}
		rows = append(rows, e)
	}
	return page, rows, nil
}

// fetchLedger reads the whole ledger, following the cursor a page at a time.
func fetchLedger(ctx context.Context, api API, app, sid string) (*Ledger, error) {
	l := &Ledger{}
	seen := map[string]int{}
	var after int64
	for {
		page, rows, err := readLedgerPage(ctx, api, app, sid, after, ledgerPageSize)
		if err != nil {
			return nil, err
		}
		l.Session = page.Session
		for _, a := range page.Agents {
			var id struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(a, &id)
			if i, ok := seen[id.ID]; ok {
				l.Agents[i] = a // a later page has the fresher row
				continue
			}
			seen[id.ID] = len(l.Agents)
			l.Agents = append(l.Agents, a)
		}
		l.Entries = append(l.Entries, page.Entries...)
		l.Rows = append(l.Rows, rows...)
		if len(rows) == 0 || len(rows) < ledgerPageSize || page.Next.After <= after {
			break
		}
		after = page.Next.After
	}
	var s struct {
		EntryAgent string `json:"entry_agent"`
	}
	_ = json.Unmarshal(l.Session, &s)
	l.EntryAgent = s.EntryAgent
	return l, nil
}

// redact replaces every "api_key" value in a JSON document. Session params
// pin each agent's resolved model config, key included; a soak's snapshots
// are meant to be shared, so no key reaches the disk.
func redact(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return raw
	}
	out, err := json.Marshal(redactValue(v))
	if err != nil {
		return raw
	}
	return out
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if k == "api_key" {
				if s, ok := x.(string); ok && s != "" {
					t[k] = "[redacted]"
				}
				continue
			}
			t[k] = redactValue(x)
		}
	case []any:
		for i, x := range t {
			t[i] = redactValue(x)
		}
	}
	return v
}
