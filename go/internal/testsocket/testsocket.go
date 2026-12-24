// Package testsocket gives tests a directory for their Unix socket files.
package testsocket

import (
	"os"
	"testing"
)

// Dir makes a directory of its own under /tmp for the test's Unix socket files, removed when the test ends. A socket path may
// hold at most 103 bytes on macOS and 107 on Linux, and TMPDIR is often longer than that, so the default temporary directory does not serve.
func Dir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "aeolus-socket-")
	if err != nil {
		t.Fatalf("make a socket directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
