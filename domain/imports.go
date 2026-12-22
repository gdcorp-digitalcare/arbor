package domain

import (
	"fmt"
	"strings"
)

// Host modules (docs/model.md §5.3). A bundle reaches node capabilities
// only through the `arbor:*` host modules it imports; the build records them
// as Manifest.Imports. The import is the grant: a session pins every module
// its bundle imports (SessionParams.Imports), and an environment that
// refuses one (AppSettings.Capabilities) refuses the session instead
// (capabilities.go).

// HostModulePrefix is the specifier prefix of every host module.
const HostModulePrefix = "arbor:"

// CapabilityName is how a module is named as a capability (the
// capabilities setting, the requirements check, the node's list): its
// import specifier, "arbor:<name>", for a host module and a resource module
// alike, so a module declared through uses and one imported are named the
// same way, one to one with what actor code imports.
func CapabilityName(module string) string {
	if strings.HasPrefix(module, HostModulePrefix) {
		return module
	}
	return HostModulePrefix + module
}

// validHostModuleName reports whether name is "arbor:<name>".
func validHostModuleName(name string) bool {
	rest, ok := strings.CutPrefix(name, HostModulePrefix)
	return ok && rest != "" && !strings.ContainsAny(rest, " \t\r\n")
}

// importNameDetails checks the manifest's list of module names.
func importNameDetails(names []string) []Detail {
	var details []Detail
	for i, n := range names {
		if !validHostModuleName(n) {
			details = append(details, FieldDetail(fmt.Sprintf("imports[%d]", i), "format.module", fmt.Sprintf("%q is not a host module; want arbor:<name>", n)))
		}
	}
	return details
}
