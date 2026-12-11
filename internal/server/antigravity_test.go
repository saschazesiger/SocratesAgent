//go:build linux

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/accounts"
	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/config"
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

// An Antigravity chat runs through its host on the agent's CLI, and with
// Antigravity's default settings it never moves to another Google account
// at a limit: no account of it may be used automatically, so no automatic
// switch, and a limit card's "Continue with" takes only an account the
// person allowed (here the key). The account picker still moves it by hand.
func TestAnAntigravityChatKeepsItsGoogleAccountByDefault(t *testing.T) {
	withFakeAgents(t)
	c := newChatEnv(t, time.Hour)
	a := c.agyAccount(t, "Google A", accounts.Subscription, "")
	b := c.agyAccount(t, "Google B", accounts.Subscription, "")
	key := c.agyAccount(t, "Gemini key", accounts.APIKey, "gemini-test-secret")
	list, _, _ := c.listAccounts(t)
	for _, v := range list {
		if v.Automatic {
			t.Fatalf("%s may be used automatically", v.Label)
		}
	}
	// Without an account chosen there is none to take.
	if code, body := c.post(t, "/api/chats", map[string]any{"client_id": "agy-none", "harness": accounts.Antigravity,
		"workdir_mode": "custom", "workdir": c.data}); code != http.StatusConflict || !strings.Contains(fmt.Sprint(body["error"]), "may be used automatically") {
		t.Fatalf("a chat with no account chosen: %d %v", code, body)
	}
	for _, v := range list {
		if v.State != accounts.SignedIn {
			t.Fatalf("%s is %s", v.Label, v.State)
		}
	}
	id := c.createAgentChat(t, accounts.Antigravity, map[string]any{"account": a})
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

	// "Continue with" an account not allowed for it is refused; with the
	// key, once allowed, it goes on.
	code, body := c.post(t, "/api/chats/"+id+"/account", map[string]any{"client_id": "cw-b", "account": b, "continue": true})
	if code != http.StatusConflict || !strings.Contains(body["error"].(string), "may not be used automatically") {
		t.Fatalf("continue with B: %d %v", code, body)
	}
	if code, raw := c.rawCall(t, "PATCH", "/api/accounts/"+key, map[string]any{"automatic": true}); code != http.StatusOK ||
		!strings.Contains(raw, `"automatic":true`) {
		t.Fatalf("allow the key: %d %s", code, raw)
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

// Antigravity's account settings are the person's: with the other Google
// account allowed to be used automatically, its chat moves to it by itself
// at a limit, as any agent's does.
func TestAntigravityAccountSettingsAreThePersons(t *testing.T) {
	withFakeAgents(t)
	c := newChatEnv(t, time.Hour)
	next := c.srv.Settings()
	next.Harnesses.Antigravity.Accounts.Pick = config.PickMostLeft
	if err := c.srv.saveSettings(next); err != nil {
		t.Fatal(err)
	}
	a := c.agyAccount(t, "Google A", accounts.Subscription, "")
	b := c.agyAccount(t, "Google B", accounts.Subscription, "")
	if code, raw := c.rawCall(t, "PATCH", "/api/accounts/"+b, map[string]any{"automatic": true}); code != http.StatusOK {
		t.Fatalf("allow B: %d %s", code, raw)
	}
	id := c.createAgentChat(t, accounts.Antigravity, map[string]any{"account": a})
	c.sendTaken(t, id, "m1", "hello there")
	c.waitJournal(t, id, 30*time.Second, "the first turn", turnsEnded(1))
	c.send(t, id, "m2", "/limit")
	events := c.waitJournal(t, id, 30*time.Second, "the switch", func(evs []agent.Event) bool {
		return count(evs, isEv(agent.TypeAccountSwitched)) > 0
	})
	var moved agent.Event
	for _, ev := range events {
		if ev.Type == agent.TypeAccountSwitched {
			moved = ev
		}
	}
	if moved.To != b {
		t.Fatalf("the chat moved to %+v, not to B", moved)
	}
}
