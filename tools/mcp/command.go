package mcp

import (
	"context"
	"encoding/json"
	"os/exec"
	"sort"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/loaapp/arbor/domain"
)

// Session is one stdio MCP server a caller runs itself (the coding module's
// browser: playwright-mcp under the workspace's sandbox, its environment
// the module's): the command is the caller's, its process group of its own.
type Session struct {
	cmd     *exec.Cmd
	session *mcp.ClientSession
}

// Command starts cmd (its environment, directory and process attributes as
// the caller set them; never the node's environment) and connects to it
// over stdio.
func Command(ctx context.Context, cmd *exec.Cmd) (*Session, error) {
	if cmd.Env == nil {
		cmd.Env = []string{} // never the node's
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "arbor", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil, domain.Unavailable("mcp: connect to the server", err)
	}
	return &Session{cmd: cmd, session: session}, nil
}

// Image is an image a tool answered.
type Image struct {
	MIME string
	Data []byte
}

// Result is a tool's answer: its text (the text parts joined), its images,
// whether the tool said it failed.
type Result struct {
	Text    string
	Images  []Image
	IsError bool
}

// Call calls a tool of the server.
func (s *Session) Call(ctx context.Context, tool string, args json.RawMessage) (Result, error) {
	var a any = map[string]any{}
	if len(args) > 0 && string(args) != "null" {
		a = args
	}
	res, err := s.session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: a})
	if err != nil {
		return Result{}, domain.Unavailable("mcp: "+tool, err)
	}
	out := Result{IsError: res.IsError}
	var texts []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			texts = append(texts, v.Text)
		case *mcp.ImageContent:
			out.Images = append(out.Images, Image{MIME: v.MIMEType, Data: v.Data})
		}
	}
	out.Text = strings.Join(texts, "\n")
	return out, nil
}

// Tools are the server's tool names, sorted.
func (s *Session) Tools(ctx context.Context) ([]string, error) {
	res, err := s.session.ListTools(ctx, nil)
	if err != nil {
		return nil, domain.Unavailable("mcp: list the tools", err)
	}
	out := make([]string, 0, len(res.Tools))
	for _, t := range res.Tools {
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out, nil
}

// Close ends the session and the server's process group.
func (s *Session) Close() error {
	err := s.session.Close()
	if s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
	}
	return err
}
