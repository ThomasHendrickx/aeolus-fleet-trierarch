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
		"run", "--rm", "-i", "--read-only", "--name", "trierarch-" + scout, "--userns=keep-id:uid=1000,gid=1000", "--network", "none", "--env", SocketTokenVariable,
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

func TestACommandRunsOnceAsTheShipsSessionSeesTheHostWithOnlyThePortGivenOnItsLoopback(t *testing.T) {
	r, _ := aContainerRuntime(t)
	binary, calls, _ := aRecordingBinary(t, "", 3, "0")
	r.Binary, r.Run = binary, nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	folder := filepath.Join(shipFolder, "repositories")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	code, err := r.RunOnce(context.Background(), scout, folder, shipFolder, 43210, map[string]string{"B": "2", "A": "1"}, []string{"claude", "-p"})

	if err != nil || code != 3 {
		t.Fatalf("RunOnce = %d, %v, want the command's exit code", code, err)
	}
	kept := callsOf(t, calls)
	at := slices.IndexFunc(kept, func(call []string) bool { return call[0] == "run" })
	if at < 0 {
		t.Fatalf("calls %q, want the command run", kept)
	}
	home, sockets, temp := filepath.Join(shipFolder, "home"), filepath.Join(shipFolder, "sockets"), filepath.Join(shipFolder, "tmp")
	want := []string{
		"run", "--rm", "--read-only", "--name", "trierarch-" + scout, "--memory-swap", "4g", "--memory", "4g", "--cpus", "2", "--pids-limit", "4096",
		"--userns=keep-id:uid=1000,gid=1000",
		"--volume", folder + ":" + folder, "--volume", home + ":/home/ubuntu", "--volume", sockets + ":" + sockets, "--volume", temp + ":/tmp",
		"--network", "pasta:--no-map-gw,-t,none,-u,none,-T,43210,-U,none",
		"--env", "A=1", "--env", "B=2", "--env", SocketTokenVariable, "--workdir", folder, r.Image, "claude", "-p",
	}
	if !slices.Equal(kept[at], want) {
		t.Fatalf("the command ran as %q, want %q", kept[at], want)
	}
	for _, mounted := range []string{home, sockets, temp} {
		if _, err := os.Stat(mounted); err != nil {
			t.Fatalf("%s: %v, want each folder it mounts made", mounted, err)
		}
	}
}

func TestACommandRunOnceThatDoesNotEndByItsDeadlineIsAnError(t *testing.T) {
	r, _ := aContainerRuntime(t)
	binary, _, _ := aRecordingBinary(t, "", 0, "30")
	r.Binary, r.Run = binary, nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	if _, err := r.RunOnce(ctx, scout, filepath.Join(shipFolder, "repositories"), shipFolder, 43210, nil, []string{"claude"}); err == nil {
		t.Fatal("RunOnce past its deadline answered no error")
	}
}

// aStallingCleanupBinary is a runtime binary on disk whose run ends at once and whose every other call, the kill, remove and list of
// a container's cleanup, stalls for the seconds given.
func aStallingCleanupBinary(t *testing.T, stall string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\n[ \"$1\" = run ] && exit 0\nsleep "+stall+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func TestAHookWhoseContainerCleanupStallsAnswersNoExitCodeSoonAfterItsDeadline(t *testing.T) {
	r, _ := aContainerRuntime(t)
	r.Binary, r.Run = aStallingCleanupBinary(t, "10"), nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, code := r.RunHook(ctx, scout, filepath.Join(shipFolder, "repositories"), shipFolder, "true", nil)

	if took := time.Since(started); code != -1 || took > 3*time.Second {
		t.Fatalf("RunHook = %d after %v, want -1 soon after its deadline whatever its cleanup does", code, took)
	}
}

func TestACommandRunOnceWhoseContainerCleanupStallsIsAnErrorSoonAfterItsDeadline(t *testing.T) {
	r, _ := aContainerRuntime(t)
	r.Binary, r.Run = aStallingCleanupBinary(t, "10"), nil
	shipFolder := filepath.Join(t.TempDir(), scout)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, err := r.RunOnce(ctx, scout, filepath.Join(shipFolder, "repositories"), shipFolder, 43210, nil, []string{"claude"})

	if took := time.Since(started); err == nil || took > 3*time.Second {
		t.Fatalf("RunOnce = %v after %v, want an error soon after its deadline whatever its cleanup does", err, took)
	}
}

func TestOneOffGuardContainersReceiveASocketTokenOnlyWhileRunning(t *testing.T) {
	for _, name := range []string{"self-check", "proof"} {
		t.Run(name, func(t *testing.T) {
			r, _ := aContainerRuntime(t)
			shipFolder := filepath.Join(t.TempDir(), scout)
			binary, calls, _ := aRecordingBinary(t, "", 0, "0")
			r.Binary, r.Run = binary, nil
			tokenFile := filepath.Join(filepath.Dir(binary), "received")
			ready := tokenFile + ".ready"
			reply := tokenFile + ".continue"
			content := readFile(t, binary)
			script := "printf '%s' \"${AEOLUS_SOCKET_TOKEN:-}\" > '" + tokenFile + "'\n" +
				"touch '" + ready + "'\n" +
				"while [ ! -f '" + reply + "' ]; do sleep 0.01; done\n"
			content = strings.Replace(content, "cat >", script+"cat >", 1)
			if err := os.WriteFile(binary, []byte(content), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(SocketTokenVariable, "")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if name == "proof" {
					_, _ = r.RunOnce(ctx, scout, shipFolder, shipFolder, 12345, nil, []string{"true"})
				} else {
					_, _ = r.RunHook(ctx, scout, shipFolder, shipFolder, "true", nil)
				}
			}()
			t.Cleanup(func() { cancel(); <-done })
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				select {
				case <-done:
					t.Fatal("one-off container exited before recording its environment")
				case <-time.After(10 * time.Millisecond):
				}
			}
			token := readFile(t, tokenFile)
			if token == "" || SocketTokenOf(r.Holds.Sessions, scout) != token {
				t.Error("the one-off container's token must match the ship socket's token")
			}
			if token != "" && strings.Contains(readFile(t, calls), token) {
				t.Error("the one-off container's token appears in runtime arguments")
			}
			if err := os.WriteFile(reply, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			<-done
			if SocketTokenOf(r.Holds.Sessions, scout) != "" {
				t.Error("the one-off container's token survived its exit")
			}
		})
	}
}
