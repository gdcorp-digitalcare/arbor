package coding

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
)

// localPlace is this node's own engines: each method is a function of
// live.go, which holds the engines and is, with place_local.go and the
// browser (the one operation the engine is given to run), the only code that
// touches one.
type localPlace struct{ m *Module }

// Admit refuses a node with no git and a node that shares its fleet, in that
// order: a workspace is bound to the node its tree is on.
func (p localPlace) Admit(ctx context.Context) error {
	if p.m.d.Git == nil {
		return gitMissing(p.m.d.GitMissing)
	}
	if p.m.d.Fleet != nil {
		others, err := p.m.d.Fleet(ctx)
		if err != nil {
			return err
		}
		if others > 0 {
			return domain.Conflict(CodeFleet, fmt.Sprintf(
				"a workspace is bound to its node, and this node shares its fleet with %d other: run the coding agents on a node of its own", others)).WithRetryable(false)
		}
	}
	return nil
}

func (p localPlace) Open(ctx context.Context, o opening) (Workspace, error) {
	return p.m.localOpen(ctx, o)
}

func (p localPlace) Reach(ctx context.Context, w Workspace) error {
	_, err := p.m.engineFor(ctx, w)
	return err
}

func (p localPlace) Operate(ctx context.Context, w Workspace, call engine.Call, op string, args json.RawMessage, _ *GitCredential) (engine.Reply, error) {
	return p.m.localDo(ctx, w, call, op, args)
}

func (p localPlace) Standing(ctx context.Context, w Workspace) (engine.Standing, error) {
	return p.m.localStanding(ctx, w)
}

func (p localPlace) Events(ctx context.Context, w Workspace, from engine.Cursor, limit int) (engine.EventRead, error) {
	return p.m.localEvents(ctx, w, from, limit)
}

func (p localPlace) Checkpoint(ctx context.Context, w Workspace, reason string) (json.RawMessage, error) {
	return p.m.localCheckpoint(ctx, w, reason)
}

func (p localPlace) FinalCheckpoint(ctx context.Context, w Workspace, reason string) (*checkpointed, error) {
	return p.m.localFinalCheckpoint(ctx, w, reason)
}

func (p localPlace) ProcessTable(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.m.localProcessTable(ctx, w)
}

func (p localPlace) Processes(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.m.localListedProcesses(ctx, w)
}

func (p localPlace) Kept(ctx context.Context, w Workspace) ([]engine.ProcessView, error) {
	return p.m.localKept(ctx, w)
}

func (p localPlace) PushPlan(ctx context.Context, w Workspace) (engine.PushPlan, error) {
	return p.m.localPushPlan(ctx, w)
}

func (p localPlace) End(ctx context.Context, w Workspace, reason string) error {
	p.m.closeEngine(ctx, w.Actor, reason, true)
	return nil
}

func (p localPlace) Remove(ctx context.Context, w Workspace) error {
	return p.m.localRemoveTree(ctx, w)
}

func (p localPlace) Watch(ctx context.Context) error { return p.m.localWatch(ctx) }

func (p localPlace) Recover(ctx context.Context) { p.m.localRecover(ctx) }

func (p localPlace) Stop(ctx context.Context, reason string) { p.m.localStop(ctx, reason) }

// localRemoveTree is removeTree of a tree on this node.
func (m *Module) localRemoveTree(ctx context.Context, w Workspace) error {
	if w.LeftOut.Any() {
		msg := "coding: a workspace's tree was dropped with paths its checkpoint left out"
		if w.LeftOut.Inherited {
			msg = "coding: a workspace's tree was dropped with paths its origin's checkpoint left out"
		}
		m.d.Logger.InfoContext(ctx, msg,
			slog.String("session", w.Session), slog.String("workspace", w.Actor), slog.Any("left_out", w.LeftOut.Names), slog.Int("left_out_total", w.LeftOut.Total))
	}
	if g := m.d.Git; g != nil && w.Clone != "" && w.Mirror != "" {
		if _, err := g.Remove(ctx, w.Mirror, w.Clone); err != nil {
			return err
		}
		removeTreeActor(w.Clone)
	}
	if w.StateDir != "" {
		if err := os.RemoveAll(w.StateDir); err != nil {
			return domain.Internal("coding: remove the workspace's state", err)
		}
	}
	return nil
}

// localOpen is the local half of an open: the credential beside commands
// under no sandbox refused before it is resolved or used for the clone's
// fetch, the tree placed on this node (with the actor file beside it first,
// so a tree no row names is an orphan the sweep finds), then the row.
func (m *Module) localOpen(ctx context.Context, o opening) (Workspace, error) {
	w, p, g := o.W, o.Policy, m.d.Git
	if err := unconfined(p); err != nil {
		return Workspace{}, err
	}
	if err := nodeUnconfined(m.d.Sandbox, p); err != nil {
		return Workspace{}, err
	}
	req := gitws.PlaceRequest{Roots: m.d.Roots, Ref: o.Ref, URL: o.URL, Local: o.Local}
	if req.URL != "" {
		var err error
		if req.Cred, err = m.credential(ctx, w, p); err != nil {
			return Workspace{}, err
		}
	}
	w.Clone, w.StateDir = treePath(g.Home(), w), statePath(g.Home(), w)
	req.Tree, req.Branch = w.Clone, w.Branch
	if err := writeTreeActor(w.Clone, w.Actor); err != nil {
		return Workspace{}, err
	}
	placed, err := m.place(ctx, g, req)
	if err != nil {
		return Workspace{}, err
	}
	w.Local, w.Mirror, w.Remote, w.Base, w.Head = placed.Local, placed.Mirror, placed.Remote, placed.Base, placed.Head
	w.OpenedAt = m.d.Clock.Now()
	stored, _, err := m.d.Store.Create(ctx, w)
	return stored, err
}
