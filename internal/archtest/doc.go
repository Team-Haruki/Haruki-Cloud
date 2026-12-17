// Package archtest holds the architecture guard: a test that loads the
// module's package import graph with `go list` and fails when a package
// imports across a forbidden layer boundary, and a test that pins the local
// import alias of selected packages (internal/pjsk/sekai must be imported as
// sekaiapi). It has no non-test code.
package archtest
