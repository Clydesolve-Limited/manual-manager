package main

// Release version stamping: release builds overwrite main.version at link
// time with -ldflags "-X main.version=<value>" (the Dockerfile does this
// from its VERSION ARG). These tests pin the reported text for the
// unstamped default and for a simulated stamp. The -version flag wiring
// itself (registered as "-version", exit status 0, and returning before the
// template parse, database, and listener) is proven end to end by running
// the built binary, as the release runbook does.

import "testing"

// TestVersionDefault pins the unstamped build: a plain `go build` with no
// ldflags must report exactly "manual-manager dev".
func TestVersionDefault(t *testing.T) {
	if got, want := version, "dev"; got != want {
		t.Errorf("version = %q, want %q", got, want)
	}
	if got, want := versionLine(), "manual-manager dev"; got != want {
		t.Errorf("versionLine() = %q, want %q", got, want)
	}
}

// TestVersionStamped simulates the release stamp (-X main.version=v9.9.9)
// by assigning the package var the linker would set, so no rebuild is
// needed. Tests in this package run sequentially (no t.Parallel), so
// mutating the var is safe.
func TestVersionStamped(t *testing.T) {
	old := version
	version = "v9.9.9"
	t.Cleanup(func() { version = old })

	if got, want := versionLine(), "manual-manager v9.9.9"; got != want {
		t.Errorf("versionLine() = %q, want %q", got, want)
	}
}
