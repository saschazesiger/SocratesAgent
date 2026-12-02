//go:build linux

package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/accounts"
	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// agyAccount adds an Antigravity account: a Google sign-in (with the fake
// agy's login in its folder) or an API key.
func (c *chatEnv) agyAccount(t *testing.T, label, kind, key string) string {
	t.Helper()
	body := map[string]any{"agent": accounts.Antigravity, "kind": kind, "label": label}
	if key != "" {
		body["key"] = key
	}
	code, raw := c.rawCall(t, "POST", "/api/accounts", body)
	if code != http.StatusCreated {
		t.Fatalf("create %s: %d %s", label, code, raw)
	}
	var out struct {
		Account accountView `json:"account"`
	}
	_ = json.Unmarshal([]byte(raw), &out)
	id := out.Account.ID
	if kind == accounts.Subscription {
		file := filepath.Join(accounts.Folder(c.data, accounts.Antigravity, id), ".gemini", "antigravity-cli", "antigravity-oauth-token")
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(`{"fake":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// An Antigravity chat runs through its host on the agent's CLI, and at a
// limit never moves to another Google account: not by the automatic switch
// (even with it on), and not by a limit card's "Continue with", which takes
// an API key only. The account picker still moves it by hand.
func TestAnAntigravityChatNeverRotatesGoogleAccounts(t *testing.T) {
	withFakeAgents(t)
	c := newChatEnv(t, time.Hour)
	a := c.agyAccount(t, "Google A", accounts.Subscription, "")
	b := c.agyAccount(t, "Google B", accounts.Subscription, "")
	key := c.agyAccount(t, "Gemini key", accounts.APIKey, "gemini-test-secret")
	list, _, _ := c.listAccounts(t)
	for _, v := range list {
		if v.State != accounts.SignedIn {
			t.Fatalf("%s is %s", v.Label, v.State)
		}
	}
	id := c.createAgentChat(t, accounts.Antigravity, map[string]any{"account": a, "auto_switch": true})
	c.sendTaken(t, id, "m1", "hello there")
	if got := lastSaid(c.waitJournal(t, id, 30*time.Second, "the first turn", turnsEnded(1))); got == "" {
		t.Fatal("the agent said nothing")
	}

	// The dashboard has the account's windows from agy, and its plan from
	// the chat's session.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		acct, _ := c.store.GetAccount(a)
		if acct.Plan == "Google AI Pro" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the plan: %+v", acct)
		}
	}
	list, _, _ = c.listAccounts(t)
	for _, v := range list {
		labels := []string{}
		for _, w := range v.Limits {
			labels = append(labels, w.Label)
		}
		want := "7d 5h Claude and GPT 7d Claude and GPT 5h"
		if v.Kind == accounts.APIKey {
			want = ""
		}
		if got := strings.Join(labels, " "); got != want {
			t.Fatalf("%s's windows: %q", v.Label, got)
		}
	}

	c.send(t, id, "m2", "/limit")
	events := c.waitJournal(t, id, 30*time.Second, "the limit", turnsEnded(2))
	if p := agent.Fold(events); p.LastTurn == nil || p.LastTurn.Outcome != agent.OutcomeLimited {
		t.Fatalf("the limited turn: %+v", p.LastTurn)
	}
	// The fake says "reset after 2h0m0s": the account renews then.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		acct, _ := c.store.GetAccount(a)
		if left := time.Until(time.UnixMilli(acct.LimitedUntil)); left > 110*time.Minute && left <= 2*time.Hour {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("A is not marked limited for two hours: %d", acct.LimitedUntil)
		}
	}
	// The automatic switch would act at once; give it the time it needs.
	time.Sleep(2 * time.Second)
	if n := count(c.journal(t, id), isEv(agent.TypeAccountSwitched)); n != 0 {
		t.Fatalf("the chat was moved by itself: %d switches", n)
	}

	// "Continue with" another Google account is refused; with the key it
	// goes on.
	code, body := c.post(t, "/api/chats/"+id+"/account", map[string]any{"client_id": "cw-b", "account": b, "continue": true})
	if code != http.StatusConflict || !strings.Contains(body["error"].(string), "API key") {
		t.Fatalf("continue with B: %d %v", code, body)
	}
	code, body = c.post(t, "/api/chats/"+id+"/account", map[string]any{"client_id": "cw-key", "account": key, "continue": true})
	if code >= 300 {
		t.Fatalf("continue with the key: %d %v", code, body)
	}
	events = c.waitJournal(t, id, 30*time.Second, "the turn carried on with the key", turnsEnded(3))
	if p := agent.Fold(events); p.LastTurn == nil || p.LastTurn.Account != key || p.LastTurn.Outcome != agent.OutcomeCompleted {
		t.Fatalf("the carried-on turn: %+v", p.LastTurn)
	}

	// By hand, outside a limit, any of its accounts.
	code, body = c.post(t, "/api/chats/"+id+"/account", map[string]any{"client_id": "pick-b", "account": b})
	if code >= 300 {
		t.Fatalf("switch to B by hand: %d %v", code, body)
	}
	c.send(t, id, "m3", "and on B?")
	events = c.waitJournal(t, id, 30*time.Second, "a turn on B", turnsEnded(4))
	if p := agent.Fold(events); p.LastTurn == nil || p.LastTurn.Account != b || p.LastTurn.Outcome != agent.OutcomeCompleted {
		t.Fatalf("the turn on B: %+v", p.LastTurn)
	}
	for _, ev := range c.journal(t, id) {
		if strings.Contains(ev.Text, "gemini-test-secret") || strings.Contains(string(ev.Content), "gemini-test-secret") {
			t.Fatalf("the journal holds the key: %+v", ev)
		}
	}
}
