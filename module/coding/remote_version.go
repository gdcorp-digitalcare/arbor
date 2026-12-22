package coding

import (
	"strings"

	"github.com/loaapp/arbor/module/coding/remote"
)

// The node judges, translates and words a workspace against one version of
// the Workspace module: the one it links. A host's daemon of another version
// may answer in shapes this translation was not written against, hold
// commands the node judged otherwise, or leave out what a save names, so a
// host that reports any other is not opened (docs/2026-12-15-design-remote-workspaces.md
// §8): it is lost, with the two versions named, and the operator builds the
// image from the version the node links (scripts/workspace-image.sh).
//
// Relation to the reading of a save's left-out paths (leftOutOfSave,
// namesLeftOut): that reading is gated on the daemon being a release at or
// above v0.13.0, so a daemon older than that names nothing. With this check
// every host that is opened runs the very version the node links (v0.13.0 or
// later by go.mod), so the gate is always met by a host that was accepted;
// it stays as the rule for the one host this check lets through that is no
// release, a dev or dryrun build under --coding-host-allow-dev-build, whose
// save counts its left-out paths and names none.

// devBuild says a daemon's reported version is that of a build with no
// release: no stamped version ("dev"), or a pre-release of the release
// workflow (dryrun-<commit>).
func devBuild(v string) bool {
	return v == "dev" || strings.HasPrefix(v, "dryrun-")
}

// versionUnfit is why a host whose daemon reports got as its build is not
// opened, "" when it is. It is the reason the host is lost with.
func (m *Module) versionUnfit(got string) string {
	want := strings.TrimSpace(m.d.EngineVersion)
	if want == "" {
		return ""
	}
	got = strings.TrimSpace(got)
	fix := " Build the host image from the Workspace version this node links (scripts/workspace-image.sh) and name it with --coding-docker-image."
	switch {
	case got == "":
		return remote.CodeHostFault + ": the workspace host's daemon does not say which Workspace version it is (an older daemon than v0.13.0 has no engine_version), and this node links " + want + "." + fix
	case devBuild(got):
		if m.d.AllowDevBuild {
			return ""
		}
		return remote.CodeHostFault + ": the workspace host's daemon is a build with no release version (" + got + "), and this node links " + want +
			"; a development node accepts such a build with --coding-host-allow-dev-build." + fix
	case got == want:
		return ""
	}
	return remote.CodeHostFault + ": the workspace host's daemon is Workspace " + got + " and this node links " + want + ", so what the node judged and translated may not be what the host does." + fix
}
