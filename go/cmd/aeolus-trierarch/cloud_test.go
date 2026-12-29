package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// aStandInTrierarch is a program in the trierarch's place: it writes its first word and what keeps it to the file, then reads its
// standard input until it closes.
func aStandInTrierarch(t *testing.T, said string) string {
	t.Helper()
	program := filepath.Join(t.TempDir(), "aeolus-trierarch")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$1\" \"$AEOLUS_TRIERARCH_CLOUD_KEPT\" > '" + said + "'\ncat > /dev/null\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program
}

func TestTheCloudProcessRunKeepsRunsTheCloudCommandAndEndsOnceRunStopsIt(t *testing.T) {
	said := filepath.Join(t.TempDir(), "said")
	process, err := startCloud(aStandInTrierarch(t, said), os.Environ())
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-process.Exited():
		t.Fatal("the cloud process ended before run stopped it")
	case <-time.After(300 * time.Millisecond):
	}
	process.Stop()

	select {
	case <-process.Exited():
	default:
		t.Fatal("the cloud process still runs after run stopped it")
	}
	text, err := os.ReadFile(said)
	if err != nil || string(text) != "cloud 1\n" {
		t.Errorf("the program was run as %q, %v, want the cloud command, kept by run", text, err)
	}
}

func TestACloudProcessThatRunKeepsLearnsThatRunIsGoneWhenItsStandardInputCloses(t *testing.T) {
	reader, writer := io.Pipe()
	gone := parentGoneOf([]string{"AEOLUS_TRIERARCH_CLOUD_KEPT=1"}, []string{"cloud"}, reader)

	select {
	case <-gone:
		t.Fatal("run counts as gone while it holds the standard input open")
	case <-time.After(100 * time.Millisecond):
	}
	_ = writer.Close()

	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("run does not count as gone after the standard input closed")
	}
}

func TestOnlyACloudProcessThatRunKeepsWatchesItsStandardInput(t *testing.T) {
	cases := []struct {
		name    string
		environ []string
		words   []string
	}{
		{"the cloud command run by hand", []string{"PATH=/usr/bin"}, []string{"cloud"}},
		{"another command", []string{"AEOLUS_TRIERARCH_CLOUD_KEPT=1"}, []string{"status"}},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			if gone := parentGoneOf(each.environ, each.words, nil); gone != nil {
				t.Error("it watches its standard input, want none watched")
			}
		})
	}
}
