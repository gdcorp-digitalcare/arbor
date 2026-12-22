package a2a

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The JSON-RPC 2.0 binding (A2A 1.0 §9): one POST per call, the method a
// name of the specification's operations, the result the operation's
// response object or an error with the codes below.

// The methods the binding names.
const (
	MethodSendMessage                      = "SendMessage"
	MethodSendStreamingMessage             = "SendStreamingMessage"
	MethodGetTask                          = "GetTask"
	MethodListTasks                        = "ListTasks"
	MethodCancelTask                       = "CancelTask"
	MethodSubscribeToTask                  = "SubscribeToTask"
	MethodCreateTaskPushNotificationConfig = "CreateTaskPushNotificationConfig"
	MethodGetTaskPushNotificationConfig    = "GetTaskPushNotificationConfig"
	MethodListTaskPushNotificationConfigs  = "ListTaskPushNotificationConfigs"
	MethodDeleteTaskPushNotificationConfig = "DeleteTaskPushNotificationConfig"
	MethodGetExtendedAgentCard             = "GetExtendedAgentCard"
)

// Streaming says the method answers over SSE.
func Streaming(method string) bool {
	return method == MethodSendStreamingMessage || method == MethodSubscribeToTask
}

// The error codes: JSON-RPC's own, then the specification's (§5.4).
const (
	CodeParseError                     = -32700
	CodeInvalidRequest                 = -32600
	CodeMethodNotFound                 = -32601
	CodeInvalidParams                  = -32602
	CodeInternalError                  = -32603
	CodeTaskNotFound                   = -32001
	CodeTaskNotCancelable              = -32002
	CodePushNotificationNotSupported   = -32003
	CodeUnsupportedOperation           = -32004
	CodeContentTypeNotSupported        = -32005
	CodeInvalidAgentResponse           = -32006
	CodeExtendedAgentCardNotConfigured = -32007
	CodeExtensionSupportRequired       = -32008
	CodeVersionNotSupported            = -32009
)

// Request is one JSON-RPC call. ID is any JSON value (a string, a number,
// null); absent makes it a notification, which the binding does not use.
type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// Response is one JSON-RPC answer: a result or an error, never both.
type Response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// Error is a JSON-RPC error; Data carries the API's envelope (code,
// reason, details) so a client keeps Arbor's words.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Errorf is an error of code with message.
func Errorf(code int, message string) *Error { return &Error{Code: code, Message: message} }

// Result is the answer to id carrying result.
func Result(id json.RawMessage, result any) Response {
	return Response{JSONRPC: "2.0", ID: idOrNull(id), Result: result}
}

// Failure is the answer to id carrying err.
func Failure(id json.RawMessage, err *Error) Response {
	return Response{JSONRPC: "2.0", ID: idOrNull(id), Error: err}
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(id)) == 0 {
		return json.RawMessage("null")
	}
	return id
}

// ParseRequest reads one call: a parse error for a body that is not JSON,
// an invalid request for one that is not a JSON-RPC 2.0 call (a batch
// among them: the binding takes one call per request).
func ParseRequest(body []byte) (Request, *Error) {
	trimmed := bytes.TrimSpace(body)
	if !json.Valid(trimmed) {
		return Request{}, Errorf(CodeParseError, "the body is not JSON")
	}
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return Request{}, Errorf(CodeInvalidRequest, "one call per request: batches are not served")
	}
	var req Request
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return Request{}, Errorf(CodeInvalidRequest, "the body is not a JSON-RPC request: "+err.Error())
	}
	if req.JSONRPC != "2.0" {
		return req, Errorf(CodeInvalidRequest, `jsonrpc must be "2.0"`)
	}
	if req.Method == "" {
		return req, Errorf(CodeInvalidRequest, "method is required")
	}
	if id := bytes.TrimSpace(req.ID); len(id) > 0 && id[0] != '"' && id[0] != 'n' && (id[0] < '0' || id[0] > '9') && id[0] != '-' {
		return req, Errorf(CodeInvalidRequest, "id is a string, a number or null")
	}
	return req, nil
}

// CheckVersion is the A2A-Version rule (§3.6): the header's value, else
// the query parameter's, must be the version the node serves; absent or
// empty means 0.3 to the protocol, which the node does not serve. A patch
// number is ignored (1.0.2 is 1.0).
func CheckVersion(header, query string) *Error {
	v := strings.TrimSpace(header)
	if v == "" {
		v = strings.TrimSpace(query)
	}
	if v == "" {
		return Errorf(CodeVersionNotSupported, "A2A-Version is required: this agent speaks 1.0 (an absent version means 0.3, which it does not)")
	}
	if parts := strings.Split(v, "."); len(parts) >= 2 && parts[0]+"."+parts[1] == ProtocolVersion {
		return nil
	}
	return Errorf(CodeVersionNotSupported, "A2A-Version "+v+" is not supported: this agent speaks 1.0")
}

// FromDomain maps a domain error to the binding's (docs/2026-11-07-design-a2a.md §5):
// a session that is not there is TaskNotFoundError; a closing, closed or
// archived one UnsupportedOperationError (a terminal task); a request the
// node refuses as invalid InvalidParamsError; anything else InternalError,
// the reason carried and the envelope as data. auth.* never reaches here:
// authentication answers with the HTTP status and the API's envelope.
func FromDomain(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := err.(*Error); ok {
		return e
	}
	de := domain.As(err)
	data := map[string]any{"code": de.Code, "reason": de.Reason, "retryable": de.Retryable}
	if len(de.Details) > 0 {
		data["details"] = de.Details
	}
	code := CodeInternalError
	switch {
	case domain.HasCode(err, "not_found.session"), domain.HasCode(err, "not_found.task"):
		code = CodeTaskNotFound
	case domain.HasCode(err, domain.CodeSessionClosing), domain.HasCode(err, domain.CodeSessionArchived), domain.HasCode(err, domain.CodeAgentClosed):
		code = CodeUnsupportedOperation
	case domain.HasCode(err, "req"), domain.HasCode(err, "not_found"), domain.HasCode(err, "conflict"), domain.HasCode(err, "auth"):
		code = CodeInvalidParams
	}
	return &Error{Code: code, Message: de.Reason, Data: data}
}
