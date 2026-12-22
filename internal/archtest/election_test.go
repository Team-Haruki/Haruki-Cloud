package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// goRedisImportPath is the Redis client whose Lua scripts make up the frozen
// dedup / response-election contract.
const goRedisImportPath = "github.com/redis/go-redis/v9"

// electionGuardRoot is the transport tree that must not own Redis scripts,
// and botTransportDir the package that must not declare an election or
// request guard implementation (module-relative).
const (
	electionGuardRoot = "api"
	botTransportDir   = "api/bot/pjsk"
)

// electionTypeNameParts are the type name fragments (case-insensitive)
// reserved for internal/bot/election in botTransportDir. Interfaces may use
// them; struct types may not.
var electionTypeNameParts = []string{"election", "requestguard"}

// TestRedisScriptsAndElectionStayOutOfAPI fails when api/** (production and
// test files) creates a go-redis Lua script or keeps one in a package-level
// variable, or when api/bot/pjsk declares a struct type named like an
// election or request guard. The election, the request guard and their
// scripts live in internal/bot/election; the transport only maps requests
// onto it.
func TestRedisScriptsAndElectionStayOutOfAPI(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	var files []scannedFile
	transportFiles := 0
	transportTypes := 0

	err := filepath.WalkDir(filepath.Join(root, electionGuardRoot), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		redisName, err := importName(file, goRedisImportPath, "redis")
		if err != nil {
			return err
		}
		files = append(files, scannedFile{rel: rel, file: file, redisName: redisName})
		if path.Dir(rel) == botTransportDir {
			transportFiles++
			transportTypes += checkNoElectionStructs(t, fset, rel, file)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", electionGuardRoot, err)
	}
	redisImporters := 0
	for _, f := range files {
		if f.redisName != "" {
			redisImporters++
		}
	}
	for _, finding := range redisScriptFindings(fset, files) {
		t.Error(finding)
	}
	// Guard against a vacuous pass: the tree must be found, some api file
	// must import go-redis (the replay guard does), and the transport
	// package must declare types.
	if len(files) < 20 || redisImporters == 0 || transportFiles == 0 || transportTypes == 0 {
		t.Fatalf("implausible scan of %s: %d files, %d importing %s, %d in %s declaring %d types",
			electionGuardRoot, len(files), redisImporters, goRedisImportPath, transportFiles, botTransportDir, transportTypes)
	}
}

// TestRedisScriptFindingsCatchEveryScriptShape keeps the script guard honest:
// each way of holding a go-redis script in a package-level variable that the
// AST can see must be reported, and ordinary Redis usage must not be.
func TestRedisScriptFindingsCatchEveryScriptShape(t *testing.T) {
	const scripts = `package fake

import goredis "github.com/redis/go-redis/v9"

var created = goredis.NewScript("return 1")
var typed *goredis.Script
var byValue goredis.Script
var converted = (*goredis.Script)(nil)
var literal = &goredis.Script{}
var allocated = new(goredis.Script)
var viaHelper = scriptHelper()
var viaLiteral = func() *goredis.Script { return nil }()
var plainClient *goredis.Client
var plainOptions = goredis.Options{}

func scriptHelper() *goredis.Script { return nil }
`
	// A sibling file without the go-redis import may still hold a script
	// returned by a helper declared elsewhere in the package.
	const sibling = `package fake

var siblingHelper = scriptHelper()
var unrelated = len("x")
`
	fset := token.NewFileSet()
	var files []scannedFile
	for _, src := range []struct{ name, body string }{{"api/fake/scripts.go", scripts}, {"api/fake/sibling.go", sibling}} {
		file, err := parser.ParseFile(fset, src.name, src.body, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", src.name, err)
		}
		redisName, err := importName(file, goRedisImportPath, "redis")
		if err != nil {
			t.Fatalf("import name %s: %v", src.name, err)
		}
		files = append(files, scannedFile{rel: src.name, file: file, redisName: redisName})
	}
	findings := strings.Join(redisScriptFindings(fset, files), "\n")
	for _, want := range []string{
		"scripts.go:5 references",
		"scripts.go:6 declares package-level var typed",
		"scripts.go:7 declares package-level var byValue",
		"scripts.go:8 declares package-level var converted",
		"scripts.go:9 declares package-level var literal",
		"scripts.go:10 declares package-level var allocated",
		"scripts.go:11 declares package-level var viaHelper",
		"scripts.go:12 declares package-level var viaLiteral",
		"sibling.go:3 declares package-level var siblingHelper",
	} {
		if !strings.Contains(findings, want) {
			t.Errorf("missing finding %q in:\n%s", want, findings)
		}
	}
	for _, unwanted := range []string{"plainClient", "plainOptions", "unrelated", "created holding"} {
		if strings.Contains(findings, unwanted) {
			t.Errorf("unexpected finding for %s in:\n%s", unwanted, findings)
		}
	}
}

// scannedFile is one parsed api file and the local name of its go-redis
// import ("" when it does not import go-redis).
type scannedFile struct {
	rel       string
	file      *ast.File
	redisName string
}

// importName returns the local name under which file imports importPath
// (fallback when it is imported without a name), or "" when it does not.
func importName(file *ast.File, importPath, fallback string) (string, error) {
	for _, spec := range file.Imports {
		got, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return "", err
		}
		if got != importPath {
			continue
		}
		if spec.Name != nil {
			return spec.Name.Name, nil
		}
		return fallback, nil
	}
	return "", nil
}

// isRedisSelector reports whether expr names <redisName>.<sel>.
func isRedisSelector(expr ast.Expr, redisName, sel string) bool {
	if redisName == "" {
		return false
	}
	switch expr := expr.(type) {
	case *ast.SelectorExpr:
		ident, ok := expr.X.(*ast.Ident)
		return ok && ident.Name == redisName && expr.Sel.Name == sel
	case *ast.Ident:
		return redisName == "." && expr.Name == sel
	}
	return false
}

// mentionsRedisScript reports whether node (non-nil) refers to the
// <redisName>.Script type anywhere: a type expression, a conversion, a
// composite literal, new() or a function literal signature.
func mentionsRedisScript(node ast.Node, redisName string) bool {
	if redisName == "" {
		return false
	}
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if found {
			return false
		}
		if expr, ok := n.(ast.Expr); ok && isRedisSelector(expr, redisName, "Script") {
			found = true
			return false
		}
		return true
	})
	return found
}

// redisScriptFindings reports every reference to <redis>.NewScript and every
// package-level variable that holds a go-redis script: its declared type or
// its initializer mentions <redis>.Script, or its initializer calls a
// function of the same package whose results mention <redis>.Script. The
// last case also covers files that do not import go-redis themselves. A
// script returned by another package's exported helper is beyond this AST
// check (it would need type information); the NewScript ban already keeps
// api from creating scripts of its own.
func redisScriptFindings(fset *token.FileSet, files []scannedFile) []string {
	var findings []string
	// Same-package helpers returning a script, keyed by directory and
	// package clause so an external _test package stays separate.
	scriptFuncs := make(map[string]map[string]bool)
	packageKey := func(f scannedFile) string { return path.Dir(f.rel) + "\x00" + f.file.Name.Name }
	for _, f := range files {
		if f.redisName == "" {
			continue
		}
		for _, decl := range f.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type.Results == nil || !mentionsRedisScript(fn.Type.Results, f.redisName) {
				continue
			}
			key := packageKey(f)
			if scriptFuncs[key] == nil {
				scriptFuncs[key] = make(map[string]bool)
			}
			scriptFuncs[key][fn.Name.Name] = true
		}
	}
	for _, f := range files {
		if f.redisName != "" {
			ast.Inspect(f.file, func(n ast.Node) bool {
				if expr, ok := n.(ast.Expr); ok && isRedisSelector(expr, f.redisName, "NewScript") {
					findings = append(findings, fmt.Sprintf("%s:%d references %s.NewScript; Redis scripts belong to internal/bot/election",
						f.rel, fset.Position(expr.Pos()).Line, goRedisImportPath))
					return false
				}
				return true
			})
		}
		helpers := scriptFuncs[packageKey(f)]
		callsHelper := func(expr ast.Expr) bool {
			call, ok := ast.Unparen(expr).(*ast.CallExpr)
			if !ok {
				return false
			}
			ident, ok := ast.Unparen(call.Fun).(*ast.Ident)
			return ok && helpers[ident.Name]
		}
		for _, decl := range f.file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				holdsScript := value.Type != nil && mentionsRedisScript(value.Type, f.redisName)
				for _, init := range value.Values {
					if holdsScript {
						break
					}
					// NewScript initializers are already reported above.
					holdsScript = mentionsRedisScript(init, f.redisName) || callsHelper(init)
				}
				if !holdsScript {
					continue
				}
				names := make([]string, 0, len(value.Names))
				for _, name := range value.Names {
					names = append(names, name.Name)
				}
				findings = append(findings, fmt.Sprintf("%s:%d declares package-level var %s holding a %s.Script; Redis scripts belong to internal/bot/election",
					f.rel, fset.Position(value.Pos()).Line, strings.Join(names, ", "), goRedisImportPath))
			}
		}
	}
	return findings
}

// checkNoElectionStructs reports struct types whose name contains an
// electionTypeNameParts fragment and returns how many type specs it saw.
func checkNoElectionStructs(t *testing.T, fset *token.FileSet, rel string, file *ast.File) int {
	t.Helper()
	seen := 0
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		seen++
		if _, isStruct := spec.Type.(*ast.StructType); !isStruct {
			return true
		}
		name := strings.ToLower(spec.Name.Name)
		for _, part := range electionTypeNameParts {
			if strings.Contains(name, part) {
				t.Errorf("%s:%d declares struct type %s; election and request guard implementations belong to internal/bot/election (interfaces are fine)",
					rel, fset.Position(spec.Pos()).Line, spec.Name.Name)
				break
			}
		}
		return true
	})
	return seen
}
