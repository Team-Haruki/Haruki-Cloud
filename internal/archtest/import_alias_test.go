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

// pinnedImportAliases maps a module import path to the only local name it
// may be imported under. internal/pjsk/sekai (the upstream HTTP clients) is
// pinned to sekaiapi so it cannot be confused with the database/sekai ent
// client or the handler package at a call site.
var pinnedImportAliases = map[string]string{
	modulePath + "/internal/pjsk/sekai": "sekaiapi",
}

// TestPinnedImportAliases parses the imports of every hand-written .go file
// in the module and fails when a pinned package is imported without its
// required alias (including an unaliased import).
func TestPinnedImportAliases(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	matched := make(map[string]int, len(pinnedImportAliases))

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		if ast.IsGenerated(file) {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			want, ok := pinnedImportAliases[importPath]
			if !ok {
				continue
			}
			matched[importPath]++
			got := "<none>"
			if spec.Name != nil {
				got = spec.Name.Name
			}
			if got != want {
				t.Errorf("%s:%d imports %q as %s; it must be imported as %s", filepath.ToSlash(rel), fset.Position(spec.Pos()).Line, importPath, got, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
	// Guard against a vacuous pass (wrong root, renamed package).
	for importPath := range pinnedImportAliases {
		if matched[importPath] == 0 {
			t.Errorf("no file imports pinned package %q; update pinnedImportAliases", importPath)
		}
	}
}
