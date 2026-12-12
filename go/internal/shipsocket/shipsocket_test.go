package shipsocket

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const scout = "shp_01m6jyczpnpp5c0vxh54c966cy"

// HTTP/2 may deliver the declared bytes before its END_STREAM frame. A ship
// closes its connection as soon as Content-Length is satisfied, cancelling the
// proxy's next read even though the whole answer has already reached the ship.
func TestACompleteAnswerIsNotBrokenOffWhenTheShipClosesBeforeTheFleetEndsItsStream(t *testing.T) {
	const body = `{"messageId":"msg_accepted"}`
	var calls atomic.Int32
	fleet := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	fleet.EnableHTTP2 = true
	fleet.StartTLS()
	t.Cleanup(fleet.Close)
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.URL, &token, false)
	sockets.client = fleet.Client()
	logged := make(chan string, 1)
	sockets.options.Log = func(line string) { logged <- line }
	socket := opened(t, sockets)

	client := over(socket)
	client.Transport.(*http.Transport).DisableKeepAlives = true
	response, err := client.Post("http://ship/api/v1/ship/send", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || string(got) != body {
		t.Fatalf("answer = %q, %v, want %q", got, err, body)
	}

	select {
	case line := <-logged:
		if line != "fleet call "+scout+" POST /api/v1/ship/send 200" {
			t.Fatalf("log = %q, want one complete 200 answer", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the complete answer was not logged")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fleet calls = %d, want exactly one send", got)
	}
}

// aFleet is a stand-in fleet that answers each call with the status, type and body given, and keeps what it was called with.
type aFleet struct {
	server *httptest.Server
	mutex  sync.Mutex
	calls  []call
}

type call struct {
	method, path, authorization, contentType, body string
}

func aFleetAnswering(t *testing.T, status int, contentType string, body string) *aFleet {
	t.Helper()
	fleet := &aFleet{}
	fleet.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := io.ReadAll(r.Body)
		fleet.mutex.Lock()
		fleet.calls = append(fleet.calls, call{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Content-Type"), string(got)})
		fleet.mutex.Unlock()
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(fleet.server.Close)
	return fleet
}

func (f *aFleet) called() []call {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]call{}, f.calls...)
}

// someSockets are the sockets of a root of their own for the fleet at the URL, the crew token the one given, every caller allowed unless refused.
func someSockets(t *testing.T, fleetURL string, crewToken *string, isRefused bool) *Sockets {
	t.Helper()
	root, err := os.MkdirTemp("", "sockets")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	sockets := New(Options{
		Root:        root,
		FleetURL:    fleetURL,
		CrewTokenOf: func(string) string { return *crewToken },
		MayCall:     func(string, int) bool { return !isRefused },
		Log:         func(string) {},
	})
	t.Cleanup(sockets.CloseAll)
	return sockets
}

// over is an HTTP client that calls the Unix socket at the path, whatever the URL's host.
func over(socket string) *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
}

func opened(t *testing.T, sockets *Sockets) string {
	t.Helper()
	path, err := sockets.Open(scout, "")
	if err != nil {
		t.Fatalf("Open(%s): %v", scout, err)
	}
	return path
}

func post(t *testing.T, socket string, path string, body string) (*http.Response, string) {
	t.Helper()
	response, err := over(socket).Post("http://ship"+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer response.Body.Close()
	got, _ := io.ReadAll(response.Body)
	return response, string(got)
}

func TestAShipCallGoesToTheFleetWithTheShipsCrewTokenAndItsAnswerComesBackUnchanged(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{"deliveries":[]}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	response, body := post(t, socket, "/api/v1/ship/receive", `{"max":1}`)

	if response.StatusCode != 200 || body != `{"deliveries":[]}` || response.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("answer = %d %s %q, want the fleet's 200 application/json and body", response.StatusCode, response.Header.Get("Content-Type"), body)
	}
	want := call{"POST", "/api/v1/ship/receive", "Bearer aeolus_ct_v1_scout", "application/json", `{"max":1}`}
	if got := fleet.called(); len(got) != 1 || got[0] != want {
		t.Fatalf("the fleet was called with %+v, want %+v", got, want)
	}
}

func TestARefusalOfTheFleetComesBackUnchanged(t *testing.T) {
	fleet := aFleetAnswering(t, 503, "application/json", `{"code":"SERVICE_UNAVAILABLE","message":"busy"}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	response, body := post(t, socket, "/api/v1/ship/send", `{}`)

	if response.StatusCode != 503 || body != `{"code":"SERVICE_UNAVAILABLE","message":"busy"}` {
		t.Fatalf("answer = %d %q, want the fleet's 503 unchanged", response.StatusCode, body)
	}
}

func TestARefusedFleetCallLogsItsCodeAndReasonWithoutItsBodyOrCrewToken(t *testing.T) {
	token := "aeolus_ct_v1_scout"
	const body = `{"code":"BAD_REQUEST","message":"send needs model\nfor aeolus_ct_v1_scout","payload":"a secret plan"}`
	fleet := aFleetAnswering(t, 400, "application/json", body)
	sockets := someSockets(t, fleet.server.URL, &token, false)
	logged := make(chan string, 1)
	sockets.options.Log = func(line string) { logged <- line }
	socket := opened(t, sockets)

	response, got := post(t, socket, "/api/v1/ship/send", `{"payload":"a secret plan"}`)
	if response.StatusCode != 400 || got != body {
		t.Fatalf("answer = %d %q, want unchanged refusal", response.StatusCode, got)
	}
	line := <-logged
	want := `fleet call ` + scout + ` POST /api/v1/ship/send 400 BAD_REQUEST "send needs model\nfor [redacted]"`
	if line != want {
		t.Fatalf("log = %q, want %q", line, want)
	}
}

func TestANonJSONRefusalLogsOnlyItsStatus(t *testing.T) {
	fleet := aFleetAnswering(t, 502, "text/html", "<html>a secret plan</html>")
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.server.URL, &token, false)
	logged := make(chan string, 1)
	sockets.options.Log = func(line string) { logged <- line }
	socket := opened(t, sockets)

	response, got := post(t, socket, "/api/v1/ship/send", `{}`)
	if response.StatusCode != 502 || got != "<html>a secret plan</html>" {
		t.Fatalf("answer = %d %q, want unchanged refusal", response.StatusCode, got)
	}
	if line := <-logged; line != "fleet call "+scout+" POST /api/v1/ship/send 502" {
		t.Fatalf("log = %q, want only status for an unrecognized refusal", line)
	}
}

func TestAFleetRefusalLogIsBoundedWhileItsAnswerIsForwardedWhole(t *testing.T) {
	for _, size := range []int{8192, 8193} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			const prefix = `{"code":"BAD_REQUEST","message":"send needs model","padding":"`
			const suffix = `"}`
			body := prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
			fleet := aFleetAnswering(t, 400, "application/json", body)
			token := "aeolus_ct_v1_scout"
			sockets := someSockets(t, fleet.server.URL, &token, false)
			logged := make(chan string, 1)
			sockets.options.Log = func(line string) { logged <- line }
			socket := opened(t, sockets)

			response, got := post(t, socket, "/api/v1/ship/send", `{}`)
			if response.StatusCode != 400 || got != body {
				t.Fatalf("answer of %d bytes = %d %q, want unchanged refusal", size, response.StatusCode, got)
			}
			want := "fleet call " + scout + " POST /api/v1/ship/send 400"
			if size == 8192 {
				want += ` BAD_REQUEST "send needs model"`
			}
			if line := <-logged; line != want {
				t.Fatalf("log of a %d byte refusal = %q, want %q", size, line, want)
			}
		})
	}
}

func TestEachCallTakesTheCrewTokenOfTheShipAsItIsThen(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_first"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))
	post(t, socket, "/api/v1/ship/inbox", `{}`)

	token = "aeolus_ct_v1_second"
	post(t, socket, "/api/v1/ship/inbox", `{}`)

	if got := fleet.called(); len(got) != 2 || got[1].authorization != "Bearer aeolus_ct_v1_second" {
		t.Fatalf("the second call = %+v, want the new crew token", got)
	}
}

func TestTheShipProtocolIsForwarded(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{"openapi":"3.1.0"}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	response, err := over(socket).Get("http://ship/api/v1/openapi.json")

	if err != nil || response.StatusCode != 200 {
		t.Fatalf("GET /api/v1/openapi.json = %v %v, want 200", response, err)
	}
	if got := fleet.called(); len(got) != 1 || got[0].method != "GET" || got[0].path != "/api/v1/openapi.json" {
		t.Fatalf("the fleet was called with %+v, want the protocol", got)
	}
}

func TestAFleetCallGoesToTheFleetWithTheShipsCrewToken(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{"shipId":"shp_1"}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	response, body := post(t, socket, "/api/v1/fleet/commission", `{"name":"scout"}`)

	if response.StatusCode != 200 || body != `{"shipId":"shp_1"}` {
		t.Fatalf("answer = %d %q, want the fleet's 200 and body", response.StatusCode, body)
	}
	want := call{"POST", "/api/v1/fleet/commission", "Bearer aeolus_ct_v1_scout", "application/json", `{"name":"scout"}`}
	if got := fleet.called(); len(got) != 1 || got[0] != want {
		t.Fatalf("the fleet was called with %+v, want %+v", got, want)
	}
}

func TestTheFleetsForbiddenForAMissingScopeComesBackUnchanged(t *testing.T) {
	refusal := `{"code":"FORBIDDEN","message":"This ship lacks the scope fleet:commission"}`
	fleet := aFleetAnswering(t, 403, "application/json", refusal)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	response, body := post(t, socket, "/api/v1/fleet/commission", `{}`)

	if response.StatusCode != 403 || body != refusal || response.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("answer = %d %s %q, want the fleet's 403 unchanged", response.StatusCode, response.Header.Get("Content-Type"), body)
	}
	if got := fleet.called(); len(got) != 1 {
		t.Fatalf("the fleet was called %d times, want once", len(got))
	}
}

func TestOnlyShipAndFleetCallsGoToTheFleetNeverRegisterOrDeregister(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	for _, path := range []string{
		"/api/v1/ship/register", "/api/v1/ship/deregister", "/api/v1/fleet/register", "/api/v1/fleet/deregister",
		"/api/v1/console/list", "/api/v1/ship/a/b", "/api/v1/fleet/ship/release", "/mcp", "/trpc/ship.send", "/trpc/fleet.commission",
		"/api/v1/ship/../../trpc/ship.send", "/api/v1/fleet/../ship/register",
	} {
		t.Run(path, func(t *testing.T) {
			response, body := post(t, socket, path, `{}`)

			if response.StatusCode != 403 || !strings.Contains(body, `"code":"FORBIDDEN"`) {
				t.Fatalf("POST %s = %d %s, want 403 FORBIDDEN", path, response.StatusCode, body)
			}
		})
	}
	if got := fleet.called(); len(got) != 0 {
		t.Fatalf("the fleet was called with %+v, want none", got)
	}
}

func TestACallOverTheBoundIsRefusedAndTheExactBoundIsForwarded(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	atBound, _ := post(t, socket, "/api/v1/ship/send", string(bytes.Repeat([]byte("a"), 320*1024)))
	overBound, body := post(t, socket, "/api/v1/ship/send", string(bytes.Repeat([]byte("a"), 320*1024+1)))

	if atBound.StatusCode != 200 {
		t.Fatalf("a call of exactly 320 KiB = %d, want 200", atBound.StatusCode)
	}
	if overBound.StatusCode != 413 || !strings.Contains(body, `"code":"PAYLOAD_TOO_LARGE"`) {
		t.Fatalf("a call one byte over = %d %s, want 413 PAYLOAD_TOO_LARGE", overBound.StatusCode, body)
	}
	if got := fleet.called(); len(got) != 1 {
		t.Fatalf("the fleet was called %d times, want once", len(got))
	}
}

func TestAFleetCallOverTheBoundIsRefusedAndTheExactBoundIsForwarded(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))

	atBound, _ := post(t, socket, "/api/v1/fleet/commission", string(bytes.Repeat([]byte("a"), 320*1024)))
	overBound, body := post(t, socket, "/api/v1/fleet/commission", string(bytes.Repeat([]byte("a"), 320*1024+1)))

	if atBound.StatusCode != 200 {
		t.Fatalf("a fleet call of exactly 320 KiB = %d, want 200", atBound.StatusCode)
	}
	if overBound.StatusCode != 413 || !strings.Contains(body, `"code":"PAYLOAD_TOO_LARGE"`) {
		t.Fatalf("a fleet call one byte over = %d %s, want 413 PAYLOAD_TOO_LARGE", overBound.StatusCode, body)
	}
	if got := fleet.called(); len(got) != 1 {
		t.Fatalf("the fleet was called %d times, want once", len(got))
	}
}

func TestACallerTheSocketMayNotAnswerIsRefusedAFleetCallToo(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, true))

	response, body := post(t, socket, "/api/v1/fleet/commission", `{}`)

	if response.StatusCode != 403 || !strings.Contains(body, "only its ship's own session") {
		t.Fatalf("answer = %d %s, want 403 for a caller of another session", response.StatusCode, body)
	}
	if got := fleet.called(); len(got) != 0 {
		t.Fatalf("the fleet was called with %+v, want none", got)
	}
}

func TestACallerTheSocketMayNotAnswerIsRefused(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, true))

	response, body := post(t, socket, "/api/v1/ship/receive", `{}`)

	if response.StatusCode != 403 || !strings.Contains(body, "only its ship's own session") {
		t.Fatalf("answer = %d %s, want 403 for a caller of another session", response.StatusCode, body)
	}
	if got := fleet.called(); len(got) != 0 {
		t.Fatalf("the fleet was called with %+v, want none", got)
	}
}

// sentry is a second ship crewed beside scout, whose socket scout's session must never call (#729).
const sentry = "shp_01m6jyczpnpp5c0vxh54c966cz"

// socketsOfTwoShipsInAVM are scout's and sentry's sockets where no caller resolves to a process the socket may answer, as a process
// of a container in a VM (Colima) does: each ship's session holds its own socket token instead (#729).
func socketsOfTwoShipsInAVM(t *testing.T, fleetURL string) (scoutSocket string, sentrySocket string) {
	t.Helper()
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleetURL, &token, true)
	socketTokens := map[string]string{scout: "scout-socket-token", sentry: "sentry-socket-token"}
	sockets.options.SocketTokenOf = func(shipID string) string { return socketTokens[shipID] }
	scoutSocket = opened(t, sockets)
	sentrySocket, err := sockets.Open(sentry, "")
	if err != nil {
		t.Fatalf("Open(%s): %v", sentry, err)
	}
	return scoutSocket, sentrySocket
}

func postWithSocketToken(t *testing.T, socket string, socketToken string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, "http://ship/api/v1/ship/receive", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if socketToken != "" {
		request.Header.Set("Aeolus-Socket-Token", socketToken)
	}
	response, err := over(socket).Do(request)
	if err != nil {
		t.Fatalf("POST over %s: %v", socket, err)
	}
	defer response.Body.Close()
	got, _ := io.ReadAll(response.Body)
	return response, string(got)
}

func TestASessionWhosePeerDoesNotResolveReachesItsOwnShipsSocketWithItsSocketToken(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{"deliveries":[]}`)
	scoutSocket, _ := socketsOfTwoShipsInAVM(t, fleet.server.URL)

	response, body := postWithSocketToken(t, scoutSocket, "scout-socket-token")

	if response.StatusCode != 200 {
		t.Fatalf("answer = %d %s, want the fleet's 200 for scout's own socket token", response.StatusCode, body)
	}
	want := call{"POST", "/api/v1/ship/receive", "Bearer aeolus_ct_v1_scout", "application/json", `{}`}
	if got := fleet.called(); len(got) != 1 || got[0] != want {
		t.Fatalf("the fleet was called with %+v, want %+v", got, want)
	}
}

func TestASessionsSocketTokenIsRefusedOnAnotherShipsSocket(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	_, sentrySocket := socketsOfTwoShipsInAVM(t, fleet.server.URL)

	response, body := postWithSocketToken(t, sentrySocket, "scout-socket-token")

	if response.StatusCode != 403 || !strings.Contains(body, "only its ship's own session") {
		t.Fatalf("answer = %d %s, want 403 for scout's socket token on sentry's socket", response.StatusCode, body)
	}
	if got := fleet.called(); len(got) != 0 {
		t.Fatalf("the fleet was called with %+v, want none", got)
	}
}

func TestACallerWithoutTheShipsSocketTokenWhosePeerDoesNotResolveIsRefused(t *testing.T) {
	for name, socketToken := range map[string]string{"none": "", "a wrong one": "scout-socket-tokeN", "a prefix": "scout-socket-toke"} {
		t.Run(name, func(t *testing.T) {
			fleet := aFleetAnswering(t, 200, "application/json", `{}`)
			scoutSocket, _ := socketsOfTwoShipsInAVM(t, fleet.server.URL)

			response, body := postWithSocketToken(t, scoutSocket, socketToken)

			if response.StatusCode != 403 {
				t.Fatalf("answer = %d %s with socket token %q, want 403", response.StatusCode, body, socketToken)
			}
			if got := fleet.called(); len(got) != 0 {
				t.Fatalf("the fleet was called with %+v, want none", got)
			}
		})
	}
}

func TestAShipWhoseSessionHoldsNoSocketTokenTakesNoEmptyOne(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.server.URL, &token, true)
	sockets.options.SocketTokenOf = func(string) string { return "" }
	socket := opened(t, sockets)

	request, _ := http.NewRequest(http.MethodPost, "http://ship/api/v1/ship/receive", strings.NewReader(`{}`))
	request.Header["Aeolus-Socket-Token"] = []string{""}
	response, err := over(socket).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()

	if response.StatusCode != 403 || len(fleet.called()) != 0 {
		t.Fatalf("answer = %d, fleet calls %+v; want 403 and none", response.StatusCode, fleet.called())
	}
}

func TestWhenTheFleetGivesNoAnswerTheSessionGetsNone(t *testing.T) {
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, "http://127.0.0.1:1", &token, false))

	response, err := over(socket).Post("http://ship/api/v1/ship/receive", "application/json", strings.NewReader(`{}`))

	if err == nil {
		t.Fatalf("answer = %d, want none", response.StatusCode)
	}
}

func TestTheSocketIsInAFolderOnlyItsUserOpens(t *testing.T) {
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, "http://127.0.0.1:1", &token, false))

	folder, err := os.Stat(strings.TrimSuffix(socket, "/fleet.sock"))

	if err != nil || folder.Mode().Perm() != 0o700 || !strings.HasSuffix(socket, "/"+scout+"/fleet.sock") {
		t.Fatalf("socket %s in a folder of mode %v (%v), want <root>/%s/fleet.sock in a folder of 0700", socket, folder.Mode().Perm(), err, scout)
	}
}

func TestAClosedSocketAnswersNoMoreAndItsFileIsGone(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.server.URL, &token, false)
	socket := opened(t, sockets)

	sockets.Close(scout, "")

	if _, err := os.Stat(socket); err == nil {
		t.Fatalf("%s is still there", socket)
	}
	if _, err := over(socket).Post("http://ship/api/v1/ship/inbox", "application/json", strings.NewReader(`{}`)); err == nil {
		t.Fatalf("a closed socket answered")
	}
}

func TestASocketLeftByATrierarchThatStoppedIsOpenedAgain(t *testing.T) {
	fleet := aFleetAnswering(t, 200, "application/json", `{}`)
	root, err := os.MkdirTemp("", "sockets")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	left := filepath.Join(root, scout, "fleet.sock")
	_ = os.MkdirAll(filepath.Dir(left), 0o700)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: left, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	sockets := New(Options{Root: root, FleetURL: fleet.server.URL, CrewTokenOf: func(string) string { return "aeolus_ct_v1_scout" }, MayCall: func(string, int) bool { return true }, Log: func(string) {}})
	t.Cleanup(sockets.CloseAll)

	socket := opened(t, sockets)

	if socket != left {
		t.Fatalf("Open = %s, want %s", socket, left)
	}
	if response, _ := post(t, socket, "/api/v1/ship/inbox", `{}`); response.StatusCode != 200 {
		t.Fatalf("answer = %d, want 200", response.StatusCode)
	}
}

func TestOpeningAnOpenSocketKeepsIt(t *testing.T) {
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, "http://127.0.0.1:1", &token, false)
	first := opened(t, sockets)

	second := opened(t, sockets)

	if first != second {
		t.Fatalf("Open again = %s, want %s", second, first)
	}
}

func TestAnAnswerThatEndsBeforeItsContentLengthGivesTheShipNoCompleteAnswer(t *testing.T) {
	var calls atomic.Int32
	fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		connection, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"id\":"))
		_ = connection.Close()
	}))
	t.Cleanup(fleet.Close)
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.URL, &token, false)
	logged := make(chan string, 1)
	sockets.options.Log = func(line string) { logged <- line }
	socket := opened(t, sockets)

	response, err := over(socket).Post("http://ship/api/v1/ship/send", "application/json", strings.NewReader(`{}`))
	if err == nil {
		_, err = io.ReadAll(response.Body)
		_ = response.Body.Close()
	}

	if err == nil {
		t.Fatal("the ship got a whole answer, want an error or a closed connection")
	}
	if line := <-logged; !strings.Contains(line, "answer broke off: unexpected EOF") {
		t.Fatalf("log = %q, want the cause of the incomplete answer", line)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("fleet calls = %d, want exactly one uncertain send", got)
	}
}

func TestACallBodyThatEndsBeforeItsContentLengthIsAnsweredNoSuccess(t *testing.T) {
	fleet := aFleetAnswering(t, http.StatusOK, "application/json", `{}`)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))
	connection, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))

	_, _ = connection.Write([]byte("POST /api/v1/ship/send HTTP/1.1\r\nHost: ship\r\nContent-Length: 50\r\n\r\n{\"payload\":"))
	_ = connection.(*net.UnixConn).CloseWrite()
	answered, _ := io.ReadAll(connection)

	if strings.HasPrefix(string(answered), "HTTP/1.1 2") {
		t.Fatalf("the ship got %q, want no success", answered)
	}
	if got := fleet.called(); len(got) != 0 {
		t.Fatalf("the fleet was called with %+v, want none", got)
	}
}

func TestAStreamedAnswerReachesTheShipAsItArrivesAndHasNoWholeCallTimeout(t *testing.T) {
	release := make(chan struct{})
	fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("event: wake\ndata: {}\n\n"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("event: end\ndata: {}\n\n"))
	}))
	t.Cleanup(fleet.Close)
	token := "aeolus_ct_v1_scout"
	sockets := someSockets(t, fleet.URL, &token, false)
	if sockets.client.Timeout != 0 {
		t.Fatalf("the fleet client waits %v for a whole call, want no timeout", sockets.client.Timeout)
	}
	socket := opened(t, sockets)
	client := over(socket)
	client.Timeout = 0

	response, err := client.Get("http://ship/api/v1/ship/wakeups")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	first := make(chan string, 1)
	go func() {
		line, _ := reader.ReadString('\n')
		first <- line
	}()

	select {
	case line := <-first:
		if line != "event: wake\n" {
			t.Fatalf("first line = %q, want the wake event", line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the first event did not arrive while the stream was open")
	}
	close(release)
	rest, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(rest), "event: end") {
		t.Fatalf("rest = %q, err = %v, want the end event after the stream stayed open", rest, err)
	}
}

// aShortFolder is a folder under /tmp, not under TMPDIR or named after the test: the release's runner points TMPDIR at a folder so long
// that a socket path in it passes the system's limit.
func aShortFolder(t *testing.T) string {
	t.Helper()
	folder, err := os.MkdirTemp("/tmp", "sockets")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	return folder
}

// A ship crewed fresh has its socket in its ship's folder, one crewed before the ship folders under the root.
func TestASocketIsInItsShipsFolder(t *testing.T) {
	root, shipFolder := aShortFolder(t), filepath.Join(aShortFolder(t), scout)
	sockets := New(Options{Root: root, CrewTokenOf: func(string) string { return "" }, MayCall: func(string, int) bool { return true }, Log: func(string) {}})
	t.Cleanup(sockets.CloseAll)

	fresh, err := sockets.Open(scout, shipFolder)
	if err != nil || fresh != filepath.Join(shipFolder, "sockets", "fleet.sock") {
		t.Fatalf("Open(%s, %s) = %q, %v", scout, shipFolder, fresh, err)
	}
	sockets.Close(scout, shipFolder)
	if _, err := os.Lstat(fresh); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket stayed after its close: %v", err)
	}
	before, err := sockets.Open(scout, "")
	if err != nil || before != filepath.Join(root, scout, "fleet.sock") {
		t.Fatalf("Open(%s, \"\") = %q, %v", scout, before, err)
	}
}

func TestAnOlderShipsSocketFolderGoesOnItsClose(t *testing.T) {
	root := aShortFolder(t)
	sockets := New(Options{Root: root, CrewTokenOf: func(string) string { return "" }, MayCall: func(string, int) bool { return true }, Log: func(string) {}})
	if _, err := sockets.Open(scout, ""); err != nil {
		t.Fatal(err)
	}

	sockets.Close(scout, "")

	if _, err := os.Lstat(filepath.Join(root, scout)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("its folder stayed: %v", err)
	}
}

// aPutReceiver is a stand-in fleet that keeps what a put reached it with and answers its media id.
type aPutReceiver struct {
	server *httptest.Server
	mutex  sync.Mutex
	got    []http.Header
	bodies [][]byte
	sizes  []int64
}

func aFleetTakingPuts(t *testing.T) *aPutReceiver {
	t.Helper()
	fleet := &aPutReceiver{}
	fleet.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		fleet.mutex.Lock()
		fleet.got = append(fleet.got, r.Header.Clone())
		fleet.bodies = append(fleet.bodies, body)
		fleet.sizes = append(fleet.sizes, r.ContentLength)
		fleet.mutex.Unlock()
		if err != nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"mediaId":"med_01m3tbfspe96yf1rnr4ank9h1e"}`))
	}))
	t.Cleanup(fleet.server.Close)
	return fleet
}

func TestAPutGoesToTheFleetWithItsBytesLengthKeyAndNamePastTheBoundOfACall(t *testing.T) {
	fleet := aFleetTakingPuts(t)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))
	image := bytes.Repeat([]byte{0x89, 0x00, 0xff, '\n'}, 2*MaxBytes/4)
	request, _ := http.NewRequest(http.MethodPost, "http://ship/api/v1/ship/putMedia", bytes.NewReader(image))
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("Idempotency-Key", "screenshot-1")
	request.Header.Set("Aeolus-Media-Name", "login%20page.png")

	response, err := over(socket).Do(request)
	if err != nil {
		t.Fatalf("POST putMedia: %v", err)
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(response.Body)

	if response.StatusCode != 200 || string(answer) != `{"mediaId":"med_01m3tbfspe96yf1rnr4ank9h1e"}` {
		t.Fatalf("answer = %d %s, want the fleet's media id", response.StatusCode, answer)
	}
	fleet.mutex.Lock()
	defer fleet.mutex.Unlock()
	if len(fleet.got) != 1 {
		t.Fatalf("the fleet was called %d times, want once", len(fleet.got))
	}
	header := fleet.got[0]
	if header.Get("Authorization") != "Bearer aeolus_ct_v1_scout" || header.Get("Content-Type") != "image/png" || header.Get("Idempotency-Key") != "screenshot-1" || header.Get("Aeolus-Media-Name") != "login%20page.png" {
		t.Fatalf("the fleet got headers %v, want the crew token, the type, the key and the name", header)
	}
	if fleet.sizes[0] != int64(len(image)) || !bytes.Equal(fleet.bodies[0], image) {
		t.Fatalf("the fleet got %d bytes stated as %d, want the %d bytes of the file", len(fleet.bodies[0]), fleet.sizes[0], len(image))
	}
}

func TestAPutBodyThatEndsBeforeItsContentLengthIsAnsweredNoSuccess(t *testing.T) {
	fleet := aFleetTakingPuts(t)
	token := "aeolus_ct_v1_scout"
	socket := opened(t, someSockets(t, fleet.server.URL, &token, false))
	connection, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))

	_, _ = connection.Write([]byte("POST /api/v1/ship/putMedia HTTP/1.1\r\nHost: ship\r\nContent-Type: image/png\r\nIdempotency-Key: k\r\nContent-Length: 50\r\n\r\n\x89PNG"))
	_ = connection.(*net.UnixConn).CloseWrite()
	answered, _ := io.ReadAll(connection)

	if strings.HasPrefix(string(answered), "HTTP/1.1 2") {
		t.Fatalf("the ship got %q, want no success", answered)
	}
}
