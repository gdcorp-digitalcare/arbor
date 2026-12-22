package mcp_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/tools/mcp"
)

// fakeArg makes this test binary a stdio MCP server (TestMain), the
// stand-in for playwright-mcp: a text tool, an image tool, an error.
const fakeArg = "arbor-fake-mcp"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == fakeArg {
		serveFake()
		return
	}
	os.Exit(m.Run())
}

func serveFake() {
	s := sdk.NewServer(&sdk.Implementation{Name: "fake", Version: "1"}, nil)
	schema := json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`)
	s.AddTool(&sdk.Tool{Name: "browser_navigate", InputSchema: schema}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		raw, _ := json.Marshal(req.Params.Arguments)
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "navigated " + string(raw) + " env=" + os.Getenv("ONLY")}}}, nil
	})
	s.AddTool(&sdk.Tool{Name: "browser_take_screenshot", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "took it"}, &sdk.ImageContent{MIMEType: "image/png", Data: []byte("\x89PNGfake")}}}, nil
	})
	s.AddTool(&sdk.Tool{Name: "browser_fail", InputSchema: schema}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "no page"}}}, nil
	})
	_ = s.Run(context.Background(), &sdk.StdioTransport{})
}

// Command speaks to a server the caller runs (its environment and its
// process group the caller's): a call answers its text, its images and
// whether it failed; Close ends the server's group.
func TestCommandSpeaksToTheCallersServer(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(exe, fakeArg)
	cmd.Env = []string{"ONLY=this"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	s, err := mcp.Command(context.Background(), cmd)
	require.NoError(t, err)
	r, err := s.Call(context.Background(), "browser_navigate", json.RawMessage(`{"url":"http://localhost:5173/"}`))
	require.NoError(t, err)
	assert.Contains(t, r.Text, "localhost:5173")
	assert.Contains(t, r.Text, "env=this", "the caller's environment, nothing else")
	assert.False(t, r.IsError)

	r, err = s.Call(context.Background(), "browser_take_screenshot", nil)
	require.NoError(t, err)
	assert.Equal(t, "took it", r.Text)
	require.Len(t, r.Images, 1)
	assert.Equal(t, "image/png", r.Images[0].MIME)
	assert.Equal(t, []byte("\x89PNGfake"), r.Images[0].Data)

	r, err = s.Call(context.Background(), "browser_fail", nil)
	require.NoError(t, err)
	assert.True(t, r.IsError)
	assert.Equal(t, "no page", r.Text)

	names, err := s.Tools(context.Background())
	require.NoError(t, err)
	assert.Contains(t, names, "browser_navigate")

	pid := cmd.Process.Pid
	require.NoError(t, s.Close())
	assert.Error(t, syscall.Kill(pid, 0), "the server's group is gone")
}
