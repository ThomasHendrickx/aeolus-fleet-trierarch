package container

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// aRecordingBinary is a runtime binary on disk that keeps the words of each call, one per line and a blank line after each, and the
// stdin of its run; it answers its run with the stderr and exit code given, after sleeping the seconds given.
func aRecordingBinary(t *testing.T, stderr string, code int, sleep string) (binary string, calls string, stdin string) {
	t.Helper()
	folder := t.TempDir()
	binary, calls, stdin = filepath.Join(folder, "podman"), filepath.Join(folder, "calls"), filepath.Join(folder, "stdin")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + calls + "'\necho >> '" + calls + "'\n" +
		"[ \"$1\" = run ] || exit 0\ncat > '" + stdin + "'\nsleep " + sleep + "\nprintf '%s' '" + stderr + "' >&2\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary, calls, stdin
}

// callsOf are the calls the recording binary kept, each as its words.
func callsOf(t *testing.T, file string) [][]string {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	for _, call := range strings.Split(strings.TrimSuffix(string(text), "\n\n"), "\n\n") {
		calls = append(calls, strings.Split(call, "\n"))
	}
	return calls
}

func TestAHookRunsWithTheShellInAContainerOfItsShipThatSeesOnlyItsSocketsTheCallOnItsStdin(t *testing.T) {
	r, _ := aContainerRuntime(t)
	binary, calls, stdin := aRecordingBinary(t, "Refused by the guard: protected: /home/ubuntu/.claude/settings.json.", 2, "0")
	r.Binary, r.Run = binary, nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	folder := filepath.Join(shipFolder, "repositories")
	sockets := filepath.Join(shipFolder, "sockets")

	stderr, code := r.RunHook(context.Background(), scout, folder, shipFolder, "curl --unix-socket x || exit 2", []byte(`{"tool_name":"Write"}`))

	if code != 2 || stderr != "Refused by the guard: protected: /home/ubuntu/.claude/settings.json." {
		t.Fatalf("RunHook = %q, %d, want the hook's stderr and exit code", stderr, code)
	}
	if read, err := os.ReadFile(stdin); err != nil || string(read) != `{"tool_name":"Write"}` {
		t.Fatalf("the hook read %q, %v, want the call", read, err)
	}
	kept := callsOf(t, calls)
	at := slices.IndexFunc(kept, func(call []string) bool { return call[0] == "run" })
	if at < 0 {
		t.Fatalf("calls %q, want the hook run", kept)
	}
	run := kept[at]
	want := []string{
		"run", "--rm", "-i", "--read-only", "--name", "trierarch-" + scout, "--userns=keep-id:uid=1000,gid=1000", "--network", "none",
		"--volume", sockets + ":" + sockets, "--entrypoint", "/bin/sh", r.Image, "-c", "curl --unix-socket x || exit 2",
	}
	if !slices.Equal(run, want) {
		t.Fatalf("the hook ran as %q, want %q", run, want)
	}
	// Its ship's socket answers a process of the container named as its session's; a container left of that name is gone first.
	if !slices.ContainsFunc(kept[:at], func(call []string) bool { return slices.Equal(call, []string{"rm", "--force", "trierarch-" + scout}) }) {
		t.Fatalf("calls %q, want the ship's container removed before the hook runs", kept)
	}
}

func TestAHookThatDoesNotEndByItsDeadlineAnswersNoExitCode(t *testing.T) {
	r, _ := aContainerRuntime(t)
	binary, _, _ := aRecordingBinary(t, "", 0, "30")
	r.Binary, r.Run = binary, nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, code := r.RunHook(ctx, scout, filepath.Join(shipFolder, "repositories"), shipFolder, "true", nil)

	if code != -1 || time.Since(started) > 10*time.Second {
		t.Fatalf("RunHook = %d after %v, want -1 soon after its deadline", code, time.Since(started))
	}
}
