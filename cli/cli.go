// Package cli exposes the anansi command line as a library.
//
// The anansi binary used to be the only way to reach schema scaffolding,
// migration generation and code generation, which forced every tool built on
// anansi to tell its users to install and run a second program. This package
// lets such tools mount the same commands in their own command tree, pinned to
// the go-anansi version they were built against:
//
//	root := &cobra.Command{Use: "mytool"}
//	for _, c := range cli.Commands(cli.Options{}) {
//		root.AddCommand(c)
//	}
//
// Commands returns the scaffold, agents, migrate, codegen and schema commands
// unparented, so a host can rename them (cmd.Use = "db") or nest them under its
// own groups. The commands return errors instead of exiting the process, and
// read their project configuration through Options.Config, so a host can supply
// its own configuration source instead of anansi.json.
//
// For hosts that want to run a step without going through cobra, the
// Generate* functions run migrations, Go and TypeScript generation directly
// against a Config.
package cli

import (
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/asaidimu/go-anansi/v8/cli/internal/schemagen"
	"github.com/spf13/cobra"
)

// modulePath is the import path of the go-anansi module this package ships in.
const modulePath = "github.com/asaidimu/go-anansi/v8"

// Config is the project configuration (anansi.json): schema glob, lockfile,
// migrations directory, TypeScript output and Go generation settings. Relative
// paths in it resolve against the process working directory.
type Config = schemagen.Config

// ErrNoSchemas is wrapped by the errors GenerateMigrations, GenerateGo and
// GenerateTypeScript return when no schema file matches the configured glob
// (the message is unchanged: `no schema files matching "<glob>"`). A host can
// treat it as "nothing to do yet" with errors.Is.
var ErrNoSchemas = schemagen.ErrNoSchemas

// ErrNoConfig is returned by ResolveConfig when no anansi.json exists in the
// working directory or any of its parents.
var ErrNoConfig = errors.New("no anansi.json found in project tree")

// Options configures the commands returned by Commands and NewRootCommand. The
// zero value is valid and behaves like the standalone anansi binary.
type Options struct {
	// Version is what `version` and `--version` print. When empty it defaults
	// to Release.
	Version string

	// Release is the go-anansi module version that `scaffold` writes into the
	// go.mod of the projects it creates. When empty it is taken from the
	// go-anansi module in the running binary's build information (the main
	// module for the anansi binary, the dependency version for a host that
	// embeds this package), and is "dev" when neither is a released version.
	//
	// It is deliberately not the host binary's own version: a host built at
	// v1.2.0 must not tell scaffold to require go-anansi v1.2.0.
	Release string

	// Config resolves the project configuration for commands that need one
	// (migrate, codegen golang/typescript, schema normalize). The command
	// applies its flag overrides to a copy, so Config may return a shared value.
	// When nil, ResolveConfig is used.
	Config func() (*Config, error)
}

// resolved returns a copy of o with every default filled in.
func (o Options) resolved() Options {
	if o.Release == "" {
		if info, ok := debug.ReadBuildInfo(); ok {
			o.Release = releaseFromBuildInfo(info)
		}
		if o.Release == "" {
			o.Release = "dev"
		}
	}
	if o.Version == "" {
		o.Version = o.Release
	}
	if o.Config == nil {
		o.Config = ResolveConfig
	}
	return o
}

// loadConfig resolves the configuration for cmd. A missing or unreadable
// configuration is not a usage error, so usage is suppressed and the message is
// returned as is.
func (o Options) loadConfig(cmd *cobra.Command) (*Config, error) {
	cfg, err := o.Config()
	if err == nil && cfg == nil {
		err = ErrNoConfig
	}
	if err != nil {
		cmd.SilenceUsage = true
		return nil, err
	}
	local := *cfg
	return &local, nil
}

// releaseFromBuildInfo returns the go-anansi module version recorded in info,
// or "" when it is unknown (development builds, or a replace directive, which
// carries no version that scaffolded projects could require).
func releaseFromBuildInfo(info *debug.BuildInfo) string {
	if info == nil {
		return ""
	}
	if info.Main.Path == modulePath {
		return releasedVersion(info.Main.Version)
	}
	for _, dep := range info.Deps {
		if dep.Path != modulePath {
			continue
		}
		if dep.Replace != nil {
			return ""
		}
		return releasedVersion(dep.Version)
	}
	return ""
}

func releasedVersion(v string) string {
	if v == "(devel)" {
		return ""
	}
	return v
}

// NewRootCommand returns the complete `anansi` command: everything Commands
// returns plus `version`. The anansi binary is exactly this command.
func NewRootCommand(opts Options) *cobra.Command {
	opts = opts.resolved()

	root := &cobra.Command{
		Use:     "anansi",
		Short:   "Anansi CLI — schema-aware document persistence toolkit",
		Version: opts.Version,
		RunE: func(cmd *cobra.Command, args []string) error {
			return cmd.Help()
		},
	}
	root.SetVersionTemplate("{{.Version}}\n")

	root.AddCommand(versionCmd(opts))
	root.AddCommand(Commands(opts)...)
	return root
}

// Commands returns the anansi commands for mounting in another command tree:
// scaffold, agents, migrate, codegen and schema. They are not attached to any
// parent, so the host decides their names and placement.
func Commands(opts Options) []*cobra.Command {
	opts = opts.resolved()
	return []*cobra.Command{
		scaffoldCmd(opts),
		agentsCmd(),
		migrateCmd(opts),
		codegenCmd(opts),
		schemaCmd(opts),
	}
}

// DefaultConfig returns the configuration anansi uses when anansi.json omits a
// field. A host that keeps its settings elsewhere can start from this value,
// adjust it, and run the Generate* functions against it.
func DefaultConfig() *Config {
	return schemagen.DefaultConfig()
}

// FindConfig returns the path of the nearest anansi.json in the working
// directory or one of its parents, or "" when there is none.
func FindConfig() string {
	return schemagen.FindConfig()
}

// LoadConfig reads the configuration at path, filling omitted fields with
// defaults. A missing file yields the defaults.
func LoadConfig(path string) (*Config, error) {
	return schemagen.LoadConfig(path)
}

// @note #cli-20261203-001 issue : Config-relative paths resolve against the working directory, not the config file's directory
// @priority medium
// @tags #cli #config
// @author claude
//
// FindConfig walks up to the nearest anansi.json, but LoadConfig records no
// directory, and RunGen, RunGoGen and RunTSGen resolve Schema.Glob, Lockfile,
// MigrationsDir and TSGen.Out relative to the process working directory.
// Verified on the standalone binary before this package existed: from a
// subdirectory of a project, `anansi migrate generate --check` finds the
// config and then fails with `no schema files matching "schemas/**/*.schema.json"`.
// A host that is not launched from the project root has the same problem and
// must chdir first, or return absolute paths from Options.Config.
// Fix: remember the config's directory in Config (unexported, set by
// LoadConfig) and resolve relative paths against it, or chdir for the duration
// of a command. Whichever is chosen, document it on Config.

// LoadConfigOver reads the configuration file at path and applies the fields it
// sets on top of base. Fields the file omits keep their value from base, which
// is how a host that derives its own defaults (from its own settings) still
// honours an explicit anansi.json. base is not modified: the result is a copy,
// and a missing file yields a copy of base.
func LoadConfigOver(base *Config, path string) (*Config, error) {
	return schemagen.ApplyConfigFile(base, path)
}

// ResolveConfig loads the nearest anansi.json, returning ErrNoConfig when the
// project has none. It is the default for Options.Config.
func ResolveConfig() (*Config, error) {
	path := FindConfig()
	if path == "" {
		return nil, ErrNoConfig
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	return cfg, nil
}

// @note #cli-20261203-002 todo : schemagen prints progress straight to os.Stdout and os.Stderr
// @priority low
// @tags #cli #embedding
// @author claude
//
// RunGen, RunGoGen, RunTSGen, RunScaffold and the rest report with fmt.Print*,
// so a host cannot capture, redirect or silence their output, and cmd.SetOut /
// cmd.SetErr only cover what the command layer itself prints (the `version`
// command). It is visible in the output of `go test ./cli/...`.
// Fix: thread an io.Writer (or a small reporter interface) through the Run*
// functions and let Options carry it, defaulting to the command's writers.

// GenerateMigrations generates migration files from schema changes, the same
// as `migrate generate`. With check set it writes nothing and fails when the
// migrations are out of date; with dryRun it only reports what it would do.
func GenerateMigrations(cfg *Config, check, dryRun bool) error {
	return schemagen.RunGen(cfg, check, dryRun)
}

// GenerateGo generates Go types for the schemas matched by cfg, the same as
// `codegen golang`. When globs are given they are used instead of
// cfg.Schema.Glob. It may fill in default tag settings on cfg, so pass a
// Config you own.
func GenerateGo(cfg *Config, dryRun bool, globs ...string) error {
	return schemagen.RunGoGen(cfg, dryRun, globs...)
}

// GenerateTypeScript generates TypeScript types for the schemas matched by
// cfg, the same as `codegen typescript`.
func GenerateTypeScript(cfg *Config, dryRun bool) error {
	return schemagen.RunTSGen(cfg, dryRun)
}
