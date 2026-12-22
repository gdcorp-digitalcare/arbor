package arbor

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// sdkSources is the @arbor/sdk package's TypeScript sources (sdk/src), in
// the binary: what a build resolves "@arbor/sdk" to when there is no SDK
// on disk (no --sdk, no checkout above the working directory), so a binary
// run anywhere (installed, outside a checkout) still builds its apps. Embedded from
// the repository's own sdk/src, so it is always the SDK this code was built
// with; nothing to generate.
//
//go:embed sdk/src
var sdkSources embed.FS

// EmbeddedSDK is the SDK sources in the binary, rooted at the package (its
// entry is src/index.ts).
func EmbeddedSDK() fs.FS {
	sub, err := fs.Sub(sdkSources, "sdk")
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	return sub
}

// ExtractSDK writes the embedded SDK under dir/<hash of its contents>/
// (once: an existing copy of the same contents is reused) and returns the
// path of its entry, src/index.ts. esbuild and tsc read files, so the
// builder is pointed at a copy on disk rather than at the embed.
func ExtractSDK(dir string) (string, error) {
	sdk := EmbeddedSDK()
	h := sha256.New()
	var files []string
	err := fs.WalkDir(sdk, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files = append(files, p)
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	for _, p := range files {
		raw, err := fs.ReadFile(sdk, p)
		if err != nil {
			return "", err
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write(raw)
	}
	root := filepath.Join(dir, hex.EncodeToString(h.Sum(nil))[:16])
	entry := filepath.Join(root, "src", "index.ts")
	if fileExists(filepath.Join(root, ".complete")) {
		return entry, nil
	}
	// Written beside and renamed into place, so two nodes starting at once
	// never read a half-written copy.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".sdk-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for _, p := range files {
		raw, _ := fs.ReadFile(sdk, p)
		target := filepath.Join(tmp, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(target, raw, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, ".complete"), nil, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, root); err != nil && !fileExists(filepath.Join(root, ".complete")) {
		return "", err
	}
	return entry, nil
}

// sdkCacheDir is where the embedded SDK is extracted: the user's cache
// directory (arbor/sdk), or the temp directory when there is none.
func sdkCacheDir() string {
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "arbor", "sdk")
	}
	return filepath.Join(os.TempDir(), "arbor-sdk")
}

// resolveSDK is the SDK a build imports against: the flag, else the one
// found upward from the working directory (a checkout), else the embedded
// copy extracted under cache ("" when even that fails: apps must then map
// @arbor/sdk themselves).
func resolveSDK(flag, found, cache string) string {
	if flag != "" {
		return flag
	}
	if found != "" {
		return found
	}
	if p, err := ExtractSDK(cache); err == nil {
		return p
	}
	return ""
}
