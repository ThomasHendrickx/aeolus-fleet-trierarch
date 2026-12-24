package testsocket

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// aLongTMPDIR is longer than a Unix socket path may be: a ship's own folder as TMPDIR is long enough to hit the limit.
func aLongTMPDIR() string {
	return "/tmp/" + strings.Repeat("long-tmpdir-", 12)
}

func TestAListenerBindsUnderALongTMPDIR(t *testing.T) {
	t.Setenv("TMPDIR", aLongTMPDIR())
	listener, err := net.Listen("unix", filepath.Join(Dir(t), "fleet.sock"))
	if err != nil {
		t.Fatalf("listen under a long TMPDIR: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
}

func TestEachCallGivesADirectoryOfItsOwn(t *testing.T) {
	first, second := Dir(t), Dir(t)
	if first == second {
		t.Fatalf("Dir() = %q twice, want two directories", first)
	}
}

func TestTheDirectoryIsRemovedWhenItsTestEnds(t *testing.T) {
	var dir string
	t.Run("inner", func(t *testing.T) {
		dir = Dir(t)
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("Dir() = %q still exists after its test ended (stat error %v), want it removed", dir, err)
	}
}
