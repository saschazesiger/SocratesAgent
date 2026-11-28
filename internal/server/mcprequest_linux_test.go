//go:build linux

package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/config"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// mcpEnv is a chat env whose Admin has three MCP servers: always (on in
// every chat), db and web (off).
func mcpEnv(t *testing.T) *chatEnv {
	t.Helper()
	c := newChatEnv(t, time.Hour)
	next := c.srv.Settings()
	next.MCP.Servers = []config.MCPServerSetting{
		{Name: "always", Type: "stdio", Command: "/bin/true", Default: true},
		{Name: "db", Type: "stdio", Command: "/bin/true", Description: "The orders database, read-only."},
		{Name: "web", Type: "stdio", Command: "/bin/true"},
	}
	if err := c.srv.saveSettings(next); err != nil {
		t.Fatal(err)
	}
	return c
}

// mcpAsk is the chat's last request_mcp_server question for name.
func (c *chatEnv) mcpAsk(t *testing.T, id, name string) (string, *askuser.Payload) {
	t.Helper()
	for _, a := range agent.Fold(c.journal(t, id)).Asks {
		if p := askuser.Decode(a.Payload); p != nil && p.MCP == name {
			return a.ID, p
		}
	}
	t.Fatalf("no question asks for %s", name)
	return "", nil
}

func mcpAnswer(option string) map[string]any {
	return map[string]any{"answers": map[string]any{"q1": map[string]any{"selected": []string{option}}}}
}

// An agent is told the MCP servers its chat has off and asks for one with
// request_mcp_server: the person gets Socrates' question with what the
// server is and what the agent wants it for, and their yes switches it on in
// the chat - the host parks, the next one has the server, and the answer
// reaches the agent there, which then has the server and no longer offers
// it. A server that is on, unknown or asked for already is not asked again.
func TestAnAgentAsksForAnMCPServerAndTheYesSwitchesItOn(t *testing.T) {
	c := mcpEnv(t)
	id := c.create(t)
	if got := c.reply(t, id, "m1", "/mcp"); !strings.Contains(got, "mcp on: [always]") || !strings.Contains(got, "db") ||
		!strings.Contains(got, "web") || strings.Contains(got, "may ask for: [always") {
		t.Fatalf("the agent's servers: %s", got)
	}
	if got := c.reply(t, id, "m2", "/requestmcp nosuch to read"); !strings.Contains(got, "no MCP server `nosuch`") {
		t.Fatalf("an unknown server: %s", got)
	}
	if got := c.reply(t, id, "m3", "/requestmcp always to read"); !strings.Contains(got, "switched on in this chat already") {
		t.Fatalf("a server that is on: %s", got)
	}
	if got := c.reply(t, id, "m4", "/requestmcp db"); !strings.Contains(got, "Say what you would use `db` for") {
		t.Fatalf("no reason: %s", got)
	}
	got := c.reply(t, id, "m5", "/requestmcp db to count last week's orders")
	if !strings.Contains(got, "asks the person to switch on `db`") {
		t.Fatalf("the request: %s", got)
	}
	ask, p := c.mcpAsk(t, id, "db")
	q := p.Questions[0]
	if !strings.Contains(got, ask) || p.MCPSeal == "" || q.AllowDelegate || q.AllowOther || len(q.Options) != 2 ||
		q.Options[0].ID != askuser.MCPOn || !strings.Contains(q.Context, "to count last week's orders") ||
		!strings.Contains(q.Context, "The orders database, read-only.") || !strings.Contains(q.Question, "`db`") {
		t.Fatalf("the question: %s %+v", got, p)
	}
	if again := c.reply(t, id, "m6", "/requestmcp db to count"); !strings.Contains(again, "Question "+ask+" already asks") {
		t.Fatalf("asked again: %s", again)
	}

	readies := count(c.journal(t, id), func(ev agent.Event) bool {
		return ev.Type == agent.TypeProcess && ev.State == agent.ProcessReady
	})
	turns := count(c.journal(t, id), isEv(agent.TypeTurnEnded))
	if code, body := c.post(t, "/api/chats/"+id+"/asks/"+ask+"/answer", map[string]any{"client_id": "yes",
		"answer": mcpAnswer(askuser.MCPOn)}); code != http.StatusOK && code != http.StatusAccepted {
		t.Fatalf("the answer: %d %v", code, body)
	}
	events := c.waitJournal(t, id, 20*time.Second, "the answer's turn", turnsEnded(turns+1))
	if parked := count(events, func(ev agent.Event) bool {
		return ev.Type == agent.TypeProcess && ev.State == agent.ProcessParked
	}); parked == 0 {
		t.Fatal("the host did not park for the server")
	}
	if n := count(events, func(ev agent.Event) bool {
		return ev.Type == agent.TypeProcess && ev.State == agent.ProcessReady
	}); n != readies+1 {
		t.Fatalf("%d agents started for the answer", n-readies)
	}
	if text := lastText(events); !strings.Contains(text, "Socrates switched the MCP server `db` on for this chat") {
		t.Fatalf("the answer as the agent got it: %s", text)
	}
	row, err := c.srv.store.GetSession(id)
	if err != nil || !readMCPChoices(row.Options)["db"] {
		t.Fatalf("the chat's choices: %v %v", readMCPChoices(row.Options), err)
	}
	if got := c.reply(t, id, "m7", "/mcp"); !strings.Contains(got, "mcp on: [always,db]") || strings.Contains(got, "may ask for: [db") {
		t.Fatalf("the agent's servers after the yes: %s", got)
	}
	if got := c.reply(t, id, "m8", "/requestmcp db to count"); !strings.Contains(got, "switched on in this chat already") {
		t.Fatalf("a server switched on: %s", got)
	}
}

// A no keeps the server off and stands: the agent is told to do without it,
// and asking again is refused. An answer that comes while the agent works
// waits for its turn to end; the yes to another server then reaches it after
// one park.
func TestANoKeepsTheServerOffAndAYesWaitsForTheTurn(t *testing.T) {
	c := mcpEnv(t)
	id := c.create(t)
	c.reply(t, id, "m1", "/requestmcp web to fetch the page")
	ask, _ := c.mcpAsk(t, id, "web")
	turns := count(c.journal(t, id), isEv(agent.TypeTurnEnded))
	if code, body := c.post(t, "/api/chats/"+id+"/asks/"+ask+"/answer", map[string]any{"client_id": "no",
		"answer": mcpAnswer(askuser.MCPOff)}); code != http.StatusOK {
		t.Fatalf("the answer: %d %v", code, body)
	}
	events := c.waitJournal(t, id, 15*time.Second, "the no's turn", turnsEnded(turns+1))
	if text := lastText(events); !strings.Contains(text, "The MCP server `web` stays off") {
		t.Fatalf("the no as the agent got it: %s", text)
	}
	if count(events, func(ev agent.Event) bool { return ev.Type == agent.TypeProcess && ev.State == agent.ProcessParked }) != 0 {
		t.Fatal("a no parked the host")
	}
	if got := c.reply(t, id, "m2", "/requestmcp web to fetch it after all"); !strings.Contains(got, "said no to switching on `web`") {
		t.Fatalf("asked again after a no: %s", got)
	}

	c.reply(t, id, "m3", "/requestmcp db to count")
	ask, _ = c.mcpAsk(t, id, "db")
	turns = count(c.journal(t, id), isEv(agent.TypeTurnEnded))
	c.send(t, id, "m4", "/sleep 1.5")
	c.waitJournal(t, id, 10*time.Second, "the sleep's turn", func(evs []agent.Event) bool {
		return agent.Fold(evs).Turn != nil
	})
	if code, body := c.post(t, "/api/chats/"+id+"/asks/"+ask+"/answer", map[string]any{"client_id": "yes",
		"answer": mcpAnswer(askuser.MCPOn)}); code != http.StatusOK {
		t.Fatalf("the answer: %d %v", code, body)
	}
	events = c.waitJournal(t, id, 20*time.Second, "the answer's turn", turnsEnded(turns+2))
	var order []string
	for _, ev := range events {
		switch {
		case ev.Type == agent.TypeTurnEnded:
			order = append(order, "end")
		case ev.Type == agent.TypeProcess && ev.State == agent.ProcessParked:
			order = append(order, "park")
		case ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && ev.AnswerTo == ask:
			order = append(order, "answer")
		}
	}
	if got := strings.Join(order, ","); !strings.HasSuffix(got, "end,park,answer,end") {
		t.Fatalf("the answer did not wait for the turn and the park: %s", got)
	}
	if got := c.reply(t, id, "m5", "/mcp"); !strings.Contains(got, "mcp on: [always,db]") {
		t.Fatalf("the agent's servers after the yes: %s", got)
	}
}

// Only Socrates' own question switches a server on: a question that names a
// server without the seal, or whose seal belongs to another question or
// chat, switches nothing.
func TestOnlyASealedQuestionSwitchesAServerOn(t *testing.T) {
	c := mcpEnv(t)
	p, err := c.srv.mcpQuestion(&store.Session{ID: "c1"}, chattools.MCPOffer{Name: "db"}, "to count")
	if err != nil {
		t.Fatal(err)
	}
	yes, _ := json.Marshal(mcpAnswer(askuser.MCPOn))
	no, _ := json.Marshal(mcpAnswer(askuser.MCPOff))
	ask := func(p askuser.Payload) *agent.Ask { return &agent.Ask{ID: "ask_1", Payload: p.JSON()} }
	if got := c.srv.approvedMCP("c1", ask(p), yes); got != "db" {
		t.Fatalf("a sealed question's yes: %q", got)
	}
	if got := c.srv.approvedMCP("c1", ask(p), no); got != "" {
		t.Fatalf("a no: %q", got)
	}
	if got := c.srv.approvedMCP("c2", ask(p), yes); got != "" {
		t.Fatalf("another chat's seal: %q", got)
	}
	forged := p
	forged.Questions = append([]askuser.Question(nil), p.Questions...)
	forged.Questions[0].Question = "May the agent go on?"
	if got := c.srv.approvedMCP("c1", ask(forged), yes); got != "" {
		t.Fatalf("a seal on another question: %q", got)
	}
	bare := p
	bare.MCPSeal = ""
	if got := c.srv.approvedMCP("c1", ask(bare), yes); got != "" {
		t.Fatalf("no seal: %q", got)
	}
	// ask_user never makes one: the fields are not read from the model.
	parsed, err := askuser.Parse(json.RawMessage(`{"question":"Switch on db?","blocks":"the count","options":[{"id":"on","label":"Yes"}],"mcp":"db","mcp_seal":"` + p.MCPSeal + `"}`))
	if err != nil || parsed.MCP != "" || parsed.MCPSeal != "" {
		t.Fatalf("ask_user took the fields: %+v %v", parsed, err)
	}
}
