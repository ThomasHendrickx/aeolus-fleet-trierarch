package hold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/testsocket"
)

// TestMain lets this test binary be the trierarch program a hold is started as, `<binary> hold ...`, and a caller of a hold's socket, `<binary> call <socket> <answer file>`.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hold" {
		os.Exit(Main(os.Args[2:], "1.2.3", os.Environ()))
	}
	if len(os.Args) > 3 && os.Args[1] == "call" {
		answer, err := Call(os.Args[2], Request{Call: "state"}, 2*time.Second)
		text, _ := json.Marshal(answer)
		if err != nil {
			text = []byte(err.Error())
		}
		_ = os.WriteFile(os.Args[3], text, 0o600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// aHoldProcess starts a hold as the trierarch does, a process of its own running this test binary as `hold`, and waits until it answers.
func aHoldProcess(t *testing.T, script string) (Files, *exec.Cmd) {
	t.Helper()
	return aHoldProcessOf(t, testsocket.Dir(t), ship, script)
}

// aHoldProcessOf starts the ship's hold in the sessions folder; its harness finds the hold's socket in SOCKET and this test binary in CALLER.
func aHoldProcessOf(t *testing.T, sessions string, shipID string, script string) (Files, *exec.Cmd) {
	t.Helper()
	files := FilesOf(sessions, shipID)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	command := exec.Command(program, "hold", shipID, "--sessions", sessions, "--folder", folder, "--harness", "claude-code", "--env", "CALLER="+program, "--env", "SOCKET="+files.Socket, "--", "sh", "-c", script)
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = command.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = command.Process.Kill()
		}
	})
	eventually(t, "the hold answering", func() bool {
		answer, err := Call(files.Socket, Request{Call: "state"}, time.Second)
		return err == nil && answer.IsOK
	})
	return files, command
}

// isGone holds once no process has the pid, or only a zombie, as ps says it on Linux and macOS alike, which has no /proc.
func isGone(pid string) bool {
	state, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
	return err != nil || strings.HasPrefix(strings.TrimSpace(string(state)), "Z")
}

func TestAHoldKilledWithNoChanceToStopStillEndsItsHarnessAndWhatItStarted(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pids")
	_, hold := aHoldProcess(t, `sleep 300 & echo "$$ $!" > `+marker+`; wait`)
	eventually(t, "the harness's pids", func() bool { return len(strings.Fields(read(marker))) == 2 })

	if err := hold.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}

	for _, pid := range strings.Fields(read(marker)) {
		eventually(t, "process "+pid+" ended", func() bool { return isGone(pid) })
	}
}

func TestTheGuardIsAProcessOfItsOwnAndNoNodeScript(t *testing.T) {
	files, hold := aHoldProcess(t, `while read -r line; do :; done`)

	guards := childrenOf(t, hold.Process.Pid)
	program, _ := os.Executable()

	found := false
	for _, pid := range guards {
		line, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
		if err == nil && strings.HasPrefix(strings.TrimSpace(string(line)), program+" hold --guard") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no `%s hold --guard` among the children of the hold %d (%s)", program, hold.Process.Pid, files.Folder)
	}
}

// childrenOf is every process whose parent is the pid, as ps lists them.
func childrenOf(t *testing.T, pid int) []int {
	t.Helper()
	listed, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		t.Fatalf("ps -A -o pid=,ppid=: %v", err)
	}
	var children []int
	for _, line := range strings.Split(string(listed), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != strconv.Itoa(pid) {
			continue
		}
		if child, err := strconv.Atoi(fields[0]); err == nil {
			children = append(children, child)
		}
	}
	return children
}

func TestTheHoldAnswersTheTrierarch(t *testing.T) {
	files, _ := aHoldProcess(t, `while read -r line; do :; done`)

	answer, err := Call(files.Socket, Request{Call: "state"}, time.Second)

	if err != nil || !answer.IsOK {
		t.Fatalf("state from the trierarch = %+v %v, want ok", answer, err)
	}
}

func TestTheHoldRefusesItsOwnSession(t *testing.T) {
	answered := filepath.Join(t.TempDir(), "answer")
	aHoldProcess(t, `"$CALLER" call "$SOCKET" `+answered+`; while read -r line; do :; done`)

	eventually(t, "the session's call answered", func() bool { return read(answered) != "" })

	if got := read(answered); !strings.Contains(got, Refused) {
		t.Fatalf("the session's own call = %s, want %q", got, Refused)
	}
}

func TestTheHoldRefusesAnotherShipsSession(t *testing.T) {
	sessions := testsocket.Dir(t)
	scout, _ := aHoldProcessOf(t, sessions, ship, `while read -r line; do :; done`)
	answered := filepath.Join(t.TempDir(), "answer")

	aHoldProcessOf(t, sessions, "shp_01m6jyczpnpp5c0vxh54c966cz", `"$CALLER" call `+scout.Socket+` `+answered+`; while read -r line; do :; done`)

	eventually(t, "the other session's call answered", func() bool { return read(answered) != "" })
	if got := read(answered); !strings.Contains(got, Refused) {
		t.Fatalf("another ship's session's call = %s, want %q", got, Refused)
	}
}

func TestTheHoldRefusesAProcessAnotherShipsSessionForkedOnceItIsReparented(t *testing.T) {
	sessions := testsocket.Dir(t)
	scout, _ := aHoldProcessOf(t, sessions, ship, `while read -r line; do :; done`)
	answered := filepath.Join(t.TempDir(), "answer")

	// The subshell ends at once, so the process it forked calls once its parent is gone.
	aHoldProcessOf(t, sessions, "shp_01m6jyczpnpp5c0vxh54c966cz", `( (sleep 1; "$CALLER" call `+scout.Socket+` `+answered+`) & ); while read -r line; do :; done`)

	eventually(t, "the reparented process's call answered", func() bool { return read(answered) != "" })
	if got := read(answered); !strings.Contains(got, Refused) {
		t.Fatalf("a reparented process of another ship's session called = %s, want %q", got, Refused)
	}
}

// A process that deliberately leaves its session's process session (setsid) and is reparented is answered: no refusal list tells it from the trierarch, and a container is the isolation against it (#196, #174).
func TestTheHoldAnswersAProcessThatLeftAnotherShipsSessionByItsOwnSetsidOnceItIsReparented(t *testing.T) {
	sessions := testsocket.Dir(t)
	scout, _ := aHoldProcessOf(t, sessions, ship, `while read -r line; do :; done`)
	answered := filepath.Join(t.TempDir(), "answer")
	reparented := answered + ".parent"
	failed := answered + ".error"
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("caller reparenting: %q; caller error: %s", read(reparented), read(failed))
		}
	})

	// Fork in perl so the child knows its original parent even if that parent
	// exits before the child runs. macOS has no setsid command.
	aHoldProcessOf(t, sessions, "shp_01m6jyczpnpp5c0vxh54c966cz", `perl -MPOSIX -e '
my $parent = $$;
defined(my $child = fork()) or die "fork: $!";
exit 0 if $child;
defined(POSIX::setsid()) or die "setsid: $!";
$SIG{ALRM} = sub { die "parent $parent did not exit\n" };
alarm 5;
select undef, undef, undef, 0.01 while getppid() == $parent;
alarm 0;
open my $ready, ">", shift @ARGV or die "record reparenting: $!";
print $ready "$parent ".getppid();
close $ready or die "close reparenting record: $!";
exec @ARGV;
die "exec caller: $!";
' `+reparented+` "$CALLER" call `+scout.Socket+` `+answered+` 2> `+failed+`; while read -r line; do :; done`)

	eventually(t, "the caller reparented or failed", func() bool { return read(reparented) != "" || read(failed) != "" })
	if failure := read(failed); failure != "" {
		t.Fatalf("prepare the reparented caller: %s", failure)
	}
	parents := strings.Fields(read(reparented))
	if len(parents) != 2 || parents[0] == parents[1] {
		t.Fatalf("caller parent before and after reparenting = %q, want two different pids", read(reparented))
	}
	eventually(t, "the call of the process that left its session answered", func() bool { return read(answered) != "" || read(failed) != "" })
	if got := read(answered); !strings.Contains(got, `"isOk":true`) {
		t.Fatalf("a reparented process that left another ship's session called = %s, error = %s, want it answered", got, read(failed))
	}
}

func TestTheGuardLeavesAGroupWhoseIdAnotherProcessNowHasAndEndsTheHoldsOwn(t *testing.T) {
	other := exec.Command("sleep", "300")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	own := exec.Command("sleep", "300")
	own.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	for _, command := range []*exec.Cmd{other, own} {
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		defer func(command *exec.Cmd) { _ = command.Process.Kill(); _ = command.Wait() }(command)
	}
	// The hold recorded another process under the id the other group now has: that group is not the hold's.
	lines := strconv.Itoa(other.Process.Pid) + " Thu_Jan_1_00:00:00_1970\n" + strconv.Itoa(own.Process.Pid) + " " + startOf(own.Process.Pid) + "\n"

	// A process of its own, as it runs: the guard ignores the signals a session may send, and the tests' children would inherit that.
	program, _ := os.Executable()
	guard := exec.Command(program, "hold", "--guard")
	guard.Stdin = strings.NewReader(lines)
	if err := guard.Run(); err != nil {
		t.Fatal(err)
	}

	ownEnded := make(chan error, 1)
	go func() { ownEnded <- own.Wait() }()
	select {
	case <-ownEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("the hold's own group was not ended")
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("the group with a reused id was signalled: %v", err)
	}
}
