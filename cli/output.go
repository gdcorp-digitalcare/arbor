package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
)

// The output contract every command keeps (docs/2026-10-25-design-agent-cli.md §6,
// cli/agent_surface_test.go): --json prints the route's body as the route
// answers it; an error under --json is the envelope as one JSON object on
// stderr; colour only on a terminal and never under NO_COLOR; no pager, and
// no prompt but a destructive command's question on a terminal without
// --yes (confirm.go).

// emit prints a command's answer: body as JSON under --json, otherwise
// human's lines (body as indented JSON when the command has no other
// form).
func emit(w io.Writer, asJSON bool, body any, human func(io.Writer) error) error {
	if asJSON || human == nil {
		return writeJSON(w, body)
	}
	return human(w)
}

// jsonAsIs is --json's usage on a command whose output already is the
// route's body as JSON.
const jsonAsIs = "print the route's body as JSON (the output is that body with or without the flag)"

// addJSONFlag registers --json with its usage.
func addJSONFlag(c *cobra.Command, v *bool, usage string) {
	c.Flags().BoolVar(v, "json", false, usage)
}

// jsonSet says whether the command ran with --json.
func jsonSet(c *cobra.Command) bool {
	if c == nil {
		return false
	}
	f := c.Flags().Lookup("json")
	return f != nil && f.Value.String() == "true"
}

// colorOn decides whether w gets colour: only a terminal, and only while
// NO_COLOR is unset (no-color.org: any value, even empty, turns it off).
// The one place the CLI decides it.
func colorOn(w io.Writer, lookupEnv func(string) (string, bool)) bool {
	if _, set := lookupEnv("NO_COLOR"); set {
		return false
	}
	return isTerminal(w)
}

// isTerminal says whether v is a terminal, not a pipe, a file, /dev/null
// or a buffer. A value that answers IsTerminal (the tests' stdin) says so
// itself; an *os.File is asked of the system.
func isTerminal(v any) bool {
	if t, ok := v.(interface{ IsTerminal() bool }); ok {
		return t.IsTerminal()
	}
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	return isatty.IsTerminal(f.Fd()) || isatty.IsCygwinTerminal(f.Fd())
}

// remoteError is an error envelope a node answered: the domain error and
// the trace it was answered under.
type remoteError struct {
	err     *domain.Error
	traceID string
}

func (e *remoteError) Error() string {
	if e.traceID == "" {
		return e.err.Error()
	}
	return e.err.Error() + " (trace " + e.traceID + ")"
}

func (e *remoteError) Unwrap() error { return e.err }

// envelopeOf is err as the wire's envelope: its code (internal for an
// error that is not a domain error), its reason (with what the command
// added around it), details, retryable, and the node's trace id when a
// node answered it.
func envelopeOf(err error) httpapi.Envelope {
	env := httpapi.Envelope{Code: domain.CodeOf(err), Reason: err.Error(), Details: []domain.Detail{}}
	var re *remoteError
	if errors.As(err, &re) {
		env.TraceID = re.traceID
	}
	if de := domain.As(err); de != nil {
		env.Retryable = de.Retryable
		if de.Details != nil {
			env.Details = de.Details
		}
		msg := err.Error()
		if env.TraceID != "" {
			msg = strings.Replace(msg, " (trace "+env.TraceID+")", "", 1)
		}
		env.Reason = strings.TrimPrefix(msg, de.Code+": ")
	}
	return env
}

// printError prints a failed command's error on w: the envelope as one
// JSON object under --json, otherwise `error: …` with the details
// indented.
func printError(w io.Writer, err error, asJSON bool) {
	if asJSON {
		raw, _ := json.Marshal(envelopeOf(err))
		fmt.Fprintln(w, string(raw))
		return
	}
	fmt.Fprintln(w, "error:", err)
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			if d.Field != "" {
				fmt.Fprintf(w, "  %s: %s (%s)\n", d.Field, d.Message, d.Code)
			} else {
				fmt.Fprintf(w, "  %s\n", d.Message)
			}
		}
	}
}
