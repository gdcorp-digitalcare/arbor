// Package buildtest is the SDK a test's build imports against: the
// checkout's sdk/ copied outside the module, so that a test's build reads
// nothing of the repository but the SDK's own files.
//
// esbuild's resolver lists every ancestor directory of every file it reads
// (for package.json, tsconfig.json and node_modules), and Go's test cache
// records each directory a test opened, by its entries' names, sizes and
// modification times, as an input of the package's cached result. A build
// against the checkout's sdk/src/index.ts so opened sdk/ and the
// repository root: any top-level change (docs/, web/, a pnpm install, a
// git checkout that touched any top-level entry) re-ran every package that
// builds an app. Against the copy, the ancestors listed are the temporary
// directory's, which Go does not track; what is read from the checkout is
// sdk/package.json, sdk/tsconfig.json and the files under sdk/src, whose
// change should re-run the tests (CLAUDE.md "Test inputs").
package buildtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Checkout is the repository root this package was compiled from (its own
// source file's directory, three levels up); "" when the compiler recorded
// no absolute path (-trimpath).
func Checkout() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(file) {
		return ""
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// SDK copies the checkout's SDK (sdk/package.json, sdk/tsconfig.json and
// sdk/src) under a directory of t's, writes node_modules/.bin/tsc beside
// it when the checkout has typescript (a script that runs the checkout's,
// so a typecheck finds tsc through the copy as it found it through the
// checkout: build.FindTSC walks up from the SDK's path), and returns the copy's
// directory: what build.Options.SDK and arbor.Config.SDK take. Nothing of
// the checkout is opened but those files and sdk/src's directories, and
// one stat of sdk/node_modules/typescript/bin/tsc: never a listing of sdk/
// or of the repository root.
func SDK(t testing.TB) string {
	t.Helper()
	dir, err := CopySDK(t.TempDir())
	if err != nil {
		t.Fatalf("buildtest: copy the SDK: %v", err)
	}
	return dir
}

// App copies the checkout's app directory rel (slash-separated from the
// repository root: "examples/care-ts") under a directory of t's that also
// holds the SDK's copy at the same place relative to it as in the checkout
// (<copy>/sdk beside <copy>/examples), so an app that maps @arbor/sdk
// through its own tsconfig paths ("../../sdk/src/index.ts") builds in place
// as it does in the checkout, without the bundler listing the checkout's
// directories above it. It returns the app's copy.
func App(t testing.TB, rel string) string {
	t.Helper()
	root := Checkout()
	if root == "" {
		t.Fatalf("buildtest: no checkout recorded (-trimpath)")
	}
	parent := t.TempDir()
	if _, err := CopySDK(parent); err != nil {
		t.Fatalf("buildtest: copy the SDK: %v", err)
	}
	src := filepath.Join(root, filepath.FromSlash(rel))
	dst := filepath.Join(parent, filepath.FromSlash(rel))
	if err := copyTree(src, dst); err != nil {
		t.Fatalf("buildtest: copy %s: %v", rel, err)
	}
	return dst
}

// copyTree copies the files under src to dst, skipping node_modules.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}

// CopySDK is SDK's copy into parent (for a TestMain, which has no t): the
// copy's directory, parent/sdk.
func CopySDK(parent string) (string, error) {
	root := Checkout()
	if root == "" {
		return "", fs.ErrNotExist
	}
	return copySDK(root, parent)
}

// copySDK copies the SDK of the checkout at root into parent/sdk.
func copySDK(root, parent string) (string, error) {
	src := filepath.Join(root, "sdk")
	dst := filepath.Join(parent, "sdk")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return "", err
	}
	for _, name := range []string{"package.json", "tsconfig.json"} {
		raw, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dst, name), raw, 0o644); err != nil {
			return "", err
		}
	}
	if err := copyTree(filepath.Join(src, "src"), filepath.Join(dst, "src")); err != nil {
		return "", err
	}
	// node_modules/.bin/tsc, a script of ours that runs the checkout's
	// typescript by its path: build.FindTSC finds tsc through the copy's path
	// (walking up from the SDK option, the one seam the build has for
	// locating tsc) as it found it through the checkout's. Never the
	// checkout's .bin shim, whose form is the installer's: pnpm 10's (CI's,
	// an install inside sdk/) finds ../typescript beside the directory it
	// was invoked from, which in the copy holds no typescript. node resolves
	// the script's target through its links itself, in its own process.
	// node_modules is a directory, never a link: the bundler lists the
	// copy's directory and resolves the links among its entries, and
	// following one into the checkout would record sdk/ and the repository
	// root again. One stat of the checkout (the typescript entry, a file,
	// not a listing) says whether there is a tsc at all: a checkout without
	// node_modules gives a copy without one, and the typecheck warns as it
	// does against the checkout.
	tsc := filepath.Join(src, "node_modules", "typescript", "bin", "tsc")
	if st, err := os.Stat(tsc); err == nil && !st.IsDir() {
		bin := filepath.Join(dst, "node_modules", ".bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			return "", err
		}
		script := "#!/bin/sh\nexec node " + shellQuote(tsc) + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "tsc"), []byte(script), 0o755); err != nil {
			return "", err
		}
	}
	return dst, nil
}

// shellQuote is s as one sh word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
