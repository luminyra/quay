package control

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const quayModule = "github.com/luminyra/quay"

// TestLayers enforces the 4-layer DDD + CQS architectural boundaries for
// quay's control plane:
//   - internal/domain/control depends on no other internal layer and no SQL,
//     HTTP, or infrastructure packages.
//   - internal/application/control depends only on internal/domain/control
//     (never port, adapter, composition root, or data plane) and imports no
//     SQL, HTTP, or adapter infrastructure packages.
//   - internal/port/control never depends on internal/adapter or the
//     composition root.
//   - internal/adapter/* never depends on internal/port or the composition root.
//   - Zero writ.Query / writ.NewQuery usage anywhere in quay (pure CQS reads).
func TestLayers(t *testing.T) {
	allImports, internalDeps := parseControlImports(t, "../..")

	rules := []struct{ from, to string }{
		{"internal/domain", "internal/application"},
		{"internal/domain", "internal/adapter"},
		{"internal/domain", "internal/port"},
		{"internal/domain", "internal/problem"},
		{"internal/domain", "internal/control"},
		{"internal/domain", "internal/app"},
		{"internal/domain", "internal/config"},
		{"internal/domain", "internal/gateway"},
		{"internal/domain", "internal/grpcbridge"},
		{"internal/domain", "internal/admission"},

		{"internal/application", "internal/adapter"},
		{"internal/application", "internal/port"},
		{"internal/application", "internal/control"},
		{"internal/application", "internal/app"},
		{"internal/application", "internal/config"},
		{"internal/application", "internal/gateway"},
		{"internal/application", "internal/grpcbridge"},
		{"internal/application", "internal/admission"},

		{"internal/port", "internal/adapter"},
		{"internal/port", "internal/control"},
		{"internal/port", "internal/app"},

		{"internal/adapter", "internal/port"},
		{"internal/adapter", "internal/control"},
		{"internal/adapter", "internal/app"},
	}

	forbiddenDomain := []string{
		"database/sql",
		"net/http",
		"github.com/luminyra/cask",
		"github.com/luminyra/conf",
		"github.com/luminyra/disc",
		"github.com/luminyra/dove",
		"github.com/luminyra/lane",
		"github.com/luminyra/memo",
		"github.com/luminyra/mint",
		"github.com/luminyra/obs",
		"github.com/luminyra/resil",
		"github.com/luminyra/seal",
		"github.com/luminyra/sl",
		"github.com/luminyra/srv",
		"github.com/luminyra/trans",
		"github.com/luminyra/veto",
	}

	forbiddenApplication := []string{
		"database/sql",
		"net/http",
		"github.com/luminyra/cask",
		"github.com/luminyra/conf",
		"github.com/luminyra/disc",
		"github.com/luminyra/dove",
		"github.com/luminyra/mint",
		"github.com/luminyra/resil",
		"github.com/luminyra/seal",
		"github.com/luminyra/srv",
		"github.com/luminyra/trans",
		"github.com/luminyra/veto",
		"github.com/luminyra/writ/writsql",
	}

	checked := 0
	for _, pkg := range sortedLayerKeys(internalDeps) {
		for _, r := range rules {
			if !inLayer(pkg, r.from) {
				continue
			}
			checked++
			if path, ok := reachesLayer(internalDeps, pkg, r.to); ok {
				t.Errorf("%s depends on %s: %s", pkg, r.to, strings.Join(path, " -> "))
			}
		}
		if inLayer(pkg, "internal/domain") {
			for _, imp := range allImports[pkg] {
				for _, bad := range forbiddenDomain {
					if imp == bad || strings.HasPrefix(imp, bad+"/") {
						t.Errorf("domain package %s imports forbidden infrastructure package %s", pkg, imp)
					}
				}
			}
		}
		if inLayer(pkg, "internal/application") {
			for _, imp := range allImports[pkg] {
				for _, bad := range forbiddenApplication {
					if imp == bad || strings.HasPrefix(imp, bad+"/") {
						t.Errorf("application package %s imports forbidden infrastructure package %s", pkg, imp)
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no layer packages checked; module root not found")
	}
}

// TestNoWritQuery enforces CQS read purity: no non-test file in quay may use
// writ.Query or writ.NewQuery.
func TestNoWritQuery(t *testing.T) {
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != "../.." && (strings.HasPrefix(name, ".") || name == "testdata" || name == "examples") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		checked++
		writAliases := map[string]bool{}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil || p != "github.com/luminyra/writ" {
				continue
			}
			if imp.Name != nil {
				writAliases[imp.Name.Name] = true
			} else {
				writAliases["writ"] = true
			}
		}
		if len(writAliases) == 0 {
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := sel.X.(*ast.Ident)
			if !ok || !writAliases[id.Name] {
				return true
			}
			if sel.Sel.Name == "Query" || sel.Sel.Name == "NewQuery" {
				t.Errorf("%s uses %s.%s; reads must be direct methods on Queries (no writ.Query)", path, id.Name, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no Go files checked")
	}
}

func inLayer(pkg, layer string) bool {
	return pkg == layer || strings.HasPrefix(pkg, layer+"/")
}

func sortedLayerKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func parseControlImports(t *testing.T, root string) (all, internal map[string][]string) {
	t.Helper()
	all = map[string][]string{}
	internal = map[string][]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "examples") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(rel)
		if _, ok := all[pkg]; !ok {
			all[pkg] = nil
			internal[pkg] = nil
		}
		for _, spec := range f.Imports {
			p, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if !slices.Contains(all[pkg], p) {
				all[pkg] = append(all[pkg], p)
			}
			if dep, ok := strings.CutPrefix(p, quayModule+"/"); ok && !slices.Contains(internal[pkg], dep) {
				internal[pkg] = append(internal[pkg], dep)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all, internal
}

func reachesLayer(imports map[string][]string, pkg, layer string) ([]string, bool) {
	seen := map[string]bool{pkg: true}
	var walk func(p string, path []string) ([]string, bool)
	walk = func(p string, path []string) ([]string, bool) {
		for _, dep := range imports[p] {
			next := append(slices.Clip(path), dep)
			if inLayer(dep, layer) {
				return next, true
			}
			if seen[dep] {
				continue
			}
			seen[dep] = true
			if found, ok := walk(dep, next); ok {
				return found, true
			}
		}
		return nil, false
	}
	return walk(pkg, []string{pkg})
}
