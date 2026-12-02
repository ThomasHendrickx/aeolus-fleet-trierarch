package permissions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Socket is the private channel in the proxy's folder, never mounted into sessions.
const Socket = "permissions.sock"

// callTimeout bounds one call: the check answers at once from local state.
const callTimeout = 10 * time.Second

// Listen serves the approval check in the trierarch. Authorization is bound to a running session and its permission server; the proxy
// never receives a crew token.
func Listen(path string, authorized func(string, string) bool, check Checker) (*Channel, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ship := strings.TrimPrefix(r.URL.Path, "/")
		token, hasBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.Method != http.MethodPost || !hasBearer || !authorized(ship, token) {
			http.Error(w, "not a running permission session", http.StatusForbidden)
			return
		}
		var input Request
		if json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&input) != nil {
			http.Error(w, "invalid permission call", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(decide(r.Context(), check, ship, input))
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: callTimeout}
	go func() { _ = server.Serve(listener) }()
	return &Channel{server: server}, nil
}

// Channel is the private channel's server.
type Channel struct{ server *http.Server }

// Close stops serving.
func (c *Channel) Close() error { return c.server.Close() }

// Client hands a permission call to the trierarch over the private channel.
type Client struct {
	Socket string
	Token  string
}

// Ask carries the whole call over the private channel and answers the check's decision; it denies when the check cannot be reached.
func (c Client) Ask(ctx context.Context, ship string, input Request) Decision {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", c.Socket)
	}}
	defer transport.CloseIdleConnections()
	failure := Decision{Behavior: "deny", Message: unreachable}
	text, err := json.Marshal(input)
	if err != nil {
		return failure
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://trierarch/"+ship, bytes.NewReader(text))
	if err != nil {
		return failure
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	answer, err := (&http.Client{Transport: transport, Timeout: callTimeout}).Do(request)
	if err != nil {
		return failure
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return failure
	}
	var decision Decision
	if json.NewDecoder(io.LimitReader(answer.Body, 8<<20)).Decode(&decision) != nil || (decision.Behavior != "deny" && decision.Behavior != "allow") {
		return failure
	}
	return decision
}
