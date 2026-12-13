package main

import (
	"runtime"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
)

func TestMacOSHostSessionsHaveShortScratchLinks(t *testing.T) {
	at := paths.Of("/Users/someone", "")

	if got := scratchLinksOn("darwin", at); got != "/Users/someone/.aeolus/t" {
		t.Fatalf("the scratch links on macOS = %q, want /Users/someone/.aeolus/t", got)
	}
}

func TestLinuxHostSessionsHaveNoScratchLinks(t *testing.T) {
	at := paths.Of("/home/someone", "")

	if got := scratchLinksOn("linux", at); got != "" {
		t.Fatalf("the scratch links on Linux = %q, want none: TMPDIR stays the scratch folder", got)
	}
}

func TestTheHostSessionRuntimeLinksScratchFoldersOnlyOnMacOS(t *testing.T) {
	at := paths.Of("/Users/someone", "")
	want := ""
	if runtime.GOOS == "darwin" {
		want = "/Users/someone/.aeolus/t"
	}

	running, ok := sessionRuntime(at, "/usr/local/bin/aeolus-trierarch", config.Configuration{}).(sessions.Runtime)

	if !ok || running.ScratchLinks != want {
		t.Fatalf("the host session runtime's scratch links = %q (a host runtime: %t), want %q", running.ScratchLinks, ok, want)
	}
}
