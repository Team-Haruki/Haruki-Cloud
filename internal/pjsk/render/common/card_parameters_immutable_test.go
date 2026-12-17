package common

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"haruki-cloud/internal/pjsk/render/masterdata"
	"haruki-cloud/internal/testutil"
)

func TestShareCardParametersCopiesHeaderAndSharesClippedParameters(t *testing.T) {
	testutil.Require(t, ShareCardParameters(nil) == nil, "nil card must stay nil")

	params := make([]masterdata.CardParameter, 2, 8)
	params[0] = masterdata.CardParameter{CardParameterType: "param1", Power: 100}
	params[1] = masterdata.CardParameter{CardParameterType: "param2", Power: 200}
	card := &masterdata.Card{ID: 1, Prefix: "cached", CardParameters: params}

	shared := ShareCardParameters(card)
	testutil.Require(t, shared != card, "header must be a new value")
	shared.Prefix = "caller"
	testutil.Require(t, card.Prefix == "cached", "header write reached the cached card")
	testutil.Require(t, &shared.CardParameters[0] == &card.CardParameters[0], "parameters must be shared, not copied")
	testutil.Require(t, cap(shared.CardParameters) == len(shared.CardParameters), "shared parameters must be clipped, cap=%d", cap(shared.CardParameters))

	shared.CardParameters = append(shared.CardParameters, masterdata.CardParameter{CardParameterType: "param3"})
	testutil.Require(t, card.CardParameters[:cap(card.CardParameters)][2].CardParameterType == "",
		"append by a caller wrote into the cached backing array")
	testutil.Require(t, len(card.CardParameters) == 2, "append changed the cached card")

	empty := ShareCardParameters(&masterdata.Card{ID: 2})
	testutil.Require(t, empty.CardParameters == nil, "nil parameters must stay nil")
}

// TestCardParametersAreNeverModifiedInPlace keeps the read-only contract
// that ShareCardParameters relies on: card providers hand the cached
// CardParameters slice to every caller, so no production code may write a
// parameter element, take its address, or sort, reverse or copy into the
// slice in place. Decoding builds fresh slices under other names and is not
// affected. Rebinding the field (card.CardParameters = other) is fine.
func TestCardParametersAreNeverModifiedInPlace(t *testing.T) {
	root := commonRepoRoot(t)
	mutating := map[string]bool{
		"sort.Slice": true, "sort.SliceStable": true, "sort.Sort": true, "sort.Stable": true,
		"slices.Sort": true, "slices.SortFunc": true, "slices.SortStableFunc": true,
		"slices.Reverse": true, "slices.Delete": true, "slices.DeleteFunc": true,
		"slices.Insert": true, "slices.Replace": true, "slices.Compact": true, "slices.CompactFunc": true,
		"copy": true, "clear": true,
	}
	var violations []string
	for _, dir := range []string{"api", "internal", "utils"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			report := func(node ast.Node, what string) {
				rel, _ := filepath.Rel(root, path)
				violations = append(violations, rel+":"+strconv.Itoa(fset.Position(node.Pos()).Line)+": "+what)
			}
			ast.Inspect(file, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.AssignStmt:
					if n.Tok == token.DEFINE {
						return true
					}
					for _, lhs := range n.Lhs {
						if indexesCardParameters(lhs) {
							report(n, "assignment to a card parameter element")
						}
					}
				case *ast.IncDecStmt:
					if indexesCardParameters(n.X) {
						report(n, "increment of a card parameter element")
					}
				case *ast.UnaryExpr:
					if n.Op == token.AND && indexesCardParameters(n.X) {
						report(n, "address of a card parameter element")
					}
				case *ast.CallExpr:
					if name := callName(n.Fun); mutating[name] && len(n.Args) > 0 && isCardParametersField(n.Args[0]) {
						report(n, name+" on CardParameters")
					}
				}
				return true
			})
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if len(violations) > 0 {
		t.Fatalf("CardParameters is shared read-only by the card providers (common.ShareCardParameters); clone it before modifying:\n%s",
			strings.Join(violations, "\n"))
	}
}

// indexesCardParameters reports whether expr is x.CardParameters[i] or a
// field of it.
func indexesCardParameters(expr ast.Expr) bool {
	for {
		switch e := expr.(type) {
		case *ast.ParenExpr:
			expr = e.X
		case *ast.SelectorExpr:
			expr = e.X
		case *ast.IndexExpr:
			return isCardParametersField(e.X)
		default:
			return false
		}
	}
}

func isCardParametersField(expr ast.Expr) bool {
	if paren, ok := expr.(*ast.ParenExpr); ok {
		expr = paren.X
	}
	if slice, ok := expr.(*ast.SliceExpr); ok {
		expr = slice.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "CardParameters"
}

func callName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		if pkg, ok := f.X.(*ast.Ident); ok {
			return pkg.Name + "." + f.Sel.Name
		}
	}
	return ""
}

func commonRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
