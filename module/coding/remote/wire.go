package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// invoke calls one tool of the daemon. withID puts the actor's call id in the
// call's _meta, the key the daemon keeps a changing call's answer under
// (workspace-1 §3.7: a call sent again after a lost reply is answered, not
// done twice); a call that reads changes nothing and sends none. A call whose
// actor call has no id sends none either. withCredential adds the
// request's credential to the call's _meta, where there is one. A refusal is
// returned as the error, with the daemon's code and reason; the result of any
// other answer is returned for the operation to translate.
func (r *run) invoke(tool string, args map[string]any, withID, withCredential bool) (Result, error) {
	var raw json.RawMessage
	if len(args) > 0 {
		raw = mustJSON(args)
	} else {
		raw = json.RawMessage(`{}`)
	}
	var meta map[string]json.RawMessage
	if withID {
		id, err := wireCallID(r.req.Call.ID)
		if err != nil {
			return Result{}, err
		}
		meta = map[string]json.RawMessage{MetaCall: mustJSON(id)}
	}
	if withCredential && r.req.Credential != nil {
		if meta == nil {
			meta = map[string]json.RawMessage{}
		}
		meta[MetaCredential] = r.req.Credential.envelope(tool)
	}
	if tool == "shell" && len(r.req.Env) > 0 {
		if meta == nil {
			meta = map[string]json.RawMessage{}
		}
		// the one place a value is written: a plain map, since engine.CallEnv marshals its names
		meta[MetaEnv] = mustJSON(map[string]string(r.req.Env))
	}
	res, err := r.c.d.Call(r.ctx, tool, raw, meta)
	if err != nil {
		// the caller's own: its code, nothing of the call's _meta; a host
		// that has no such tool is told by the tool's name
		if e := domain.As(err); e != nil && e.Code == CodeHostFault {
			ne := domain.New(e.Code, e.Reason).WithRetryable(e.Retryable).WithDetails(e.Details...)
			return Result{}, ne.WithDetails(domain.Detail{Field: "tool", Value: tool, Message: "the workspace host answered this tool with a protocol error: it may not list it"})
		}
		return Result{}, err
	}
	if res.IsError {
		return Result{}, r.refusal(res)
	}
	return res, nil
}

// MaxCallID is the longest call id the daemon takes (workspace-1 §3.7).
const MaxCallID = 128

// CodeNoCallID is a changing call whose actor call has no id: nothing is sent,
// since a call that could run twice is not sent without the key that makes a
// repeat harmless.
const CodeNoCallID = "internal.workspace_remote"

// wireCallID is the id a call is sent under: the actor's call id as it is, or,
// past the daemon's cap, "sha256-" and the hexadecimal SHA-256 of it (71
// characters), the same for the same id, so a repeat is still a repeat.
func wireCallID(id string) (string, error) {
	switch {
	case id == "":
		return "", domain.New(CodeNoCallID, "a call that changes the workspace has no call id: it is not sent, since a repeat of it could not be told").WithRetryable(false)
	case len(id) > MaxCallID:
		sum := sha256.Sum256([]byte(id))
		return "sha256-" + hex.EncodeToString(sum[:]), nil
	}
	return id, nil
}

// repeated says the daemon answered from its memory of the call id.
func repeated(res Result) bool {
	v, ok := res.Meta[MetaRepeated]
	return ok && string(v) != "false" && string(v) != "null"
}

// ---- refusals ----------------------------------------------------------------------------------

var wellFormedCode = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)*$`)

// refusal is the daemon's refusal (workspace-1 §3.6) as an error: the code
// and the reason kept, the daemon's now and next and its details as details,
// retryable where the daemon says retry. Nothing of the credential is in it:
// it is scrubbed of the token whatever the daemon said.
func (r *run) refusal(res Result) error {
	var s struct {
		Code, Reason, Now, Next, Retry string
		Details                        json.RawMessage
	}
	ok := len(res.Structured) > 0 && json.Unmarshal(res.Structured, &s) == nil && s.Code != ""
	if !ok {
		s = struct {
			Code, Reason, Now, Next, Retry string
			Details                        json.RawMessage
		}{}
		for _, line := range strings.Split(res.Text, "\n") {
			k, v, found := strings.Cut(line, ": ")
			if !found {
				continue
			}
			switch k {
			case "refused":
				s.Code = v
			case "reason":
				s.Reason = v
			case "now":
				s.Now = v
			case "next":
				s.Next = v
			case "retry":
				s.Retry = v
			}
		}
	}
	s.Now, s.Next = hostWords.Replace(s.Now), hostWords.Replace(s.Next)
	scrub := r.scrubber()
	if len(r.req.Env) > 0 && s.Code == "req.invalid.params" && strings.Contains(s.Reason, "shell.caller_env") {
		return domain.New(CodeHostHolds, "the workspace's host takes no environment values with a command (its daemon's shell.caller_env is not set), and this workspace's coding.env needs them: "+
			"the command was not run. The host's image must be built to take them (scripts/workspace-image.sh does)").WithRetryable(false)
	}
	if s.Code == "needs.approval" {
		e := hostHolds(scrub(oneLine(s.Reason)))
		if s.Now != "" {
			e = e.WithDetails(domain.Detail{Field: "now", Message: scrub(s.Now)})
		}
		if s.Next != "" {
			e = e.WithDetails(domain.Detail{Field: "next", Message: scrub(s.Next)})
		}
		return e
	}
	if !wellFormedCode.MatchString(s.Code) {
		return domain.New(CodeHostFault, "the workspace host refused with an answer that is not in a refusal's form").
			WithDetails(domain.Detail{Field: "said", Value: clip(scrub(s.Code), 100), Message: clip(scrub(oneLine(s.Reason)), 300)})
	}
	// The reason the agent reads holds the host's now and next as the local
	// engine's refusals say what to do (a sentence, then what is true and the
	// call that works); the parts stay in the details for a layer in front.
	reason := scrub(strings.TrimSpace(s.Reason))
	if s.Now != "" {
		reason = sentence(reason) + " Now: " + sentence(scrub(s.Now))
	}
	if s.Next != "" {
		reason = sentence(reason) + " Next: " + sentence(scrub(s.Next))
	}
	code := ArborCode(s.Code)
	// Never a retryable error: engine.Refusal makes a retryable unavailable or
	// internal one a retry of the whole step, and a host's retry yes (a remote
	// that is down, a credential that ended) is for the agent, or the caller
	// that makes a credential, to act on. The hint is in the details.
	e := domain.New(code, reason).WithRetryable(false)
	if code != s.Code {
		e = e.WithDetails(domain.Detail{Field: "host_code", Value: s.Code, Message: "the code the workspace host gave"})
	}
	if s.Retry != "" {
		e = e.WithDetails(domain.Detail{Field: "retry", Value: s.Retry, Message: "whether trying the call again may help, as the workspace host says"})
	}
	if s.Now != "" {
		e = e.WithDetails(domain.Detail{Field: "now", Message: scrub(s.Now)})
	}
	if s.Next != "" {
		e = e.WithDetails(domain.Detail{Field: "next", Message: scrub(s.Next)})
	}
	if len(s.Details) > 0 && string(s.Details) != "null" {
		var d map[string]json.RawMessage
		if json.Unmarshal(s.Details, &d) == nil {
			var field string
			_ = json.Unmarshal(d["field"], &field)
			e = e.WithDetails(domain.Detail{Field: "details", Message: scrub(string(s.Details)), Value: field})
		}
	}
	return e
}

// sentence is s ended by a full stop.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") {
		return s
	}
	return s + "."
}

// hostCodes are the codes the host says that the actor's tools say another
// way (module/coding/tools.go teaches the agent the engine's): a file that
// changed since it was read, an overwrite of one never read, a hunk that
// did not match. Every other code is the same on both sides, conflict.exists
// among them.
var hostCodes = map[string]string{
	"conflict.version":            "conflict.stale_read",
	"conflict.version_required":   "conflict.stale_read",
	"conflict.patch_verification": "req.invalid.patch_verification",
}

// ArborCode is the code the actor's tools say for a code of the host.
func ArborCode(host string) string {
	if c, ok := hostCodes[host]; ok {
		return c
	}
	return host
}

// HostCodes is the table of ArborCode, host code to the actor's.
func HostCodes() map[string]string {
	out := make(map[string]string, len(hostCodes))
	for k, v := range hostCodes {
		out[k] = v
	}
	return out
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// scrubber replaces the credential's token and the values of the call's
// environment in a string: a daemon's refusal never carries one, and one at
// fault is not trusted to have kept that.
func (r *run) scrubber() func(string) string {
	var secrets []string
	if c := r.req.Credential; c != nil && c.token != "" {
		secrets = append(secrets, c.token)
	}
	for _, v := range r.req.Env {
		if v != "" {
			secrets = append(secrets, v)
		}
	}
	if len(secrets) == 0 {
		return func(s string) string { return s }
	}
	return func(s string) string {
		for _, x := range secrets {
			s = strings.ReplaceAll(s, x, "[redacted]")
		}
		return s
	}
}

// ---- results -----------------------------------------------------------------------------------

// fault is a daemon's answer that does not fit its contract.
func fault(tool, why string, cause error) error {
	e := domain.New(CodeHostFault, "the workspace host's answer to "+tool+" is not in its contract's form: "+why).WithRetryable(false)
	if cause != nil {
		e = e.WithCause(cause)
	}
	return e
}

// into reads a result's structured part into v; a tool with a text form
// answers text alone, whose header and body are read by form.
func into(tool string, res Result, form *textForm, v any) error {
	raw := res.Structured
	if len(raw) == 0 {
		if form == nil {
			if json.Valid([]byte(res.Text)) {
				raw = json.RawMessage(res.Text)
			} else {
				return fault(tool, "no structured result", nil)
			}
		} else {
			obj, err := form.parse(res.Text)
			if err != nil {
				return fault(tool, err.Error(), nil)
			}
			raw = obj
		}
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fault(tool, err.Error(), err)
	}
	return nil
}

// textForm is a tool's text form (workspace-1 §3.4): the header's facts in
// their order, one to a line as `name: value`, a line holding only `---`, then
// the text as it is in the field body.
type textForm struct {
	header []string
	body   string
}

var (
	readForm  = &textForm{[]string{"path", "version", "lines", "total_lines", "cut", "next_offset"}, "content"}
	grepForm  = &textForm{[]string{"mode", "total_matches", "total_files", "skipped_files", "cut", "next_cursor"}, "matches"}
	diffForm  = &textForm{[]string{"from", "to", "files", "insertions", "deletions", "total_lines", "cut", "next_offset"}, "diff"}
	shellForm = &textForm{[]string{"process", "state", "exit", "reason", "snapshot", "snapshot_after", "snapshot_seconds", "no_snapshot", "changed", "changed_files",
		"refused_hosts", "refused_note", "detached", "output_bytes", "elapsed_seconds", "cut", "next_offset", "next"}, "output"}
)

const textSeparator = "---"

// parse reads the text into a JSON object of its header's facts and its body.
// A value written plainly (not JSON) is a string; one that is JSON is that.
func (f *textForm) parse(text string) (json.RawMessage, error) {
	// the separator is a line of its own: the first line that is exactly it
	// (a header value cannot hold a newline), or the text's very first line
	var head, body string
	var ok bool
	if rest, first := strings.CutPrefix(text, textSeparator+"\n"); first {
		head, body, ok = "", rest, true
	} else if i := strings.Index(text, "\n"+textSeparator+"\n"); i >= 0 {
		head, body, ok = text[:i+1], text[i+len(textSeparator)+2:], true
	}
	if !ok {
		return nil, errNoSeparator
	}
	obj := map[string]json.RawMessage{f.body: mustJSON(body)}
	if head != "" {
		at := 0
		for _, line := range strings.Split(strings.TrimSuffix(head, "\n"), "\n") {
			name, value, found := strings.Cut(line, ": ")
			if !found {
				return nil, errHeaderLine
			}
			known := false
			for ; at < len(f.header); at++ {
				if f.header[at] == name {
					known = true
					at++
					break
				}
			}
			if !known {
				return nil, errHeaderName
			}
			if json.Valid([]byte(value)) {
				obj[name] = json.RawMessage(value)
			} else {
				obj[name] = mustJSON(value)
			}
		}
	}
	return mustJSON(obj), nil
}

type textError string

func (e textError) Error() string { return string(e) }

const (
	errNoSeparator textError = "the text has no line holding only `---` between a header and the text"
	errHeaderLine  textError = "a header line is not `name: value`"
	errHeaderName  textError = "a header names a fact that is not one of the tool's, in their order"
)

// version is a shown hash as the daemon says a version: the first 12
// hexadecimal characters of the content's SHA-256. A hash the engine's own
// way ("sha256:" and 64) is cut to it.
func version(shown string) string {
	s := strings.TrimPrefix(shown, "sha256:")
	if len(s) > 12 {
		s = s[:12]
	}
	return s
}

// absent is the version of a path where nothing is.
const absent = "absent"

// unabsent is a version as the engine's facts say it: "" for nothing.
func unabsent(v string) string {
	if v == absent {
		return ""
	}
	return v
}
