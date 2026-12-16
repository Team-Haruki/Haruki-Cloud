package ent_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Persistence code (hand-written schemas under ent/ and the generated clients
// under database/) must not depend on domain, transport or runtime packages.
// JSON column types are owned by the schema packages; services convert at
// their boundary (audit LAY-1/LAY-8).
func TestPersistencePackagesDoNotImportApplicationPackages(t *testing.T) {
	forbidden := []string{
		"haruki-cloud/internal/",
		"haruki-cloud/api/",
		"haruki-cloud/utils/",
		"haruki-cloud/config",
	}
	for _, root := range []string{".", "../database"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range file.Imports {
				importPath, _ := strconv.Unquote(spec.Path.Value)
				for _, prefix := range forbidden {
					if strings.HasPrefix(importPath, prefix) {
						t.Errorf("%s imports %s", path, importPath)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}
