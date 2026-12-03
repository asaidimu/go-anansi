package cli_test

import (
	"fmt"
	"sort"
	"strings"

	"github.com/asaidimu/go-anansi/v8/cli"
	"github.com/spf13/cobra"
)

// A host CLI mounts anansi's commands in its own tree. Because Commands returns
// them unparented, the host chooses their names; here the schema group is
// exposed as `mytool db`.
func ExampleCommands() {
	root := &cobra.Command{Use: "mytool"}
	for _, c := range cli.Commands(cli.Options{}) {
		if c.Name() == "schema" {
			c.Use = "db"
		}
		root.AddCommand(c)
	}

	var names []string
	for _, c := range root.Commands() {
		names = append(names, c.Name())
	}
	sort.Strings(names)
	fmt.Println(strings.Join(names, " "))
	// Output: agents codegen db migrate scaffold
}

// A host that keeps its settings in its own file can supply them through
// Options.Config instead of relying on anansi.json.
func ExampleOptions_config() {
	opts := cli.Options{
		Config: func() (*cli.Config, error) {
			cfg := cli.DefaultConfig()
			cfg.Schema.Glob = "core/**/*.schema.json"
			cfg.Schema.MigrationsDir = "core/migrations/"
			return cfg, nil
		},
	}
	root := cli.NewRootCommand(opts)
	fmt.Println(root.Name())
	// Output: anansi
}
