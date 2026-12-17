package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// configImportPath is the package holding the process-wide config.Cfg.
const configImportPath = modulePath + "/config"

// configGlobalRoots are the module-relative trees that may read config.Cfg:
// the config package itself, the startup composition in internal/server and
// the standalone commands. Everything else receives its settings through
// constructors, options and route configs built there.
var configGlobalRoots = []string{"internal/server", "config", "cmd"}

// TestConfigGlobalOnlyInStartupPackages fails when a Go file (production or
// test) outside configGlobalRoots selects Cfg from its import of
// haruki-cloud/config. Config is loaded once at startup and never mutated,
// so reading it at construction time and injecting the values keeps the
// behaviour while making every dependency explicit.
func TestConfigGlobalOnlyInStartupPackages(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	scanned := 0
	importers := 0
	outsideImporters := 0
	allowedReads := 0

	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if p != root && (name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			// A nested go.mod starts another module.
			if p != root {
				if _, statErr := os.Stat(filepath.Join(p, "go.mod")); statErr == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		scanned++
		header, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		name, err := importName(header, configImportPath, "config")
		if err != nil {
			return err
		}
		if name == "" || name == "_" {
			return nil
		}
		importers++
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		allowed := underAny(rel, configGlobalRoots)
		if !allowed {
			outsideImporters++
		}
		file, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		for _, pos := range configGlobalReads(file, name) {
			if allowed {
				allowedReads++
				continue
			}
			t.Errorf("%s:%d reads %s.Cfg; only %v may read the process-wide config, pass the value in instead",
				rel, fset.Position(pos).Line, name, configGlobalRoots)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
	// Guard against a vacuous pass: the walk must cover the module, packages
	// outside the startup roots must import config (for its types), and the
	// startup roots must still read config.Cfg.
	if scanned < 500 || importers == 0 || outsideImporters == 0 || allowedReads == 0 {
		t.Fatalf("implausible scan: %d files, %d importing %s (%d outside %v), %d config.Cfg reads in those roots",
			scanned, importers, configImportPath, outsideImporters, configGlobalRoots, allowedReads)
	}
}

// configGlobalReads returns the position of every <name>.Cfg selector (or a
// bare Cfg identifier under a dot import).
func configGlobalReads(file *ast.File, name string) []token.Pos {
	var reads []token.Pos
	var visit func(n ast.Node) bool
	visit = func(n ast.Node) bool {
		switch expr := n.(type) {
		case *ast.SelectorExpr:
			if ident, ok := expr.X.(*ast.Ident); ok && ident.Name == name && expr.Sel.Name == "Cfg" {
				reads = append(reads, expr.Pos())
				return false
			}
			// The selected name is a field or method, never the global.
			ast.Inspect(expr.X, visit)
			return false
		case *ast.Ident:
			if name == "." && expr.Name == "Cfg" {
				reads = append(reads, expr.Pos())
			}
		}
		return true
	}
	ast.Inspect(file, visit)
	return reads
}
