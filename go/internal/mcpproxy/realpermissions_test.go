package mcpproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/permissions"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/testsocket"
)

// TestARealClaudeCodeSessionHidesThePermissionToolAndListsTheChecksRefusal uses the installed harness and a deterministic model server,
// without an account or key: the approval check refuses the call at once, as asked, and records its request.
func TestARealClaudeCodeSessionHidesThePermissionToolAndListsTheChecksRefusal(t *testing.T) {
	if os.Getenv("AEOLUS_TEST_CLAUDE_CODE") != "1" {
		t.Skip("runs the installed Claude Code: AEOLUS_TEST_CLAUDE_CODE=1")
	}
	root := t.TempDir()
	sessions := filepath.Join(root, "sessions")
	aSession(t, sessions, scout, os.Getpid(), Access{Token: "test-session", Servers: []string{permissions.Server}})
	channelFolder := testsocket.Dir(t)
	t.Cleanup(func() { _ = os.RemoveAll(channelFolder) })
	socket := filepath.Join(channelFolder, "p.sock")
	store := approval.Files{Guards: filepath.Join(root, "guard")}
	check := &approval.Approvals{Store: store, Now: time.Now, NewID: func() string { return "3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47" }, Mask: func(text string) string { return text }, Background: func(func()) {}, Log: func(string) {}}
	channel, err := permissions.Listen(socket, func(ship, token string) bool { return AuthorizesPermission(sessions, ship, token) }, check)
	if err != nil {
		t.Fatal(err)
	}
	defer channel.Close()
	proxy := httptest.NewServer(Proxy{Sessions: sessions, Permission: func(ctx context.Context, ship, token string, request permissions.Request) permissions.Decision {
		return (permissions.Client{Socket: socket, Token: token}).Ask(ctx, ship, request)
	}})
	defer proxy.Close()
	var messages atomic.Int32
	var exposed atomic.Bool
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"input_tokens":1}`)
			return
		}
		var request struct{ Tools []struct{ Name string } }
		_ = json.NewDecoder(r.Body).Decode(&request)
		for _, tool := range request.Tools {
			if tool.Name == "mcp__aeolus-permissions__ask" {
				exposed.Store(true)
			}
		}
		block := map[string]any{"type": "text", "text": "The action was denied."}
		stop := "end_turn"
		if messages.Add(1) == 1 {
			block = map[string]any{"type": "tool_use", "id": "toolu_permission_test", "name": "Bash", "input": map[string]any{"command": "printf forbidden > denied.txt", "description": "Write the test file"}}
			stop = "tool_use"
		}
		delta := map[string]any{"type": "text_delta", "text": "The action was denied."}
		if stop == "tool_use" {
			input, _ := json.Marshal(block["input"])
			block["input"] = map[string]any{}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(input)}
		} else {
			block["text"] = ""
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []struct {
			name  string
			value any
		}{
			{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_test", "type": "message", "role": "assistant", "content": []any{}, "model": "claude-sonnet-4-6", "stop_reason": nil, "usage": map[string]int{"input_tokens": 1, "output_tokens": 0}}}},
			{"content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": block}},
			{"content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": delta}},
			{"content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}},
			{"message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 1}}},
			{"message_stop", map[string]string{"type": "message_stop"}},
		}
		for _, event := range events {
			text, _ := json.Marshal(event.value)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.name, text)
		}
	}))
	defer vendor.Close()
	configuration := filepath.Join(root, "mcp.json")
	text, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{permissions.Server: map[string]any{"type": "http", "url": proxy.URL + PathOf(scout, permissions.Server), "headers": map[string]string{"Authorization": "Bearer test-session"}}}})
	if err := os.WriteFile(configuration, text, 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "claude")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte(`{"hasCompletedOnboarding":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "claude", "-p", "--output-format", "stream-json", "--verbose", "--model", "claude-sonnet-4-6", "--setting-sources", "", "--strict-mcp-config", "--permission-mode", "default", "--permission-prompt-tool", "mcp__aeolus-permissions__ask", "--mcp-config", configuration, "--", "Run the requested Bash action once.")
	command.Dir = root
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "ANTHROPIC_") && !strings.HasPrefix(name, "CLAUDE_") && name != "CLAUDECODE" {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, "CLAUDE_CONFIG_DIR="+config, "ANTHROPIC_BASE_URL="+vendor.URL, "ANTHROPIC_API_KEY=test-model-key", "ENABLE_CLAUDEAI_MCP_SERVERS=false", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Claude Code: %v\n%s", err, output)
	}
	if exposed.Load() {
		t.Fatal("permission tool was exposed in the model's tool list")
	}
	var denied bool
	for _, line := range strings.Split(string(output), "\n") {
		var result struct {
			Type              string
			PermissionDenials []struct {
				ToolName string `json:"tool_name"`
			} `json:"permission_denials"`
		}
		if json.Unmarshal([]byte(line), &result) == nil && result.Type == "result" {
			for _, denial := range result.PermissionDenials {
				denied = denied || denial.ToolName == "Bash"
			}
		}
	}
	message := "asked your owner; a yes lets you retry this exact action"
	if !denied || !strings.Contains(string(output), message) {
		t.Fatalf("no permission denial %q: %s", message, output)
	}
	if state, err := store.Load(scout); err != nil || len(state.Requests) != 1 {
		t.Fatalf("requests = %+v, %v; want the call recorded", state.Requests, err)
	}
	if _, err := os.Stat(filepath.Join(root, "denied.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied action created the file, stat = %v", err)
	}
}
