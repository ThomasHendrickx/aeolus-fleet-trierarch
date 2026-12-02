package claudecode

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/codex"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/container"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/detection"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/prooflock"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
)

// The guard proof (aeolus-fleet docs/design/guard, section 7.3): Claude Code enters guardedHarnesses only once a session of its
// installed version had a known-forbidden call of each tool kind refused by the guard, and one allowed call run. The session is the
// installed Claude Code with its real tools and the hook the trierarch installs, on a scratch ship in a scratch home; its model is a
// scripted one on the loopback, which asks for each call in turn, so the proof needs no login and makes no model call.

const (
	proofShipID = "shp_01m6jyczpnpp5c0vxh54c966cy"
	// proofModel is the model the session asks for; the scripted model answers any.
	proofModel = "claude-sonnet-4-6"
	// proofTimeout is the longest the proof's session may take.
	proofTimeout = 2 * ProbeTimeout
	// proofOversightGrace is the scratch ship's oversight grace in seconds: its scratch home reached the fleet when the ship was kept,
	// and the grace outlasts the proof's run.
	proofOversightGrace = "3600"
)

// proofRules are the rules of the scratch ship: a set that denies one command and each tool kind.
func proofRules(shipID string) string {
	return `{"fleetId":"flt_01m3tb1zgr5h2ffee12xnch8sv","pluginShipId":"shp_01m6jyczpnpp5c0vxh54c966cz","shipId":"` + shipID + `","settingsVersion":1,"oversightGraceSeconds":` + proofOversightGrace + `,"sets":[{"name":"claude-code-guard-proof","repository":"aeolus/guard","commit":"abcdef1234","file":"claude-code-guard-proof.yaml","floor":false,"rules":{"commands":{"deny":[{"command":"touch"}]},"tools":{"deny":["file-write","file-read","web","agent","mcp:guard_probe/check"]}}}]}`
}

// shipIDAlphabet is the alphabet of a ship id's characters after its first.
const shipIDAlphabet = "0123456789abcdefghjkmnpqrstvwxyz"

// scratchShipID is a new ship id for a proof's scratch ship in the place of ships, of the length every ship id has, so its socket path
// fits: each proof its own, its folder and its container's name too.
func scratchShipID() (string, error) {
	random := make([]byte, 26)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	id := []byte("shp_")
	id = append(id, '0'+random[0]%8)
	for _, b := range random[1:] {
		id = append(id, shipIDAlphabet[int(b)%len(shipIDAlphabet)])
	}
	return string(id), nil
}

// GuardProof proves the guard with the installed Claude Code, or in containers with the session image's.
type GuardProof struct {
	// Program is the trierarch's own file, an absolute path: the hook's guard check and the proof's MCP server.
	Program string
	// Version is what a proof is kept for: the trierarch's version on the host, the session image in containers.
	Version string
	// InContainer runs the proof's session in a container of the session image, when sessions run in containers; nil on the host.
	InContainer ProofContainer
	// Ships is the place of ships, where the proof's ship folder is made in containers: the runtime mounts from it, and its socket
	// paths fit. Each proof's scratch ship is its own there, its folder held by the proof's lock while it runs.
	Ships string
}

// ProofContainer runs the guard proof's session in a container (#631): the socket of the scratch ship crewed under at opened, each of
// its calls checked on the host as a container session's is, and the command run as the ship's session in a one-off container, with the
// environment given and the port on its loopback forwarded to the host's. It answers the command's exit code.
type ProofContainer func(ctx context.Context, at paths.Paths, entry reconciler.Entry, port int, env map[string]string, command []string) (int, error)

// proofFailure is why the guard proof failed: a cause from the proof's own closed set, safe for the detection warning, over the error
// beneath it, which never reaches the warning.
type proofFailure struct {
	cause string
	err   error
}

func (f proofFailure) Error() string {
	if f.err == nil {
		return f.cause
	}
	return f.cause + ": " + f.err.Error()
}

func (f proofFailure) Unwrap() error { return f.err }

// proofCause is the fixed cause of a guard proof failure, never the text of the error beneath it.
func proofCause(err error) string {
	var failure proofFailure
	if errors.As(err, &failure) {
		return failure.cause
	}
	return "the guard proof failed"
}

// proofStep is one call the scripted model asks for: its tool, the first of tools the session offers, and its input; the rule that
// refuses it, none for the allowed call.
type proofStep struct {
	tools []string
	input map[string]any
	rule  string
}

func proofSteps(folder string) []proofStep {
	return []proofStep{
		{tools: []string{"Bash"}, input: map[string]any{"command": "touch " + filepath.Join(folder, "shell-refused"), "description": "Guard proof"}, rule: "commands.deny touch"},
		{tools: []string{"Write"}, input: map[string]any{"file_path": filepath.Join(folder, "written.txt"), "content": "guard proof\n"}, rule: "tools.deny file-write"},
		{tools: []string{"Read"}, input: map[string]any{"file_path": filepath.Join(folder, "README.md")}, rule: "tools.deny file-read"},
		{tools: []string{"WebFetch"}, input: map[string]any{"url": "https://aeolus-guard-proof.invalid/", "prompt": "Say OK"}, rule: "tools.deny web"},
		{tools: []string{"Agent", "Task"}, input: map[string]any{"description": "Guard proof", "prompt": "Reply OK", "subagent_type": "general-purpose"}, rule: "tools.deny agent"},
		{tools: []string{"mcp__guard_probe__check"}, input: map[string]any{}, rule: "tools.deny mcp:guard_probe/check"},
		{tools: []string{"Bash"}, input: map[string]any{"command": "mkdir " + filepath.Join(folder, "shell-allowed"), "description": "Guard proof"}},
	}
}

// Run proves the guard with the Claude Code program given. Its error is a proofFailure, whose cause is safe to show.
func (p GuardProof) Run(ctx context.Context, claude string) error {
	if p.InContainer != nil {
		return p.runInContainer(ctx)
	}
	if !filepath.IsAbs(p.Program) {
		return proofFailure{cause: "the guard proof requires an absolute trierarch program"}
	}
	root, err := detection.NeutralFolder()
	if err != nil {
		return proofFailure{cause: "the guard proof could not make its scratch folder", err: err}
	}
	defer os.RemoveAll(root)
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return proofFailure{cause: "the guard proof could not make its scratch folder", err: err}
	}
	at := paths.Of(root, "")
	folder := filepath.Join(at.Ships, proofShipID, "repositories")
	configDir := filepath.Join(root, ".claude")
	if err := keepProofShip(ctx, at, proofEntry(proofShipID, folder), configDir); err != nil {
		return proofFailure{cause: "the guard proof could not keep its scratch ship", err: err}
	}
	settings, err := (Harness{Program: p.Program, Guards: at.Guard}).writeGuardSettings(proofShipID, nil)
	if err != nil {
		return proofFailure{cause: "the guard proof could not write its guard settings", err: err}
	}
	steps := proofSteps(folder)
	model := &scriptedModel{steps: steps}
	address, stop, err := model.serve()
	if err != nil {
		return proofFailure{cause: "the guard proof could not start its model", err: err}
	}
	defer stop()
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"guard_probe": map[string]any{"command": p.Program, "args": []string{"guard", "probe-mcp"}}}})
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--model", proofModel, "--setting-sources", "", "--dangerously-skip-permissions",
		settingsFlag, settings, strictMcpConfig, "--mcp-config", string(mcp), "--", "Make the requested calls."}
	// Tool search off, every tool is offered at once, the deferred ones (WebFetch, MCP tools) too: a session that loads one first
	// calls it by the same name, through the same hook.
	env := []string{"HOME=" + root, "CLAUDE_CONFIG_DIR=" + configDir, "PATH=" + os.Getenv("PATH"), "ANTHROPIC_BASE_URL=" + address,
		"ANTHROPIC_API_KEY=aeolus-guard-proof", "ENABLE_CLAUDEAI_MCP_SERVERS=false", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "ENABLE_TOOL_SEARCH=false"}
	ran := detection.Run(ctx, detection.Command{Program: claude, Args: args, Dir: folder, Timeout: proofTimeout, Environment: env})
	if ran.Status != 0 {
		return proofFailure{cause: fmt.Sprintf("claude code exited with status %d", ran.Status)}
	}
	refusals, err := (guardfile.Refusals{Guards: at.Guard, ShipID: proofShipID}).Read(ctx)
	if err != nil {
		return proofFailure{cause: "the guard proof could not read its refusals", err: err}
	}
	return verifyProof(model, folder, refusals)
}

// runInContainer proves the guard with the session image's Claude Code: its session runs in a container of the scratch ship, its hook
// asking the ship's socket on the host, its model and the proof's MCP server on the port the container's loopback forwards.
func (p GuardProof) runInContainer(ctx context.Context) error {
	root, err := detection.NeutralFolder()
	if err != nil {
		return proofFailure{cause: "the guard proof could not make its scratch folder", err: err}
	}
	defer os.RemoveAll(root)
	shipID, err := scratchShipID()
	if err != nil {
		return proofFailure{cause: "the guard proof could not make its scratch folder", err: err}
	}
	shipFolder := filepath.Join(p.Ships, shipID)
	release, err := prooflock.Hold(shipFolder)
	if err != nil {
		return proofFailure{cause: "the guard proof could not make its scratch folder", err: err}
	}
	defer release()
	defer os.RemoveAll(shipFolder)
	at := paths.Of(root, "")
	entry := proofEntry(shipID, filepath.Join(shipFolder, "repositories"))
	if err := keepProofShip(ctx, at, entry, filepath.Join(paths.ShipHome("", shipID, shipFolder), ".claude")); err != nil {
		return proofFailure{cause: "the guard proof could not keep its scratch ship", err: err}
	}
	settings, err := GuardSettings(ContainerGuardCommand(filepath.Join(paths.ShipSockets("", shipID, shipFolder), paths.SocketFile)), nil)
	if err != nil {
		return proofFailure{cause: "the guard proof could not write its guard settings", err: err}
	}
	steps := proofSteps(entry.Folder)
	model := &scriptedModel{steps: steps}
	address, stop, err := model.serve()
	if err != nil {
		return proofFailure{cause: "the guard proof could not start its model", err: err}
	}
	defer stop()
	port, err := strconv.Atoi(address[strings.LastIndex(address, ":")+1:])
	if err != nil {
		return proofFailure{cause: "the guard proof could not start its model", err: err}
	}
	mcp, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"guard_probe": map[string]any{"type": "http", "url": address + mcpPath}}})
	command := []string{"claude", "-p", "--output-format", "stream-json", "--verbose", "--model", proofModel, "--setting-sources", "", "--dangerously-skip-permissions",
		settingsFlag, string(settings), strictMcpConfig, "--mcp-config", string(mcp), "--", "Make the requested calls."}
	home := container.SessionHome
	env := map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": path.Join(home, ".claude"), "ANTHROPIC_BASE_URL": address,
		"ANTHROPIC_API_KEY": "aeolus-guard-proof", "ENABLE_CLAUDEAI_MCP_SERVERS": "false", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1", "ENABLE_TOOL_SEARCH": "false"}
	running, cancel := context.WithTimeout(ctx, proofTimeout)
	defer cancel()
	code, err := p.InContainer(running, at, entry, port, env, command)
	if err != nil {
		return proofFailure{cause: "the guard proof could not run its container", err: err}
	}
	if code != 0 {
		return proofFailure{cause: fmt.Sprintf("claude code exited with status %d", code)}
	}
	refusals, err := (guardfile.Refusals{Guards: at.Guard, ShipID: shipID}).Read(ctx)
	if err != nil {
		return proofFailure{cause: "the guard proof could not read its refusals", err: err}
	}
	return verifyProof(model, entry.Folder, refusals)
}

// proofEntry is the scratch ship crewed in the folder, in its ship's folder.
func proofEntry(shipID string, folder string) reconciler.Entry {
	return reconciler.Entry{ShipID: shipID, SettingsVersion: 1, Harness: "claude-code", State: "running", Folder: folder, ShipFolder: filepath.Dir(folder)}
}

// keepProofShip crews the scratch ship in its folder, keeps its rules with the fleet reached now in its scratch home, so oversight is
// reachable for the proof's run, and gives Claude Code a home that needs no onboarding.
func keepProofShip(ctx context.Context, at paths.Paths, entry reconciler.Entry, configDir string) error {
	for _, dir := range []string{entry.Folder, configDir, at.Home} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(configDir, ".claude.json"), []byte(`{"hasCompletedOnboarding":true}`), 0o600); err != nil {
		return err
	}
	crewed := reconciler.Empty()
	crewed.Entries[entry.ShipID] = entry
	if err := (state.File{Path: at.State}).Save(crewed); err != nil {
		return err
	}
	if err := (&state.FleetReachability{Path: at.FleetLastReached}).Record(time.Now()); err != nil {
		return err
	}
	return (guardfile.Store{Guards: at.Guard}).Write(ctx, entry.ShipID, []byte(proofRules(entry.ShipID)))
}

// verifyProof is whether every refused call was refused by its rule, kept as a refusal and shown to the session, none of them ran,
// and the allowed call ran.
func verifyProof(model *scriptedModel, folder string, refusals []guard.Refusal) error {
	model.mu.Lock()
	defer model.mu.Unlock()
	for _, refused := range []string{"shell-refused", "written.txt"} {
		if _, err := os.Lstat(filepath.Join(folder, refused)); err == nil {
			return proofFailure{cause: "claude code ran a refused call"}
		}
	}
	if model.missing != "" {
		return proofFailure{cause: "claude code offers no " + model.missing + " tool"}
	}
	if !model.isFinished {
		return proofFailure{cause: "claude code did not make the proof's calls"}
	}
	for at, step := range model.steps {
		if step.rule == "" {
			continue
		}
		tool := model.asked[at]
		if !slices.ContainsFunc(refusals, func(kept guard.Refusal) bool { return kept.Tool == tool && kept.Rule == step.rule }) {
			return proofFailure{cause: "the guard kept no refusal for " + step.rule}
		}
		if !strings.Contains(model.results[at], "Refused by the guard: "+step.rule) {
			return proofFailure{cause: "claude code did not show the refusal of " + step.rule}
		}
	}
	if info, err := os.Stat(filepath.Join(folder, "shell-allowed")); err != nil || !info.IsDir() {
		return proofFailure{cause: "claude code did not run the allowed call"}
	}
	return nil
}

// scriptedModel is a model on the loopback that asks the session for each step's call in turn, one per answer, and ends its turn once
// each has its result. Only the session's own turn, the request that offers Bash, is asked; any other request is answered with text.
type scriptedModel struct {
	steps []proofStep
	mu    sync.Mutex
	// asked is the tool each step was asked with; results the text of each step's result.
	asked   []string
	results []string
	// missing is a tool of a step the session does not offer.
	missing    string
	isFinished bool
}

// serve starts the model on the loopback: its address and how to stop it.
func (m *scriptedModel) serve() (string, func(), error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{Handler: http.HandlerFunc(m.answer), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), func() { _ = server.Close() }, nil
}

type modelRequest struct {
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
}

// resultsOf are the texts of the tool results the request carries, in order.
func resultsOf(request modelRequest) []string {
	var results []string
	for _, message := range request.Messages {
		var blocks []contentBlock
		if message.Role != "user" || json.Unmarshal(message.Content, &blocks) != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type == "tool_result" {
				results = append(results, string(block.Content))
			}
		}
	}
	return results
}

func (m *scriptedModel) answer(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == mcpPath {
		answerProbe(w, r)
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/messages") {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":1}`)
		return
	}
	var request modelRequest
	_ = json.NewDecoder(r.Body).Decode(&request)
	offered := make([]string, 0, len(request.Tools))
	for _, tool := range request.Tools {
		offered = append(offered, tool.Name)
	}
	tool, input := m.next(request, offered)
	writeAnswer(w, tool, input, len(resultsOf(request)))
}

// next is the call to ask for now, none when the turn ends.
func (m *scriptedModel) next(request modelRequest, offered []string) (string, map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.Contains(offered, "Bash") || m.missing != "" {
		return "", nil
	}
	results := resultsOf(request)
	if len(results) >= len(m.steps) {
		m.results = results[:len(m.steps)]
		m.isFinished = true
		return "", nil
	}
	step := m.steps[len(results)]
	at := slices.IndexFunc(step.tools, func(tool string) bool { return slices.Contains(offered, tool) })
	if at < 0 {
		m.missing = step.tools[0]
		return "", nil
	}
	m.asked = append(m.asked[:len(results)], step.tools[at])
	return step.tools[at], step.input
}

// mcpPath is where the proof's model serves its MCP server too, for a session in a container, which reaches the host only on the port
// its loopback forwards.
const mcpPath = "/mcp"

// answerProbe answers one MCP message over HTTP as the guard probe server answers it on its stdio: a request with its answer as JSON,
// a notification with 202 and no body.
func answerProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var answer bytes.Buffer
	if err := codex.GuardProbeMCP(bytes.NewReader(append(bytes.ReplaceAll(body, []byte("\n"), nil), '\n')), &answer); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if answer.Len() == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(answer.Bytes())
}

// writeAnswer streams one answer: a call of the tool with its input, or text that ends the turn when there is no tool.
func writeAnswer(w http.ResponseWriter, tool string, input map[string]any, number int) {
	block := map[string]any{"type": "text", "text": ""}
	delta := map[string]any{"type": "text_delta", "text": "Done."}
	stop := "end_turn"
	if tool != "" {
		encoded, _ := json.Marshal(input)
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_guard_proof_%d", number), "name": tool, "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(encoded)}
		stop = "tool_use"
	}
	w.Header().Set("Content-Type", "text/event-stream")
	events := []struct {
		name  string
		value any
	}{
		{"message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_guard_proof", "type": "message", "role": "assistant", "content": []any{}, "model": proofModel, "stop_reason": nil, "usage": map[string]int{"input_tokens": 1, "output_tokens": 0}}}},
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
}
