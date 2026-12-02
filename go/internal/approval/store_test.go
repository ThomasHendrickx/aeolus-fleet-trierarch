package approval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheFilesKeepAShipsApprovalsInItsGuardFolderAcrossAnotherProcess(t *testing.T) {
	guards := t.TempDir()
	kept := State{OwnerRoot: "person", Grants: []Grant{{Call: aBashCall("npm publish")}}}
	if err := (Files{Guards: guards}).Save(aShipID, kept); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(guards, aShipID, "approvals", "approvals.json")); err != nil {
		t.Fatalf("the approvals are not in the guard folder: %v", err)
	}
	read, err := (Files{Guards: guards}).Load(aShipID)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Grants) != 1 || !read.Grants[0].Call.isSame(aBashCall("npm publish")) || read.OwnerRoot != "person" {
		t.Fatalf("read = %+v, want what was kept", read)
	}
}

func TestTheFilesReadNoApprovalsForAShipWithoutAny(t *testing.T) {
	read, err := (Files{Guards: t.TempDir()}).Load(aShipID)
	if err != nil || len(read.Requests)+len(read.Grants) != 0 {
		t.Fatalf("read = %+v, %v; want none", read, err)
	}
}

func TestTheFilesRemoveAShipsApprovalsAndNothingElseOfItsGuardFolder(t *testing.T) {
	guards := t.TempDir()
	files := Files{Guards: guards}
	if err := files.Save(aShipID, State{Grants: []Grant{{Call: aBashCall("ls")}}}); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(guards, aShipID, "rules.json")
	if err := os.WriteFile(rules, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := files.Remove(aShipID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(guards, aShipID, "approvals")); !os.IsNotExist(err) {
		t.Fatalf("approvals still there: %v", err)
	}
	if _, err := os.Stat(rules); err != nil {
		t.Fatalf("the guard's rules went too: %v", err)
	}
}

func TestTheFilesRefuseAnInvalidShipID(t *testing.T) {
	if err := (Files{Guards: t.TempDir()}).Save("../elsewhere", State{}); err == nil {
		t.Fatal("saved under an invalid ship id")
	}
}

func TestOnlyTheOwnerReadsTheApprovals(t *testing.T) {
	guards := t.TempDir()
	if err := (Files{Guards: guards}).Save(aShipID, State{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(guards, aShipID, "approvals"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("mode = %v, want 0700", info.Mode().Perm())
	}
}
