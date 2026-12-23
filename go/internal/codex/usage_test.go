package codex

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/usage"
)

// On the session log (rollout file) of a real Codex session today's trierarch is tested on, kept to its session start, turns and token counts, every text elided (#353).
// Codex documents no format for them: when a recapture on a newer Codex fails here, its format changed, and the reader must follow it.

const (
	usageFolder = "/home/operator/ship"
	rollout     = "rollout-2026-10-15T19-04-09-01a14085-6f83-7763-ab56-8681c4557c43.jsonl"
)

var day = filepath.Join("2026", "10", "15")

func capturedTokens(t *testing.T) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("testdata", "codex-tokens.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// The capture was kept without its creator: these stand for the ids Codex writes there.
	return strings.Replace(string(text), `"cwd":"`+usageFolder+`"`, `"cwd":"`+usageFolder+`","creator_account_id":"account-1","creator_user_id":"user-1"`, 1)
}

func writeLog(t *testing.T, sessions string, name string, text string) {
	t.Helper()
	path := filepath.Join(sessions, day, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func utc(text string) time.Time {
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		panic(err)
	}
	return parsed
}

func aUsage(sessions string, madeAt string) *Usage {
	return &Usage{Sessions: sessions, MadeAt: func(string) (time.Time, error) { return utc(madeAt), nil }}
}

// perModel is what the reader counted, added up per model and login over the hours, as the report gives it.
func perModel(counted []usage.HourTokens) []usage.HourTokens {
	var summed []usage.HourTokens
	for _, each := range counted {
		each.Hour = time.Time{}
		found := false
		for at := range summed {
			if summed[at].Model == each.Model && summed[at].Login == each.Login {
				summed[at].Tokens = summed[at].Tokens.Plus(each.Tokens)
				found = true
			}
		}
		if !found {
			summed = append(summed, each)
		}
	}
	return summed
}

func mustTokensOf(t *testing.T, reader *Usage, ship usage.Ship) []usage.HourTokens {
	t.Helper()
	counted, err := reader.TokensOf(ship)
	if err != nil {
		t.Fatal(err)
	}
	return counted
}

const meta = `{"timestamp":"2026-10-15T17:09:00.000Z","type":"session_meta","payload":{"timestamp":"2026-10-15T17:09:00.000Z","cwd":"/home/operator/ship"}}`

func turn(model string) string {
	return `{"timestamp":"2026-10-15T17:10:00.000Z","type":"turn_context","payload":{"model":"` + model + `"}}`
}

func counted(total string, at string) string {
	return `{"timestamp":"` + at + `","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":` + total + `,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":0}}}}`
}

func lines(each ...string) string {
	return strings.Join(each, "\n") + "\n"
}

func TestACodexShipsTokensAreEachModelItsFoldersSessionsUsedInputWithoutWhatWasReadFromTheCache(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, rollout, capturedTokens(t))

	got := perModel(mustTokensOf(t, aUsage(sessions, "2026-10-15T00:00:00Z"), usage.Ship{ShipID: "shp_ship", Folder: usageFolder}))

	if want := []usage.HourTokens{{Model: "gpt-6.1-sol", Tokens: usage.Tokens{Input: 43_216, Output: 1428, CacheRead: 250_240}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestACodexShipLeavesOutTheSessionsOfAnotherFolderAndThoseStartedBeforeItsFolderWasMade(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, "rollout-other.jsonl", strings.Replace(capturedTokens(t), `"cwd":"`+usageFolder+`"`, `"cwd":"/home/operator/other"`, 1))
	writeLog(t, sessions, rollout, capturedTokens(t))

	if got := mustTokensOf(t, aUsage(sessions, "2026-10-15T18:00:00Z"), usage.Ship{ShipID: "shp_ship", Folder: usageFolder}); len(got) != 0 {
		t.Fatalf("tokens = %+v, want none", got)
	}
}

func TestACodexTurnGivesItsTokensToTheModelOfThatTurn(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, "rollout-switch.jsonl", lines(meta, turn("gpt-6.1-sol"), counted("100", "2026-10-15T17:10:01.000Z"), turn("gpt-6-luna"), counted("130", "2026-10-15T17:10:01.000Z"), counted("130", "2026-10-15T17:10:01.000Z")))

	got := perModel(mustTokensOf(t, aUsage(sessions, "2026-10-15T00:00:00Z"), usage.Ship{ShipID: "shp_ship", Folder: usageFolder}))

	want := []usage.HourTokens{{Model: "gpt-6-luna", Tokens: usage.Tokens{Input: 30}}, {Model: "gpt-6.1-sol", Tokens: usage.Tokens{Input: 100}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestACodexTurnCountsInTheUTCHourItsTokenCountWasWritten(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, "rollout-hours.jsonl", lines(meta, turn("gpt-6.1-sol"), counted("100", "2026-10-15T17:59:59.000Z"), counted("130", "2026-10-15T18:00:00.000Z")))

	got := mustTokensOf(t, aUsage(sessions, "2026-10-15T00:00:00Z"), usage.Ship{ShipID: "shp_ship", Folder: usageFolder})

	want := []usage.HourTokens{
		{Model: "gpt-6.1-sol", Hour: utc("2026-10-15T17:00:00Z"), Tokens: usage.Tokens{Input: 100}},
		{Model: "gpt-6.1-sol", Hour: utc("2026-10-15T18:00:00Z"), Tokens: usage.Tokens{Input: 30}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestACodexTokenCountCountsToTheLoginOfTheSessionThatWroteIt(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, "rollout-resumed.jsonl", lines(meta, turn("gpt-6.1-sol"), counted("100", "2026-10-15T17:10:01.000Z"), counted("130", "2026-10-15T17:20:01.000Z")))
	logins := &usage.Logins{Login: "apiKey", Earlier: []reconciler.EarlierLogin{{Login: "subscription", Until: "2026-10-15T17:15:00.000Z"}}}

	got := perModel(mustTokensOf(t, aUsage(sessions, "2026-10-15T00:00:00Z"), usage.Ship{ShipID: "shp_ship", Folder: usageFolder, Logins: logins}))

	want := []usage.HourTokens{{Model: "gpt-6.1-sol", Login: "apiKey", Tokens: usage.Tokens{Input: 30}}, {Model: "gpt-6.1-sol", Login: "subscription", Tokens: usage.Tokens{Input: 100}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

func TestACodexSessionLogIsReadOnFromWhereTheLastReadEnded(t *testing.T) {
	sessions := t.TempDir()
	writeLog(t, sessions, "rollout-growing.jsonl", lines(meta, turn("gpt-6.1-sol"), counted("100", "2026-10-15T17:10:01.000Z")))
	reader := aUsage(sessions, "2026-10-15T00:00:00Z")
	ship := usage.Ship{ShipID: "shp_ship", Folder: usageFolder}
	mustTokensOf(t, reader, ship)
	file, err := os.OpenFile(filepath.Join(sessions, day, "rollout-growing.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(counted("130", "2026-10-15T17:20:01.000Z") + "\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	got := perModel(mustTokensOf(t, reader, ship))

	if want := []usage.HourTokens{{Model: "gpt-6.1-sol", Tokens: usage.Tokens{Input: 130}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %+v, want %+v", got, want)
	}
}

// aLogin is a ChatGPT login as Codex keeps it in auth.json: the account id of its tokens, and the user id its ID token claims.
func aLogin(account string, user string) string {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_user_id":"` + user + `"}}`))
	return `{"auth_mode":"chatgpt","tokens":{"id_token":"header.` + claims + `.signature","account_id":"` + account + `"}}`
}

// aSessionsFolder is the sessions folder of a Codex home logged in as auth says; not logged in when it is empty.
func aSessionsFolder(t *testing.T, auth string) string {
	t.Helper()
	sessions := filepath.Join(t.TempDir(), "sessions")
	if auth != "" {
		logIn(t, sessions, auth)
	}
	return sessions
}

func logIn(t *testing.T, sessions string, auth string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(sessions), "auth.json"), []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
}

// createdBy is the captured log as the login of the account and user created it, its windows' first the percent used given.
func createdBy(t *testing.T, account string, user string, used string) string {
	t.Helper()
	text := strings.Replace(capturedTokens(t), `"creator_account_id":"account-1","creator_user_id":"user-1"`, `"creator_account_id":"`+account+`","creator_user_id":"`+user+`"`, 1)
	return strings.ReplaceAll(text, `"used_percent":2.0`, `"used_percent":`+used)
}

func usedPercents(t *testing.T, reader *Usage) []float64 {
	t.Helper()
	windows, err := reader.Subscription()
	if err != nil {
		t.Fatal(err)
	}
	var used []float64
	for _, window := range windows {
		used = append(used, window.UsedPercent)
	}
	return used
}

func TestCodexsSubscriptionLeavesOutTheLogsAnotherLoginCreated(t *testing.T) {
	cases := []struct{ name, account, user string }{
		{"another account", "account-2", "user-1"},
		{"another user", "account-1", "user-2"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
			writeLog(t, sessions, "rollout-2026-10-14T08-00-00-own.jsonl", createdBy(t, "account-1", "user-1", "41.0"))
			for at := range newestLogsSearched {
				writeLog(t, sessions, fmt.Sprintf("rollout-2026-10-15T%02d-00-00-other.jsonl", at), createdBy(t, each.account, each.user, "99.0"))
			}

			if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); !reflect.DeepEqual(got, []float64{41, 0}) {
				t.Fatalf("used = %v, want the own login's [41 0]", got)
			}
		})
	}
}

func TestCodexsSubscriptionLeavesOutALogThatNamesNoCreator(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, rollout, strings.Replace(capturedTokens(t), `,"creator_account_id":"account-1","creator_user_id":"user-1"`, "", 1))

	if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); got != nil {
		t.Fatalf("used = %v, want none", got)
	}
}

func TestCodexsSubscriptionIsNoneWithoutAChatGPTLogin(t *testing.T) {
	cases := []struct{ name, auth string }{
		{"not logged in", ""},
		{"an API key", `{"auth_mode":"apikey","OPENAI_API_KEY":"aeolus-test-key"}`},
		{"an unreadable login", "{"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			sessions := aSessionsFolder(t, each.auth)
			writeLog(t, sessions, rollout, capturedTokens(t))

			if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); got != nil {
				t.Fatalf("used = %v, want none", got)
			}
		})
	}
}

func TestCodexsLoginKeyChangesWithTheLoginAndNeverSaysItsIDs(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	reader, ok := any(aUsage(sessions, "2026-10-15T00:00:00Z")).(interface{ LoginKey() string })
	if !ok {
		t.Fatal("Codex's usage has no login key")
	}
	first, again := reader.LoginKey(), reader.LoginKey()
	logIn(t, sessions, aLogin("account-2", "user-1"))
	other := reader.LoginKey()

	if first == "" || first != again || first == other {
		t.Fatalf("keys = %q, %q, then after a login switch %q, want one key per login", first, again, other)
	}
	if strings.Contains(first, "account-1") || strings.Contains(first, "user-1") {
		t.Fatalf("key %q says an id in clear", first)
	}
}

func TestCodexsSubscriptionIsHowMuchOfItsWindowsTheNewestLogsLastTokenCountSaysIsUsed(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, "rollout-2026-10-14T08-00-00-old.jsonl", strings.ReplaceAll(capturedTokens(t), `"used_percent":2.0`, `"used_percent":99.0`))
	writeLog(t, sessions, rollout, capturedTokens(t))

	got, err := aUsage(sessions, "2026-10-15T00:00:00Z").Subscription()
	if err != nil {
		t.Fatal(err)
	}

	want := []usage.Window{
		{WindowMinutes: 300, UsedPercent: 2, ResetsAt: utc("2026-10-15T22:04:13Z")},
		{WindowMinutes: 10_080, UsedPercent: 0, ResetsAt: utc("2026-10-22T17:04:13Z")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Subscription = %+v, want %+v", got, want)
	}
}

func TestCodexsSubscriptionIsNoneBeforeCodexWroteAnySessionLog(t *testing.T) {
	got, err := aUsage(aSessionsFolder(t, aLogin("account-1", "user-1")), "2026-10-15T00:00:00Z").Subscription()
	if err != nil || got != nil {
		t.Fatalf("Subscription = %+v, %v, want none", got, err)
	}
}

// logInAsReadOnce makes auth.json a pipe that says first to its first reader, and is already next for every reader after: a login switch while the subscription is read.
func logInAsReadOnce(t *testing.T, sessions string, first string, next string) {
	t.Helper()
	auth := filepath.Join(filepath.Dir(sessions), "auth.json")
	if err := os.Remove(auth); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(auth, 0o600); err != nil {
		t.Fatal(err)
	}
	switched := auth + ".next"
	if err := os.WriteFile(switched, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		pipe, err := os.OpenFile(auth, os.O_WRONLY, 0)
		if err != nil {
			written <- err
			return
		}
		_, err = pipe.WriteString(first)
		written <- errors.Join(err, os.Rename(switched, auth), pipe.Close())
	}()
	t.Cleanup(func() {
		if err := <-written; err != nil {
			t.Error(err)
		}
	})
}

type noShips struct{}

func (noShips) Load() (reconciler.State, error) { return reconciler.State{}, nil }

func TestAReadingSampledDuringALoginSwitchIsNeverKeptUnderTheOtherLogin(t *testing.T) {
	sessions := aSessionsFolder(t, "")
	writeLog(t, sessions, "rollout-2026-10-15T08-00-00-first.jsonl", createdBy(t, "account-1", "user-1", "41.0"))
	writeLog(t, sessions, "rollout-2026-10-15T09-00-00-second.jsonl", createdBy(t, "account-2", "user-1", "99.0"))
	logInAsReadOnce(t, sessions, aLogin("account-1", "user-1"), aLogin("account-2", "user-1"))
	reader := &usage.Reader{
		Harnesses:  map[string]usage.Harness{"codex": aUsage(sessions, "2026-10-15T00:00:00Z")},
		Configured: []string{"codex"},
		Store:      noShips{},
		Now:        func() time.Time { return utc("2026-10-15T18:00:00Z") },
		Log:        func(line string) { t.Log(line) },
	}
	if _, err := reader.Read(); err != nil {
		t.Fatal(err)
	}
	logIn(t, sessions, aLogin("account-1", "user-1"))

	got, err := reader.Read()

	if err != nil {
		t.Fatal(err)
	}
	if len(got.Subscriptions) != 1 || got.Subscriptions[0].Windows[0].UsedPercent != 41 {
		t.Fatalf("Subscriptions = %+v, want the first login's own 41 percent", got.Subscriptions)
	}
}

func TestCodexsSubscriptionSaysSoWhenASessionLogsCreatorCannotBeRead(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, rollout, capturedTokens(t))
	// A link to a folder opens as a file does, and fails when read.
	if err := os.Symlink(t.TempDir(), filepath.Join(sessions, day, "rollout-2026-10-15T20-00-00-unreadable.jsonl")); err != nil {
		t.Fatal(err)
	}

	got, err := aUsage(sessions, "2026-10-15T00:00:00Z").Subscription()

	if !errors.Is(err, syscall.EISDIR) {
		t.Fatalf("Subscription = %+v, %v, want the read's error", got, err)
	}
}

func TestCodexsSubscriptionPassesOverASessionLogWhoseFirstLineIsCutShort(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, rollout, capturedTokens(t))
	writeLog(t, sessions, "rollout-2026-10-15T20-00-00-starting.jsonl", `{"type":"session_meta","payload":{"creator_acc`)

	if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); !reflect.DeepEqual(got, []float64{2, 0}) {
		t.Fatalf("used = %v, want the written log's [2 0]", got)
	}
}

// countedAt is the captured log with every line written at the time given, its windows' first the percent used given.
func countedAt(t *testing.T, written string, used string) string {
	t.Helper()
	text := regexp.MustCompile(`"timestamp":"[^"]*"`).ReplaceAllString(capturedTokens(t), `"timestamp":"`+written+`"`)
	return strings.ReplaceAll(text, `"used_percent":2.0`, `"used_percent":`+used)
}

func TestCodexsSubscriptionIsTheNewestTokenCountNotTheNewestSessions(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, "rollout-2026-10-14T08-00-00-resumed.jsonl", countedAt(t, "2026-10-15T18:00:00.000Z", "60.0"))
	writeLog(t, sessions, "rollout-2026-10-15T09-00-00-later.jsonl", countedAt(t, "2026-10-15T10:00:00.000Z", "20.0"))

	if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); !reflect.DeepEqual(got, []float64{60, 0}) {
		t.Fatalf("used = %v, want the resumed session's later count [60 0]", got)
	}
}

func TestCodexsSubscriptionSearchesASessionResumedAfterManyNewerOnesStarted(t *testing.T) {
	sessions := aSessionsFolder(t, aLogin("account-1", "user-1"))
	writeLog(t, sessions, "rollout-2026-10-14T08-00-00-resumed.jsonl", countedAt(t, "2026-10-15T18:00:00.000Z", "60.0"))
	for at := range newestLogsSearched {
		name := fmt.Sprintf("rollout-2026-10-15T%02d-00-00-later.jsonl", at)
		writeLog(t, sessions, name, countedAt(t, "2026-10-15T10:00:00.000Z", "20.0"))
		// Written before the resumed session was.
		written := time.Now().Add(-time.Hour)
		if err := os.Chtimes(filepath.Join(sessions, day, name), written, written); err != nil {
			t.Fatal(err)
		}
	}

	if got := usedPercents(t, aUsage(sessions, "2026-10-15T00:00:00Z")); !reflect.DeepEqual(got, []float64{60, 0}) {
		t.Fatalf("used = %v, want the resumed session's later count [60 0]", got)
	}
}
