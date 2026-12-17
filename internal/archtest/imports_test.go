package archtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePath = "haruki-cloud"

// importScope says which import lists of a package an edge came from.
type importScope int

const (
	scopeProd importScope = iota // non-test .go files (Imports)
	scopeTest                    // _test.go files (TestImports, XTestImports)
)

func (s importScope) String() string {
	if s == scopeTest {
		return "test"
	}
	return "prod"
}

// layerRule forbids every package under one of From from importing a package
// under one of To. Paths are module-relative; "a/b" matches "a/b" and every
// package below it. Rules cover test files too, so a test cannot reach across
// a boundary either; test-only exceptions go into the allowlist.
type layerRule struct {
	Name string
	From []string
	To   []string
}

var layerRules = []layerRule{
	{
		Name: "internal packages must not import the api transport layer",
		From: []string{"internal"},
		To:   []string{"api"},
	},
	{
		Name: "render must not import handlers, the api layer or server bootstrap",
		From: []string{"internal/pjsk/render"},
		To:   []string{"internal/pjsk/handler", "api", "internal/server"},
	},
	{
		Name: "handler and requestbuilder reach data through the services and controllers wired into them and render/provider, never the generated database clients",
		From: []string{"internal/pjsk/handler", "internal/pjsk/requestbuilder"},
		To:   []string{"database"},
	},
	{
		Name: "requestbuilder takes explicit dependencies, never the render composition root",
		From: []string{"internal/pjsk/requestbuilder"},
		To:   []string{"internal/pjsk/render/app"},
	},
	{
		Name: "api must not reach into the render composition root",
		From: []string{"api"},
		To:   []string{"internal/pjsk/render/app"},
	},
	{
		Name: "generated database clients must not import the PJSK domain",
		From: []string{"database"},
		To:   []string{"internal/pjsk"},
	},
	{
		Name: "internal/core must not import the PJSK domain or the api layer",
		From: []string{"internal/core"},
		To:   []string{"internal/pjsk", "api"},
	},
}

// allowedEdge is a documented exception to layerRules. Every entry must
// still match at least one import, so a stale exception fails the test.
type allowedEdge struct {
	From   string // module-relative package, exact
	To     string // module-relative prefix, as in layerRule.To
	Scope  importScope
	Reason string
}

var allowedEdges = []allowedEdge{
	{
		From:   "internal/server",
		To:     "api",
		Scope:  scopeProd,
		Reason: "internal/server is the process bootstrap: it mounts the api route groups and hands them their dependencies, so it is the one internal package that sits above api",
	},
	{
		From:   "internal/server",
		To:     "api",
		Scope:  scopeTest,
		Reason: "bootstrap tests drive the mounted api routes and middleware end to end",
	},
	{
		From:   "internal/pjsk/handler",
		To:     "database/sekai",
		Scope:  scopeTest,
		Reason: "tests seed an in-memory sekai masterdata DB (enttest) behind the DB-backed render/provider; non-test code still goes through the provider",
	},
	{
		From:   "internal/pjsk/requestbuilder",
		To:     "database/sekai",
		Scope:  scopeTest,
		Reason: "tests seed an in-memory sekai masterdata DB (enttest) behind the DB-backed render/provider; non-test code still goes through the provider",
	},
	{
		From:   "internal/pjsk/handler",
		To:     "database/pjsk/enttest",
		Scope:  scopeTest,
		Reason: "tests open an in-memory pjsk DB (enttest) behind the accountdata binding service and user settings store that NewRuntime wires, and seed user settings in it; non-test code reaches that DB only through those services and the accountdata/alias helpers",
	},
	{
		From:   "internal/pjsk/handler",
		To:     "database/users/enttest",
		Scope:  scopeTest,
		Reason: "tests open an in-memory users DB (enttest) behind the identity resolver and the ban service that NewRuntime wires into the request services; non-test code only sees those services",
	},
	{
		From:   "internal/pjsk/requestbuilder",
		To:     "database/pjsk/enttest",
		Scope:  scopeTest,
		Reason: "birthday tests open an in-memory pjsk DB (enttest) behind the alias service they pass in MiscBirthdayDeps; non-test code only sees that service",
	},
	{
		From:   "api/bot/pjsk",
		To:     "internal/pjsk/render/app",
		Scope:  scopeTest,
		Reason: "route tests build a render App literal and turn it into BotRouteDeps the way internal/server does (newTestBotRouteDeps); non-test code receives only the handler Runtime and the route deps",
	},
}

type listedPackage struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
	Error        *struct{ Err string }
}

type importEdge struct {
	From, To string // module-relative
	Scope    importScope
}

func TestLayerImportRules(t *testing.T) {
	edges := loadModuleImportEdges(t)

	used := make([]bool, len(allowedEdges))
	for _, edge := range edges {
		for _, rule := range layerRules {
			if !underAny(edge.From, rule.From) || !underAny(edge.To, rule.To) {
				continue
			}
			if i := allowedIndex(edge); i >= 0 {
				used[i] = true
				continue
			}
			t.Errorf("%s: %s imports %s (%s files)", rule.Name, edge.From, edge.To, edge.Scope)
		}
	}
	for i, ok := range used {
		if !ok {
			a := allowedEdges[i]
			t.Errorf("stale allowlist entry %s -> %s (%s): no import uses it any more; remove it", a.From, a.To, a.Scope)
		}
	}
}

// TestLayerRulesMatcher pins the prefix semantics so a rule for "api" does
// not accidentally cover a sibling such as "apidocs".
func TestLayerRulesMatcher(t *testing.T) {
	cases := []struct {
		path, root string
		want       bool
	}{
		{"api", "api", true},
		{"api/bot/pjsk", "api", true},
		{"apidocs", "api", false},
		{"internal/pjsk/render/app", "internal/pjsk/render", true},
		{"internal/pjsk/renderer", "internal/pjsk/render", false},
		{"database/sekai/enttest", "database/sekai", true},
		{"database/sekaimeta", "database/sekai", false},
		{"database/pjsk/enttest", "database", true},
		{"databases", "database", false},
	}
	for _, c := range cases {
		if got := under(c.path, c.root); got != c.want {
			t.Errorf("under(%q, %q) = %v, want %v", c.path, c.root, got, c.want)
		}
	}
}

func allowedIndex(edge importEdge) int {
	return slices.IndexFunc(allowedEdges, func(a allowedEdge) bool {
		return a.From == edge.From && a.Scope == edge.Scope && under(edge.To, a.To)
	})
}

func underAny(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool { return under(path, root) })
}

func under(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

// loadModuleImportEdges runs `go list` over the whole module and returns every
// module-internal import edge, deduplicated per scope.
func loadModuleImportEdges(t *testing.T) []importEdge {
	t.Helper()
	root := moduleRoot(t)

	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go toolchain not found on PATH: %v", err)
	}
	cmd := exec.Command(goBin, "list", "-e", "-json=ImportPath,Imports,TestImports,XTestImports,Error", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}

	seen := make(map[importEdge]bool)
	var edges []importEdge
	add := func(from string, imports []string, scope importScope) {
		for _, imp := range imports {
			to, ok := moduleRelative(imp)
			if !ok || to == from {
				continue
			}
			e := importEdge{From: from, To: to, Scope: scope}
			if !seen[e] {
				seen[e] = true
				edges = append(edges, e)
			}
		}
	}

	var packages int
	var sawHandler bool
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg listedPackage
		if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		if pkg.Error != nil {
			t.Fatalf("go list %s: %s", pkg.ImportPath, pkg.Error.Err)
		}
		from, ok := moduleRelative(pkg.ImportPath)
		if !ok {
			continue
		}
		packages++
		sawHandler = sawHandler || from == "internal/pjsk/handler"
		add(from, pkg.Imports, scopeProd)
		add(from, pkg.TestImports, scopeTest)
		add(from, pkg.XTestImports, scopeTest)
	}
	// Guard against a vacuous pass (wrong directory, empty listing).
	if packages < 50 || !sawHandler || len(edges) == 0 {
		t.Fatalf("go list returned an implausible graph: %d packages, handler listed=%v, %d edges", packages, sawHandler, len(edges))
	}
	return edges
}

// moduleRelative strips the module path; ok is false for packages outside
// the module (stdlib, third-party).
func moduleRelative(importPath string) (string, bool) {
	if importPath == modulePath {
		return ".", true
	}
	rel, ok := strings.CutPrefix(importPath, modulePath+"/")
	return rel, ok
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatalf("module root %s: %v", dir, err)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("module "+modulePath+"\n")) {
		t.Fatalf("%s/go.mod does not declare module %s", dir, modulePath)
	}
	return dir
}
