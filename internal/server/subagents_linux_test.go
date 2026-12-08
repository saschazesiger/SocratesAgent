//go:build linux

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/accounts"
	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/catalog"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// fakeOther is the second scripted agent's harness.
const fakeOther = agent.FakeOtherHarness

// A second scripted agent, for a subagent on another agent than its chat's;
// the host processes are this test binary, so it registers in every one.
func init() { agent.Register(fakeOther, agent.NewFake) }

// withAgents gives the catalogue two agents with models, as a discovery
// would have left it: the scripted agent of the chats, and a second one
// (fakeOther) a subagent may run on.
func (c *chatEnv) withAgents(t *testing.T) {
	t.Helper()
	snap := catalog.Snapshot{Schema: 4, RefreshedAt: time.Now().UnixMilli(), Agents: []catalog.Agent{
		{
			ID: agent.FakeHarness, Label: "Scripted agent", Enabled: true, Installed: true, DefaultModel: "mid-model",
			Models: []harnesses.Model{
				{ID: "big-model", Label: "Opus", Hint: "the hardest work", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
				{ID: "mid-model", Label: "Sonnet", Hint: "everyday work", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
				{ID: "small-model", Label: "Haiku", Hint: "fast and cheap"},
			},
		},
		{
			ID: fakeOther, Label: "Other Agent", Enabled: true, Installed: true, DefaultModel: "other-small",
			Models: []harnesses.Model{
				{ID: "other-fast", Label: "Other-Fast", Hint: "Fast, go-to model for everyday work.", Efforts: []string{"low", "high"}, DefaultEffort: "low"},
				{ID: "other-best", Label: "Other-Best", Hint: "Our most capable model for complex work.", Efforts: []string{"low", "high", "max"}, DefaultEffort: "high"},
				{ID: "other-small", Label: "Other-Small", Hint: "Cheap model for easy tasks."},
			},
		},
		// Not installed: no subagent runs on it.
		{ID: "missing", Label: "Missing", Enabled: true, Installed: false},
	}}
	if err := c.srv.store.SetJSON(catalog.CacheKey, snap); err != nil {
		t.Fatal(err)
	}
	c.srv.catalog = catalog.New(c.srv.store, c.srv.Settings)
	// An account of the other agent's, signed in as the scripted agent's
	// always are.
	a := &store.Account{ID: accounts.NewID(), Agent: fakeOther, Label: "Other", Kind: accounts.Subscription, State: accounts.SignedIn}
	if err := accounts.Prepare(c.srv.dataDir, a); err != nil {
		t.Fatal(err)
	}
	if err := c.srv.store.CreateAccount(a); err != nil {
		t.Fatal(err)
	}
}

// callTool has the chat's scripted agent call one chat tool and returns
// what it said back.
func (c *chatEnv) callTool(t *testing.T, chat, key, tool string, args any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	before := len(c.journal(t, chat))
	c.send(t, chat, key, "/calltool "+tool+" "+string(raw))
	// The turn that answers it: one a report started meanwhile ends first.
	evs := c.waitJournal(t, chat, 30*time.Second, tool+" answered", func(evs []agent.Event) bool {
		return len(evs) > before && strings.Contains(allText(evs[before:]), tool+": ") &&
			count(evs[before:], func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded }) > 0
	})
	return allText(evs[before:])
}

// subPassed passes the subagent clock until cond holds for the subagent.
func (c *chatEnv) subPassed(t *testing.T, id, what string, cond func(store.Subagent) bool) store.Subagent {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		c.srv.subs.pass(context.Background())
		sub, err := c.srv.store.GetSubagent(id)
		if err != nil {
			t.Fatal(err)
		}
		if cond(sub) {
			return sub
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %+v", what, sub)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// onlySubagent is the one subagent the chat started.
func (c *chatEnv) onlySubagent(t *testing.T, chat string) store.Subagent {
	t.Helper()
	subs, err := c.srv.store.ListSubagents()
	if err != nil {
		t.Fatal(err)
	}
	var mine []store.Subagent
	for _, s := range subs {
		if s.Chat == chat {
			mine = append(mine, s)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("the chat's subagents: %+v", mine)
	}
	return mine[0]
}

// reportsIn is the messages of the chat's journal that are reports of its
// subagents.
func reportsIn(evs []agent.Event) []agent.Event {
	var out []agent.Event
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && ev.Sender != nil && ev.Sender.Subagent != "" {
			out = append(out, ev)
		}
	}
	return out
}

// A chat's agent starts a subagent on another agent, with a model it names
// by its name: the subagent is a chat of its own, filed in the background,
// in the parent's folder, on that agent and model, whose first message is
// the job; its final answer reaches the parent as a message from it, which
// wakes the parent's agent; it is put down as done and delivered, its chat
// filed done. A subagent has no chat tools.
func TestASubagentOnAnotherAgentReportsByMessage(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	said := c.callTool(t, parent, "start", chattools.StartSubagent, map[string]any{
		"agent": "Other Agent", "model": "Other-Best", "effort": "max", "title": "Check the parser",
		"prompt": "Read parser.go and say what is wrong with it.",
	})
	if !strings.Contains(said, "Started the subagent sub_") || !strings.Contains(said, "“Check the parser” on Other Agent, other-best (effort max)") {
		t.Fatalf("start_subagent said: %s", said)
	}
	sub := c.onlySubagent(t, parent)
	if sub.Harness != fakeOther || sub.Model != "other-best" || sub.Effort != "max" || sub.State != store.SubagentRunning ||
		sub.Jobs != 1 || sub.Title != "Check the parser" {
		t.Fatalf("the subagent: %+v", sub)
	}
	parentRow, _ := c.srv.store.GetSession(parent)
	row, err := c.srv.store.GetSession(sub.Child)
	if err != nil || row.Status != store.StatusBackground || row.Workdir != parentRow.Workdir || row.Harness != fakeOther ||
		row.Model != "other-best" || subOfRow(row) == nil || subOfRow(row).Parent != parent || !unattended(row) {
		t.Fatalf("the subagent's chat: %+v %v", row, err)
	}
	childEvs := c.waitJournal(t, sub.Child, 30*time.Second, "the subagent's turn", turnsEnded(1))
	job, note := "", ""
	for _, ev := range childEvs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser {
			job, note = ev.Text, ev.Note
			if ev.Sender == nil || ev.Sender.Chat != parent || ev.Sender.Subagent != sub.ID || ev.Sender.Job != 1 {
				t.Fatalf("the job's sender: %+v", ev.Sender)
			}
		}
	}
	// The chat shows the job alone; the agent reads Socrates' note with it.
	if job != "Read parser.go and say what is wrong with it." {
		t.Fatalf("the job: %q", job)
	}
	for _, want := range []string{"You are its subagent " + sub.ID, "end your turn with your report", parentRow.Workdir,
		"Other Agent, other-best", "“" + parentRow.Title + "”"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note lacks %q:\n%s", want, note)
		}
	}
	sub = c.subPassed(t, sub.ID, "the report delivered", func(s store.Subagent) bool { return s.Delivered != "" })
	if sub.State != store.SubagentDone || sub.Delivered != store.DeliveredMessage || !strings.HasPrefix(sub.Report, "you said: Read parser.go") {
		t.Fatalf("after its turn: %+v", sub)
	}
	parentEvs := c.waitJournal(t, parent, 30*time.Second, "the report answered", turnsEnded(2))
	reports := reportsIn(parentEvs)
	if len(reports) != 1 || reports[0].Sender.Chat != sub.Child || reports[0].Sender.Title != "Check the parser" ||
		!strings.HasPrefix(reports[0].Text, "you said: Read parser.go") ||
		!strings.Contains(reports[0].Note, "report of your subagent "+sub.ID) {
		t.Fatalf("the report in the parent chat: %+v", reports)
	}
	if row, _ := c.srv.store.GetSession(sub.Child); row.Status != store.StatusDone {
		t.Fatalf("the subagent's chat is %s, not done", row.Status)
	}
	// Passes after it send nothing again.
	c.srv.subs.pass(context.Background())
	c.srv.subs.pass(context.Background())
	time.Sleep(200 * time.Millisecond)
	if n := len(reportsIn(c.journal(t, parent))); n != 1 {
		t.Fatalf("the report came %d times", n)
	}
	// The list carries the subagent with its chat.
	rows, _ := c.srv.store.ListSessions()
	list, _ := json.Marshal(c.srv.views(rows))
	if !strings.Contains(string(list), `"subagents":[{"id":"`+sub.ID+`"`) {
		t.Fatalf("the list: %s", list)
	}
	// A subagent's tools are none of a chat's.
	ep, _ := c.srv.chatToolsEndpoint(sub.Child)
	for _, tool := range []string{chattools.List, chattools.StartSubagent, chattools.CreateTask} {
		if res := ep.Call(context.Background(), tool, json.RawMessage(`{"prompt":"x"}`)); !res.Error || !strings.Contains(res.Text, "no chat tools") {
			t.Fatalf("a subagent called %s: %+v", tool, res)
		}
	}
	// list_subagents says how it stands.
	pep, _ := c.srv.chatToolsEndpoint(parent)
	if res := pep.Call(context.Background(), chattools.ListSubagents, nil); res.Error ||
		!strings.Contains(res.Text, sub.ID+" “Check the parser” on Other Agent, other-best (effort max): done; its report reached you as a message") {
		t.Fatalf("list_subagents: %+v", res)
	}
	// A follow-up goes on in its conversation, and its new report comes
	// back the same way.
	if res := pep.Call(context.Background(), chattools.MessageSub, json.RawMessage(`{"subagent":"`+sub.ID+`","text":"And the tests?"}`)); res.Error ||
		!strings.Contains(res.Text, "Sent to "+sub.ID) {
		t.Fatalf("message_subagent: %+v", res)
	}
	sub = c.subPassed(t, sub.ID, "the second report delivered", func(s store.Subagent) bool { return s.Jobs == 2 && s.Delivered != "" })
	if sub.State != store.SubagentDone || !strings.Contains(sub.Report, "you said: And the tests?") {
		t.Fatalf("after the follow-up: %+v", sub)
	}
	parentEvs = c.waitJournal(t, parent, 30*time.Second, "the second report", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 2 })
	if r := reportsIn(parentEvs)[1]; !strings.Contains(r.Text, "you said: And the tests?") {
		t.Fatalf("the second report: %+v", r)
	}
}

// wait_for_subagents returns the report of a subagent done in time, and no
// message brings it again; one still running after the wait is said to be,
// and its report arrives as a message later.
func TestWaitForSubagentsReturnsTheReportOnce(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	start, _ := json.Marshal(map[string]any{"prompt": "Count the files.", "title": "Count"})
	before := len(c.journal(t, parent))
	c.send(t, parent, "start-wait", "/calltool "+chattools.StartSubagent+" "+string(start)+"\n/calltool "+chattools.WaitSubagents+" {}")
	evs := c.waitJournal(t, parent, 40*time.Second, "the wait answered", func(evs []agent.Event) bool {
		return len(evs) > before && count(evs[before:], func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded }) > 0
	})
	said := allText(evs[before:])
	sub := c.onlySubagent(t, parent)
	// No agent named: the chat's own, on its default model.
	if sub.Harness != agent.FakeHarness || sub.Model != "mid-model" || sub.Effort != "medium" {
		t.Fatalf("the subagent: %+v", sub)
	}
	if !strings.Contains(said, chattools.WaitSubagents+": ## "+sub.ID+" “Count” (Scripted agent, mid-model (effort medium)): done") ||
		!strings.Contains(said, "you said: Count the files.") || strings.Contains(said, "Still running") {
		t.Fatalf("the wait said: %s", said)
	}
	sub, _ = c.srv.store.GetSubagent(sub.ID)
	if sub.Delivered != store.DeliveredTool {
		t.Fatalf("delivered %q", sub.Delivered)
	}
	for i := 0; i < 3; i++ {
		c.srv.subs.pass(context.Background())
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(reportsIn(c.journal(t, parent))); n != 0 {
		t.Fatalf("the report came again as a message (%d)", n)
	}
	// Waiting again names nothing running.
	if said := c.callTool(t, parent, "wait-none", chattools.WaitSubagents, map[string]any{}); !strings.Contains(said, "None of your subagents is running") {
		t.Fatalf("a wait with nothing running: %s", said)
	}

	// One that works longer than the wait.
	c.srv.subs.waitMax = time.Second
	said = c.callTool(t, parent, "start-slow", chattools.StartSubagent, map[string]any{"prompt": "Work long.\n/do /sleep 4", "title": "Slow"})
	if !strings.Contains(said, "Started the subagent") {
		t.Fatalf("start: %s", said)
	}
	var slow store.Subagent
	subs, _ := c.srv.store.ListSubagents()
	for _, s := range subs {
		if s.Title == "Slow" {
			slow = s
		}
	}
	said = c.callTool(t, parent, "wait-slow", chattools.WaitSubagents, map[string]any{"subagents": slow.ID})
	if !strings.Contains(said, "Still running after this wait: "+slow.ID+" “Slow”") {
		t.Fatalf("the short wait said: %s", said)
	}
	slow = c.subPassed(t, slow.ID, "the slow report delivered", func(s store.Subagent) bool { return s.Delivered != "" })
	if slow.Delivered != store.DeliveredMessage || slow.State != store.SubagentDone {
		t.Fatalf("the slow one: %+v", slow)
	}
	c.waitJournal(t, parent, 30*time.Second, "the slow report", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 1 })
	// Named again, a report that reached the agent comes once more, marked.
	c.srv.subs.waitMax = chattools.WaitMax
	if said := c.callTool(t, parent, "wait-again", chattools.WaitSubagents, map[string]any{"subagents": []string{slow.ID}}); !strings.Contains(said, "you had this report before") {
		t.Fatalf("a wait for a delivered one: %s", said)
	}
	// A follow-up sent while a report has reached nobody yet carries it in
	// its answer, and no message brings it after.
	ep, _ := c.srv.chatToolsEndpoint(parent)
	raw, _ := json.Marshal(map[string]any{"prompt": "Quick one.", "title": "Quick"})
	res := ep.Call(context.Background(), chattools.StartSubagent, raw)
	quick := store.Subagent{}
	subs, _ = c.srv.store.ListSubagents()
	for _, s := range subs {
		if s.Title == "Quick" {
			quick = s
		}
	}
	release := c.srv.subs.hold([]string{quick.ID})
	quick = c.subPassed(t, quick.ID, "the quick job done", func(s store.Subagent) bool { return !s.Running() })
	if quick.Delivered != "" {
		t.Fatalf("delivered while held: %+v %s", quick, res.Text)
	}
	res = ep.Call(context.Background(), chattools.MessageSub, json.RawMessage(`{"subagent":"`+quick.ID+`","text":"/do /sleep 2"}`))
	release()
	if res.Error || !strings.Contains(res.Text, "The report of its job before") || !strings.Contains(res.Text, "you said: Quick one.") {
		t.Fatalf("a follow-up over an undelivered report: %+v", res)
	}
	quick = c.subPassed(t, quick.ID, "the second job delivered", func(s store.Subagent) bool { return s.Jobs == 2 && s.Delivered != "" && s.DeliveredAt > 0 })
	evs = c.waitJournal(t, parent, 30*time.Second, "the second job's report", func(evs []agent.Event) bool {
		for _, r := range reportsIn(evs) {
			if r.Sender.Subagent == quick.ID {
				return true
			}
		}
		return false
	})
	for _, r := range reportsIn(evs) {
		if r.Sender.Subagent == quick.ID && strings.Contains(r.Text, "Quick one.") {
			t.Fatalf("the first job's report came as a message too: %+v", r)
		}
	}
}

// The agent and model of a subagent: named, by its name or a loose spelling;
// a model alone finds its agent; an agent or model nobody has is refused
// with what there is. list_agent_models lists the agents that may run one,
// with their models, and a query narrows them.
func TestASubagentsAgentAndModelAreChosen(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	cases := []struct {
		agent, model, effort string
		harness, id, eff     string
		refused              string
	}{
		{model: "other-best", harness: fakeOther, id: "other-best", eff: "high"},
		{model: "Other Fast", harness: fakeOther, id: "other-fast", eff: "low"},
		{model: "sonnet", harness: agent.FakeHarness, id: "mid-model", eff: "medium"},
		{agent: "other", harness: fakeOther, id: "other-small"},
		{agent: "FAKE-OTHER", model: "best", harness: fakeOther, id: "other-best", eff: "high"},
		{agent: "scripted agent", model: "Haiku", harness: agent.FakeHarness, id: "small-model"},
		{model: "gpt-9", refused: "no agent knows a model \"gpt-9\""},
		{agent: "codex", refused: "none of the agents a subagent may run on: fake, fake-other"},
		{agent: "missing", refused: "none of the agents"},
		{agent: fakeOther, model: "other-best", effort: "ultra", refused: "takes low, high, max"},
		{agent: fakeOther, model: "nope", refused: "none of this agent's models"},
	}
	for _, tc := range cases {
		harness, model, effort, err := c.srv.subModel(agent.FakeHarness, tc.agent, tc.model, tc.effort)
		if tc.refused != "" {
			if err == nil || !strings.Contains(err.Error(), tc.refused) {
				t.Errorf("%+v: %v, not refused with %q", tc, err, tc.refused)
			}
			continue
		}
		if err != nil || harness != tc.harness || model != tc.id || effort != tc.eff {
			t.Errorf("%+v: %s %s %s %v", tc, harness, model, effort, err)
		}
	}
	ep, _ := c.srv.chatToolsEndpoint(parent)
	res := ep.Call(context.Background(), chattools.ListModels, nil)
	for _, want := range []string{"## `fake` - Scripted agent (your own agent)", "## `fake-other` - Other Agent",
		"- `other-best`: Our most capable model for complex work.; efforts low, high, max (default high)",
		"Default model: `other-small`."} {
		if res.Error || !strings.Contains(res.Text, want) {
			t.Fatalf("list_agent_models lacks %q:\n%s", want, res.Text)
		}
	}
	if strings.Contains(res.Text, "Missing") {
		t.Fatalf("an agent that is not installed is listed:\n%s", res.Text)
	}
	res = ep.Call(context.Background(), chattools.ListModels, json.RawMessage(`{"agent":"other","query":"capable"}`))
	if res.Error || !strings.Contains(res.Text, "other-best") || strings.Contains(res.Text, "other-fast") || strings.Contains(res.Text, "Scripted") {
		t.Fatalf("list_agent_models of one agent with a query:\n%s", res.Text)
	}
	// The tools a chat is told carry the agents.
	h := c.srv.subagentHarnesses(agent.FakeHarness)
	if len(h) != 2 || h[0].ID != agent.FakeHarness || !h[0].Own || h[1].ID != fakeOther {
		t.Fatalf("the harnesses: %+v", h)
	}
	if words := chattools.SubagentGuidance("mcp__socrates__", h); !strings.Contains(words, "`fake-other` (Other Agent)") ||
		!strings.Contains(words, "mcp__socrates__list_agent_models") {
		t.Fatalf("the guidance: %s", words)
	}
	// An empty prompt is refused before anything starts.
	if res := ep.Call(context.Background(), chattools.StartSubagent, json.RawMessage(`{"agent":"fake-other"}`)); !res.Error || !strings.Contains(res.Text, "Give the subagent its job") {
		t.Fatalf("no prompt: %+v", res)
	}
}

// A subagent stopped by the agent that started it ends without a report and
// without a message; one the person stops is told to that agent; a chat
// deleted takes its subagents along.
func TestSubagentsAreStoppedAndGoWithTheirChat(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	start := func(title string) store.Subagent {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"prompt": "Work.\n/do /sleep 30", "title": title, "agent": fakeOther})
		if res := ep.Call(context.Background(), chattools.StartSubagent, raw); res.Error {
			t.Fatalf("start: %+v", res)
		}
		subs, _ := c.srv.store.ListSubagents()
		for _, s := range subs {
			if s.Title == title {
				c.waitJournal(t, s.Child, 30*time.Second, "its turn started", func(evs []agent.Event) bool {
					return count(evs, func(ev agent.Event) bool { return ev.Type == agent.TypeTurnStarted }) > 0
				})
				return s
			}
		}
		t.Fatalf("no subagent %q", title)
		return store.Subagent{}
	}
	one := start("One")
	res := ep.Call(context.Background(), chattools.StopSubagent, json.RawMessage(`{"subagent":"`+one.ID+`","reason":"Not needed."}`))
	if res.Error || !strings.Contains(res.Text, "Stopped "+one.ID) {
		t.Fatalf("stop_subagent: %+v", res)
	}
	one, _ = c.srv.store.GetSubagent(one.ID)
	if one.State != store.SubagentStopped || one.Delivered != store.DeliveredNobody || !strings.Contains(one.Error, "Not needed.") {
		t.Fatalf("stopped: %+v", one)
	}
	if res := ep.Call(context.Background(), chattools.StopSubagent, json.RawMessage(`{"subagent":"`+one.ID+`"}`)); res.Error || !strings.Contains(res.Text, "stopped already") {
		t.Fatalf("a second stop: %+v", res)
	}
	two := start("Two")
	code, body := c.post(t, "/api/subagents/"+two.ID+"/stop", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("the person's stop: %d %v", code, body)
	}
	two = c.subPassed(t, two.ID, "the stop told", func(s store.Subagent) bool { return s.Delivered != "" })
	if two.State != store.SubagentStopped || two.Delivered != store.DeliveredMessage {
		t.Fatalf("stopped by the person: %+v", two)
	}
	evs := c.waitJournal(t, parent, 30*time.Second, "the stop in the parent", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 1 })
	if r := reportsIn(evs)[0]; !strings.Contains(r.Text, "The person stopped it.") || !strings.Contains(r.Note, "from Socrates") {
		t.Fatalf("the word of the stop: %+v", r)
	}
	if code, _ := c.post(t, "/api/subagents/"+two.ID+"/stop", map[string]any{}); code != http.StatusConflict {
		t.Fatalf("a stop of a stopped one: %d", code)
	}
	// Another chat cannot touch them.
	other := c.createNamed(t, "Other")
	oep, _ := c.srv.chatToolsEndpoint(other)
	if res := oep.Call(context.Background(), chattools.MessageSub, json.RawMessage(`{"subagent":"`+one.ID+`","text":"hi"}`)); !res.Error || !strings.Contains(res.Text, "no subagent") {
		t.Fatalf("another chat's follow-up: %+v", res)
	}
	three := start("Three")
	if err := c.srv.deleteSession(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	for _, s := range []store.Subagent{one, two, three} {
		if _, err := c.srv.store.GetSubagent(s.ID); err == nil {
			t.Fatalf("%s outlived its chat", s.Title)
		}
		if _, err := c.srv.store.GetSession(s.Child); err == nil {
			t.Fatalf("the chat of %s outlived its parent", s.Title)
		}
	}
}

// A subagent outlives a restart of the server: its job goes on in its host,
// the new server's clock finds it from its document, and its report reaches
// the parent once.
func TestASubagentOutlivesARestart(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.StartSubagent,
		json.RawMessage(`{"prompt":"Across a restart.\n/do /sleep 3","title":"Restart","agent":"`+fakeOther+`"}`)); res.Error {
		t.Fatalf("start: %+v", res)
	}
	sub := c.onlySubagent(t, parent)
	c.waitJournal(t, sub.Child, 30*time.Second, "its turn started", func(evs []agent.Event) bool {
		return count(evs, func(ev agent.Event) bool { return ev.Type == agent.TypeTurnStarted }) > 0
	})
	c.restart(t, 100*time.Millisecond, nil)
	sub = c.subPassed(t, sub.ID, "the report after the restart", func(s store.Subagent) bool { return s.Delivered != "" && s.DeliveredAt > 0 })
	if sub.State != store.SubagentDone || sub.Delivered != store.DeliveredMessage || !strings.Contains(sub.Report, "slept") {
		t.Fatalf("after the restart: %+v", sub)
	}
	evs := c.waitJournal(t, parent, 30*time.Second, "the report", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 1 })
	for i := 0; i < 3; i++ {
		c.srv.subs.pass(context.Background())
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(reportsIn(c.journal(t, parent))); n != 1 {
		t.Fatalf("the report came %d times: %v", n, reportsIn(evs))
	}
}

// A message claimed for delivery whose send a restart cut short is sent at
// the next pass, once.
func TestAReportClaimedButNotSentGoesOnce(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.StartSubagent, json.RawMessage(`{"prompt":"Quick.","title":"Claimed"}`)); res.Error {
		t.Fatalf("start: %+v", res)
	}
	sub := c.onlySubagent(t, parent)
	release := c.srv.subs.hold([]string{sub.ID})
	c.subPassed(t, sub.ID, "the job done", func(s store.Subagent) bool { return !s.Running() })
	// As a server that died between its claim and its send left it.
	if _, err := c.srv.store.UpdateSubagent(sub.ID, func(x *store.Subagent) error {
		x.Delivered, x.DeliveredAt = store.DeliveredMessage, 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	release()
	sub = c.subPassed(t, sub.ID, "sent", func(s store.Subagent) bool { return s.DeliveredAt > 0 })
	c.waitJournal(t, parent, 30*time.Second, "the report", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 1 })
	// Sent again (a pass that read it before it was marked): one message.
	c.srv.subs.deliver(context.Background(), sub.ID)
	_, _ = c.srv.store.UpdateSubagent(sub.ID, func(x *store.Subagent) error { x.DeliveredAt = 0; return nil })
	c.srv.subs.deliver(context.Background(), sub.ID)
	time.Sleep(500 * time.Millisecond)
	if n := len(reportsIn(c.journal(t, parent))); n != 1 {
		t.Fatalf("the report came %d times", n)
	}
}

// A wait the parent's turn gives up (its person stopped it) takes nothing:
// the report arrives as a message once the subagent is done.
func TestAWaitThatIsStoppedLeavesTheReportToAMessage(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	start, _ := json.Marshal(map[string]any{"prompt": "Long.\n/do /sleep 6", "title": "Waited"})
	c.send(t, parent, "start-and-wait", "/calltool "+chattools.StartSubagent+" "+string(start)+"\n/calltool "+chattools.WaitSubagents+" {}")
	var sub store.Subagent
	deadline := time.Now().Add(20 * time.Second)
	for sub.ID == "" && time.Now().Before(deadline) {
		if subs, _ := c.srv.store.ListSubagents(); len(subs) == 1 {
			sub = subs[0]
		}
		time.Sleep(50 * time.Millisecond)
	}
	if sub.ID == "" {
		t.Fatal("no subagent started")
	}
	time.Sleep(time.Second)
	if code, body := c.post(t, "/api/chats/"+parent+"/interrupt", map[string]any{"client_id": "stop-wait"}); code >= 300 {
		t.Fatalf("interrupt: %d %v", code, body)
	}
	sub = c.subPassed(t, sub.ID, "the report delivered", func(s store.Subagent) bool { return s.Delivered != "" && s.DeliveredAt > 0 })
	if sub.State != store.SubagentDone || sub.Delivered != store.DeliveredMessage {
		t.Fatalf("after the stopped wait: %+v", sub)
	}
	c.waitJournal(t, parent, 30*time.Second, "the report as a message", func(evs []agent.Event) bool { return len(reportsIn(evs)) == 1 })
}

// A chat runs at most subsPerChat subagents at once; a subagent of a chat
// in a GitHub repository works in its worktree with its credentials.
func TestSubagentBoundsAndTheParentsRepository(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	for i := 0; i < subsPerChat; i++ {
		if err := c.srv.store.CreateSubagent(&store.Subagent{ID: "sub_busy" + string(rune('a'+i)), Chat: parent, Child: "none",
			Title: "Busy", Harness: agent.FakeHarness, State: store.SubagentRunning, Jobs: 1, TurnAt: time.Now().UnixMilli()}); err != nil {
			t.Fatal(err)
		}
	}
	ep, _ := c.srv.chatToolsEndpoint(parent)
	res := ep.Call(context.Background(), chattools.StartSubagent, json.RawMessage(`{"prompt":"One more."}`))
	if !res.Error || !strings.Contains(res.Text, "the most it may at once") {
		t.Fatalf("a ninth subagent: %+v", res)
	}
	// The repository: a subagent's tools carry its parent's, and its git
	// credentials are asked for as the parent's.
	repoChat := &store.Session{ID: "repochat000000000000000000000001", ClientID: "repo-chat", Title: "In a repository",
		Harness: agent.FakeHarness, Kind: store.KindChat, State: store.StateRunning, Workdir: c.data,
		Repo: "acme/widget", Branch: "socrates/x", Base: "main"}
	if err := c.srv.store.CreateSession(repoChat); err != nil {
		t.Fatal(err)
	}
	repo := c.srv.subRepo(&subOptions{ID: "sub_x", Parent: repoChat.ID})
	if repo == nil || repo.FullName != "acme/widget" || repo.Branch != "socrates/x" || repo.Base != "main" || repo.Worktree != c.data {
		t.Fatalf("the subagent's repository: %+v", repo)
	}
	if c.srv.subRepo(&subOptions{ID: "sub_x", Parent: "gone"}) != nil || c.srv.subRepo(&subOptions{ID: "sub_x", Parent: parent}) != nil {
		t.Fatal("a parent that is gone, or in a folder, has a repository")
	}
}

// A subagent whose turn ends with a wakeup of its own due (Claude Code's
// ScheduleWakeup) is not done yet: its answer now is no report. Once
// nothing is scheduled any more, it is.
func TestASubagentWithAWakeupDueRunsOn(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.StartSubagent,
		json.RawMessage(`{"prompt":"Look again later.\n/do /schedule 4","title":"Later"}`)); res.Error {
		t.Fatalf("start: %+v", res)
	}
	sub := c.onlySubagent(t, parent)
	c.waitJournal(t, sub.Child, 30*time.Second, "its turn ended with a wakeup", func(evs []agent.Event) bool {
		return count(evs, func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded }) > 0 &&
			count(evs, func(ev agent.Event) bool { return ev.Type == agent.TypeSchedules }) > 0
	})
	for i := 0; i < 5; i++ {
		c.srv.subs.pass(context.Background())
		time.Sleep(100 * time.Millisecond)
	}
	if got, _ := c.srv.store.GetSubagent(sub.ID); !got.Running() {
		t.Fatalf("ended while its wakeup was due: %+v", got)
	}
	got := c.subPassed(t, sub.ID, "done once the wakeup is gone", func(s store.Subagent) bool { return !s.Running() })
	if got.State != store.SubagentDone {
		t.Fatalf("after the wakeup: %+v", got)
	}
}

// A job that fails or is stopped by the clock takes its message out of the
// chat's outbox if its agent never took it up: no later host runs a job
// that says it ended. A follow-up's message, the next job's, stays.
func TestAnEndedJobLeavesNoMessageToRunLater(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withAgents(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.StartSubagent,
		json.RawMessage(`{"prompt":"Slow.\n/do /sleep 20","title":"Unsent"}`)); res.Error {
		t.Fatalf("start: %+v", res)
	}
	sub := c.onlySubagent(t, parent)
	// As a host that never acknowledged the job left it, and the next job's.
	for _, key := range []string{"subagent-" + sub.ID + "-job-1", "subagent-" + sub.ID + "-job-2"} {
		if _, err := c.srv.store.PutOutbox(sub.Child, key, json.RawMessage(`{"op":"send","text":"x"}`)); err != nil {
			t.Fatal(err)
		}
	}
	c.srv.endJob(context.Background(), sub.ID, 1, store.SubagentFailed, "", "Its agent did not take up the job.")
	pending, err := c.srv.store.Outbox(sub.Child)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ClientID != "subagent-"+sub.ID+"-job-2" {
		t.Fatalf("the outbox after the job failed: %+v", pending)
	}
	_ = c.srv.store.ClearOutbox(sub.Child)
}
