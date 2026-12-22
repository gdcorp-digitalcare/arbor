package cli

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// outboundRead is GET /v1/admin/sessions/{id}/outbound's body
// (usecase.ReadOutboundResult) as the CLI prints it.
type outboundRead struct {
	Session   string `json:"session"`
	Ingresses []struct {
		Ingress     string     `json:"ingress"`
		Kind        string     `json:"kind"`
		URL         string     `json:"url"`
		Position    int64      `json:"position"`
		Delivered   int64      `json:"delivered"`
		DeadLetters int64      `json:"dead_letters"`
		Attempts    int        `json:"attempts"`
		LastError   string     `json:"last_error"`
		NextAt      *time.Time `json:"next_at"`
		Closing     bool       `json:"closing"`
		Done        bool       `json:"done"`
		Failures    []struct {
			Pos    int64     `json:"pos"`
			At     time.Time `json:"at"`
			Status int       `json:"status"`
			Error  string    `json:"error"`
			Dead   bool      `json:"dead"`
		} `json:"failures"`
	} `json:"ingresses"`
}

// newAdminSessionOutboundCmd is `arbor admin session outbound`: where a session's
// outbound targets stand (docs/2026-10-04-design-resource.md §5), an operator's read.
func newAdminSessionOutboundCmd(cfg *cliConfig) *cobra.Command {
	var session string
	var asJSON bool
	c := &cobra.Command{
		Use:   "outbound --session <id>",
		Short: "Show where a session's outbound targets stand: cursors, attempts, the last error, dead letters (an operator's read)",
		Long: `Reads GET /v1/admin/sessions/{id}/outbound: for the ingress the session
was opened through, when it pushes the stream of the root the session talks
to outside (the ingress's outbound), the position delivered
through, what was delivered and dead-lettered, the attempts on the entry
that waits, when the next goes and the last error; then the latest failed
attempts (pos, when, the receiver's status, dead or retried, why). The
--env's credentials must be an operator's (admin:read). --json prints the
route's body.

  arbor admin session outbound --session s-1
  arbor admin session outbound --session s-1 --json | jq '.ingresses[] | {ingress, position, dead_letters, last_error}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, _, err := cfg.sessionClient(cmd, cfg.Env)
			if err != nil {
				return err
			}
			var read outboundRead
			if err := cl.do(cmd.Context(), "GET", "/v1/admin/sessions/"+url.PathEscape(session)+"/outbound", nil, &read); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(w, read)
			}
			if len(read.Ingresses) == 0 {
				fmt.Fprintln(w, "the ingress this session came through pushes nothing outside")
			}
			for _, g := range read.Ingresses {
				line := fmt.Sprintf("%s  %s %s  through %d  delivered %d  dead %d  attempts %d", g.Ingress, g.Kind, g.URL, g.Position, g.Delivered, g.DeadLetters, g.Attempts)
				if g.NextAt != nil {
					line += "  next " + g.NextAt.UTC().Format(time.RFC3339)
				}
				switch {
				case g.Done:
					line += "  done"
				case g.Closing:
					line += "  closing"
				}
				fmt.Fprintln(w, line)
				if g.LastError != "" {
					fmt.Fprintln(w, "  last error: "+g.LastError)
				}
				for _, f := range g.Failures {
					how := "retried"
					if f.Dead {
						how = "dead"
					}
					status := "-"
					if f.Status != 0 {
						status = fmt.Sprint(f.Status)
					}
					fmt.Fprintln(w, strings.Join([]string{"  " + fmt.Sprint(f.Pos), f.At.UTC().Format(time.RFC3339), status, how, f.Error}, "  "))
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&session, "session", "", "the session's id (required)")
	c.Flags().BoolVar(&asJSON, "json", false, "print the read as JSON")
	_ = c.MarkFlagRequired("session")
	return c
}
