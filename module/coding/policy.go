package coding

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/loaapp/arbor/module"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
)

// What the node hands the workspace module's git (gitws.Options) so a
// workspace's history reads as Arbor's: the engine names no embedder.
const (
	// CheckpointPrefix starts a checkpoint commit's message, followed by
	// the reason in parentheses.
	CheckpointPrefix = "arbor: checkpoint"
	// SavedRefs is where a checkout saves the head it left when the ref it
	// moves to does not hold it.
	SavedRefs = "refs/arbor/saved/"
)

// Policy is what a workspace keeps of the environment's settings at its
// open (Workspace.Policy): its repository's rules (never the credential's
// value, only its reference), what the module decides by (the checkpoint,
// the keep, the browser) and what the engine runs under (Engine).
type Policy struct {
	Repo       Repo              `json:"repo"`
	DenyRead   []string          `json:"deny_read,omitempty"`
	Check      map[string]string `json:"check,omitempty"`
	Checkpoint string            `json:"checkpoint,omitempty"`
	Keep       engine.Duration   `json:"keep,omitempty"`
	// Sandbox is coding.sandbox as the environment wrote it ("": auto).
	Sandbox string `json:"sandbox,omitempty"`
	// Env is coding.env as written: literals, and references (never their
	// values, resolved at each command). Allow is coding.network.allow.
	Env   map[string]string `json:"env,omitempty"`
	Allow []string          `json:"allow,omitempty"`
	// Shell is coding.shell.*: the commands' limits. Approve is
	// coding.approve: the patterns that hold a command for a person.
	Shell   *engine.Shell `json:"shell,omitempty"`
	Approve []string      `json:"approve,omitempty"`
	// Browser is coding.browser: on lets the workspace run its browser.
	Browser string `json:"browser,omitempty"`
	// Host is coding.workspace.host as the environment wrote it, of a
	// workspace on a host (nil: the backend's default size); the host is made
	// with it at every generation.
	Host *HostSize `json:"host,omitempty"`
}

// PolicyOf is the policy w opened under.
func PolicyOf(w Workspace) Policy {
	var p Policy
	_ = json.Unmarshal(w.Policy, &p)
	return p
}

// Engine is the part of p the engine runs under: the push rule and its
// credential, the paths, the checks, the sandbox, the environment, the
// network, the shell's limits and the approval rules.
func (p Policy) Engine() engine.Policy {
	return engine.Policy{Push: p.Repo.Push, Auth: p.Repo.Auth, DenyRead: p.DenyRead, Check: p.Check, Sandbox: p.Sandbox, Env: p.Env,
		Allow: p.Allow, Shell: p.Shell, Approve: p.Approve}
}

// DefaultKeep is how long a closed workspace's tree is kept when coding.keep
// is unset: 7 days.
func DefaultKeep() time.Duration { return 7 * 24 * time.Hour }

// keepFor is how long a closed workspace's tree is kept under p.
func (p Policy) keepFor() time.Duration {
	if p.Keep > 0 {
		return time.Duration(p.Keep)
	}
	return DefaultKeep()
}

// ---- the node's naming ------------------------------------------------------------------

var (
	unsafeSeg   = regexp.MustCompile(`[^a-z0-9-]+`)
	unsafeAlnum = regexp.MustCompile(`[^a-z0-9]+`)
)

// ShortID is a session's short id in branch names: the last eight
// characters of its id after its placement (a UUID's random tail, whatever
// its version), lower-case letters and digits.
func ShortID(session string) string {
	raw := session
	if i := strings.LastIndex(raw, "."); i >= 0 {
		raw = raw[i+1:]
	}
	raw = unsafeAlnum.ReplaceAllString(strings.ToLower(raw), "")
	if len(raw) > 8 {
		raw = raw[len(raw)-8:]
	}
	if raw == "" {
		raw = "session"
	}
	return raw
}

func segment(name string) string {
	s := strings.Trim(unsafeSeg.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if s == "" {
		return "workspace"
	}
	return s
}

// BranchOf is the session's branch for a workspace named name.
func BranchOf(session, name string) string { return "arbor/" + ShortID(session) + "/" + segment(name) }

// IdentityOf is who the module's commits are by: the session.
func IdentityOf(s module.SessionRef) gitws.Identity {
	return gitws.Identity{Name: "Arbor session " + ShortID(s.ID) + " (" + s.App + ")", Email: ShortID(s.ID) + "@sessions.arbor.invalid"}
}

// placeOf is the actor's place under a tree of the coding home:
// <app>/<short session>-<name>-<a digest of the actor>.
func placeOf(w Workspace) string {
	sum := sha256.Sum256([]byte(w.Actor))
	return filepath.Join(segment(w.App), ShortID(w.Session)+"-"+segment(w.Name)+"-"+hex.EncodeToString(sum[:4]))
}

// treePath is where an actor's work tree lives under the coding home.
func treePath(home string, w Workspace) string { return filepath.Join(home, "clones", placeOf(w)) }

// statePath is where an actor's engine keeps its state under the coding
// home, beside the trees and never inside one.
func statePath(home string, w Workspace) string { return filepath.Join(home, "state", placeOf(w)) }

// runtimeKey is a short stable name of an actor's workspace on this node,
// for its short directory (a socket's path is at most 104 bytes).
func runtimeKey(actor string) string {
	sum := sha256.Sum256([]byte(actor))
	return hex.EncodeToString(sum[:6])
}

// SaveBranchOf is the ref a save of the workspace named name goes to, on a backend that keeps no host's disk: a ref of its
// own beside the session's branch (BranchOf), so that a save, which nobody reviewed, never writes a branch someone consumes.
// One rule for the setup the node sends and for what the notice says.
func SaveBranchOf(session, name string) string {
	return "arbor/save/" + ShortID(session) + "/" + segment(name)
}

// saveRefOf is the ref w's saves go to, "" where the workspace's host keeps its disk (a save is then the branch's, as it
// always was). It never equals the workspace's branch, whatever branch a caller chose at the open.
func (m *Module) saveRefOf(w Workspace) string {
	if m.capsOf(w.Host.Backend).KeepsDisk {
		return ""
	}
	ref := SaveBranchOf(w.Session, w.Name)
	if ref == w.Branch {
		ref += "-save"
	}
	return ref
}
