package build

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/outbound"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/schedules"
)

// The build names the operator's modules without a node to ask
// (operatorModule); this holds that name to the modules Arbor compiles in: a
// module is the operator's exactly when every route it serves needs the
// operator (domain.ModuleNeedsOperator) and it refuses a declaration.
func TestOperatorModuleIsTheModulesWhoseRoutesAreTheOperators(t *testing.T) {
	type mod interface {
		Name() string
		Routes() []module.Route
		Declare(json.RawMessage) (module.Declared, error)
	}
	for _, m := range []mod{&artifacts.Module{}, &console.Module{}, &quality.Module{}, &memory.Module{}, &outbound.Module{}, &schedules.Module{}} {
		routes := m.Routes()
		operator := len(routes) > 0
		for _, r := range routes {
			operator = operator && r.Needs == domain.ModuleNeedsOperator
		}
		assert.Equal(t, operator, operatorModule(m.Name()), "%s", m.Name())
		if operator {
			_, err := m.Declare(json.RawMessage(`{}`))
			assert.Error(t, err, "%s: the operator's module takes no declaration", m.Name())
		}
	}
}
