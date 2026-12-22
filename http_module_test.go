package arbor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
)

// The node's host modules and the typings the editor and the build's tsc
// read name the same modules: one added to one without the other is a
// build that typechecks and fails at load, or the reverse. The build's
// loaders get the node's set (arbor.BuildHostModules), so its lint knows
// arbor:http.
func TestHostModulesMatchTheTypings(t *testing.T) {
	mods := arbor.BuildHostModules()
	assert.ElementsMatch(t, tsgen.HostModuleNames(), mods.Names())
	assert.Contains(t, mods.Names(), domain.HTTPModule)
	assert.Contains(t, mods.Names(), domain.NodeModule)
}
