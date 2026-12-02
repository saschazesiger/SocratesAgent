package askuser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
)

// In a chat nobody reads - a subagent, a run of a recurring task - ask_user
// asks nobody: the call is answered at once with what to do instead, and
// nothing reaches Put. A chat somebody reads asks as before.
func TestAskUserInAChatNobodyReadsAsksNobody(t *testing.T) {
	ask := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"ask_user","arguments":{"question":"Which file?","blocks":"The fix waits for it.","options":[{"label":"a.go"},{"label":"b.go"}]}}}`
	for _, tc := range []struct {
		name string
		ep   chattools.Endpoint
		want string
	}{
		{"subagent", chattools.Endpoint{Socket: "/s", Token: "t", Sub: &chattools.Sub{ID: "sub_1"}}, "you are a subagent"},
		{"run", chattools.Endpoint{Socket: "/s", Token: "t", Run: &chattools.Run{Task: "task_1"}}, "run of a recurring task"},
	} {
		put := 0
		m := &MCP{Chats: tc.ep, Put: func(context.Context, Call) (string, error) { put++; return "ask_1", nil }}
		out := handle(t, m, context.Background(), ask)
		raw, _ := json.Marshal(out)
		if put != 0 || !strings.Contains(string(raw), tc.want) || !strings.Contains(string(raw), `"isError":true`) {
			t.Fatalf("%s: put %d, answered %s", tc.name, put, raw)
		}
	}
	put := 0
	m := &MCP{Chats: chattools.Endpoint{Socket: "/s", Token: "t"}, Put: func(context.Context, Call) (string, error) { put++; return "ask_1", nil }}
	handle(t, m, context.Background(), ask)
	if put != 1 {
		t.Fatalf("a chat somebody reads did not ask (%d)", put)
	}
	if UnattendedText(chattools.Endpoint{Sub: &chattools.Sub{ID: "x"}}) != "" {
		t.Fatal("an endpoint that cannot be called is no chat of Socrates'")
	}
}
