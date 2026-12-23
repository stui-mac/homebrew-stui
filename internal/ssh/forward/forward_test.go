package forward

import (
	"strings"
	"testing"
)

func TestTruncateOutput(t *testing.T) {
	long := strings.Repeat("x", 200)
	got := truncateOutput("  multiple   spaces \n here "+long, maxErrorOutput)
	if strings.Contains(got, "\n") || strings.Contains(got, "   ") {
		t.Fatalf("whitespace not collapsed: %q", got)
	}
	if runes := []rune(got); len(runes) != maxErrorOutput {
		t.Fatalf("expected %d runes, got %d", maxErrorOutput, len(runes))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix: %q", got)
	}
}

func TestTruncateOutputShort(t *testing.T) {
	if got := truncateOutput("bind: address already in use", maxErrorOutput); got != "bind: address already in use" {
		t.Fatalf("short output must pass through unchanged: %q", got)
	}
}
