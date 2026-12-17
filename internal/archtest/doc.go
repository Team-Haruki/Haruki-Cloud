// Package archtest holds the architecture guard: a test that loads the
// module's package import graph with `go list` and fails when a package
// imports across a forbidden layer boundary, a test that pins the local
// import alias of selected packages (internal/pjsk/sekai must be imported as
// sekaiapi), and the handler wiring guard (only handler/wire.go may import
// the render composition root, and only NewRuntime may take it), and the
// election placement guard (no Redis scripts under api, no election or
// request guard struct types in api/bot/pjsk), and the config guard (only
// internal/server, config and cmd read config.Cfg). It has no non-test code.
package archtest
