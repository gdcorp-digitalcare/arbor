package buildtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaapp/arbor/tooltest"
)

// fakeCheckout is a checkout whose sdk/ was installed the way CI installs
// it (pnpm 10, `pnpm install` inside sdk/): sdk/node_modules/typescript a
// link into the store under node_modules/.pnpm, and sdk/node_modules/.bin/tsc
// a shell shim that finds its target beside the directory it was invoked
// from, not beside its own real location. Its tsc prints what it was
// asked. With shim false, sdk/ has no node_modules at all.
func fakeCheckout(t *testing.T, shim bool) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, text string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("sdk/package.json", `{"name": "@arbor/sdk", "type": "module"}`, 0o644)
	write("sdk/tsconfig.json", `{}`, 0o644)
	write("sdk/src/index.ts", "export const x = 1;\n", 0o644)
	if !shim {
		return root
	}
	write("node_modules/.pnpm/typescript@7.0.2/node_modules/typescript/bin/tsc",
		"#!/usr/bin/env node\nprocess.stdout.write('fake tsc ' + process.argv.slice(2).join(' '));\n", 0o755)
	if err := os.MkdirAll(filepath.Join(root, "sdk", "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "node_modules", ".pnpm", "typescript@7.0.2", "node_modules", "typescript"),
		filepath.Join(root, "sdk", "node_modules", "typescript")); err != nil {
		t.Fatal(err)
	}
	// the shim pnpm 10 writes, reduced to what locates the target
	write("sdk/node_modules/.bin/tsc", "#!/bin/sh\nbasedir=$(dirname \"$(echo \"$0\" | sed -e 's,\\\\,/,g')\")\nexec node \"$basedir/../typescript/bin/tsc\" \"$@\"\n", 0o755)
	return root
}

// The copy's tsc runs the checkout's typescript whatever form the
// checkout's .bin shim has: here the pnpm 10 shim CI's install writes,
// which resolves ../typescript beside the directory it was invoked from.
func TestTheCopysTscRunsTheCheckoutsTypescriptUnderAPnpm10Shim(t *testing.T) {
	tooltest.Path(t, tooltest.Node) // the shim runs node from the PATH
	dst, err := copySDK(fakeCheckout(t, true), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tsc := filepath.Join(dst, "node_modules", ".bin", "tsc")
	out, err := exec.Command(tsc, "--noEmit", "-p", "x").CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", tsc, err, out)
	}
	if got := string(out); got != "fake tsc --noEmit -p x" {
		t.Fatalf("the copy's tsc printed %q", got)
	}
	if st, err := os.Lstat(filepath.Join(dst, "node_modules")); err != nil || !st.IsDir() {
		t.Fatalf("the copy's node_modules is a directory, never a link: %v %v", st, err)
	}
}

// A checkout with no node_modules gives a copy with no tsc: the typecheck
// says tsc was not found, as it does against the checkout itself.
func TestACheckoutWithoutNodeModulesGivesNoTsc(t *testing.T) {
	dst, err := copySDK(fakeCheckout(t, false), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "node_modules", ".bin", "tsc")); err == nil {
		t.Fatal("a tsc in the copy of a checkout that has none")
	}
	raw, err := os.ReadFile(filepath.Join(dst, "src", "index.ts"))
	if err != nil || !strings.Contains(string(raw), "export const x") {
		t.Fatalf("the sources copied: %q %v", raw, err)
	}
}
