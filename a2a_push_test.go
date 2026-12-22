package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
)

// pushReceiver is a client's push endpoint: it keeps each POST's headers
// and body.
type pushReceiver struct {
	srv *httptest.Server
	mu  sync.Mutex
	got []pushed
}

type pushed struct {
	auth, token, key string
	body             map[string]json.RawMessage
}

func newPushReceiver(t *testing.T) *pushReceiver {
	r := &pushReceiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		var body map[string]json.RawMessage
		_ = json.Unmarshal(raw, &body)
		r.mu.Lock()
		r.got = append(r.got, pushed{auth: req.Header.Get("Authorization"), token: req.Header.Get("X-A2A-Notification-Token"), key: req.Header.Get("Idempotency-Key"), body: body})
		r.mu.Unlock()
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *pushReceiver) wait(t *testing.T, n int) []pushed {
	t.Helper()
	require.Eventually(t, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.got) >= n }, 20*time.Second, 2*time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]pushed(nil), r.got...)
}

// A push config (docs/2026-11-07-design-a2a.md §5a) is an outbound target of the task
// instance: each event after it was registered is POSTed to the client as
// the protocol's StreamResponse, with its Authorization and its token,
// through the completed event; the configs are read, listed and deleted.
func TestA2APushNotifications(t *testing.T) {
	recv := newPushReceiver(t)
	n, app := a2aNode(t, nil, arbortest.WithConfig(allowLoopback))
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	task := cl.send(a2aText("m1", "a lamp"))
	require.Equal(t, "TASK_STATE_INPUT_REQUIRED", task.Status.State)

	var cfg struct {
		ID     string `json:"id"`
		TaskID string `json:"taskId"`
		URL    string `json:"url"`
		Token  string `json:"token"`
	}
	cl.must("CreateTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "id": "c1", "url": recv.srv.URL + "/push", "token": "tok-1",
		"authentication": map[string]any{"scheme": "Bearer", "credentials": "abc"}}, &cfg)
	assert.Equal(t, "c1", cfg.ID)
	assert.Equal(t, task.ID, cfg.TaskID)
	cl.must("GetTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "id": "c1"}, &cfg)
	assert.Equal(t, "tok-1", cfg.Token)
	var list struct {
		Configs []json.RawMessage `json:"configs"`
	}
	cl.must("ListTaskPushNotificationConfigs", map[string]any{"taskId": task.ID}, &list)
	assert.Len(t, list.Configs, 1)

	done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)
	got := recv.wait(t, 3)
	var kinds []string
	for _, p := range got {
		assert.Equal(t, "Bearer abc", p.auth)
		assert.Equal(t, "tok-1", p.token)
		assert.NotEmpty(t, p.key)
		for k := range p.body {
			kinds = append(kinds, k)
		}
	}
	assert.Equal(t, []string{"statusUpdate", "artifactUpdate", "statusUpdate"}, kinds, "working, the receipt, completed: nothing from before the config")
	var last struct {
		Status struct {
			State string `json:"state"`
		} `json:"status"`
		TaskID string `json:"taskId"`
	}
	require.NoError(t, json.Unmarshal(got[2].body["statusUpdate"], &last))
	assert.Equal(t, "TASK_STATE_COMPLETED", last.Status.State)
	assert.Equal(t, task.ID, last.TaskID)

	cl.must("DeleteTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "id": "c1"}, nil)
	_, e := cl.call("GetTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "id": "c1"})
	require.NotNil(t, e)
	_, e = cl.call("CreateTaskPushNotificationConfig", map[string]any{"taskId": task.ID, "url": recv.srv.URL})
	require.NotNil(t, e)
	assert.Equal(t, -32004, e.Code, "a terminal task pushes nothing more")
}
