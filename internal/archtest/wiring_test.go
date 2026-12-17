package archtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// renderAppImportPath is the render composition root (*renderapp.App).
const renderAppImportPath = modulePath + "/internal/pjsk/render/app"

// handlerWiringDirs are the PJSK command packages (module-relative) whose
// non-test code must not see the render composition root, except through
// the files in renderAppImportAllowlist.
var handlerWiringDirs = []string{
	"internal/pjsk/handler",
	"internal/pjsk/requestbuilder",
}

// renderAppImportAllowlist maps a module-relative file to the reason it may
// import the render composition root. Every entry must still import it, so
// a stale entry fails the test.
var renderAppImportAllowlist = map[string]string{
	"internal/pjsk/handler/wire.go": "NewRuntime is the single place that turns the App into the command Runtime; every other handler file gets its dependencies from the Runtime",
}

// handlerWiringFile is the allowlisted file whose use of the App is checked
// in detail by TestHandlerWiringKeepsAppLocal, and handlerWiringFunc the one
// function in it that may take the App.
const (
	handlerWiringFile = "internal/pjsk/handler/wire.go"
	handlerWiringFunc = "NewRuntime"
)

// TestHandlerPackagesImportRenderAppOnlyInWiring fails when a non-test,
// hand-written file of a handlerWiringDirs package imports the render
// composition root and is not in renderAppImportAllowlist.
func TestHandlerPackagesImportRenderAppOnlyInWiring(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	scanned := 0
	importers := map[string]bool{}

	for _, dir := range handlerWiringDirs {
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(dir)), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if name := d.Name(); name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly|parser.ParseComments)
			if err != nil {
				return err
			}
			if ast.IsGenerated(file) {
				return nil
			}
			scanned++
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				if importPath != renderAppImportPath {
					continue
				}
				importers[rel] = true
				if _, ok := renderAppImportAllowlist[rel]; !ok {
					t.Errorf("%s:%d imports %s; only %s may (take dependencies from the Runtime instead)",
						rel, fset.Position(spec.Pos()).Line, renderAppImportPath, handlerWiringFile)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	if scanned == 0 {
		t.Fatalf("scanned no files under %v; check moduleRoot and handlerWiringDirs", handlerWiringDirs)
	}
	for file := range renderAppImportAllowlist {
		if !importers[file] {
			t.Errorf("stale renderAppImportAllowlist entry %s: it no longer imports %s", file, renderAppImportPath)
		}
	}
}

// TestHandlerWiringKeepsAppLocal fails when the render composition root
// escapes NewRuntime in wire.go: a renderapp-qualified identifier may appear
// only in NewRuntime's parameter list and in local expressions of its body,
// never in a struct field type, a func result type, a func literal
// signature, a package-level declaration or another function.
func TestHandlerWiringKeepsAppLocal(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	path := filepath.Join(root, filepath.FromSlash(handlerWiringFile))
	file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse %s: %v", handlerWiringFile, err)
	}

	local := ""
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if importPath != renderAppImportPath {
			continue
		}
		local = "app"
		if spec.Name != nil {
			local = spec.Name.Name
		}
	}
	switch local {
	case "":
		t.Fatalf("%s does not import %s; update the wiring guard", handlerWiringFile, renderAppImportPath)
	case ".", "_":
		t.Fatalf("%s imports %s as %q; import it under a name", handlerWiringFile, renderAppImportPath, local)
	}

	report := func(node ast.Node, where string) {
		ast.Inspect(node, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == local {
					t.Errorf("%s:%d: %s.%s appears in %s; the App may only be NewRuntime's parameter and a local value",
						handlerWiringFile, fset.Position(sel.Pos()).Line, local, sel.Sel.Name, where)
				}
			}
			return true
		})
	}

	sawParam := false
	sawFunc := false
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.GenDecl:
			if decl.Tok == token.IMPORT {
				continue
			}
			report(decl, "a package-level "+decl.Tok.String()+" declaration")
		case *ast.FuncDecl:
			if decl.Name.Name != handlerWiringFunc || decl.Recv != nil {
				report(decl, "function "+decl.Name.Name)
				continue
			}
			sawFunc = true
			if decl.Type.TypeParams != nil {
				report(decl.Type.TypeParams, handlerWiringFunc+"'s type parameters")
			}
			if decl.Type.Results != nil {
				report(decl.Type.Results, handlerWiringFunc+"'s result type")
			}
			ast.Inspect(decl.Type.Params, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if ident, ok := sel.X.(*ast.Ident); ok && ident.Name == local {
						sawParam = true
					}
				}
				return true
			})
			if decl.Body == nil {
				continue
			}
			ast.Inspect(decl.Body, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.StructType:
					report(n, "a struct type in "+handlerWiringFunc)
					return false
				case *ast.FuncType:
					report(n, "a func signature in "+handlerWiringFunc)
					return false
				case *ast.InterfaceType:
					report(n, "an interface type in "+handlerWiringFunc)
					return false
				}
				return true
			})
		}
	}
	if !sawFunc {
		t.Fatalf("%s declares no %s; update the wiring guard", handlerWiringFile, handlerWiringFunc)
	}
	if !sawParam {
		t.Fatalf("%s does not take the App (%s.App) as a parameter; update the wiring guard", handlerWiringFunc, local)
	}
}
