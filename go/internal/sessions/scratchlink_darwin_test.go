package sessions

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A guarded macOS session's ship folder is under ~/.aeolus/trierarch/ships/, so its scratch folder passes
// macOS's 104 bytes for a socket's path; its TMPDIR, the short link, takes a socket there (#731).
func TestAGuardedMacOSSessionBindsAUnixSocketUnderItsTmpdir(t *testing.T) {
	runtime := aRuntime(t)
	// The hold's own socket is under its sessions folder: in /tmp it fits too.
	runtime.Sessions, runtime.ScratchLinks = shortFolder(t, "s"), shortFolder(t, "t")
	shipFolder := filepath.Join(t.TempDir(), strings.Repeat("s", 104), scout)
	socket := filepath.Join("sockets1", "fleet.sock")
	if err := os.MkdirAll(filepath.Join(shipFolder, ".scratch", "sockets1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if listener, err := net.Listen("unix", filepath.Join(shipFolder, ".scratch", socket)); err == nil {
		_ = listener.Close()
		t.Fatal("a socket bound under the scratch folder itself, want its path too long for macOS: the test proves nothing")
	}

	tmpdir := startedInTemp(t, runtime, scout, shipFolder)

	listener, err := net.Listen("unix", filepath.Join(tmpdir, socket))
	if err != nil {
		t.Fatalf("bind a socket under the session's TMPDIR %q: %v", tmpdir, err)
	}
	_ = listener.Close()
}

// shortFolder is a new folder in /tmp, removed after the test.
func shortFolder(t *testing.T, prefix string) string {
	t.Helper()
	folder, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	return folder
}
