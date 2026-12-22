package arbor

import (
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

// The configuration's walk (docs/configuration-model.md §6): a node composes
// the kernel's sections with its modules' (module.Module.Settings) when it is
// built (App.Settings). A reader with no node (arbor pull, which keeps the
// environment's keys out of arbor.yaml) takes the walk of the modules Arbor
// ships, which every node registers unless a composer replaces one.

// standardSections is the sections of the modules Arbor ships: the coding
// module's (coding.*).
func standardSections() []catalog.Section {
	return []catalog.Section{*codingmod.SettingsFace()}
}

// ShippedSettings is the configuration's walk of a node built with the
// modules Arbor ships.
func ShippedSettings() *domain.SettingsWalk {
	w, err := catalog.ComposeSettings(standardSections()...)
	if err != nil {
		// a shipped module's section that does not compose fails its own
		// tests first; failing here is a bug
		panic(err)
	}
	return w
}
