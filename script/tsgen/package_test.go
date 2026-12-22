package tsgen_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script/tsgen"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

// packageManifest declares something of every part of the contract the
// generated package types: two roles, two roots, inputs of each type, a
// kind with a schema and one without, client tools on two definitions,
// client events.
func packageManifest(t *testing.T) domain.Manifest {
	t.Helper()
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "rpg-game", "session": {"roles": {"dm": {"max": 1, "principal": true}, "player": {"max": 4}}, "partition": {"by": "campaign", "mode": "one"}, "exposed": ["table"]}, "roots": ["table", "dice"],
	  "agents": {
	    "table": {"instructions": "You run the table.", "modules": {"clientEvents": {"subtypes": ["check_out", "participant_joined"]}},
	      "participants": ["dm", "player"],
	      "describe": {"summary": "The game table", "description": "Runs a session of the game for a dm and players.", "tags": ["rpg"], "examples": ["I open the door"]},
	      "client_tools": [{"name": "pick_seat", "description": "Pick a seat", "params": {"type": "object", "properties": {"seat": {"type": "integer"}}, "required": ["seat"]}}]},
	    "dice": {"instructions": "You roll.", "modules": {}, "participants": ["player"],
	      "client_tools": [{"name": "roll", "description": "Roll a die", "params": {"type": "object", "properties": {"sides": {"type": "number"}, "label": {"type": "string"}}, "required": ["sides"]}},
	                       {"name": "shrug"}]}
	  },
	  "inputs": {"campaign": {"type": "string", "required": true}, "mode": {"type": "string", "enum": ["solo", "party"]},
	             "level": {"type": "integer"}, "hardcore": {"type": "boolean"}},
	  "uses": {"artifacts": {"kinds": {
	    "sheet": {"schema": {"type": "object", "properties": {"name": {"type": "string"}, "harm": {"type": "integer"}}, "required": ["name"]}},
	    "notes": {"mime": "text/markdown"}}}}
	}`))
	require.NoError(t, err)
	return m
}

func packageInput(t *testing.T) tsgen.PackageInput {
	return tsgen.PackageInput{Manifest: packageManifest(t), Name: "@arbor/rpg-game", Version: "1.2.0", ClientRange: "^0.1.0"}
}

// The generated package of a fixture manifest, file by file, against the
// goldens in testdata/package (go test ./script/tsgen -update rewrites them).
func TestPackageGolden(t *testing.T) {
	files, err := tsgen.Package(packageInput(t))
	require.NoError(t, err)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	assert.Equal(t, []string{"README.md", "contract.json", "index.d.ts", "index.js", "package.json"}, names)
	dir := filepath.Join("testdata", "package")
	if *updateGolden {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		for n, b := range files {
			require.NoError(t, os.WriteFile(filepath.Join(dir, n), b, 0o644))
		}
	}
	for n, b := range files {
		want, err := os.ReadFile(filepath.Join(dir, n))
		require.NoError(t, err, "golden %s missing: run go test ./script/tsgen -run TestPackageGolden -update", n)
		assert.Equal(t, string(want), string(b), "%s differs from its golden", n)
	}
}

// The package documents each exposed root by what it says of itself
// (domain.Describe): the README lists it, the Exposed type's comment
// names it.
func TestPackageDocumentsTheExposedRootsDescribe(t *testing.T) {
	files, err := tsgen.Package(packageInput(t))
	require.NoError(t, err)
	readme := string(files["README.md"])
	assert.Contains(t, readme, "## Roots")
	assert.Contains(t, readme, "`table`: The game table")
	assert.Contains(t, readme, "Runs a session of the game for a dm and players.")
	assert.Contains(t, readme, "I open the door")
	assert.Contains(t, string(files["index.d.ts"]), " * - `table`: The game table")
}

// What the files say, beyond the golden: package.json's name, version,
// peer and arbor block; contract.json is the contract with its hash.
func TestPackageCarriesTheContract(t *testing.T) {
	in := packageInput(t)
	files, err := tsgen.Package(in)
	require.NoError(t, err)
	c := domain.ContractOf(in.Manifest)

	var pkg struct {
		Name, Version, Type string
		Peer                map[string]string `json:"peerDependencies"`
		Arbor               struct{ App, Contract string }
		Files               []string
	}
	require.NoError(t, json.Unmarshal(files["package.json"], &pkg))
	assert.Equal(t, "@arbor/rpg-game", pkg.Name)
	assert.Equal(t, "1.2.0", pkg.Version)
	assert.Equal(t, "module", pkg.Type)
	assert.Equal(t, map[string]string{"@arbor/client": "^0.1.0"}, pkg.Peer)
	assert.Equal(t, "rpg-game", pkg.Arbor.App)
	assert.Equal(t, c.Hash(), pkg.Arbor.Contract)
	assert.ElementsMatch(t, []string{"README.md", "contract.json", "index.d.ts", "index.js"}, pkg.Files)

	var cj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(files["contract.json"], &cj))
	assert.JSONEq(t, `"`+c.Hash()+`"`, string(cj["hash"]))
	assert.JSONEq(t, `"rpg-game"`, string(cj["app"]))
	assert.JSONEq(t, `"1.2.0"`, string(cj["version"]))
	var back domain.Contract
	require.NoError(t, json.Unmarshal(files["contract.json"], &back))
	assert.Equal(t, c.Hash(), back.Hash(), "contract.json decodes to the contract it hashes")

	assert.Contains(t, string(files["index.d.ts"]), "export declare const rpgGame: {", "the app's name as an identifier")
	assert.Contains(t, string(files["index.js"]), "contract: contract.hash", "the client sends the hash on open")
}

func TestPackageIsDeterministic(t *testing.T) {
	a, err := tsgen.Package(packageInput(t))
	require.NoError(t, err)
	for range 10 {
		b, err := tsgen.Package(packageInput(t))
		require.NoError(t, err)
		assert.Equal(t, a, b)
	}
	ta, err := tsgen.Tarball(a)
	require.NoError(t, err)
	tb, err := tsgen.Tarball(a)
	require.NoError(t, err)
	assert.Equal(t, ta, tb, "the same files, byte-identical tarballs")
}

func TestPackageRefusesWhatIsNotAPackage(t *testing.T) {
	for name, in := range map[string]tsgen.PackageInput{
		"no name":       {Manifest: packageManifest(t), Version: "1.0.0", ClientRange: "^0.1.0"},
		"no version":    {Manifest: packageManifest(t), Name: "@arbor/rpg-game", ClientRange: "^0.1.0"},
		"no peer range": {Manifest: packageManifest(t), Name: "@arbor/rpg-game", Version: "1.0.0"},
	} {
		_, err := tsgen.Package(in)
		assert.Error(t, err, name)
	}
}

func TestAppIdentifier(t *testing.T) {
	for app, want := range map[string]string{
		"rpg": "rpg", "rpg-game": "rpgGame", "my.app_x": "myAppX", "2048": "_2048", "class": "classApp", "contract": "contractApp",
		"a--b": "aB",
	} {
		assert.Equal(t, want, tsgen.AppIdentifier(app), app)
	}
}

// The tarball: gzip with no name and a zero mtime, entries sorted under
// package/, mode 0644, uid/gid 0, zero mtimes, plain ustar headers.
func TestTarballIsDeterministicAndNpmShaped(t *testing.T) {
	files := map[string][]byte{"package.json": []byte(`{}`), "index.js": []byte("x"), "README.md": []byte("r")}
	b, err := tsgen.Tarball(files)
	require.NoError(t, err)
	zr, err := gzip.NewReader(bytes.NewReader(b))
	require.NoError(t, err)
	assert.Empty(t, zr.Name)
	assert.True(t, zr.ModTime.IsZero() || zr.ModTime.Unix() == 0, "no mtime in the gzip header")
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, h.Name)
		assert.EqualValues(t, 0o644, h.Mode, h.Name)
		assert.Zero(t, h.Uid)
		assert.Zero(t, h.Gid)
		assert.Equal(t, int64(0), h.ModTime.Unix(), h.Name)
		assert.Equal(t, byte(tar.TypeReg), h.Typeflag)
		assert.Empty(t, h.PAXRecords, "no extended headers")
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		assert.Equal(t, files[h.Name[len("package/"):]], body)
	}
	assert.Equal(t, []string{"package/README.md", "package/index.js", "package/package.json"}, names)

	_, err = tsgen.Tarball(map[string][]byte{"../x": nil})
	assert.Error(t, err, "a path that leaves the package")
}
