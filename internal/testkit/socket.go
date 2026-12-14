// Package testkit provides test-only helpers shared across packages.
package testkit

import (
	"os"
	"path/filepath"
	"testing"
)

// SocketPath returns a path inside a fresh short directory. macOS enforces
// a 104-byte limit on unix socket paths and t.TempDir() appends long
// per-test directories under the per-user $TMPDIR, so control-socket tests
// must bind from here instead: a short "ck" prefix under os.TempDir()
// (sandbox-friendly) or /tmp when TMPDIR itself is too long.
func SocketPath(t testing.TB, name string) string {
	t.Helper()
	base := os.TempDir()
	if len(base)+len("/ckXXXXXXXX/sess-test.sock") > 100 {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "ck")
	if err != nil {
		t.Fatalf("short socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, name)
}
