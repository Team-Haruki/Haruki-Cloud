package archtest

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// contextRootScope lists the module-relative trees whose non-test code is
// checked by TestContextRootsAreJustified, and contextRootExcluded the trees
// inside them that are not: internal/server owns process startup and
// shutdown (the lifecycle roots), internal/archtest has no non-test code.
var (
	contextRootScope    = []string{"api", "internal"}
	contextRootExcluded = []string{"internal/server", "internal/archtest"}
)

// contextRootPackageAllowlist maps a module-relative package directory to
// the reason every context.Background in it is accepted.
var contextRootPackageAllowlist = map[string]string{
	"internal/storage/storagetest": "test-helper package compiled as non-test code: the storage conformance suite has no caller context",
	"internal/testutil":            "test-helper package compiled as non-test code: fixture builders have no caller context",
}

// contextRootSite names the function that creates a context root: the
// module-relative file and the enclosing function ("Recv.Method" for
// methods, "(package scope)" for package-level initializers). Function
// literals count towards the function that declares them.
type contextRootSite struct {
	File string
	Func string
}

// contextRootEntry is an accepted root: why it may not use the caller's
// context, and how many context.Background references the function holds.
// The count is exact so an added root in an allowlisted function, or a
// removed one, fails until the entry is updated.
type contextRootEntry struct {
	Reason string
	Count  int
}

// contextRootAllowlist holds every context.Background that is neither a nil
// normalization nor in an allowlisted package. The reasons fall into a few
// classes: lifecycle (a root owned by a process-lived component or its
// Close), shared (singleflight or batched work serving several requests, so
// no single request's cancellation, trace or budget may reach it), adapter
// (an interface method without a ctx parameter; WithoutCancel would leak the
// trace, probe budget and force flag into it), cleanup (election and guard
// cleanup that must run after the request is gone), and fallback (a helper
// that returns the caller's context when there is one).
var contextRootAllowlist = map[contextRootSite]contextRootEntry{
	{"internal/bot/election/election.go", "Coordinator.leave"}:                                                         {"cleanup: election cleanup (frozen contract) must run after the request is cancelled", 1},
	{"internal/bot/election/election.go", "Coordinator.reconcileFailedPublish"}:                                        {"cleanup: election cleanup (frozen contract) must run after the request is cancelled", 1},
	{"internal/bot/election/guard.go", "Guard.MarkComplete"}:                                                           {"cleanup: request guard cleanup (frozen contract) must run after the request is cancelled", 1},
	{"internal/bot/election/guard_cleanup.go", "Guard.Close"}:                                                          {"lifecycle: Close has no caller context; the flush has its own timeout", 1},
	{"internal/bot/election/guard_cleanup.go", "newRequestGuardCleanupDispatcher"}:                                     {"lifecycle: the cleanup workers live until CloseContext cancels them", 1},
	{"internal/cachepersist/tasks.go", "Tasks.Start"}:                                                                  {"lifecycle: default task context when Configure was not called; Close cancels it", 1},
	{"internal/cachepersist/writer.go", "New"}:                                                                         {"lifecycle: the writer goroutine lives until Close cancels it", 1},
	{"internal/pjsk/drawing/cache_index.go", "renderIndexWriter.flush"}:                                                {"shared: one flush batches index writes from many requests", 1},
	{"internal/pjsk/render/app/app.go", "App.Close"}:                                                                   {"lifecycle: Close has no caller context; shutdown has its own timeout", 1},
	{"internal/pjsk/render/app/app_masterdata_registry.go", "registryMasterdataRefreshState.scheduleSettleResets"}:     {"lifecycle: settle timers fire after their poll returned; stop() cancels them", 1},
	{"internal/pjsk/render/assetindex/manager.go", "New"}:                                                              {"lifecycle: the manager root; Start links it to the caller and Close cancels it", 1},
	{"internal/pjsk/render/assets/helper.go", "AssetHelper.FirstExisting"}:                                             {"shared: the singleflight probe serves every waiter with a fresh trace and no probe budget", 2},
	{"internal/pjsk/render/assets/helper.go", "AssetHelper.directoryIndex"}:                                            {"shared: the singleflight directory probe serves every waiter with a fresh trace", 2},
	{"internal/pjsk/render/costume/preview3d_capture.go", "Preview3DService.ensureCapture"}:                            {"shared: the singleflight 3D capture serves every waiting requester", 1},
	{"internal/pjsk/render/costume/preview3d_capture.go", "Preview3DService.staticCaptureSharedContext"}:               {"shared: the static capture object is published once for every requester", 1},
	{"internal/pjsk/render/costume/preview3d_registry.go", "Preview3DService.registry"}:                                {"shared: the singleflight registry load serves every waiting requester", 1},
	{"internal/pjsk/render/deck/remote_engine_recommend.go", "RemoteDeckRecommender.Recommend"}:                        {"adapter: PjskDeckRecommender.Recommend has no ctx parameter", 1},
	{"internal/pjsk/render/deck/remote_engine_recommend.go", "RemoteDeckRecommender.RecommendBatch"}:                   {"adapter: rawBatchChallengeRecommender.RecommendBatch has no ctx parameter", 1},
	{"internal/pjsk/render/deck/remote_engine_recommend.go", "RemoteDeckRecommender.runReadyFlight"}:                   {"shared: the engine readiness flight serves every waiting requester", 1},
	{"internal/pjsk/render/mysekai/controller.go", "masterdataResolver.Resolve"}:                                       {"lifecycle: NewController binds the default region at construction", 1},
	{"internal/pjsk/render/mysekai/housing_competition_cache.go", "housingCompetitionStatsCache.loadPersisted"}:        {"lifecycle: the persisted cache is loaded once at construction", 1},
	{"internal/pjsk/render/provider/db_bulk_index.go", "runDBBulkIndexFlight"}:                                         {"shared: the singleflight bulk load serves every waiting requester", 1},
	{"internal/pjsk/render/provider/db_mysekai.go", "dbMySekaiProvider.LoadList"}:                                      {"adapter: provider.MySekai.LoadList has no ctx parameter", 1},
	{"internal/pjsk/render/provider/db_mysekai.go", "dbMySekaiProvider.LoadMapByID"}:                                   {"adapter: provider.MySekai.LoadMapByID has no ctx parameter", 1},
	{"internal/pjsk/render/provider/db_mysekai.go", "pingMySekaiDatabase"}:                                             {"lifecycle: startup reachability check during provider construction", 1},
	{"internal/pjsk/render/sk/forecast_data_cache.go", "forecastDataCache.StartRefreshQuery"}:                          {"shared: the refresh fills the process-wide forecast cache for every requester", 1},
	{"internal/pjsk/render/sk/forecast_data_cache.go", "forecastDataCache.startRefreshWithProvider"}:                   {"shared: the refresh fills the process-wide forecast cache for every requester", 1},
	{"internal/pjsk/render/sk/forecast_data_cache_persistence.go", "forecastDataCache.loadPersisted"}:                  {"lifecycle: the persisted cache is loaded once at construction", 1},
	{"internal/pjsk/sekai/client_base.go", "logRestyRetry"}:                                                            {"fallback: a retry without a request has no context to log under", 1},
	{"internal/pjsk/sekai/client_toolbox.go", "HarukiToolboxClient.GetToolboxUserFastVerificationGameAccountBindings"}: {"adapter: accountdata.FastVerificationProvider has no ctx parameter", 1},
	{"internal/pjsk/sekai/client_tracker.go", "TrackerClient.getRaw"}:                                                  {"shared: one singleflight tracker fetch serves every waiting requester", 1},
	{"internal/realtime/forward.go", "forwarder.post"}:                                                                 {"detached: the forward goroutine outlives the ingest request, whose Fiber context is released when the handler returns", 1},
}

// TestContextRootsAreJustified fails when a non-test file under
// contextRootScope references context.TODO, or references
// context.Background (as a call or a function value) where it is neither a
// structural nil normalization (see isNilNormalization) nor accepted by
// contextRootPackageAllowlist or contextRootAllowlist. Request paths must
// pass the caller's context on; a new root has to be justified here.
func TestContextRootsAreJustified(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	scanned := 0
	structural := 0
	packageAllowed := map[string]int{}
	seen := map[contextRootSite]int{}

	for _, scope := range contextRootScope {
		err := filepath.WalkDir(filepath.Join(root, scope), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if name := d.Name(); name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || underAny(rel, contextRootExcluded) {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, p, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			if ast.IsGenerated(file) {
				return nil
			}
			scanned++
			refs, err := contextRootRefs(fset, file)
			if err != nil {
				return err
			}
			dir := filepath.ToSlash(filepath.Dir(rel))
			_, pkgAllowed := contextRootPackageAllowlist[dir]
			for _, ref := range refs {
				switch {
				case ref.Name == "TODO":
					t.Errorf("%s:%d references %s; pass the caller's context, or context.Background with a justification", rel, ref.Line, ref.Expr)
				case ref.Structural:
					structural++
				case pkgAllowed:
					packageAllowed[dir]++
				default:
					seen[contextRootSite{File: rel, Func: ref.Func}]++
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", scope, err)
		}
	}

	var unexpected []string
	for site, got := range seen {
		entry, ok := contextRootAllowlist[site]
		switch {
		case !ok:
			unexpected = append(unexpected, fmt.Sprintf("%s %s: %d context.Background reference(s) without a justification; pass the caller's context on, or add a contextRootAllowlist entry with a reason", site.File, site.Func, got))
		case entry.Count != got:
			unexpected = append(unexpected, fmt.Sprintf("%s %s: %d context.Background reference(s), contextRootAllowlist expects %d; update the entry", site.File, site.Func, got, entry.Count))
		}
	}
	for site := range contextRootAllowlist {
		if seen[site] == 0 {
			unexpected = append(unexpected, fmt.Sprintf("%s %s: stale contextRootAllowlist entry, no context.Background left there", site.File, site.Func))
		}
	}
	sort.Strings(unexpected)
	for _, msg := range unexpected {
		t.Error(msg)
	}
	for _, entry := range contextRootAllowlist {
		if strings.TrimSpace(entry.Reason) == "" || entry.Count <= 0 {
			t.Errorf("contextRootAllowlist entry %+v needs a reason and a positive count", entry)
		}
	}
	for dir, reason := range contextRootPackageAllowlist {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("contextRootPackageAllowlist entry %s needs a reason", dir)
		}
		if packageAllowed[dir] == 0 {
			t.Errorf("stale contextRootPackageAllowlist entry %s, no context.Background left there", dir)
		}
	}
	// Guard against a vacuous pass: the walk must cover the module, nil
	// normalizations must be recognised, and the allowlists must match.
	if scanned < 500 || structural == 0 || len(packageAllowed) == 0 || len(seen) == 0 {
		t.Fatalf("implausible scan: %d files, %d nil normalizations, %d package-allowlisted packages and %d allowlisted functions",
			scanned, structural, len(packageAllowed), len(seen))
	}
	t.Logf("%d files: %d nil normalizations, %d allowlisted functions, %d allowlisted packages", scanned, structural, len(seen), len(packageAllowed))
}

// contextRootRef is one reference to context.Background or context.TODO.
type contextRootRef struct {
	Name       string // "Background" or "TODO"
	Expr       string // as written, for messages
	Line       int
	Func       string // see contextRootSite.Func
	Structural bool   // a nil normalization, see isNilNormalization
}

// contextRootRefs returns every reference to Background or TODO of the
// file's "context" imports (under any local name), whether called or used as
// a function value. A dot import of "context" is rejected so no reference can
// hide behind a bare identifier.
func contextRootRefs(fset *token.FileSet, file *ast.File) ([]contextRootRef, error) {
	names := map[string]bool{}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if importPath != "context" {
			continue
		}
		name := "context"
		if spec.Name != nil {
			name = spec.Name.Name
		}
		switch name {
		case "_":
			continue
		case ".":
			return nil, fmt.Errorf("%s dot-imports context; import it by name", fset.Position(spec.Pos()))
		}
		names[name] = true
	}
	if len(names) == 0 {
		return nil, nil
	}
	var refs []contextRootRef
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Background" || sel.Sel.Name == "TODO") {
			if ident, ok := sel.X.(*ast.Ident); ok && names[ident.Name] {
				refs = append(refs, contextRootRef{
					Name:       sel.Sel.Name,
					Expr:       ident.Name + "." + sel.Sel.Name,
					Line:       fset.Position(sel.Pos()).Line,
					Func:       enclosingFuncName(stack),
					Structural: sel.Sel.Name == "Background" && isNilNormalization(stack, sel, names),
				})
			}
		}
		stack = append(stack, n)
		return true
	})
	return refs, nil
}

// enclosingFuncName names the outermost function declaration on stack.
func enclosingFuncName(stack []ast.Node) string {
	for _, n := range stack {
		decl, ok := n.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if decl.Recv == nil || len(decl.Recv.List) == 0 {
			return decl.Name.Name
		}
		return receiverTypeName(decl.Recv.List[0].Type) + "." + decl.Name.Name
	}
	return "(package scope)"
}

func receiverTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return receiverTypeName(e.X)
	case *ast.IndexExpr:
		return receiverTypeName(e.X)
	case *ast.IndexListExpr:
		return receiverTypeName(e.X)
	case *ast.Ident:
		return e.Name
	}
	return "?"
}

// isNilNormalization reports whether ref (a Background selector whose
// ancestors are stack, outermost first) is a structural nil
// normalization. Exactly two shapes qualify, and in both the call must be the
// whole right-hand side or result, without arguments:
//
//  1. `x = context.Background()` or `return ..., context.Background(), ...`
//     inside the body of an if statement (of the same function) whose
//     condition contains an `<expr> == nil` comparison, possibly within a
//     compound && or || condition.
//  2. `return context.Background()` as the last top-level statement of a
//     function whose only result is a context.Context.
//
// Anything else (a func value, an argument to another call, `:=`, a
// condition without `== nil`) is not structural.
func isNilNormalization(stack []ast.Node, ref ast.Node, ctxNames map[string]bool) bool {
	if len(stack) < 2 {
		return false
	}
	call, ok := stack[len(stack)-1].(*ast.CallExpr)
	if !ok || call.Fun != ref || len(call.Args) != 0 {
		return false
	}
	stmt := stack[len(stack)-2]
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		if s.Tok != token.ASSIGN || !containsExpr(s.Rhs, call) {
			return false
		}
	case *ast.ReturnStmt:
		if !containsExpr(s.Results, call) {
			return false
		}
		if isFinalContextReturn(stack[:len(stack)-2], s, ctxNames) {
			return true
		}
	default:
		return false
	}
	// Shape 1: an enclosing if (within the same function) whose body holds
	// the statement and whose condition compares something with nil.
	for i := len(stack) - 3; i >= 0; i-- {
		switch n := stack[i].(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return false
		case *ast.IfStmt:
			if i+1 < len(stack) && stack[i+1] == n.Body && hasNilEquality(n.Cond) {
				return true
			}
		}
	}
	return false
}

// isFinalContextReturn reports whether ret is the last top-level statement
// of the innermost function on stack and that function returns exactly one
// context.Context (under one of the file's names for the context import).
func isFinalContextReturn(stack []ast.Node, ret *ast.ReturnStmt, ctxNames map[string]bool) bool {
	if len(ret.Results) != 1 || len(stack) < 2 {
		return false
	}
	body, ok := stack[len(stack)-1].(*ast.BlockStmt)
	if !ok || len(body.List) == 0 || body.List[len(body.List)-1] != ret {
		return false
	}
	var typ *ast.FuncType
	switch fn := stack[len(stack)-2].(type) {
	case *ast.FuncDecl:
		if fn.Body != body {
			return false
		}
		typ = fn.Type
	case *ast.FuncLit:
		if fn.Body != body {
			return false
		}
		typ = fn.Type
	default:
		return false
	}
	if typ.Results == nil || len(typ.Results.List) != 1 || len(typ.Results.List[0].Names) > 1 {
		return false
	}
	rt, ok := typ.Results.List[0].Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := rt.X.(*ast.Ident)
	return ok && ctxNames[ident.Name] && rt.Sel.Name == "Context"
}

func containsExpr(list []ast.Expr, target ast.Expr) bool {
	for _, e := range list {
		if e == target {
			return true
		}
	}
	return false
}

// hasNilEquality reports whether cond contains `<expr> == nil` (or
// `nil == <expr>`) anywhere, including inside && / || chains.
func hasNilEquality(cond ast.Expr) bool {
	found := false
	ast.Inspect(cond, func(n ast.Node) bool {
		if found {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		bin, ok := n.(*ast.BinaryExpr)
		if ok && bin.Op == token.EQL && (isNilIdent(bin.X) || isNilIdent(bin.Y)) {
			found = true
			return false
		}
		return true
	})
	return found
}

func isNilIdent(expr ast.Expr) bool {
	ident, ok := ast.Unparen(expr).(*ast.Ident)
	return ok && ident.Name == "nil"
}

// TestContextRootMatcher pins the nil-normalization matcher on small
// sources: the accepted shapes, and the near misses that must be reported.
func TestContextRootMatcher(t *testing.T) {
	const src = `package fake

import (
	"context"
	stdctx "context"
)

type svc struct{}

func normalizeAssign(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background() // ok: assign in if == nil
	}
	return ctx
}

func normalizeCompound(ctx context.Context, force bool) context.Context {
	if force || ctx == nil {
		return stdctx.Background() // ok: return in compound if == nil, other import name
	}
	return ctx
}

func (s *svc) fallback(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background() // ok: final return of a func returning Context
}

func notNilCheck(ctx context.Context) context.Context {
	if ctx != nil {
		ctx = context.Background() // bad: condition is != nil
	}
	return ctx
}

func elseBranch(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	} else {
		ctx = context.Background() // bad: else branch
	}
	return ctx
}

func define() context.Context {
	if x := 1; x == 0 {
		return nil
	}
	ctx := context.Background() // bad: plain root
	return ctx
}

func wrapped(ctx context.Context) context.Context {
	if ctx == nil {
		ctx, _ = context.WithCancel(context.Background()) // bad: argument of another call
	}
	return ctx
}

func otherName(ctx stdctx.Context) stdctx.Context {
	return stdctx.Background() // ok: final return, Context under another import name
}

func earlyReturn(ok bool) context.Context {
	if ok {
		return context.Background() // bad: not final, no nil check
	}
	return nil
}

func twoResults() (context.Context, error) {
	return context.Background(), nil // bad: not a single Context result
}

func lit(ctx context.Context) func() context.Context {
	if ctx == nil {
		return func() context.Context {
			return context.Background() // ok: final return of the literal
		}
	}
	return func() context.Context {
		ctx = context.Background() // bad: the nil check is outside the literal
		return ctx
	}
}

var root = context.Background() // bad: package scope

func funcValue() func() context.Context {
	return context.Background // bad: func value
}

func todo(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.TODO() // bad: TODO is never accepted
	}
	return ctx
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "fake.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := contextRootRefs(fset, file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(src, "\n")
	if len(refs) != 15 {
		t.Fatalf("got %d references, want 15: %+v", len(refs), refs)
	}
	for _, ref := range refs {
		line := lines[ref.Line-1]
		wantOK := strings.Contains(line, "// ok:")
		if !wantOK && !strings.Contains(line, "// bad:") {
			t.Fatalf("line %d has no expectation: %s", ref.Line, line)
		}
		if ref.Structural != wantOK {
			t.Errorf("line %d (%s): structural = %v, want %v: %s", ref.Line, ref.Func, ref.Structural, wantOK, strings.TrimSpace(line))
		}
	}
	funcs := map[string]string{}
	for _, ref := range refs {
		funcs[strings.TrimSpace(lines[ref.Line-1])] = ref.Func
	}
	for marker, want := range map[string]string{
		"final return of a func returning Context": "svc.fallback",
		"bad: package scope":                       "(package scope)",
		"the nil check is outside the literal":     "lit",
	} {
		got := ""
		for line, fn := range funcs {
			if strings.Contains(line, marker) {
				got = fn
			}
		}
		if got != want {
			t.Errorf("%q: func = %q, want %q", marker, got, want)
		}
	}
	if refs[len(refs)-1].Name != "TODO" {
		t.Errorf("last reference = %+v, want TODO", refs[len(refs)-1])
	}

	const dotImport = `package fake

import . "context"

var root = Background()
`
	dotFile, err := parser.ParseFile(fset, "dot.go", dotImport, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := contextRootRefs(fset, dotFile); err == nil {
		t.Error("a dot import of context must be rejected")
	}
}
