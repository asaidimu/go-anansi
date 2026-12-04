package schemagen

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/asaidimu/go-anansi/v8/codegen/golang"
	"github.com/bmatcuk/doublestar/v4"
)

// TODO: extract hardcoded strings into configuration
// For example the extension name on generated files and
// the default package name

func RunGoGen(cfg *Config, dryRun bool, globs ...string) error {
	patterns := globs
	if len(patterns) == 0 {
		patterns = []string{cfg.Schema.Glob}
	}
	matches, err := globFiles(patterns...)
	if err != nil {
		return err
	}
	if len(matches) == 0 {
		return fmt.Errorf("%w matching %q", ErrNoSchemas, patterns)
	}

	// Default tags if none specified in cfg.GoGen. An explicit empty tags
	// block (cfg.GoGen.TagsSet) opts out of tags entirely.
	if !cfg.GoGen.TagsSet && len(cfg.GoGen.Tags) == 0 {
		cfg.GoGen.Tags = golang.TagConfigFromMap(map[string]string{
			"json":   "name",
			"anansi": "name",
		}, "json")
	}

	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err != nil {
			return fmt.Errorf("read %s: %w", m, err)
		}

		// 1. Determine Go package name from the file's directory
		dir := filepath.Dir(m)
		pkgName := derivePackageName(dir)

		// 2. Output file path alongside schema file (e.g., user.json ->
		// user.model.go)
		ext := filepath.Ext(m)
		outPath := strings.TrimSuffix(m, ext) + ".model.go"

		// 3. Generate Go source code. The generator writes the package clause
		// itself, after the "Code generated ... DO NOT EDIT." header: Go tooling
		// only recognises a file as generated when that comment comes first.
		gen := golang.NewGoGenerator(&golang.GeneratorConfig{
			TagConfig:      cfg.GoGen.Tags,
			ScopedPackages: cfg.GoGen.ScopedPackages,
			NameRules:      cfg.GoGen.NameRules,
			Mode:           cfg.GoGen.Mode,
			PackageName:    pkgName,
		})

		result, err := gen.Generate(raw)
		if err != nil {
			return fmt.Errorf("generate %s: %w", m, err)
		}

		rawCode := result

		// 4. Format generated Go code using standard go/format
		formattedCode, err := format.Source([]byte(rawCode))
		if err != nil {
			// Fall back to unformatted code if formatting fails to allow syntax debugging
			formattedCode = []byte(rawCode)
		}

		if dryRun {
			fmt.Printf("would generate %s (package %s)\n", outPath, pkgName)
			continue
		}

		if err := os.WriteFile(outPath, formattedCode, 0644); err != nil {
			return fmt.Errorf("write %s: %w", outPath, err)
		}

		fmt.Printf("generated %s (package %s)\n", outPath, pkgName)
	}

	return nil
}

// globFiles expands one or more glob patterns and returns the de-duplicated
// set of matching file paths in a deterministic order.
func globFiles(patterns ...string) ([]string, error) {
	seen := make(map[string]bool)
	var matches []string
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		ms, err := doublestar.FilepathGlob(pattern)
		if err != nil {
			return nil, fmt.Errorf("glob pattern %q: %w", pattern, err)
		}
		for _, m := range ms {
			if !seen[m] {
				seen[m] = true
				matches = append(matches, m)
			}
		}
	}
	return matches, nil
}

// DerivePackageName extracts and cleans the parent directory name into a valid Go package identifier.
func derivePackageName(dirPath string) string {
	absPath, err := filepath.Abs(dirPath)
	if err != nil {
		absPath = dirPath
	}
	base := filepath.Base(absPath)

	// Clean base string: convert to lowercase and keep only alphanumeric runes
	var buf strings.Builder
	for _, r := range strings.ToLower(base) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			buf.WriteRune(r)
		}
	}

	res := buf.String()
	// Fallback to "main" or "models" if directory name contains no valid identifiers
	if res == "" || res == "." || unicode.IsDigit([]rune(res)[0]) {
		return "model"
	}

	return res
}
