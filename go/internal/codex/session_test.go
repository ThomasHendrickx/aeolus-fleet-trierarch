package codex

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAStartIsCodexExecWithTheFlagsTheJSONEventsNoNativePromptsNoChatGPTAppsAndThePromptLast(t *testing.T) {
	for _, test := range []struct {
		name         string
		isFirstStart bool
		want         []string
	}{
		{"a first start", true, []string{"codex", "exec", "-m", "gpt-5.6-terra", "--json", "--config=tools.experimental_request_user_input.enabled=false", "--config=features.apps=false", "--config=approval_policy=never", "--", "--look"}},
		{"a restart, on the folder's last conversation", false, []string{"codex", "exec", "resume", "--last", "-m", "gpt-5.6-terra", "--json", "--config=tools.experimental_request_user_input.enabled=false", "--config=features.apps=false", "--config=approval_policy=never", "--", "--look"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := CommandLine([]string{"-m", "gpt-5.6-terra", "--no-daemon"}, "--look", test.isFirstStart)

			if !slices.Equal(got, test.want) {
				t.Fatalf("CommandLine = %q, want %q", got, test.want)
			}
		})
	}
}

// logs are events captured from `codex exec --json`, kept in testdata.
func logs(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join("testdata", name)
}

func TestWhyAStartFailedIsTheMessageOfCodexsLastErrorEvent(t *testing.T) {
	events := filepath.Join(t.TempDir(), "events.jsonl")
	text := `{"type":"thread.started","thread_id":"t-1"}` + "\n" + `{"type":"error","message":"stream disconnected"}` + "\n" + `{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized"}}` + "\n"
	if err := os.WriteFile(events, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, want := ErrorIn(events), "unexpected status 401 Unauthorized"; got != want {
		t.Fatalf("ErrorIn = %q, want %q", got, want)
	}
}

func TestAnAPIErrorCodexPassesOnIsSaidByItsOwnMessage(t *testing.T) {
	if got, want := ErrorIn(logs(t, "codex-events-refused.jsonl")), "The 'gpt-nonexistent-9' model is not supported when using Codex with a ChatGPT account."; got != want {
		t.Fatalf("ErrorIn = %q, want %q", got, want)
	}
}

func TestATurnThatAnsweredSaysNoError(t *testing.T) {
	if got := ErrorIn(logs(t, "codex-events-answered.jsonl")); got != "" {
		t.Fatalf("ErrorIn = %q, want none", got)
	}
}

func TestCodexErrorReaderAcrossRotation(t *testing.T) {
	for _, test := range []struct{ name, active, want string }{
		{"retains the failure", `{"type":"thread.started"}`, "launch failed"},
		{"clears the failure after success", `{"type":"turn.completed"}`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(path+".1", []byte(`{"type":"error","message":"launch failed"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(test.active+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := ErrorIn(path); got != test.want {
				t.Fatalf("ErrorIn = %q, want %q", got, test.want)
			}
		})
	}
}

func TestAStartThatWroteNoErrorEventIsCausedByTheErrorCodexWroteOnStderr(t *testing.T) {
	cases := map[string]struct {
		events string
		want   string
	}{
		"an error on stderr": {
			`{"type":"aeolus.stderr","line":"Reading additional input from stdin..."}` + "\n" + `{"type":"aeolus.stderr","line":"Error loading config.toml: unknown field"}` + "\n",
			"Error loading config.toml: unknown field",
		},
		"only notes on stderr": {
			`{"type":"aeolus.stderr","line":"Reading additional input from stdin..."}` + "\n",
			"",
		},
		"an error event after it": {
			`{"type":"aeolus.stderr","line":"Error: first"}` + "\n" + `{"type":"error","message":"Reconnecting... 1/5 (stream disconnected before completion: idle timeout waiting for SSE)"}` + "\n",
			"Reconnecting... 1/5 (stream disconnected before completion: idle timeout waiting for SSE)",
		},
		"a completed turn after it": {
			`{"type":"aeolus.stderr","line":"Error: first"}` + "\n" + `{"type":"turn.completed"}` + "\n",
			"",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			events := filepath.Join(t.TempDir(), "events.jsonl")
			if err := os.WriteFile(events, []byte(c.events), 0o600); err != nil {
				t.Fatal(err)
			}

			if got := ErrorIn(events); got != c.want {
				t.Fatalf("ErrorIn(%q) = %q, want %q", c.events, got, c.want)
			}
		})
	}
}
