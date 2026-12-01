//go:build !windows

package opencode

import (
	"strings"
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// Every prompt carries the instructions of the model it runs on as its
// system, which OpenCode adds to its own: a switch needs nothing more, and a
// model without instructions sends none.
func TestAPromptCarriesItsModelsInstructions(t *testing.T) {
	a := &Adapter{spec: agent.StartSpec{Instructions: map[string]string{"anthropic/claude-sonnet-4-5": "NOTE-SONNET"}}}
	j := job{kind: jobPrompt, msg: agent.Outgoing{MessageID: "m1", Text: "hello"}}
	system := func(model string) any {
		a.model = model
		body, err := a.bodyLocked(j, "msg_1")
		if err != nil {
			t.Fatal(err)
		}
		return body.(map[string]any)["system"]
	}
	want := "The person's instructions for anthropic/claude-sonnet-4-5, the model this chat runs on:\n\nNOTE-SONNET"
	if got := system("anthropic/claude-sonnet-4-5"); got != want {
		t.Fatalf("system = %q, want %q", got, want)
	}
	if got := system("openai/gpt-5.5"); got != nil {
		t.Fatalf("a model without instructions sent %q", got)
	}
}

// Short replies ride on every prompt's system, with or without the model's
// instructions.
func TestAPromptCarriesShortReplies(t *testing.T) {
	a := &Adapter{spec: agent.StartSpec{Concise: true, Instructions: map[string]string{"m/with": "NOTE"}}}
	j := job{kind: jobPrompt, msg: agent.Outgoing{MessageID: "m1", Text: "hello"}}
	for _, model := range []string{"m/with", "m/without"} {
		a.model = model
		body, err := a.bodyLocked(j, "msg_1")
		if err != nil {
			t.Fatal(err)
		}
		system, _ := body.(map[string]any)["system"].(string)
		if !strings.HasSuffix(system, agent.ConciseGuidance) || (model == "m/with") != strings.Contains(system, "NOTE") {
			t.Fatalf("%s: system = %q", model, system)
		}
	}
}
