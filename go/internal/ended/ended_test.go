package ended

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteReportsDirectoryFailure(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "ended"), []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	err := Write(home, "ship", End{})
	if err == nil || !strings.Contains(err.Error(), "create ended directory") {
		t.Fatalf("Write(%q, ship) error = %v, want contextual directory error", home, err)
	}
}

func TestAGivenBackEndIsKeptApartFromTheShipsLastEndReadableByItsUserAlone(t *testing.T) {
	home := t.TempDir()

	if err := WriteGivenBack(home, "shp_scout", End{ExitReason: "no activity within a minute of its start"}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(home, "given-back", "shp_scout.json")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 || GivenBackPath(home, "shp_scout") != path {
		t.Fatalf("stat %s = %v, %v; GivenBackPath = %q, want a file of mode 600 there", path, info, err, GivenBackPath(home, "shp_scout"))
	}
	if err := Remove(home, "shp_scout"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the given-back end went with the ship's last end: %v", err)
	}
}

func TestOnlyTheNewestGivenBackEndsAreKept(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, "given-back")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range KeptGivenBack {
		older := filepath.Join(folder, "shp_old"+strings.Repeat("x", i)+".json")
		if err := os.WriteFile(older, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-time.Duration(KeptGivenBack-i) * time.Hour)
		if err := os.Chtimes(older, at, at); err != nil {
			t.Fatal(err)
		}
	}

	if err := WriteGivenBack(home, "shp_scout", End{}); err != nil {
		t.Fatal(err)
	}

	left, _ := os.ReadDir(folder)
	_, newest := os.Stat(filepath.Join(folder, "shp_scout.json"))
	_, oldest := os.Stat(filepath.Join(folder, "shp_old.json"))
	if len(left) != KeptGivenBack || newest != nil || oldest == nil {
		t.Fatalf("%d kept, newest %v, oldest %v, want %d with the newest and without the oldest", len(left), newest, oldest, KeptGivenBack)
	}
}
