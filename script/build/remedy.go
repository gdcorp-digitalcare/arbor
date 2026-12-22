package build

import (
	"fmt"
	"strconv"
	"strings"
)

// SDKTypeScript is the TypeScript the SDK is checked against: the
// typescript dependency of sdk/package.json, which a test holds this to. A tsc of
// another major may report other type errors than the ones the SDK's own
// checks passed.
const SDKTypeScript = "7.0.2"

// Install is how the node was installed, as plain data the root reads from
// its process and hands in: the builder decides nothing about the process,
// it only words the remedy for a missing tsc to fit.
type Install string

const (
	// InstallOther is any install the others do not name; its remedy is
	// npm's.
	InstallOther Install = ""
	// InstallHomebrew is a binary run from a Homebrew Cellar.
	InstallHomebrew Install = "homebrew"
	// InstallCheckout is a node whose SDK is a source checkout's sdk/.
	InstallCheckout Install = "checkout"
)

// TSCRemedy is the command that gives a node of this install a tsc.
func (i Install) TSCRemedy() string {
	switch i {
	case InstallHomebrew:
		return "brew install typescript"
	case InstallCheckout:
		return "pnpm -C sdk install"
	}
	return "npm install -g typescript"
}

// SDKTypeScriptMismatch is the sentence that says a tsc (the version it
// printed, "Version 6.0.1" or "6.0.1") is of another major than the
// SDK's TypeScript; empty for the same major, and for a version that is not
// known or not read. It refuses nothing.
func SDKTypeScriptMismatch(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "Version ")
	major, ok := majorOf(v)
	pin, _ := majorOf(SDKTypeScript)
	if !ok || major == pin {
		return ""
	}
	return fmt.Sprintf("the tsc found is %s, and the SDK is checked against TypeScript %s: type errors may differ from what the SDK was checked against", v, SDKTypeScript)
}

// majorOf reads the leading number of a dotted version.
func majorOf(v string) (int, bool) {
	head, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(head)
	return n, err == nil
}
