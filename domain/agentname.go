package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Names, summaries and task status (model.md §7.3a): what a forest of
// children was for, at a glance.

// MaxTaskLine bounds a child's summary and a task status: one line, at most
// this many characters.
const MaxTaskLine = 120

// CodeDuplicateName refuses a child name a sibling already has.
const CodeDuplicateName = "conflict.duplicate_name"

var agentNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidateAgentName checks a child's name: lowercase letters, digits, '-'
// and '_', starting with a letter or digit, at most 32 characters.
func ValidateAgentName(name string) error {
	if !agentNameRE.MatchString(name) {
		msg := fmt.Sprintf("%q is not a valid name: use lowercase letters, digits, '-' and '_', starting with a letter or digit, at most 32 characters", name)
		return Invalid(msg, FieldDetail("name", "format", msg))
	}
	return nil
}

// Template is the agent name of the agent's definition URN ("researcher" for
// care:researcher:1); "" when the URN is malformed.
func (a Agent) Template() string {
	_, name, _, err := ParseDefinitionURN(a.DefinitionURN)
	if err != nil {
		return ""
	}
	return name
}

// DisplayName is how the agent is shown to a model or a person: its Name,
// else its definition's agent name, else the first 8 characters of its id.
func (a Agent) DisplayName() string {
	if a.Name != "" {
		return a.Name
	}
	if t := a.Template(); t != "" {
		return t
	}
	if len(a.ID) > 8 {
		return a.ID[:8]
	}
	return a.ID
}

// ChildName is the name a new child of template gets among siblings (every
// child of the parent so far, closed ones and this turn's included):
// requested, when it is a valid name no sibling has; else, with none
// requested, <template>-<n>, where n counts the siblings of that template
// with the new child among them, moved past any name a sibling already has.
func ChildName(siblings []Agent, template, requested string) (string, error) {
	taken := make(map[string]string, len(siblings))
	n := 1
	for _, s := range siblings {
		if s.Name != "" {
			taken[s.Name] = s.ID
		}
		if s.Template() == template {
			n++
		}
	}
	if requested != "" {
		if err := ValidateAgentName(requested); err != nil {
			return "", err
		}
		if id, ok := taken[requested]; ok {
			return "", Conflict(CodeDuplicateName, fmt.Sprintf("you already have a child named %q (%s): pick another name, or send that child the task", requested, id)).WithRetryable(false)
		}
		return requested, nil
	}
	for {
		name := fmt.Sprintf("%s-%d", template, n)
		if _, ok := taken[name]; !ok {
			return name, nil
		}
		n++
	}
}

// TaskSummary is a child's one-line summary: the given one, checked (one
// line, at most MaxTaskLine characters), or the first line of the task cut
// to MaxTaskLine characters.
func TaskSummary(summary, task string) (string, error) {
	if s := strings.TrimSpace(summary); s != "" {
		if err := validTaskLine("summary", s); err != nil {
			return "", err
		}
		return s, nil
	}
	line, _, _ := strings.Cut(strings.TrimSpace(task), "\n")
	return clipRunes(strings.TrimSpace(line), MaxTaskLine), nil
}

// TaskStatus is what an agent is doing now, in a line (model.md §7.3a): set
// by the agent itself (set_status) or by its host at the moments it knows
// (reported), kept in the agent's own state (AgentState.Status) and shown in
// its projection (ProjectAgent); a read shows the lifecycle's parked and
// closed over it (Shown). Distinct from the lifecycle Status.
type TaskStatus struct {
	Text string    `json:"text"`
	At   time.Time `json:"at"`
	By   string    `json:"by"` // TaskStatusByAgent or TaskStatusByPlatform
}

// Who set a TaskStatus.
const (
	TaskStatusByAgent    = "agent"
	TaskStatusByPlatform = "platform"
)

// The platform's own task status texts: reported is the host's (a child's
// report sent), parked and closed the lifecycle's as Shown reads it.
const (
	TaskStatusReported = "reported"
	TaskStatusParked   = "parked"
	TaskStatusClosed   = "closed"
)

// IsZero reports an unset status.
func (s TaskStatus) IsZero() bool { return s.Text == "" }

// NewTaskStatus checks text (one line, 1..MaxTaskLine characters) and stamps it.
func NewTaskStatus(text, by string, at time.Time) (TaskStatus, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return TaskStatus{}, Invalid("text is required: say in one line what you are doing now", FieldDetail("text", "required", "say in one line what you are doing now"))
	}
	if err := validTaskLine("text", text); err != nil {
		return TaskStatus{}, err
	}
	return TaskStatus{Text: text, At: at, By: by}, nil
}

// PlatformTaskStatus is a status the platform sets (TaskStatusReported, ...).
func PlatformTaskStatus(text string, at time.Time) TaskStatus {
	return TaskStatus{Text: text, At: at, By: TaskStatusByPlatform}
}

// TaskStatusPayload is a `status` ledger event's payload.
type TaskStatusPayload struct {
	AgentID string `json:"agent_id"`
	Text    string `json:"text"`
	By      string `json:"by"`
}

func validTaskLine(field, s string) error {
	if strings.ContainsAny(s, "\r\n") {
		msg := field + " must be one line"
		return Invalid(msg, FieldDetail(field, "format", msg))
	}
	if n := utf8.RuneCountInString(s); n > MaxTaskLine {
		msg := fmt.Sprintf("%s is %d characters; at most %d", field, n, MaxTaskLine)
		return Invalid(msg, FieldDetail(field, "max_length", msg))
	}
	return nil
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}
