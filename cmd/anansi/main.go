package main

import (
	"os"
	"runtime/debug"

	"github.com/asaidimu/go-anansi/v8/cli"
)

// Version and Release are set at link time (see the Makefile) or, for binaries
// installed with `go install`, from the module version in the build info.
var Version = "dev"
var Release = "dev"

func init() {
	if info, ok := debug.ReadBuildInfo(); ok {
		mv := info.Main.Version
		if mv != "" && mv != "(devel)" {
			Version = mv
			Release = mv
		}
	}
}

func main() {
	root := cli.NewRootCommand(cli.Options{Version: Version, Release: Release})
	if err := root.Execute(); err != nil {
		os.Exit(1)
	}
}
