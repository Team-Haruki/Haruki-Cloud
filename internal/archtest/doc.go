// Package archtest holds the architecture guards. It has no non-test code.
//
//   - imports_test.go: TestLayerImportRules loads the module's package import
//     graph with `go list` (test imports included) and fails when a package
//     imports across a forbidden layer boundary; exceptions live in
//     allowedEdges with a reason and a prod/test scope, and an unused
//     exception fails. TestLayerRulesMatcher pins the path prefix matcher.
//   - import_alias_test.go: TestPinnedImportAliases pins the local import
//     alias of selected packages (internal/pjsk/sekai must be imported as
//     sekaiapi).
//   - wiring_test.go: only handler/wire.go may import the render composition
//     root among the non-test files of internal/pjsk/handler and
//     internal/pjsk/requestbuilder, and inside wire.go only NewRuntime may
//     take it (parameter and locals, never a field, result or package-level
//     declaration).
//   - election_test.go: no go-redis script is created or kept in a
//     package-level variable under api/**, and api/bot/pjsk declares no
//     election or request guard struct type; the response election lives in
//     internal/bot/election. TestRedisScriptFindingsCatchEveryScriptShape
//     pins the script finder.
//   - config_test.go: only internal/server, config and cmd read config.Cfg,
//     in production and test files alike.
//   - context_roots_test.go: non-test code under api/** and internal/**
//     (except internal/server and internal/archtest) never references
//     context.TODO and references context.Background only as a structural
//     nil normalization, in an allowlisted test-helper package, or in a
//     (file, function) entry of contextRootAllowlist with a reason and an
//     exact count. TestContextRootMatcher pins the matcher.
//
// Every guard with an allowlist fails on a stale entry, and every guard fails
// on a vacuous scan.
package archtest
