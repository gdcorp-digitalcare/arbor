package arbor

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/loaapp/arbor/script/build"
)

// processInstall is how this process was installed, read from where its
// executable resolves to (symlinks followed: Homebrew's bin/arbor links into
// its Cellar) and from the SDK the node builds against.
func processInstall(sdk string) build.Install {
	exe, err := os.Executable()
	if err != nil {
		return installOf("", sdk)
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return installOf(exe, sdk)
}

// installOf tells the install from the resolved executable and the SDK
// path: a binary inside a Homebrew Cellar is Homebrew's; an SDK that is a
// checkout's sdk/ (the directory, or its src/index.ts, beside a
// package.json) is a checkout's; anything else, which includes the SDK
// embedded in the binary and extracted to the cache, is neither.
func installOf(exe, sdk string) build.Install {
	if strings.Contains(filepath.ToSlash(exe), "/Cellar/") {
		return build.InstallHomebrew
	}
	dir := sdk
	if filepath.Base(dir) == "index.ts" {
		dir = filepath.Dir(filepath.Dir(dir))
	}
	if sdk != "" && filepath.Base(dir) == "sdk" && fileExists(filepath.Join(dir, "package.json")) {
		return build.InstallCheckout
	}
	return build.InstallOther
}
