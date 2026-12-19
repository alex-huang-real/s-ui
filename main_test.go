package main

import (
	"strings"
	"testing"
)

func TestOfflineCheckIsRedacted(t *testing.T) {
	for _, input := range []string{"private", `{"private":"key","inbounds":[{"type":"private"}]}`} {
		var out strings.Builder
		if checkAgentConfig(strings.NewReader(input), &out) != 1 || out.Len() == 0 || strings.Contains(out.String(), "private") {
			t.Fatalf("unexpected diagnostics %q", out.String())
		}
	}
}
