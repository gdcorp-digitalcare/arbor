// Package apps holds the apps Arbor itself ships: TypeScript bundles
// embedded in the binary and published at boot, built from their sources as
// any app is.
package apps

import (
	"embed"
	"io/fs"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/module/quality"
)

//go:embed quality/app.ts quality/prompts quality/arbor.yaml quality/README.md quality/package.json
var files embed.FS

// QualityApp is the quality app's name: the app the quality module opens a
// shipped judge's replay and a simulated user's replay in (quality.QualityApp).
const QualityApp = quality.QualityApp

// Quality is the quality app's sources (docs/2026-10-21-design-eval.md §7, §9 E6: the
// rubric and the preference judge, each a root answering through its score
// tool, and the simulated user, a root playing a person that ends through
// its done tool; entry app.ts, its prompts, README, arbor.yaml whose
// defaults travel with the build, and the package.json whose version it is
// released under) as the node builds them at boot: one arbor.AppSource. An
// operator's changes are overrides and survive a restart. Bump package.json's
// version when they change: a changed build under a released version refuses
// the boot (conflict.version_taken).
func Quality() arbor.AppSource { return source("quality", QualityApp) }

func source(dir, app string) arbor.AppSource {
	sub, err := fs.Sub(files, dir)
	if err != nil {
		panic(err) // an embedded directory always exists
	}
	return arbor.AppSource{Name: app + " (embedded)", FS: sub}
}
