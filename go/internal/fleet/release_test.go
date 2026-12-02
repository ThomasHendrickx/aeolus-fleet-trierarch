package fleet

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// aFleetRefusingConfirmation answers every confirmation with the status and body given, and keeps the body it was asked.
func aFleetRefusingConfirmation(t *testing.T, status int, body string) (*string, Client) {
	t.Helper()
	asked := new(string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, _ := io.ReadAll(r.Body)
		*asked = string(text)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return asked, Client{URL: server.URL, CrewToken: "aeolus_ct_v1_trierarch"}
}

func aListedReport() *reconciler.ReleaseReport {
	return &reconciler.ReleaseReport{State: "listed", Repositories: []reconciler.ReleasedRepository{{
		Repository: "aeolus-fleet",
		Files:      []reconciler.ReleasedFile{{Path: "README.md", Change: "modified"}, {Path: "new draft.txt", Change: "untracked"}},
		Total:      2,
	}}}
}

func TestAConfirmationCarriesItsReleaseReport(t *testing.T) {
	recorded, client := aFleetAnswering(t, map[string]string{"/api/v1/fleet/confirmCrewRelease": `{}`})

	if err := client.ConfirmRelease(scout, aListedReport()); err != nil {
		t.Fatal(err)
	}

	sameJSON(t, recorded.asked["/api/v1/fleet/confirmCrewRelease"], `{"shipId":"`+scout+`","releaseReport":{"state":"listed","repositories":[{"repository":"aeolus-fleet","files":[{"path":"README.md","change":"modified"},{"path":"new draft.txt","change":"untracked"}],"total":2,"isCut":false}]}}`)
}

func TestAConfirmationCarriesAReportNotListedWithItsReason(t *testing.T) {
	recorded, client := aFleetAnswering(t, map[string]string{"/api/v1/fleet/confirmCrewRelease": `{}`})

	if err := client.ConfirmRelease(scout, &reconciler.ReleaseReport{State: "notListed", Reason: "git status failed"}); err != nil {
		t.Fatal(err)
	}

	sameJSON(t, recorded.asked["/api/v1/fleet/confirmCrewRelease"], `{"shipId":"`+scout+`","releaseReport":{"state":"notListed","reason":"git status failed"}}`)
}

func TestARefusedReleaseReportIsATypedRefusalNamingTheFieldCoreRefused(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantFor string
	}{
		{
			name:    "a malformed field, as core names its path",
			status:  http.StatusBadRequest,
			body:    `{"code":"BAD_REQUEST","message":"✖ Invalid option: expected one of \"modified\"|\"deleted\"|\"untracked\"\n  → at releaseReport.repositories[0].files[0].change"}`,
			wantFor: "releaseReport.repositories.0.files.0.change",
		},
		{
			name:    "a report over its limit in bytes",
			status:  http.StatusBadRequest,
			body:    `{"code":"BAD_REQUEST","message":"✖ A release report is at most 65536 bytes\n  → at releaseReport"}`,
			wantFor: "releaseReport",
		},
		{
			name:    "a request body too large for core to read",
			status:  http.StatusRequestEntityTooLarge,
			body:    `{"code":"PAYLOAD_TOO_LARGE","message":"The request body is over 1 MiB"}`,
			wantFor: "releaseReport",
		},
		{
			name:    "a refusal whose message names no field",
			status:  http.StatusBadRequest,
			body:    `{"code":"BAD_REQUEST","message":"The release report is malformed"}`,
			wantFor: "releaseReport",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, client := aFleetRefusingConfirmation(t, test.status, test.body)

			err := client.ConfirmRelease(scout, aListedReport())

			var refused *ReleaseReportRefusal
			if !errors.As(err, &refused) {
				t.Fatalf("ConfirmRelease(%s) = %v, want a ReleaseReportRefusal", test.body, err)
			}
			if refused.Field != test.wantFor {
				t.Fatalf("ConfirmRelease(%s) refused field %q, want %q", test.body, refused.Field, test.wantFor)
			}
			var refusal *Refusal
			if !errors.As(err, &refusal) {
				t.Fatalf("ConfirmRelease(%s) = %v, want core's refusal within it", test.body, err)
			}
		})
	}
}

func TestARefusalOfAConfirmationWithoutAReportIsCoresOwn(t *testing.T) {
	_, client := aFleetRefusingConfirmation(t, http.StatusBadRequest, `{"code":"BAD_REQUEST","message":"✖ Invalid input\n  → at shipId"}`)

	err := client.ConfirmRelease(scout, nil)

	var refused *ReleaseReportRefusal
	if errors.As(err, &refused) {
		t.Fatalf("ConfirmRelease without a report = %v, want no ReleaseReportRefusal", err)
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != "BAD_REQUEST" {
		t.Fatalf("ConfirmRelease without a report = %v, want core's BAD_REQUEST", err)
	}
}

func TestAConfirmationRefusedForAnotherReasonIsNoReleaseReportRefusal(t *testing.T) {
	_, client := aFleetRefusingConfirmation(t, http.StatusConflict, `{"code":"CREW_REQUEST_NOT_RELEASING","message":"scout's crew request is not releasing: nothing to confirm"}`)

	err := client.ConfirmRelease(scout, aListedReport())

	var refused *ReleaseReportRefusal
	if errors.As(err, &refused) {
		t.Fatalf("ConfirmRelease = %v, want no ReleaseReportRefusal", err)
	}
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != "CREW_REQUEST_NOT_RELEASING" {
		t.Fatalf("ConfirmRelease = %v, want core's CREW_REQUEST_NOT_RELEASING", err)
	}
}
