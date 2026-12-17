package archtest

import (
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
	scanned := 0
	redisImporters := 0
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
		scanned++

		redisName, err := importName(file, goRedisImportPath, "redis")
		if err != nil {
			return err
		}
		if redisName != "" {
			redisImporters++
			checkNoRedisScripts(t, fset, rel, file, redisName)
		}
		if path.Dir(rel) == botTransportDir {
			transportFiles++
			transportTypes += checkNoElectionStructs(t, fset, rel, file)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", electionGuardRoot, err)
	}
	// Guard against a vacuous pass: the tree must be found, some api file
	// must import go-redis (the replay guard does), and the transport
	// package must declare types.
	if scanned < 20 || redisImporters == 0 || transportFiles == 0 || transportTypes == 0 {
		t.Fatalf("implausible scan of %s: %d files, %d importing %s, %d in %s declaring %d types",
			electionGuardRoot, scanned, redisImporters, goRedisImportPath, transportFiles, botTransportDir, transportTypes)
	}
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

// checkNoRedisScripts reports every reference to <redis>.NewScript and every
// package-level variable typed *<redis>.Script.
func checkNoRedisScripts(t *testing.T, fset *token.FileSet, rel string, file *ast.File, redisName string) {
	t.Helper()
	isRedis := func(expr ast.Expr, sel string) bool {
		switch expr := expr.(type) {
		case *ast.SelectorExpr:
			ident, ok := expr.X.(*ast.Ident)
			return ok && ident.Name == redisName && expr.Sel.Name == sel
		case *ast.Ident:
			return redisName == "." && expr.Name == sel
		}
		return false
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if expr, ok := n.(ast.Expr); ok && isRedis(expr, "NewScript") {
			t.Errorf("%s:%d references %s.NewScript; Redis scripts belong to internal/bot/election",
				rel, fset.Position(expr.Pos()).Line, goRedisImportPath)
			return false
		}
		return true
	})
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			if star, ok := value.Type.(*ast.StarExpr); ok && isRedis(star.X, "Script") {
				t.Errorf("%s:%d declares a package-level *%s.Script; Redis scripts belong to internal/bot/election",
					rel, fset.Position(value.Pos()).Line, goRedisImportPath)
			}
		}
	}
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
