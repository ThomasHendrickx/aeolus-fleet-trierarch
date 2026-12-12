// Package shipsocket is the socket of each ship the trierarch crews
// (decision 0026): a session holds no fleet credential, so its fleet calls
// come over a Unix socket of its ship's own, `<root>/<ship id>/fleet.sock`,
// in a folder only the trierarch's user opens. The trierarch adds the ship's
// crew token, read at each call so a new crew reaches the same socket, and
// forwards the call unchanged, a put's file streamed as it arrives; the fleet's answer goes back unchanged as it arrives (a stream too, with no timeout on the whole call), a 503
// included. It answers only a caller the caller check allows, and checks
// only the path (the ship API, the fleet API and the ship protocol, never
// register or deregister) and the size of a call other than a put: core decides each fleet call by the
// ship's scopes and reach (decision 0057). It logs one line per call, with
// a refusal's code and reason but no other body fields. It queues nothing: when the fleet gives no answer, the session
// gets none either.
package shipsocket

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/peer"
)

// MaxBytes is the most a call's body may hold: a 256 KB payload with the JSON around it (aeolus-fleet decision 0006).
const MaxBytes = 320 * 1024

// putMedia is the one call whose body is a file's bytes (aeolus-fleet decision 0076): streamed to the fleet, never read whole here,
// so it takes no bound of its own and the fleet refuses a file over its limit by the length the call states.
const putMedia = "/api/v1/ship/putMedia"

// socketTokenHeader is where a session states its socket token on a call (#729).
const socketTokenHeader = "Aeolus-Socket-Token"

// forwardedHeaders are what a call states besides its body and type: a put's key and name.
var forwardedHeaders = []string{"Idempotency-Key", "Aeolus-Media-Name"}

// protocol is the ship protocol, which a session reads at each start (`aeolus-fleet.sh protocol`).
const protocol = "/api/v1/openapi.json"

// forwardedCall is one word under the ship API or the fleet API: `/api/v1/ship/send`, `/api/v1/fleet/commission`.
var forwardedCall = regexp.MustCompile(`^/api/v1/(?:ship|fleet)/([A-Za-z]+)$`)

// crewCalls make or end a crew: only the trierarch makes them, never a session.
var crewCalls = map[string]bool{"register": true, "deregister": true}

type Options struct {
	Root     string
	FleetURL string
	// CrewTokenOf is the ship's crew token as the state holds it now.
	CrewTokenOf func(shipID string) string
	// MayCall is whether the process at the other end of a connection may call the ship's socket.
	MayCall func(shipID string, pid int) bool
	// SocketTokenOf is the socket token the ship's running session holds, empty when it holds none (#729): a session in a container
	// in a VM resolves to no process of the host, so it states its socket token instead. Nil takes none.
	SocketTokenOf func(shipID string) string
	// GuardCheck checks one tool call of the ship's session on the host (guard check over the socket, #631); nil refuses every call.
	GuardCheck func(ctx context.Context, shipID string, input io.ReadCloser) guard.Answer
	// GuardDeadline bounds a guard check over the socket; zero is the guard's own deadline.
	GuardDeadline time.Duration
	Log           func(line string)
}

type open struct {
	server   *http.Server
	listener net.Listener
	path     string
}

// Sockets are the ships' sockets this trierarch has open.
type Sockets struct {
	options Options
	client  *http.Client
	mutex   sync.Mutex
	servers map[string]open
}

func New(options Options) *Sockets {
	return &Sockets{options: options, client: &http.Client{}, servers: map[string]open{}}
}

type connectionKey struct{}

// Open opens the ship's socket in the sockets folder of its ship's folder, or for a ship crewed before the ship folders (none) in its
// folder under the root, or keeps the one open; answers its path.
func (s *Sockets) Open(shipID string, shipFolder string) (string, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if opened, ok := s.servers[shipID]; ok {
		return opened.path, nil
	}
	folder := paths.ShipSockets(s.options.Root, shipID, shipFolder)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(folder, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(folder, paths.SocketFile)
	// A socket file left by a trierarch that stopped: nothing listens on it any more.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return "", fmt.Errorf("open the socket of %s: %w", shipID, err)
	}
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.handle(shipID, w, r) }),
		ConnContext: func(ctx context.Context, connection net.Conn) context.Context {
			return context.WithValue(ctx, connectionKey{}, connection)
		},
	}
	go func() { _ = server.Serve(listener) }()
	s.servers[shipID] = open{server: server, listener: listener, path: path}
	return path, nil
}

// Close closes the ship's socket and removes its file: a call then gets no answer. The folder of a ship crewed before the ship folders
// goes with it, as nothing else is in it; a ship's folder goes with the ship.
func (s *Sockets) Close(shipID string, shipFolder string) {
	s.mutex.Lock()
	opened, ok := s.servers[shipID]
	delete(s.servers, shipID)
	s.mutex.Unlock()
	if ok {
		_ = opened.server.Close()
	}
	folder := paths.ShipSockets(s.options.Root, shipID, shipFolder)
	_ = os.Remove(filepath.Join(folder, paths.SocketFile))
	if shipFolder == "" {
		_ = os.Remove(folder)
	}
}

// closeOpen closes the ship's socket if it is open and removes its file, its folder staying for the session's next socket.
func (s *Sockets) closeOpen(shipID string) {
	s.mutex.Lock()
	opened, ok := s.servers[shipID]
	delete(s.servers, shipID)
	s.mutex.Unlock()
	if ok {
		_ = opened.server.Close()
		_ = os.Remove(opened.path)
	}
}

// CloseAll closes every socket open.
func (s *Sockets) CloseAll() {
	s.mutex.Lock()
	shipIDs := make([]string, 0, len(s.servers))
	for shipID := range s.servers {
		shipIDs = append(shipIDs, shipID)
	}
	s.mutex.Unlock()
	for _, shipID := range shipIDs {
		s.closeOpen(shipID)
	}
}

// isForwarded is whether the socket forwards a call to this path: the ship API and the fleet API but crewing, and the protocol.
func isForwarded(method string, path string) bool {
	if method == http.MethodGet && path == protocol {
		return true
	}
	match := forwardedCall.FindStringSubmatch(path)
	return match != nil && !crewCalls[match[1]]
}

// refusalCodes are the code a refusal of each status says, as the fleet's refusals do.
var refusalCodes = map[int]string{http.StatusForbidden: "FORBIDDEN", http.StatusRequestEntityTooLarge: "PAYLOAD_TOO_LARGE"}

func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Connection", "close")
	w.WriteHeader(status)
	text, _ := json.Marshal(map[string]string{"code": refusalCodes[status], "message": message})
	_, _ = w.Write(text)
}

// holdsSocketToken is whether the call states the socket token the ship's running session holds; a ship holding none takes none.
func (s *Sockets) holdsSocketToken(shipID string, r *http.Request) bool {
	if s.options.SocketTokenOf == nil {
		return false
	}
	held := s.options.SocketTokenOf(shipID)
	stated := r.Header.Get(socketTokenHeader)
	return held != "" && subtle.ConstantTimeCompare([]byte(stated), []byte(held)) == 1
}

func (s *Sockets) handle(shipID string, w http.ResponseWriter, r *http.Request) {
	path := r.URL.RequestURI()
	said := func(outcome string) {
		s.options.Log(fmt.Sprintf("fleet call %s %s %s %s", shipID, r.Method, path, outcome))
	}
	connection, _ := r.Context().Value(connectionKey{}).(net.Conn)
	if connection == nil || (!s.options.MayCall(shipID, peer.PID(connection)) && !s.holdsSocketToken(shipID, r)) {
		refuse(w, http.StatusForbidden, "This socket answers only its ship's own session")
		said("403")
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == guardCheckPath {
		s.checkGuard(shipID, w, r)
		return
	}
	if !isForwarded(r.Method, r.URL.Path) {
		refuse(w, http.StatusForbidden, "This socket forwards only ship and fleet calls, never register or deregister")
		said("403")
		return
	}
	var forwarded io.Reader
	length := int64(-1)
	if r.Method == http.MethodPost && r.URL.Path == putMedia {
		// A body that ends before its stated length fails the fleet call, so the session gets no answer.
		forwarded, length = r.Body, r.ContentLength
	} else {
		body, err := io.ReadAll(io.LimitReader(r.Body, MaxBytes+1))
		if err != nil {
			// The call did not arrive whole: none forwarded, no answer, never a 200.
			closeWithoutAnswer(w)
			said("no body")
			return
		}
		if len(body) > MaxBytes {
			refuse(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("A call is at most %d bytes", MaxBytes))
			said("413")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			forwarded = bytes.NewReader(body)
		}
	}
	call, err := http.NewRequestWithContext(r.Context(), r.Method, strings.TrimSuffix(s.options.FleetURL, "/")+path, forwarded)
	if err != nil {
		refuse(w, http.StatusForbidden, err.Error())
		said("403")
		return
	}
	if length >= 0 {
		call.ContentLength = length
	}
	for _, name := range forwardedHeaders {
		if value := r.Header.Get(name); value != "" {
			call.Header.Set(name, value)
		}
	}
	crewToken := s.options.CrewTokenOf(shipID)
	if crewToken != "" {
		call.Header.Set("Authorization", "Bearer "+crewToken)
	}
	if contentType := r.Header.Get("Content-Type"); contentType != "" {
		call.Header.Set("Content-Type", contentType)
	}
	answer, err := s.client.Do(call)
	if err != nil {
		// No answer from the fleet: none for the session either, as when it calls a fleet that is down.
		closeWithoutAnswer(w)
		said("no answer")
		return
	}
	defer answer.Body.Close()
	if contentType := answer.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if answer.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(answer.ContentLength, 10))
	}
	var from io.Reader = answer.Body
	if answer.ContentLength >= 0 {
		// A ship can close as soon as it receives these bytes. Do not wait for
		// HTTP/2's END_STREAM and mistake that close's cancellation for truncation.
		from = io.LimitReader(from, answer.ContentLength)
	}
	var refusal refusalReason
	if answer.StatusCode >= http.StatusBadRequest {
		from = io.TeeReader(from, &refusal)
	}
	w.WriteHeader(answer.StatusCode)
	if err := stream(w, from); err != nil {
		// The answer ended before it was whole: close the connection, so the session sees a failed call, not a short answer.
		said(fmt.Sprintf("answer broke off: %v", err))
		panic(http.ErrAbortHandler)
	}
	said(fmt.Sprint(answer.StatusCode) + refusal.reason(crewToken))
}

// refusalReason keeps at most 8 KiB for the fleet's JSON code and message.
// A proxy's HTML or an oversized refusal is forwarded, never dumped to logs.
type refusalReason struct {
	body []byte
}

const maxRefusalBytes = 8 * 1024

func (r *refusalReason) Write(body []byte) (int, error) {
	r.body = append(r.body, body[:min(len(body), maxRefusalBytes-len(r.body))]...)
	return len(body), nil
}

var refusalCode = regexp.MustCompile(`^[A-Z_]+$`)

func (r *refusalReason) reason(crewToken string) string {
	var refusal struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if json.Unmarshal(r.body, &refusal) != nil || !refusalCode.MatchString(refusal.Code) || refusal.Message == "" {
		return ""
	}
	if crewToken != "" {
		refusal.Message = strings.ReplaceAll(refusal.Message, crewToken, "[redacted]")
	}
	// Quoting keeps a refusal containing line breaks on one log line.
	return fmt.Sprintf(" %s %q", refusal.Code, refusal.Message)
}

// closeWithoutAnswer closes the session's connection with nothing written.
func closeWithoutAnswer(w http.ResponseWriter) {
	if hijacker, ok := w.(http.Hijacker); ok {
		if raw, _, err := hijacker.Hijack(); err == nil {
			_ = raw.Close()
		}
	}
}

// stream copies the fleet's answer to the session as it arrives, flushing each piece, so an event stream delivers its events when they come.
func stream(w http.ResponseWriter, from io.Reader) error {
	flusher, _ := w.(http.Flusher)
	buffer := make([]byte, 32*1024)
	for {
		read, readErr := from.Read(buffer)
		if read > 0 {
			if _, err := w.Write(buffer[:read]); err != nil {
				return err
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
