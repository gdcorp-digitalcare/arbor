package arbor_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
)

// a2aClient is an Agent2Agent client of one agent of a node, as a test
// drives it: JSON-RPC 2.0 over HTTP with the A2A-Version header and a
// bearer token, written from the specification (A2A 1.0), not from the
// node's code.
type a2aClient struct {
	t     *testing.T
	n     *arbortest.Node
	url   string
	token string
	ids   atomic.Int64
}

func newA2AClient(t *testing.T, n *arbortest.Node, app, ingress, root, token string) *a2aClient {
	return &a2aClient{t: t, n: n, url: n.URL() + "/v1/apps/" + app + "/ingress/" + ingress + "/roots/" + root + "/a2a", token: token}
}

// rpcErr is a JSON-RPC error answered.
type rpcErr struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// call makes one call: the result, or the error the agent answered.
func (c *a2aClient) call(method string, params any) (json.RawMessage, *rpcErr) {
	c.t.Helper()
	status, body := c.post(method, params, map[string]string{"A2A-Version": "1.0"})
	require.Equal(c.t, http.StatusOK, status, body)
	var res struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   *rpcErr         `json:"error"`
	}
	require.NoError(c.t, json.Unmarshal([]byte(body), &res), body)
	require.Equal(c.t, "2.0", res.JSONRPC)
	return res.Result, res.Error
}

// must is call that fails the test on an error, decoding the result.
func (c *a2aClient) must(method string, params any, out any) {
	c.t.Helper()
	res, e := c.call(method, params)
	require.Nil(c.t, e, "%s: %+v", method, e)
	if out != nil {
		require.NoError(c.t, json.Unmarshal(res, out), string(res))
	}
}

func (c *a2aClient) post(method string, params any, header map[string]string) (int, string) {
	c.t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.ids.Add(1), "method": method, "params": params})
	require.NoError(c.t, err)
	req, err := http.NewRequestWithContext(c.n.Ctx, http.MethodPost, c.url, strings.NewReader(string(body)))
	require.NoError(c.t, err)
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := c.n.Server().Client().Do(req)
	require.NoError(c.t, err)
	defer res.Body.Close()
	var b strings.Builder
	_, _ = bufio.NewReader(res.Body).WriteTo(&b)
	return res.StatusCode, b.String()
}

// stream makes a streaming call and returns each event's result, in order,
// until the server closes the stream.
func (c *a2aClient) stream(method string, params any) []json.RawMessage {
	var out []json.RawMessage
	for ev := range c.streamCh(method, params) {
		out = append(out, ev)
	}
	return out
}

// streamCh makes a streaming call and delivers each event's result as it
// arrives, closing when the server closes the stream; a failure is the
// test's error (it may run on another goroutine, so it does not stop it).
func (c *a2aClient) streamCh(method string, params any) <-chan json.RawMessage {
	out := make(chan json.RawMessage, 64)
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.ids.Add(1), "method": method, "params": params})
	go func() {
		defer close(out)
		req, err := http.NewRequestWithContext(c.n.Ctx, http.MethodPost, c.url, strings.NewReader(string(body)))
		if err != nil {
			c.t.Errorf("stream: %v", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("A2A-Version", "1.0")
		req.Header.Set("Authorization", "Bearer "+c.token)
		res, err := c.n.Server().Client().Do(req)
		if err != nil {
			c.t.Errorf("stream: %v", err)
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
			var b strings.Builder
			_, _ = bufio.NewReader(res.Body).WriteTo(&b)
			c.t.Errorf("stream: %d %s: %s", res.StatusCode, res.Header.Get("Content-Type"), b.String())
			return
		}
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			var ev struct {
				Result json.RawMessage `json:"result"`
				Error  *rpcErr         `json:"error"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev); err != nil || ev.Error != nil {
				c.t.Errorf("stream event %s: %v %+v", line, err, ev.Error)
				return
			}
			out <- ev.Result
		}
	}()
	return out
}

// a2aTask is a task as the tests read one.
type a2aTask struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State   string `json:"state"`
		Message *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text *string `json:"text"`
			} `json:"parts"`
		} `json:"message"`
	} `json:"status"`
	Artifacts []struct {
		ArtifactID string `json:"artifactId"`
		Parts      []struct {
			Text      *string `json:"text"`
			MediaType string  `json:"mediaType"`
		} `json:"parts"`
		Metadata map[string]string `json:"metadata"`
	} `json:"artifacts"`
	History []struct {
		Role  string `json:"role"`
		Parts []struct {
			Text *string `json:"text"`
		} `json:"parts"`
	} `json:"history"`
}

func (t a2aTask) question() string {
	if t.Status.Message == nil || len(t.Status.Message.Parts) == 0 || t.Status.Message.Parts[0].Text == nil {
		return ""
	}
	return *t.Status.Message.Parts[0].Text
}

// a2aText is a user message of text.
func a2aText(id, text string, ids ...string) map[string]any {
	m := map[string]any{"messageId": id, "role": "ROLE_USER", "parts": []any{map[string]any{"text": text}}}
	if len(ids) > 0 && ids[0] != "" {
		m["contextId"] = ids[0]
	}
	if len(ids) > 1 && ids[1] != "" {
		m["taskId"] = ids[1]
	}
	return map[string]any{"message": m}
}

func (c *a2aClient) send(params map[string]any) a2aTask {
	c.t.Helper()
	var res struct {
		Task *a2aTask `json:"task"`
	}
	c.must("SendMessage", params, &res)
	require.NotNil(c.t, res.Task, "SendMessage answers a task")
	return *res.Task
}

var _ = fmt.Sprint
