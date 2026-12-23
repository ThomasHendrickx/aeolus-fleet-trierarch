package main

import (
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/claudecode"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
)

func TestClaudeCodesUsageIsReadOnTheModelTokenOnlyWhereSessionsRunOnIt(t *testing.T) {
	at := paths.Paths{ModelToken: "/home/operator/.aeolus/trierarch/model-token", Homes: "/home/operator/.aeolus/trierarch/homes"}
	cases := []struct {
		name    string
		runtime *config.Runtime
		want    string
	}{
		{"on the host", nil, ""},
		{"in containers", &config.Runtime{Kind: "container"}, at.ModelToken},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			read := usageOf(config.Configuration{Runtime: each.runtime}, map[string]string{}, "/home/operator", at, nil)

			if got := read.Harnesses["claude-code"].(*claudecode.Usage).ModelToken; got != each.want {
				t.Fatalf("ModelToken = %q, want %q", got, each.want)
			}
		})
	}
}
