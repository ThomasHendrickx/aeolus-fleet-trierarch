package claudecode

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestContainerGuardHookAuthenticatesOverTheSocketAndPreservesTheCall(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "guard-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "guard.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	const token = "test-socket-credential"
	const call = "{\n  \"tool_name\": \"Write\"\n}\n"
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/guard/check" || err != nil || string(body) != call {
			http.Error(w, "unexpected guard request", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Aeolus-Socket-Token") != token {
			http.Error(w, "missing or incorrect socket token", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	command := ContainerGuardCommand(socket)
	if strings.Contains(command, token) {
		t.Fatal("the hook command contains the socket token")
	}
	run := exec.Command("sh", "-c", command)
	run.Env = append(run.Environ(), "AEOLUS_SOCKET_TOKEN="+token)
	run.Stdin = strings.NewReader(call)
	if output, err := run.CombinedOutput(); err != nil {
		t.Fatalf("the guard hook failed: %v, %s", err, output)
	}
}
