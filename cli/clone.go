package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// newAdminCloneCmd is `arbor admin clone`: a single node's data directory
// copied offline into another (arbor.CloneDataDir).
func newAdminCloneCmd(cfg *cliConfig) *cobra.Command {
	var to string
	var force, asJSON bool
	c := &cobra.Command{
		Use:   "clone --data-dir <source> --to <target> [--force]",
		Short: "Copy a single node's database and blobs (its data directory) into another directory, offline",
		Long: `Copies a single node's data directory (--store sqlite): arbor.db with
SQLite's backup (VACUUM INTO, a consistent read, never a file copy under a
live WAL) and artifacts/, into --to, then prints what it copied with sizes.
A node running on the source (its lock beside arbor.db) is refused
(conflict.node_running) unless --force; a target that already holds a
database is refused (conflict.clone_target). The node's token key and TLS
files are not copied. A clone across nodes over the API is not built.
--json prints what it copied as one object.

  arbor admin clone --data-dir ~/.arbor --to /tmp/arbor-copy
  arbor admin clone --data-dir ~/.arbor --to /tmp/arbor-copy --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cfg.DataDir == "" {
				return domain.Invalid("name the source", domain.FieldDetail("data_dir", "required", "--data-dir <the node's data directory>"))
			}
			res, err := arbor.CloneDataDir(cmd.Context(), arbor.CloneCmd{From: cfg.DataDir, To: to, Force: force})
			if err != nil {
				return err
			}
			return printClone(cmd, res, asJSON)
		},
	}
	c.Flags().StringVar(&to, "to", "", "the target directory (empty or new)")
	c.Flags().BoolVar(&force, "force", false, "copy although a node runs on the source")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return c
}

// newDevCloneCmd is `arbor dev clone --from <env>`: an environment's data
// directory on this machine copied into the project's local node.
func newDevCloneCmd() *cobra.Command {
	var from string
	var force, asJSON bool
	c := &cobra.Command{
		Use:   "clone --from <env> --yes [--force]",
		Short: "Replace the local node's data with a copy of an environment's data directory on this machine",
		Long: `Copies an environment's single-node data directory into the project's
local node (~/.arbor/projects/<name>/), replacing what the local node had,
as arbor admin clone does. The environment names its directory in
arbor.yaml (data-dir: <path> on its entry); one that names none is a node
elsewhere, and a clone across nodes over the API is not built. The local
node running is refused (conflict.node_running): stop arbor dev watch first.
--force copies although a node runs on the source. --json prints what it
copied as one object.

  arbor dev clone --from play --yes
  arbor dev clone --from play --yes --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := findProject()
			if err != nil {
				return err
			}
			src, err := p.envDataDir(from)
			if err != nil {
				return err
			}
			local, err := localDataDir(p.Name)
			if err != nil {
				return err
			}
			if host := localHost(p.localPort()); healthy(cmd.Context(), host) {
				return domain.Conflict("conflict.node_running", "the local node answers on "+host+": stop arbor dev watch first").WithRetryable(false)
			}
			res, err := arbor.CloneDataDir(cmd.Context(), arbor.CloneCmd{From: src, To: local, Force: force, Replace: true})
			if err != nil {
				return err
			}
			return printClone(cmd, res, asJSON)
		},
	}
	c.Flags().StringVar(&from, "from", "", "the environment to copy (one arbor.yaml names a data-dir for)")
	c.Flags().BoolVar(&force, "force", false, "copy although a node runs on the source")
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	_ = c.MarkFlagRequired("from")
	return destructive(c, func(*cobra.Command, []string) string {
		return "replace this project's local node data with a copy of " + from + "'s"
	})
}

// envDataDir is the data directory of environment name on this machine:
// local's is the project's local node directory; another's is the
// data-dir its arbor.yaml entry names.
func (p *project) envDataDir(name string) (string, error) {
	if name == localEnv {
		return localDataDir(p.Name)
	}
	for _, e := range p.Environments {
		if e.Name != name {
			continue
		}
		if e.DataDir == "" {
			return "", domain.Invalid("environment "+name+" names no data directory on this machine",
				domain.FieldDetail("from", "data_dir", "add data-dir: <path> to its entry in "+usecase.ProjectFile+"; a clone across nodes over the API is not built"))
		}
		return e.DataDir, nil
	}
	err := domain.NotFound("environment", name)
	err.Reason = fmt.Sprintf("environment %q is not in %s", name, usecase.ProjectFile)
	return "", err
}

func printClone(cmd *cobra.Command, res arbor.CloneResult, asJSON bool) error {
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), res)
	}
	out := cmd.OutOrStdout()
	if res.Forced {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: a node runs on %s; copied under it\n", res.From)
	}
	fmt.Fprintf(out, "Cloned %s -> %s\n", res.From, res.To)
	fmt.Fprintf(out, "- database: %s (%s)\n", res.Database.Path, humanBytes(res.Database.Bytes))
	fmt.Fprintf(out, "- blobs: %s (%d files, %s)\n", res.Blobs.Path, res.Blobs.Files, humanBytes(res.Blobs.Bytes))
	return nil
}

// humanBytes is a size as a reader wants it: 812 B, 3.4 KB, 1.2 MB, 2.0 GB.
func humanBytes(n int64) string {
	const k = 1024
	switch {
	case n < k:
		return fmt.Sprintf("%d B", n)
	case n < k*k:
		return fmt.Sprintf("%.1f KB", float64(n)/k)
	case n < k*k*k:
		return fmt.Sprintf("%.1f MB", float64(n)/(k*k))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(k*k*k))
	}
}
