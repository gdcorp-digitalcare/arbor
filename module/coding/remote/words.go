package remote

import "strings"

// hostWords puts the agent's ws_ tools where a daemon's hints name its own
// tools. It is applied to a refusal's now and next hints alone, which are the
// daemon's own sentences, never to a reason (which can quote a file's lines) or
// to a result's content (a file, a command's output), where a token such as
// git_commit is the content and must come back as it is.
var hostWords = strings.NewReplacer(
	"git_status", "ws_status", "git_diff", "ws_diff", "git_log", "ws_log", "git_commit", "ws_commit", "git_push", "ws_push",
	"process_output", `ws_process action="output"`, "process_list", `ws_process action="list"`, "process_kill", `ws_process action="kill"`,
	"then add the rest with edit", "then add the rest with ws_edit",
	"inspect it with a command through shell", "inspect it with a command through ws_shell",
)

// HostWords is hostWords, for the tests of what an agent reads.
func HostWords(s string) string { return hostWords.Replace(s) }
