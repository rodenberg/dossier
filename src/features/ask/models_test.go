package ask

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dossier/src/shared/llm"
	"dossier/src/shared/sessiontest"
)

// The stand-in asks for one search, then answers once it sees the result.
const standIn = `#!/bin/sh
input=$(cat)
case "$input" in
*"## result of search_journal"*) echo "See ∞/journal/2026/December/22/standup.md" ;;
*) echo '<tool_call>{"name":"search_journal","arguments":{"words":"coupa"}}</tool_call>' ;;
esac
`

func TestAskRunsTheToolsForClaudeOnceItWasNamed(t *testing.T) {
	dossier := sessiontest.New(t)
	dossier.Write("∞/journal/2026/December/22/standup.md", "We discussed the Coupa loader.")
	program := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(program, []byte(standIn), 0o700); err != nil {
		t.Fatal(err)
	}
	service := NewService(dossier.Holder, dossier.Device)
	service.findClaude = func() (string, error) { return program, nil }
	store := dossier.Device.For(dossier.Session.WorkspaceID)
	ctx := context.Background()
	// Nothing listens here, so no local model is offered.
	if err := llm.Save(store, llm.RoleAsk, llm.Choice{Provider: llm.Ollama, Address: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	if err := service.SetModel(ctx, claudePrefix+"haiku"); err == nil {
		t.Fatal("Claude was accepted before it was named")
	}
	if err := llm.Save(store, llm.RoleRules, llm.Choice{Model: "haiku"}); err != nil {
		t.Fatal(err)
	}
	setup, err := service.Setup(ctx)
	if err != nil || len(setup.Models) != 1 || setup.Model != "" || !strings.HasPrefix(setup.Models[0].Label, "Claude haiku") {
		t.Fatalf("%+v %v", setup, err)
	}
	if err := service.SetModel(ctx, setup.Models[0].Name); err != nil {
		t.Fatal(err)
	}
	if setup, err = service.Setup(ctx); err != nil || setup.Model != claudePrefix+"haiku" || setup.Problem != "" {
		t.Fatalf("%+v %v", setup, err)
	}
	answer, err := service.Ask(ctx, "What about Coupa?", nil, "")
	if err != nil || len(answer.Searches) != 1 || len(answer.Files) != 1 {
		t.Fatalf("%+v %v", answer, err)
	}
	// The local provider is still the one that is listed.
	if kept := localChoice(store, llm.Load(store, llm.RoleAsk)); kept.Address != "http://127.0.0.1:1" {
		t.Fatalf("%+v", kept)
	}
}
