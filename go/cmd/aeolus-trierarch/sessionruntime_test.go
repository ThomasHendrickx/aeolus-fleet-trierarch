package main

import (
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
)

func TestTheHostSessionRuntimeLinksEachShipsScratchFolderInTheShortScratchLinksFolder(t *testing.T) {
	at := paths.Of("/Users/someone", "")

	running, ok := sessionRuntime(at, "/usr/local/bin/aeolus-trierarch", config.Configuration{}).(sessions.Runtime)

	if !ok || running.ScratchLinks != "/Users/someone/.aeolus/t" {
		t.Fatalf("the host session runtime's scratch links = %q (a host runtime: %t), want /Users/someone/.aeolus/t", running.ScratchLinks, ok)
	}
}
