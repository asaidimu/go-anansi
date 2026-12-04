package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommands_Surface(t *testing.T) {
	got := map[string][]string{}
	for _, c := range Commands(Options{}) {
		var subs []string
		for _, s := range c.Commands() {
			subs = append(subs, s.Name())
		}
		sort.Strings(subs)
		got[c.Name()] = subs
	}

	require.Equal(t, map[string][]string{
		"scaffold": nil,
		"agents":   nil,
		"migrate":  {"generate", "squash"},
		"codegen":  {"faker", "golang", "typescript"},
		"schema":   {"new", "normalize"},
	}, got)
}

func TestCommands_AreUnparented(t *testing.T) {
	// A host decides where these go, so none may come pre-attached.
	for _, c := range Commands(Options{}) {
		require.False(t, c.HasParent(), "%s must not have a parent", c.Name())
	}
}

func TestNewRootCommand_Version(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		root := NewRootCommand(Options{Version: "1.2.3", Release: "v8.1.0"})
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(args)
		require.NoError(t, root.Execute())
		require.Equal(t, "1.2.3\n", out.String(), "args %v", args)
	}
}

func TestOptions_VersionDefaultsToRelease(t *testing.T) {
	root := NewRootCommand(Options{Release: "v8.5.0"})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"version"})
	require.NoError(t, root.Execute())
	require.Equal(t, "v8.5.0\n", out.String())
}

func TestConfigResolver_ErrorIsReturnedNotFatal(t *testing.T) {
	// A library command that exits the process would take the test binary down
	// with it, so reaching the assertions is itself part of the check.
	root := NewRootCommand(Options{Config: func() (*Config, error) {
		return nil, errors.New("boom config")
	}})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"migrate", "generate"})

	err := root.Execute()
	require.ErrorContains(t, err, "boom config")
	require.NotContains(t, out.String(), "Usage:", "a config failure is not a usage error")
}

func TestConfigResolver_NilConfigIsErrNoConfig(t *testing.T) {
	root := NewRootCommand(Options{Config: func() (*Config, error) { return nil, nil }})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"codegen", "typescript"})
	require.ErrorIs(t, root.Execute(), ErrNoConfig)
}

func TestConfigResolver_FlagOverridesDoNotMutateHostConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	host := DefaultConfig()
	before := *host

	root := NewRootCommand(Options{Config: func() (*Config, error) { return host, nil }})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"migrate", "generate", "--dry-run", "--glob", "elsewhere/*.json", "--out", "other"})
	_ = root.Execute() // outcome is irrelevant; the host's value must survive it

	require.Equal(t, before, *host)
}

func TestScaffold_RecordsReleaseNotHostVersion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	root := NewRootCommand(Options{Version: "host-9.9.9", Release: "v8.77.0"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"scaffold", dir, "--no-interactive"})
	require.NoError(t, root.Execute())

	gomod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	require.NoError(t, err)
	require.Contains(t, string(gomod), "v8.77.0")
	require.NotContains(t, string(gomod), "host-9.9.9")
}

func TestReleaseFromBuildInfo(t *testing.T) {
	dep := func(version string, replace *debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{
			Main: debug.Module{Path: "example.com/host", Version: "v1.2.3"},
			Deps: []*debug.Module{
				{Path: "github.com/spf13/cobra", Version: "v1.10.2"},
				{Path: modulePath, Version: version, Replace: replace},
			},
		}
	}

	cases := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"nil info", nil, ""},
		{"go-anansi is the main module", &debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "v8.11.0"}}, "v8.11.0"},
		{"go-anansi main module in development", &debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "(devel)"}}, ""},
		{"go-anansi as a dependency", dep("v8.10.1", nil), "v8.10.1"},
		{"dependency replaced by a fork or directory", dep("v8.10.1", &debug.Module{Path: "../go-anansi"}), ""},
		{"dependency in development", dep("(devel)", nil), ""},
		{"go-anansi not linked", &debug.BuildInfo{Main: debug.Module{Path: "example.com/host", Version: "v1.2.3"}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, releaseFromBuildInfo(tc.info))
		})
	}
}

func TestResolveConfig(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	_, err := ResolveConfig()
	require.ErrorIs(t, err, ErrNoConfig)

	require.NoError(t, os.WriteFile(filepath.Join(root, "anansi.json"),
		[]byte(`{"schema":{"glob":"x/*.json"}}`), 0o644))
	nested := filepath.Join(root, "a", "b")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	t.Chdir(nested)

	cfg, err := ResolveConfig()
	require.NoError(t, err, "config is found from a nested directory")
	require.Equal(t, "x/*.json", cfg.Schema.Glob)
	require.Equal(t, DefaultConfig().Schema.Lockfile, cfg.Schema.Lockfile, "omitted fields keep their defaults")
}

func TestResolveConfig_InvalidJSON(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "anansi.json"), []byte(`{not json`), 0o644))
	_, err := ResolveConfig()
	require.ErrorContains(t, err, "load config")
	require.NotErrorIs(t, err, ErrNoConfig)
}

func TestGenerate_EndToEnd(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "proj")
	root := NewRootCommand(Options{Release: "v8.1.0"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"scaffold", proj, "--no-interactive"})
	require.NoError(t, root.Execute())
	t.Chdir(proj)

	cfg, err := ResolveConfig()
	require.NoError(t, err)

	// Scaffold generates the initial migration, so a fresh project is current.
	require.NoError(t, GenerateMigrations(cfg, true, false))

	// Add a field to the example schema: the project is now out of date.
	schemaPath := filepath.Join(proj, "schemas", "example.schema.json")
	raw, err := os.ReadFile(schemaPath)
	require.NoError(t, err)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(raw, &schema))
	schema["fields"].(map[string]any)["019f4066-6563-7605-8bfb-c27365b73581"] = map[string]any{
		"name": "price", "type": "decimal",
	}
	raw, err = json.MarshalIndent(schema, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(schemaPath, raw, 0o644))

	before, err := os.ReadDir(filepath.Join(proj, "migrations"))
	require.NoError(t, err)

	err = GenerateMigrations(cfg, true, false)
	require.ErrorContains(t, err, "migrations needed")
	after, err := os.ReadDir(filepath.Join(proj, "migrations"))
	require.NoError(t, err)
	require.Len(t, after, len(before), "check mode writes nothing")

	require.NoError(t, GenerateMigrations(cfg, false, false))
	require.NoError(t, GenerateMigrations(cfg, true, false), "up to date after regenerating")
	after, err = os.ReadDir(filepath.Join(proj, "migrations"))
	require.NoError(t, err)
	require.Greater(t, len(after), len(before), "a new migration was written")

	require.NoError(t, GenerateGo(cfg, false))
	generated, err := os.ReadFile(filepath.Join(proj, "schemas", "example.schema.model.go"))
	require.NoError(t, err)
	require.Contains(t, string(generated), "Price")

	require.NoError(t, GenerateTypeScript(cfg, false))
	ts, err := os.ReadFile(filepath.Join(proj, cfg.TSGen.Out))
	require.NoError(t, err)
	require.Contains(t, string(ts), "price")
}

func TestLoadConfigOver(t *testing.T) {
	newBase := func() *Config {
		base := DefaultConfig()
		base.Schema.Glob = "{core,modules}/**/*.schema.json"
		base.Schema.Lockfile = "derived.lock.json"
		base.GoGen.NameRules = DefaultConfig().GoGen.NameRules
		return base
	}
	write := func(t *testing.T, body string) string {
		path := filepath.Join(t.TempDir(), "anansi.json")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		return path
	}

	t.Run("fields the file omits keep the base value", func(t *testing.T) {
		base := newBase()
		got, err := LoadConfigOver(base, write(t, `{"schema":{"migrations_dir":"db/migrations/"}}`))
		require.NoError(t, err)
		require.Equal(t, "db/migrations/", got.Schema.MigrationsDir, "set by the file")
		require.Equal(t, "{core,modules}/**/*.schema.json", got.Schema.Glob, "kept from base, not reset to the default")
		require.Equal(t, "derived.lock.json", got.Schema.Lockfile)
	})

	t.Run("fields the file sets win", func(t *testing.T) {
		got, err := LoadConfigOver(newBase(), write(t, `{"schema":{"glob":"x/*.json"},"gogen":{"name_rules":[{"pattern":"^t_(.+)$","prefix":"T"}]}}`))
		require.NoError(t, err)
		require.Equal(t, "x/*.json", got.Schema.Glob)
		require.Len(t, got.GoGen.NameRules, 1)
		require.Equal(t, "T", got.GoGen.NameRules[0].Prefix)
	})

	t.Run("base is never modified", func(t *testing.T) {
		base := newBase()
		before := *base
		_, err := LoadConfigOver(base, write(t, `{"schema":{"glob":"x/*.json","lockfile":"y.lock"}}`))
		require.NoError(t, err)
		require.Equal(t, before, *base)
	})

	t.Run("a missing file yields a copy of base", func(t *testing.T) {
		base := newBase()
		got, err := LoadConfigOver(base, filepath.Join(t.TempDir(), "absent.json"))
		require.NoError(t, err)
		require.Equal(t, *base, *got)
		require.NotSame(t, base, got)
	})

	t.Run("invalid JSON is an error", func(t *testing.T) {
		_, err := LoadConfigOver(newBase(), write(t, `{not json`))
		require.ErrorContains(t, err, "parse config")
	})
}

func TestGenerateGo_FileIsRecognisedAsGenerated(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "proj")
	root := NewRootCommand(Options{Release: "v8.1.0"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"scaffold", proj, "--no-interactive"})
	require.NoError(t, root.Execute())
	t.Chdir(proj)

	cfg, err := ResolveConfig()
	require.NoError(t, err)
	require.NoError(t, GenerateGo(cfg, false))

	path := filepath.Join(proj, "schemas", "example.schema.model.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
	require.NoError(t, err)

	// Go tooling (gopls, linters, go vet) decides this from the position of the
	// "Code generated ... DO NOT EDIT." comment relative to the package clause.
	require.True(t, ast.IsGenerated(file), "the generated-code header must come before the package clause")
	require.Equal(t, "schemas", file.Name.Name)
}

func TestErrNoSchemas(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg := DefaultConfig()

	for name, err := range map[string]error{
		"migrations": GenerateMigrations(cfg, false, false),
		"go":         GenerateGo(cfg, false),
		"typescript": GenerateTypeScript(cfg, false),
	} {
		require.ErrorIs(t, err, ErrNoSchemas, name)
		require.ErrorContains(t, err, `no schema files matching`, name+": the message is unchanged")
	}
}

// snapshotTree returns every file under root with its contents.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	})
	require.NoError(t, err)
	return files
}

// scaffoldProject creates a scaffolded project, makes it the working directory
// and returns its path together with the loaded configuration.
func scaffoldProject(t *testing.T) (string, *Config) {
	t.Helper()
	proj := filepath.Join(t.TempDir(), "proj")
	root := NewRootCommand(Options{Release: "v8.1.0"})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"scaffold", proj, "--no-interactive"})
	require.NoError(t, root.Execute())
	t.Chdir(proj)
	cfg, err := ResolveConfig()
	require.NoError(t, err)
	return proj, cfg
}

func TestGenerateMigrations_CheckAndDryRunWriteNothing(t *testing.T) {
	proj, cfg := scaffoldProject(t)

	// Hand-written schema change that is not yet normalized: the situation in
	// which normalization used to rewrite the file (and leave a .bak) even
	// under --check.
	schemaPath := filepath.Join(proj, "schemas", "example.schema.json")
	raw, err := os.ReadFile(schemaPath)
	require.NoError(t, err)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(raw, &schema))
	schema["fields"].(map[string]any)["019f4066-6563-7605-8bfb-c27365b73581"] = map[string]any{"name": "price", "type": "decimal"}
	raw, err = json.Marshal(schema) // compact: differs from normalized form
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(schemaPath, raw, 0o644))

	before := snapshotTree(t, proj)

	err = GenerateMigrations(cfg, true, false)
	require.ErrorContains(t, err, "migrations needed")
	require.Equal(t, before, snapshotTree(t, proj), "--check must not write, back up or normalize anything")

	require.NoError(t, GenerateMigrations(cfg, false, true))
	require.Equal(t, before, snapshotTree(t, proj), "--dry-run must not write, back up or normalize anything")
}

func TestGenerateMigrations_DryRunDoesNotPruneTheLockfile(t *testing.T) {
	proj, cfg := scaffoldProject(t)

	// With the schema gone from disk, a real run prunes its lockfile entry. A
	// dry run (or check) must only say so.
	require.NoError(t, os.Remove(filepath.Join(proj, "schemas", "example.schema.json")))
	before := snapshotTree(t, proj)

	require.NoError(t, GenerateMigrations(cfg, false, true))
	require.Equal(t, before, snapshotTree(t, proj), "--dry-run rewrote the lockfile")
	require.NoError(t, GenerateMigrations(cfg, true, false))
	require.Equal(t, before, snapshotTree(t, proj), "--check rewrote the lockfile")

	// A real run still prunes it.
	require.NoError(t, GenerateMigrations(cfg, false, false))
	require.NotEqual(t, before, snapshotTree(t, proj))
}
