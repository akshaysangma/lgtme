package main

import (
	"strings"
	"testing"
)

func TestLookupAgentGemini(t *testing.T) {
	_, err := lookupAgent("Gemini")
	if err == nil || !strings.Contains(err.Error(), "no longer supports Gemini CLI") || !strings.Contains(err.Error(), "Antigravity CLI") ||
		!strings.Contains(err.Error(), "claude, opencode, codex") {
		t.Fatalf("gemini: %v", err)
	}
}
