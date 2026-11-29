package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/ota-fayz/refurbed-notifier"

// EXE-F1 (spec §4.1): the executable uses the library only through its public
// API, with the dependency directions the spec fixes. Each package imports
// only the module packages listed for it, and names only the listed library
// identifiers: app uses the three admission sentinels and ErrInterrupted
// (whether Close's drain was interrupted), and never names *notifier.Client;
// report uses the public failure types; cli uses Config and the Default*
// constants; input and schedule don't import the library.
// (Unexported library identifiers can't compile outside the package.)
func TestImports_PublicAPIOnly(t *testing.T) {
	type rule struct {
		imports  []string // module packages it may import ("" = the library)
		notifier func(name string) bool
	}
	anyExported := func(string) bool { return true }
	only := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	internal := func(p string) string { return "cmd/notify/internal/" + p }
	rules := map[string]rule{
		".":                 {[]string{"", internal("app"), internal("cli"), internal("input"), internal("report"), internal("schedule")}, anyExported},
		"internal/app":      {[]string{"", internal("input"), internal("report"), internal("schedule")}, only("ErrQueueFull", "ErrClosed", "ErrMessageTooLarge", "ErrInterrupted")},
		"internal/report":   {[]string{""}, only("Failure", "HTTPStatusError", "TransportError", "ErrNotAttempted")},
		"internal/cli":      {[]string{""}, func(n string) bool { return n == "Config" || strings.HasPrefix(n, "Default") }},
		"internal/input":    {nil, only()},
		"internal/schedule": {nil, only()},
	}
	dirs, err := filepath.Glob("internal/*")
	if err != nil {
		t.Fatal(err)
	}
	dirs = append(dirs, ".")
	for _, dir := range dirs {
		r, ok := rules[dir]
		if !ok {
			t.Errorf("package %s has no import rule: add it to the spec's dependency table and here", dir)
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		parsed := 0
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			parsed++
			libName := ""
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				if path != module && !strings.HasPrefix(path, module+"/") {
					continue
				}
				rel := strings.TrimPrefix(strings.TrimPrefix(path, module), "/")
				if !slices.Contains(r.imports, rel) {
					t.Errorf("%s imports %s, which its rule does not allow", name, path)
				}
				if rel == "" {
					libName = "notifier"
					if imp.Name != nil {
						libName = imp.Name.Name
					}
				}
			}
			if libName == "" {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == libName && !r.notifier(sel.Sel.Name) {
						t.Errorf("%s uses notifier.%s, which its rule does not allow", name, sel.Sel.Name)
					}
				}
				return true
			})
		}
		if parsed == 0 {
			t.Errorf("package %s: no source files parsed", dir)
		}
	}
}
