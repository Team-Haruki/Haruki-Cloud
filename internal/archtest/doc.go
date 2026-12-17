// Package archtest holds the architecture guard: a test that loads the
// module's package import graph with `go list` and fails when a package
// imports across a forbidden layer boundary. It has no non-test code.
package archtest
