//go:build linux

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/catalog"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

// taskEnv is a chat env whose workspace is a folder of its own, with a
// parent chat on the scripted agent.
func newTaskEnv(t *testing.T) (*chatEnv, string) {
	t.Helper()
	c := newChatEnv(t, time.Hour)
	next := c.srv.Settings()
	next.Workspace.Root = t.TempDir()
	if err := c.srv.saveSettings(next); err != nil {
		t.Fatal(err)
	}
	return c, c.create(t)
}

// makeTask has the parent's agent make a task through its tool, and
// returns it.
func (c *chatEnv) makeTask(t *testing.T, parent, title, instructions string) store.Task {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"title": title, "instructions": instructions, "every": "6h"})
	before := len(c.journal(t, parent))
	c.send(t, parent, "make-"+title, "/calltool "+chattools.CreateTask+" "+string(args))
	evs := c.waitJournal(t, parent, 15*time.Second, "the task made", func(evs []agent.Event) bool {
		return len(evs) > before && count(evs[before:], func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded }) > 0
	})
	if !journalSays(evs, "Made the recurring task “"+title+"”") {
		t.Fatalf("the tool did not make the task: %s", allText(evs))
	}
	tasks, err := c.srv.store.ListTasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Title == title {
			return task
		}
	}
	t.Fatalf("no task %q in %+v", title, tasks)
	return store.Task{}
}

func (c *chatEnv) createNamed(t *testing.T, name string) string {
	t.Helper()
	code, body := c.post(t, "/api/chats", map[string]any{"client_id": "create-" + name, "harness": "fake",
		"title": name, "workdir_mode": "custom", "workdir": c.data})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, body)
	}
	return body["session"].(map[string]any)["id"].(string)
}

// journalSays is whether an assistant text part of the journal holds s.
func journalSays(evs []agent.Event, s string) bool {
	return strings.Contains(allText(evs), s)
}

func allText(evs []agent.Event) string {
	var b strings.Builder
	for _, m := range agent.Fold(evs).Messages {
		for _, part := range m.Parts {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

// runEnded passes the task clock until the task has no run going on.
func (c *chatEnv) runEnded(t *testing.T, id string) store.Task {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		c.srv.tasks.pass(context.Background())
		task, err := c.srv.store.GetTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if task.Run == nil {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run did not end: %+v", task.Run)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A chat's agent makes a recurring task; the clock starts its run in a chat
// of its own, filed in the background, with the instructions; the run's
// update reaches the parent chat as a message from the task, which wakes its
// agent; the run is put down in the task's history, its chat filed done, and
// the next run is an interval later. The session list carries the task with
// its chat, and the run's chat says which run it is.
func TestARecurringTaskRunsAndPostsIntoItsChat(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Qwen watch",
		"Check whether Qwen 4 is out.\n/calltool "+chattools.PostUpdate+` {"text": "Qwen 4 is out: https://example.com/qwen4"}`)
	if task.State != store.TaskActive || task.EveryS != 6*3600 || task.Harness != agent.FakeHarness || task.Chat != parent ||
		task.NextRunAt == 0 || !strings.Contains(task.Workdir, "task-") {
		t.Fatalf("the task: %+v", task)
	}
	if info, err := os.Stat(task.Workdir); err != nil || !info.IsDir() {
		t.Fatalf("its folder: %v", err)
	}
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run == nil || task.Runs != 1 {
		t.Fatalf("no run started: %+v", task)
	}
	runChat := task.Run.Chat
	row, err := c.srv.store.GetSession(runChat)
	if err != nil || row.Status != store.StatusBackground || row.Workdir != task.Workdir || taskOfRow(row) == nil ||
		taskOfRow(row).N != 1 || row.Title != "Qwen watch · run 1" {
		t.Fatalf("the run's chat: %+v %v", row, err)
	}
	// A second pass while it runs starts no second run.
	c.srv.tasks.pass(context.Background())
	if again, _ := c.srv.store.GetTask(task.ID); again.Runs != 1 {
		t.Fatalf("a second run started: %+v", again)
	}
	runEvs := c.waitJournal(t, runChat, 15*time.Second, "the run's turn", turnsEnded(1))
	if !journalSays(runEvs, "post_task_update: Posted.") {
		t.Fatalf("the run: %s", allText(runEvs))
	}
	prompt := ""
	for _, ev := range runEvs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser {
			prompt = ev.Text
		}
	}
	for _, want := range []string{"Run 1 of the recurring task “Qwen watch”", "every 6 hours", "Check whether Qwen 4 is out.",
		"This is the first run", task.Workdir, "NOTES.md"} {
		if !strings.Contains(prompt, want) && !(want == "This is the first run" && strings.Contains(prompt, "this is the first run")) {
			t.Fatalf("the run's instructions lack %q:\n%s", want, prompt)
		}
	}
	parentEvs := c.waitJournal(t, parent, 15*time.Second, "the update answered", turnsEnded(2))
	var update *agent.Event
	for i, ev := range parentEvs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && ev.Sender != nil && ev.Sender.Task == task.ID {
			update = &parentEvs[i]
		}
	}
	if update == nil || update.Text != "Qwen 4 is out: https://example.com/qwen4" || update.Sender.Run != 1 ||
		update.Sender.Chat != runChat || !strings.Contains(update.Note, "update that run 1 of your recurring task “Qwen watch”") {
		t.Fatalf("the update in the parent chat: %+v", update)
	}
	task = c.runEnded(t, task.ID)
	if len(task.History) != 1 || task.History[0].Outcome != store.RunCompleted || task.History[0].Posted != 1 ||
		task.Posted != 1 || task.Failures != 0 || task.State != store.TaskActive {
		t.Fatalf("after the run: %+v", task)
	}
	if left := time.UnixMilli(task.NextRunAt).Sub(time.UnixMilli(task.History[0].StartedAt)); left != 6*time.Hour {
		t.Fatalf("the next run is %s after the first", left)
	}
	if row, _ := c.srv.store.GetSession(runChat); row.Status != store.StatusDone {
		t.Fatalf("the run's chat is %s, not done", row.Status)
	}
	// The list carries the task with its chat.
	rows, _ := c.srv.store.ListSessions()
	list, _ := json.Marshal(c.srv.views(rows))
	if !strings.Contains(string(list), `"recurring":[{"id":"`+task.ID+`"`) {
		t.Fatalf("the list: %s", list)
	}
	// The run's chat posts nothing once its run has ended.
	ep, _ := c.srv.chatToolsEndpoint(runChat)
	if res := ep.Call(context.Background(), chattools.PostUpdate, json.RawMessage(`{"text":"late"}`)); !res.Error ||
		!strings.Contains(res.Text, "This run has ended") {
		t.Fatalf("a late post: %+v", res)
	}
	// The parent's tools see the task; a run's tools are not a chat's.
	parentEp, _ := c.srv.chatToolsEndpoint(parent)
	if res := parentEp.Call(context.Background(), chattools.ListTasks, nil); res.Error ||
		!strings.Contains(res.Text, "id "+task.ID+": “Qwen watch”, active, its next run in 5 hours") ||
		!strings.Contains(res.Text, "Last update") {
		t.Fatalf("list_recurring_tasks: %+v", res)
	}
	if res := ep.Call(context.Background(), chattools.CreateTask, json.RawMessage(`{"title":"x","instructions":"y","every":"1h"}`)); !res.Error {
		t.Fatalf("a run made a task: %+v", res)
	}
	if res := ep.Call(context.Background(), chattools.List, nil); !res.Error || !strings.Contains(res.Text, "has only") {
		t.Fatalf("a run listed the chats: %+v", res)
	}
	// A message to a run's chat files it back in the background.
	c.send(t, runChat, "poke-run", "hello")
	if row, _ := c.srv.store.GetSession(runChat); row.Status != store.StatusBackground {
		t.Fatalf("a run's chat written to is %s", row.Status)
	}
	// The second run is told what the first posted.
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(7 * time.Hour) })
	if _, err := c.srv.store.UpdateTask(task.ID, func(t *store.Task) error {
		t.Instructions = "Check again."
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run == nil || task.Run.N != 2 {
		t.Fatalf("no second run: %+v", task)
	}
	second := c.waitJournal(t, task.Run.Chat, 15*time.Second, "the second run", turnsEnded(1))
	for _, ev := range second {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && (!strings.Contains(ev.Text, "run 1: Qwen 4 is out") ||
			!strings.Contains(ev.Text, "Run 1, ")) {
			t.Fatalf("the second run is not told the first one's update:\n%s", ev.Text)
		}
	}
}

// A run that finds the job done finishes the task with a last update: the
// parent hears it, the task is done, and no run follows however long one
// waits. Stopping a task by the person is the same end without an update.
func TestARunFinishesItsTask(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Release watch",
		"/calltool "+chattools.FinishTask+` {"reason": "It is out.", "update": "Version 2 was released today."}`+"\n"+
			"/calltool "+chattools.FinishTask+` {"reason": "It is out.", "update": "Version 2 was released today."}`)
	c.srv.tasks.pass(context.Background())
	task = c.runEnded(t, task.ID)
	if task.State != store.TaskDone || task.EndReason != "It is out." || task.NextRunAt != 0 || len(task.History) != 1 ||
		task.History[0].Outcome != store.RunFinished || task.EndRun != 1 {
		t.Fatalf("after the finishing run: %+v", task)
	}
	evs := c.waitJournal(t, parent, 15*time.Second, "the last update answered", turnsEnded(2))
	found := false
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.Sender != nil && ev.Sender.Task == task.ID && ev.Text == "Version 2 was released today." &&
			strings.Contains(ev.Note, "The run ended the task with it (It is out.)") {
			found = true
		}
	}
	if !found {
		t.Fatal("the parent did not hear that the task is done")
	}
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(100 * time.Hour) })
	c.srv.tasks.pass(context.Background())
	if again, _ := c.srv.store.GetTask(task.ID); again.Runs != 1 || again.Run != nil {
		t.Fatalf("a done task ran again: %+v", again)
	}
	// The buttons refuse a task that ended.
	if code, _ := c.post(t, "/api/tasks/"+task.ID+"/run", map[string]any{}); code != http.StatusConflict {
		t.Fatalf("run now on a done task: %d", code)
	}
}

// A run that cannot start counts as failed; after taskMaxFailures in a row
// the task pauses and its chat is told. Resuming it runs it at once with
// the count back at zero.
func TestFailingRunsPauseTheTask(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Broken", "Check something.")
	if _, err := c.srv.store.UpdateTask(task.ID, func(t *store.Task) error { t.Harness = "nope"; return nil }); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	c.srv.tasks.setNow(func() time.Time { return clock })
	for i := 0; i < taskMaxFailures; i++ {
		c.srv.tasks.pass(context.Background())
		clock = clock.Add(7 * time.Hour)
	}
	task, _ = c.srv.store.GetTask(task.ID)
	if task.State != store.TaskPaused || task.Failures != taskMaxFailures || task.Runs != taskMaxFailures ||
		task.History[0].Outcome != store.RunNotStarted || !strings.Contains(task.EndReason, "Paused after 5 failed runs") {
		t.Fatalf("after %d failures: %+v", taskMaxFailures, task)
	}
	// No chat of a run that did not start is left.
	rows, _ := c.srv.store.ListSessions()
	for i := range rows {
		if taskOfRow(&rows[i]) != nil {
			t.Fatalf("a run's chat is left: %+v", rows[i])
		}
	}
	evs := c.waitJournal(t, parent, 15*time.Second, "the pause answered", turnsEnded(2))
	told := false
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.Sender != nil && ev.Sender.Task == task.ID &&
			strings.Contains(ev.Text, "failed 5 times in a row and is paused") {
			told = true
		}
	}
	if !told {
		t.Fatal("the chat was not told the task paused")
	}
	c.srv.tasks.pass(context.Background())
	if again, _ := c.srv.store.GetTask(task.ID); again.Runs != taskMaxFailures {
		t.Fatal("a paused task ran")
	}
	// The parent's agent cannot resume it as it was; the person can.
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.ChangeTask, json.RawMessage(`{"task":"`+task.ID+`","paused":false}`)); !res.Error ||
		!strings.Contains(res.Text, "new instructions") {
		t.Fatalf("the agent resumed a task Socrates paused: %+v", res)
	}
	// While it is paused, the sweep keeps its chat, filed done long ago.
	if err := c.srv.store.SetSessionStatus(parent, store.StatusDone); err != nil {
		t.Fatal(err)
	}
	c.srv.sweep(context.Background(), time.Now().Add(365*24*time.Hour))
	if _, err := c.srv.store.GetSession(parent); err != nil {
		t.Fatalf("the sweep deleted the chat of a paused task: %v", err)
	}
	if code, body := c.post(t, "/api/tasks/"+task.ID+"/resume", map[string]any{}); code != http.StatusOK {
		t.Fatalf("resume: %d %v", code, body)
	}
	task, _ = c.srv.store.GetTask(task.ID)
	if task.State != store.TaskActive || task.Failures != 0 || task.NextRunAt > clock.UnixMilli() || task.AutoPaused {
		t.Fatalf("after resume: %+v", task)
	}
	// Paused a third time, it stops for good.
	for pause := 2; pause <= taskMaxAutoPauses; pause++ {
		for i := 0; i < taskMaxFailures; i++ {
			c.srv.tasks.pass(context.Background())
			clock = clock.Add(7 * time.Hour)
		}
		task, _ = c.srv.store.GetTask(task.ID)
		if pause < taskMaxAutoPauses {
			if task.State != store.TaskPaused {
				t.Fatalf("pause %d: %+v", pause, task)
			}
			if _, err := c.srv.store.UpdateTask(task.ID, func(t *store.Task) error { c.srv.tasks.setPaused(t, false, ""); return nil }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if task.State != store.TaskStopped || !strings.Contains(task.EndReason, "Stopped after 5 failed runs") {
		t.Fatalf("after the third pause: %+v", task)
	}
}

// A run that is still going when its time is up is stopped and counted as
// failed; a run whose chat somebody deleted ends as stopped.
func TestARunThatTakesTooLongIsStopped(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Slow", "Take your time.")
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run == nil {
		t.Fatal("no run")
	}
	c.srv.tasks.runLimit = 0
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run != nil || len(task.History) != 1 || task.History[0].Outcome != store.RunTimedOut || task.Failures != 1 {
		t.Fatalf("after the time ran out: %+v", task)
	}
	c.srv.tasks.runLimit = time.Hour
	if code, body := c.post(t, "/api/tasks/"+task.ID+"/run", map[string]any{}); code != http.StatusOK {
		t.Fatalf("run now: %d %v", code, body)
	}
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run == nil || task.Run.N != 2 {
		t.Fatalf("run now did not run: %+v", task)
	}
	if err := c.srv.deleteSession(context.Background(), task.Run.Chat); err != nil {
		t.Fatal(err)
	}
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run != nil || task.History[1].Outcome != store.RunStopped {
		t.Fatalf("after its chat was deleted: %+v", task)
	}
}

// The parent's agent changes, pauses and stops its tasks; another chat
// cannot touch them; deleting the parent chat deletes its tasks with the
// chats of their runs and their folders.
func TestATasksChatManagesItAndTakesItAlong(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Watch", "/calltool "+chattools.PostUpdate+` {"text": "news"}`)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	call := func(ep chattools.Endpoint, tool string, args any) chattools.Response {
		raw, _ := json.Marshal(args)
		return ep.Call(context.Background(), tool, raw)
	}
	if res := call(ep, chattools.ChangeTask, map[string]any{"task": task.ID, "every": "2m"}); !res.Error || !strings.Contains(res.Text, "at most every 5 minutes") {
		t.Fatalf("too often: %+v", res)
	}
	if res := call(ep, chattools.ChangeTask, map[string]any{"task": task.ID, "every": "1d", "paused": true, "title": "Daily watch"}); res.Error ||
		!strings.Contains(res.Text, "“Daily watch”") || !strings.Contains(res.Text, "it is paused and runs every day") {
		t.Fatalf("change: %+v", res)
	}
	other := c.createNamed(t, "other")
	otherEp, _ := c.srv.chatToolsEndpoint(other)
	if res := call(otherEp, chattools.StopTask, map[string]any{"task": task.ID}); !res.Error || !strings.Contains(res.Text, "no recurring task") {
		t.Fatalf("another chat stopped it: %+v", res)
	}
	if res := call(ep, chattools.ChangeTask, map[string]any{"task": task.ID, "paused": false}); res.Error || !strings.Contains(res.Text, "active") {
		t.Fatalf("resume: %+v", res)
	}
	c.srv.tasks.pass(context.Background())
	task = c.runEnded(t, task.ID)
	runChat := task.History[0].Chat
	if res := call(ep, chattools.StopTask, map[string]any{"task": task.ID, "reason": "Not needed."}); res.Error {
		t.Fatalf("stop: %+v", res)
	}
	if again, _ := c.srv.store.GetTask(task.ID); again.State != store.TaskStopped || again.EndReason != "Not needed." {
		t.Fatalf("after stop: %+v", again)
	}
	if err := c.srv.deleteSession(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	if _, err := c.srv.store.GetTask(task.ID); err == nil {
		t.Fatal("the task outlived its chat")
	}
	if _, err := c.srv.store.GetSession(runChat); err == nil {
		t.Fatal("the run's chat outlived the task")
	}
	if _, err := os.Stat(task.Workdir); !os.IsNotExist(err) {
		t.Fatalf("the task's folder outlived it: %v", err)
	}
}

func TestIntervalsAreReadAndWorded(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"30m": 30 * time.Minute, "6h": 6 * time.Hour, "1d": 24 * time.Hour, "1h30m": 90 * time.Minute,
		"2 days": 48 * time.Hour, "90": 90 * time.Minute, "1 week": 7 * 24 * time.Hour, "1h and 15 minutes": 75 * time.Minute,
	} {
		if got, err := parseEvery(text); err != nil || got != want {
			t.Errorf("%q: %s %v", text, got, err)
		}
	}
	for _, bad := range []string{"", "soon", "1 month", "h", "nan", "inf", "1e30", "-5", "99999999d"} {
		if _, err := parseEvery(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if _, err := checkEvery("4m"); err == nil {
		t.Error("4 minutes was taken")
	}
	if _, err := checkEvery("31d"); err == nil {
		t.Error("31 days was taken")
	}
	for seconds, want := range map[int64]string{3600: "every hour", 86400: "every day", 6 * 3600: "every 6 hours",
		5400: "every 1 hour 30 minutes", 2 * 86400: "every 2 days", 300: "every 5 minutes"} {
		if got := everyWords(seconds); got != want {
			t.Errorf("%d: %q, not %q", seconds, got, want)
		}
	}
}

// withModels gives the catalogue a list of models for the scripted agent, as
// a discovery would have left it.
func (c *chatEnv) withModels(t *testing.T) {
	t.Helper()
	snap := catalog.Snapshot{Schema: 4, RefreshedAt: time.Now().UnixMilli(), Agents: []catalog.Agent{{
		ID: agent.FakeHarness, Label: "Scripted agent", Enabled: true, Installed: true,
		Models: []harnesses.Model{
			{ID: "big-model", Label: "Opus", Hint: "the hardest work", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
			{ID: "mid-model", Label: "Sonnet", Hint: "everyday work", Efforts: []string{"low", "medium", "high"}, DefaultEffort: "medium"},
			{ID: "small-model", Label: "Haiku", Hint: "fast and cheap"},
		},
	}}}
	if err := c.srv.store.SetJSON(catalog.CacheKey, snap); err != nil {
		t.Fatal(err)
	}
	c.srv.catalog = catalog.New(c.srv.store, c.srv.Settings)
}

// The agent is told the models it may choose from, names one by its name
// ("Sonnet") or its id, and an effort it offers; another is refused with the
// list. The person changes a task's title, description, interval, model and
// effort with PATCH, which checks them the same way; a task that ended takes
// no change.
func TestATasksModelIsChosenFromTheListAndThePersonEditsIt(t *testing.T) {
	c, parent := newTaskEnv(t)
	c.withModels(t)
	if got := c.srv.toolModels(agent.FakeHarness); len(got) != 3 || got[1].Label != "Sonnet" {
		t.Fatalf("the models the agent is told: %+v", got)
	}
	if words := chattools.ModelChoice(c.srv.toolModels(agent.FakeHarness)); !strings.Contains(words, "- mid-model (Sonnet): everyday work; efforts low, medium, high") ||
		!strings.Contains(words, "the one the person names") {
		t.Fatalf("the tool's words about the models: %s", words)
	}
	ep, _ := c.srv.chatToolsEndpoint(parent)
	call := func(args any) chattools.Response {
		raw, _ := json.Marshal(args)
		return ep.Call(context.Background(), chattools.CreateTask, raw)
	}
	if res := call(map[string]any{"title": "A", "instructions": "x", "every": "1h", "model": "gpt-9"}); !res.Error ||
		!strings.Contains(res.Text, "big-model, mid-model, small-model") {
		t.Fatalf("an unknown model: %+v", res)
	}
	if res := call(map[string]any{"title": "A", "instructions": "x", "every": "1h", "model": "Sonnet", "effort": "max"}); !res.Error ||
		!strings.Contains(res.Text, "takes low, medium, high") {
		t.Fatalf("an effort the model does not take: %+v", res)
	}
	// A full id that names one of them among its words, as an agent knows
	// its models (claude-haiku-5-5 for haiku).
	if res := call(map[string]any{"title": "Full", "instructions": "x", "every": "1h", "model": "vendor-small-model-5-5", "first_run_in": "1d"}); res.Error ||
		!strings.Contains(res.Text, "on small-model") {
		t.Fatalf("a full id: %+v", res)
	}
	if tasks, _ := c.srv.store.ListTasks(); len(tasks) == 1 {
		_ = c.srv.store.DeleteTask(tasks[0].ID)
	}
	res := call(map[string]any{"title": "Watch", "instructions": "Look.", "every": "1h", "model": "sonnet", "first_run_in": "1d"})
	if res.Error || !strings.Contains(res.Text, "on mid-model") {
		t.Fatalf("Sonnet by its name: %+v", res)
	}
	tasks, _ := c.srv.store.ListTasks()
	task := tasks[0]
	if task.Model != "mid-model" || task.Effort != "medium" {
		t.Fatalf("the task's model: %q %q", task.Model, task.Effort)
	}
	patch := func(body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		res, decoded := c.do(t, c.client, "PATCH", "/api/tasks/"+task.ID, string(raw))
		return res.StatusCode, decoded
	}
	if code, body := patch(map[string]any{"model": "nope"}); code != http.StatusBadRequest {
		t.Fatalf("an unknown model by the person: %d %v", code, body)
	}
	code, body := patch(map[string]any{"title": "Daily watch", "instructions": "Look closer.", "every": "1d", "model": "Haiku"})
	if code != http.StatusOK {
		t.Fatalf("edit: %d %v", code, body)
	}
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Title != "Daily watch" || task.Instructions != "Look closer." || task.EveryS != 86400 || task.Model != "small-model" || task.Effort != "" {
		t.Fatalf("after the edit: %+v", task)
	}
	if code, _ := patch(map[string]any{"effort": "high", "model": "big-model"}); code != http.StatusOK {
		t.Fatalf("model and effort: %d", code)
	}
	if task, _ = c.srv.store.GetTask(task.ID); task.Model != "big-model" || task.Effort != "high" || task.Title != "Daily watch" {
		t.Fatalf("after the second edit: %+v", task)
	}
	if code, body := c.post(t, "/api/tasks/"+task.ID+"/stop", map[string]any{}); code != http.StatusOK {
		t.Fatalf("stop: %d %v", code, body)
	}
	if code, _ := patch(map[string]any{"title": "x"}); code != http.StatusConflict {
		t.Fatalf("an ended task edited: %d", code)
	}
	if code, _ := c.do(t, c.client, "PATCH", "/api/tasks/task_none", `{"title":"x"}`); code.StatusCode != http.StatusNotFound {
		t.Fatalf("a task that is not there: %d", code.StatusCode)
	}
}

// A task ends by itself: 30 days when nobody said, or the span or the day it
// was given, within a year. On that day the clock ends it - after a run
// going on - and its chat is told; a new end runs it again. A task of the
// first builds, without an end, is given one.
func TestATaskEndsOnItsEndDate(t *testing.T) {
	c, parent := newTaskEnv(t)
	ep, _ := c.srv.chatToolsEndpoint(parent)
	call := func(tool string, args any) chattools.Response {
		raw, _ := json.Marshal(args)
		return ep.Call(context.Background(), tool, raw)
	}
	for _, bad := range []string{"400d", "yesterday", "2020-01-01", "0m"} {
		if res := call(chattools.CreateTask, map[string]any{"title": "x", "instructions": "y", "every": "1h", "ends": bad}); !res.Error ||
			!strings.Contains(res.Text, "ends:") {
			t.Fatalf("ends %q was taken: %+v", bad, res)
		}
	}
	if res := call(chattools.CreateTask, map[string]any{"title": "x", "instructions": "y", "every": "1d", "first_run_in": "3d", "ends": "2d"}); !res.Error ||
		!strings.Contains(res.Text, "before its first run") {
		t.Fatalf("an end before the first run: %+v", res)
	}
	day := time.Now().AddDate(0, 2, 0).Format("2006-01-02")
	res := call(chattools.CreateTask, map[string]any{"title": "By day", "instructions": "y", "every": "1d", "ends": day, "first_run_in": "1d"})
	if res.Error || !strings.Contains(res.Text, "until "+day+" 23:59") {
		t.Fatalf("an end by its day: %+v", res)
	}
	task := c.makeTask(t, parent, "Default end", "/calltool "+chattools.PostUpdate+` {"text": "seen"}`)
	if left := time.Until(time.UnixMilli(task.EndsAt)); left < 29*24*time.Hour || left > 30*24*time.Hour {
		t.Fatalf("the default end is in %s", left)
	}
	// Its first run is going on when the end comes: it finishes first.
	c.srv.tasks.pass(context.Background())
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	c.srv.tasks.runLimit = 1000 * time.Hour
	task = c.runEnded(t, task.ID)
	if task.State != store.TaskActive || len(task.History) != 1 || task.History[0].Outcome != store.RunCompleted {
		t.Fatalf("the run going on did not finish first: %+v", task)
	}
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.State != store.TaskExpired || task.NextRunAt != 0 || !strings.Contains(task.EndReason, "Ended on its end date") {
		t.Fatalf("after its end date: %+v", task)
	}
	evs := c.waitJournal(t, parent, 15*time.Second, "the end told", func(evs []agent.Event) bool {
		for _, ev := range evs {
			if ev.Type == agent.TypeMessage && ev.Sender != nil && ev.Sender.Task == task.ID && strings.Contains(ev.Text, "reached its end date") {
				return true
			}
		}
		return false
	})
	_ = evs
	if res := call(chattools.ChangeTask, map[string]any{"task": task.ID, "title": "again"}); !res.Error || !strings.Contains(res.Text, "new end") {
		t.Fatalf("a change without a new end: %+v", res)
	}
	if res := call(chattools.ChangeTask, map[string]any{"task": task.ID, "ends": "1w"}); res.Error || !strings.Contains(res.Text, "active") {
		t.Fatalf("a new end: %+v", res)
	}
	task, _ = c.srv.store.GetTask(task.ID)
	if task.State != store.TaskActive || time.UnixMilli(task.EndsAt).Sub(time.Now().Add(31*24*time.Hour)) < 6*24*time.Hour {
		t.Fatalf("after a new end: %+v", task)
	}
	// A task without an end is given one.
	if _, err := c.srv.store.UpdateTask(task.ID, func(t *store.Task) error {
		t.EndsAt, t.NextRunAt = 0, time.Now().Add(1000*time.Hour).UnixMilli()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	c.srv.tasks.pass(context.Background())
	if task, _ = c.srv.store.GetTask(task.ID); task.EndsAt == 0 || task.State != store.TaskActive {
		t.Fatalf("a task without an end: %+v", task)
	}
}

// A run that ended while the server was down is put down by the next one:
// the task's document says which run goes on, the run's journal how it
// ended.
func TestARunIsFollowedAcrossARestart(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Across", "/calltool "+chattools.PostUpdate+` {"text": "before the restart"}`)
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	if task.Run == nil {
		t.Fatal("no run")
	}
	runChat := task.Run.Chat
	c.waitJournal(t, runChat, 15*time.Second, "the run's turn", turnsEnded(1))
	c.restart(t, 0, nil)
	task = c.runEnded(t, task.ID)
	if len(task.History) != 1 || task.History[0].Outcome != store.RunCompleted || task.History[0].Posted != 1 || task.History[0].Chat != runChat {
		t.Fatalf("after the restart: %+v", task)
	}
}

// A run that ends without posting, without ending its task and without a
// line that says nothing was new is asked once whether it had news - a
// small model writes its news into its answer, which nobody reads; one that
// says "Nothing new:" is not asked.
func TestARunThatSaysNothingIsAskedOnce(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Mute", "Check something.")
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	runChat := task.Run.Chat
	c.waitJournal(t, runChat, 15*time.Second, "the run's turn", turnsEnded(1))
	c.srv.tasks.pass(context.Background())
	evs := c.waitJournal(t, runChat, 15*time.Second, "the run asked", turnsEnded(2))
	asked := 0
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && strings.HasPrefix(ev.Text, "Socrates: this run ended without telling") {
			asked++
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
	task = c.runEnded(t, task.ID)
	if !task.History[0].Asked || task.History[0].Outcome != store.RunCompleted {
		t.Fatalf("after the question: %+v", task.History[0])
	}
	if got := len(c.journal(t, runChat)); count(c.journal(t, runChat), func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded }) != 2 {
		t.Fatalf("the run was asked again (%d events)", got)
	}
	for text, want := range map[string]bool{
		"Nothing new: the page still says Example Domain.": true, "**Nothing new:** same as before": true,
		"Checked it.\n- Nothing new: v1.2 is still the latest": true, "I found nothing new on the page.": false,
		`I end with a line that starts with "Nothing new:"`: false,
	} {
		if saysNothingNew(text) != want {
			t.Errorf("%q: %v", text, !want)
		}
	}
}

// The edges of an end: a number without a unit is refused (minutes or
// days?), a moment as the page sends it is taken, an end before the next
// run is refused, a task past its end is not resumed but given a new end,
// and a revived task starts afresh. A finish asks once before it ends the task.
func TestTheEdgesOfATasksEnd(t *testing.T) {
	c, parent := newTaskEnv(t)
	now := time.Now()
	if _, err := endsAt("30", now); err == nil || !strings.Contains(err.Error(), "no unit") {
		t.Fatalf("a bare number: %v", err)
	}
	moment := now.AddDate(0, 0, 10).UTC().Format("2006-01-02T15:04:05.000Z")
	if at, err := endsAt(moment, now); err != nil || time.UnixMilli(at).Sub(now) < 9*24*time.Hour {
		t.Fatalf("a moment from the page: %v %v", at, err)
	}
	if _, err := endsAt(now.AddDate(0, 0, 366).Format(time.RFC3339), now); err == nil {
		t.Fatal("a moment past a year")
	}
	task := c.makeTask(t, parent, "Edges", "/calltool "+chattools.PostUpdate+` {"text": "x"}`)
	patch := func(body any) (int, map[string]any) {
		raw, _ := json.Marshal(body)
		res, decoded := c.do(t, c.client, "PATCH", "/api/tasks/"+task.ID, string(raw))
		return res.StatusCode, decoded
	}
	c.srv.tasks.pass(context.Background())
	c.runEnded(t, task.ID)
	if code, body := patch(map[string]any{"every": "7d", "ends": "1d"}); code != http.StatusBadRequest || !strings.Contains(fmt.Sprint(body), "before its next run") {
		t.Fatalf("an end before the next run: %d %v", code, body)
	}
	if code, body := patch(map[string]any{"ends": "nope"}); code != http.StatusBadRequest {
		t.Fatalf("a bad end: %d %v", code, body)
	}
	// Past its end while paused: Resume says to give it a new end.
	if _, err := c.srv.store.UpdateTask(task.ID, func(t *store.Task) error {
		t.State, t.EndsAt, t.AutoPaused, t.AutoPauses = store.TaskPaused, time.Now().Add(-time.Minute).UnixMilli(), true, 2
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code, body := c.post(t, "/api/tasks/"+task.ID+"/resume", map[string]any{}); code != http.StatusConflict || !strings.Contains(fmt.Sprint(body), "past its end date") {
		t.Fatalf("resume past the end: %d %v", code, body)
	}
	c.srv.tasks.pass(context.Background())
	if task, _ = c.srv.store.GetTask(task.ID); task.State != store.TaskExpired {
		t.Fatalf("a paused task past its end: %+v", task)
	}
	// The agent cannot revive a task Socrates paused without new
	// instructions; the person can, and it starts afresh.
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.ChangeTask, json.RawMessage(`{"task":"`+task.ID+`","ends":"1w"}`)); !res.Error ||
		!strings.Contains(res.Text, "new instructions") {
		t.Fatalf("the agent revived a task Socrates paused: %+v", res)
	}
	if code, body := patch(map[string]any{"ends": "1w"}); code != http.StatusOK {
		t.Fatalf("the person's new end: %d %v", code, body)
	}
	if task, _ = c.srv.store.GetTask(task.ID); task.State != store.TaskActive || task.AutoPaused || task.AutoPauses != 0 {
		t.Fatalf("after the new end: %+v", task)
	}
	// A finish asks once before it ends the task, whatever it says.
	c.srv.tasks.pass(context.Background())
	task, _ = c.srv.store.GetTask(task.ID)
	runEp, _ := c.srv.chatToolsEndpoint(task.Run.Chat)
	finish := json.RawMessage(`{"reason":"done","confirm":true}`)
	if res := runEp.Call(context.Background(), chattools.FinishTask, finish); res.Error || res.Text != chattools.FinishCheck {
		t.Fatalf("the first finish: %+v", res)
	}
	if task, _ = c.srv.store.GetTask(task.ID); task.State != store.TaskActive {
		t.Fatalf("the first finish ended the task: %+v", task)
	}
	if res := runEp.Call(context.Background(), chattools.FinishTask, finish); res.Error || !strings.Contains(res.Text, "The task is finished") {
		t.Fatalf("the second finish: %+v", res)
	}
}

// A quiet task (on_update notify) tells the person, not the agent: its run's
// update is journaled in the parent chat as the task's line and starts no
// turn there; the chat is unread, the update is pushed and told to the page
// as "Update" with its first line, and Home's reading says so. The agent
// reads it with the next message it is given, once. Changed to wake, the
// next update arrives as a message that starts a turn, as updates did.
func TestAQuietTaskTellsThePersonWithoutWakingTheAgent(t *testing.T) {
	c, parent := newTaskEnv(t)
	sent := catch(c.srv.push)
	if err := c.srv.push.add(pushSub{Subscription: testSubscription("https://push.example.net/a")}); err != nil {
		t.Fatal(err)
	}
	frames := c.newsFrames(t)
	update, _ := json.Marshal(map[string]any{"text": "**Qwen 4** is out\nhttps://example.com/qwen4"})
	said := c.callTool(t, parent, "make-quiet", chattools.CreateTask, map[string]any{"title": "Qwen watch", "every": "6h",
		"on_update": chattools.OnUpdateNotify, "instructions": "Check whether Qwen 4 is out.\n/calltool " + chattools.PostUpdate + " " + string(update)})
	if !strings.Contains(said, "Made the recurring task “Qwen watch”") || !strings.Contains(said, "without waking you (on_update notify)") {
		t.Fatalf("the tool said: %s", said)
	}
	tasks, _ := c.srv.store.ListTasks()
	if len(tasks) != 1 || !tasks[0].Quiet {
		t.Fatalf("the task: %+v", tasks)
	}
	task := tasks[0]
	// The person has read the chat: what comes now is the task's.
	c.waitActivity(t, parent, termux.StateIdle)
	c.srv.manager.MarkRead(parent)

	c.srv.tasks.pass(context.Background())
	isPost := func(ev agent.Event) bool { return ev.Type == agent.TypeNotice && ev.Code == agent.NoticeTaskPost }
	evs := c.waitJournal(t, parent, 20*time.Second, "the quiet update", func(evs []agent.Event) bool { return count(evs, isPost) == 1 })
	var post agent.Event
	for _, ev := range evs {
		if isPost(ev) {
			post = ev
		}
	}
	started, _ := c.srv.store.GetTask(task.ID)
	if post.Text != "**Qwen 4** is out\nhttps://example.com/qwen4" || post.Sender == nil || post.Sender.Task != task.ID ||
		post.Sender.Run != 1 || post.Sender.Title != "Qwen watch" {
		t.Fatalf("the update in the parent chat: %+v (task %+v)", post, started)
	}
	var push pushNote
	for !strings.HasPrefix(push.Body, updateWord) {
		push = pushOfKind(t, sent, pushFinished, 10*time.Second)
	}
	if push.Body != "Update · Qwen 4 is out" || push.ID != parent {
		t.Fatalf("the push: %+v", push)
	}
	select {
	case frame := <-frames:
		if frame["id"] != parent || frame["body"] != "Update · Qwen 4 is out" {
			t.Fatalf("the page's news: %v", frame)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the page was told no news")
	}
	if a := c.waitActivity(t, parent, termux.StateIdle); !a.Unread {
		t.Fatalf("the update left the chat %+v", a)
	}
	d := c.waitDigest(t, parent, "the update on Home", func(d map[string]any) bool { return d["post"] == true })
	if d["summary"] != "Qwen 4 is out" || d["update"] == true {
		t.Fatalf("Home's reading: %v", d)
	}
	task = c.runEnded(t, task.ID)
	if task.Posted != 1 || task.History[0].Posted != 1 || task.History[0].Outcome != store.RunCompleted {
		t.Fatalf("after the run: %+v", task)
	}
	// The run was told who reads it.
	runEvs := c.journal(t, task.History[0].Chat)
	prompt := ""
	for _, ev := range runEvs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && prompt == "" {
			prompt = ev.Text
		}
	}
	if !strings.Contains(prompt, "Your update goes straight to the person") || !journalSays(runEvs, "post_task_update: Posted.") {
		t.Fatalf("the run: %s\n%s", prompt, allText(runEvs))
	}
	// Nothing woke the parent's agent: its one turn is the one that made the task.
	if n := count(c.journal(t, parent), func(ev agent.Event) bool { return ev.Type == agent.TypeTurnStarted }); n != 1 {
		t.Fatalf("%d turns in the parent chat", n)
	}

	// The person writes: the agent is handed the update with the message.
	c.send(t, parent, "m-and", "and?")
	evs = c.waitJournal(t, parent, 15*time.Second, "the next turn", turnsEnded(2))
	var next agent.Event
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.ClientID == "m-and" {
			next = ev
		}
	}
	if next.PostsSeen != post.Seq || !strings.Contains(next.Note, "Run 1 of the recurring task “Qwen watch” (id "+task.ID+")") ||
		!strings.Contains(next.Note, "**Qwen 4** is out") || !strings.Contains(next.Note, "you were not woken") {
		t.Fatalf("the message after the update: seen %d (post %d), note %q", next.PostsSeen, post.Seq, next.Note)
	}
	c.send(t, parent, "m-more", "more")
	evs = c.waitJournal(t, parent, 15*time.Second, "the turn after", turnsEnded(3))
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.ClientID == "m-more" && (ev.Note != "" || ev.PostsSeen != 0) {
			t.Fatalf("the update was handed twice: %+v", ev)
		}
	}
	if b := c.waitBrief(t, parent, func(b chatBrief) bool { return b.News != "" }); b.Update || b.Post || !strings.HasPrefix(b.News, "Finished") {
		t.Fatalf("after the person's turn: %+v", b)
	}

	// A chat filed done stays done when a quiet update comes: nobody was
	// woken. The update is told all the same.
	if err := c.srv.store.SetSessionStatus(parent, store.StatusDone); err != nil {
		t.Fatal(err)
	}
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(7 * time.Hour) })
	c.srv.tasks.pass(context.Background())
	c.waitJournal(t, parent, 20*time.Second, "the second quiet update", func(evs []agent.Event) bool { return count(evs, isPost) == 2 })
	for push = (pushNote{}); !strings.HasPrefix(push.Body, updateWord); {
		push = pushOfKind(t, sent, pushFinished, 10*time.Second)
	}
	if row, _ := c.srv.store.GetSession(parent); row.Status != store.StatusDone {
		t.Fatalf("a quiet update picked up a chat filed done: %s", row.Status)
	}
	c.runEnded(t, task.ID)
	if err := c.srv.store.SetSessionStatus(parent, store.StatusInProgress); err != nil {
		t.Fatal(err)
	}

	// Its chat's agent sees which it is, and may change it; a word that is
	// neither is refused.
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.ListTasks, nil); res.Error ||
		!strings.Contains(res.Text, "updates notify the person without waking you (on_update notify)") {
		t.Fatalf("list_recurring_tasks: %+v", res)
	}
	if res := ep.Call(context.Background(), chattools.ChangeTask, json.RawMessage(`{"task":"`+task.ID+`","on_update":"sometimes"}`)); !res.Error ||
		!strings.Contains(res.Text, `on_update: say "notify"`) {
		t.Fatalf("an on_update that is neither: %+v", res)
	}
	if res := ep.Call(context.Background(), chattools.ChangeTask, json.RawMessage(`{"task":"`+task.ID+`","on_update":"wake"}`)); res.Error ||
		!strings.Contains(res.Text, "starts a turn of yours (on_update wake)") {
		t.Fatalf("change to wake: %+v", res)
	}
	if again, _ := c.srv.store.GetTask(task.ID); again.Quiet {
		t.Fatalf("still quiet: %+v", again)
	}
	// The next run's update wakes the agent, as a message from the task.
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(14 * time.Hour) })
	c.srv.tasks.pass(context.Background())
	evs = c.waitJournal(t, parent, 20*time.Second, "the update that wakes", turnsEnded(4))
	woke := false
	for _, ev := range evs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && ev.Sender != nil && ev.Sender.Task == task.ID && ev.Sender.Run == 3 {
			woke = true
		}
	}
	if !woke || count(evs, isPost) != 2 {
		t.Fatalf("the second update: woke %v, %d quiet posts", woke, count(evs, isPost))
	}
	c.runEnded(t, task.ID)
	if b := c.waitBrief(t, parent, func(b chatBrief) bool { return b.News != "" }); !b.Update || !strings.HasPrefix(b.News, "Update · ") {
		t.Fatalf("after the update that woke the agent: %+v", b)
	}
}

// waitBrief waits for the server's own reading of a chat to satisfy cond: it
// follows the journal a moment behind.
func (c *chatEnv) waitBrief(t *testing.T, id string, cond func(chatBrief) bool) chatBrief {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, ok := c.srv.chats.briefOfChat(id)
		if ok && cond(b) {
			return b
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the chat's brief: %+v", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A task made without on_update wakes, as tasks did before there was a
// choice, and its agent is told so; the person's form changes it.
func TestATaskWithoutOnUpdateWakesAndThePersonMayQuietIt(t *testing.T) {
	c, parent := newTaskEnv(t)
	said := c.callTool(t, parent, "make-plain", chattools.CreateTask, map[string]any{"title": "Plain", "every": "6h", "instructions": "Check."})
	if !strings.Contains(said, "on_update wake, as none was given") {
		t.Fatalf("the tool said: %s", said)
	}
	tasks, _ := c.srv.store.ListTasks()
	if len(tasks) != 1 || tasks[0].Quiet {
		t.Fatalf("the task: %+v", tasks)
	}
	res, body := c.do(t, c.client, "PATCH", "/api/tasks/"+tasks[0].ID, `{"quiet":true}`)
	view, _ := body["task"].(map[string]any)
	if res.StatusCode != http.StatusOK || view["quiet"] != true {
		t.Fatalf("the person's change: %d %v", res.StatusCode, body)
	}
	if again, _ := c.srv.store.GetTask(tasks[0].ID); !again.Quiet || again.Title != "Plain" {
		t.Fatalf("after the change: %+v", again)
	}
	// A change of something else leaves it.
	c.do(t, c.client, "PATCH", "/api/tasks/"+tasks[0].ID, `{"title":"Plainer"}`)
	if again, _ := c.srv.store.GetTask(tasks[0].ID); !again.Quiet || again.Title != "Plainer" {
		t.Fatalf("after another change: %+v", again)
	}
}

// A task's notes (tasknotes.go): what a run leaves in NOTES.md is kept as a
// version of that run's and is in the next run's first message; the person
// corrects them through the dialog's form, the chat's agent through its
// tool, each kept as a version of its own; the list tells the agent what
// they say.
func TestATasksNotesGoFromRunToRunAndThePersonMayCorrectThem(t *testing.T) {
	c, parent := newTaskEnv(t)
	task := c.makeTask(t, parent, "Python watch", "Check whether Python 3.16 is out.")
	c.srv.tasks.pass(context.Background())
	task = c.runEnded(t, task.ID)
	notes := filepath.Join(task.Workdir, chattools.NotesFile)
	// What the first run wrote down (the scripted agent writes no files).
	written := "## Last seen\n- 3.16.0b2, python.org, 2026-12-11\n## Reported\n- nothing yet\n"
	if err := os.WriteFile(notes, []byte(written), 0o600); err != nil {
		t.Fatal(err)
	}
	if !c.srv.keepNotesVersion(&task, "run-1") || c.srv.keepNotesVersion(&task, "run-1") {
		t.Fatal("a version is kept once, and only when the notes changed")
	}
	// The second run starts from them.
	c.srv.tasks.setNow(func() time.Time { return time.Now().Add(7 * time.Hour) })
	c.srv.tasks.pass(context.Background())
	started, _ := c.srv.store.GetTask(task.ID)
	runEvs := c.waitJournal(t, started.Run.Chat, 15*time.Second, "the second run", turnsEnded(1))
	prompt := ""
	for _, ev := range runEvs {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser && prompt == "" {
			prompt = ev.Text
		}
	}
	for _, want := range []string{"## The task's notes (NOTES.md)", "last changed by run 1", "<notes>\n## Last seen\n- 3.16.0b2",
		`"## Reported"`, "Keep them under 4000 characters"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the second run's message lacks %q:\n%s", want, prompt)
		}
	}
	task = c.runEnded(t, task.ID)

	// The person corrects them in the task's form.
	res, body := c.do(t, c.client, "PATCH", "/api/tasks/"+task.ID, `{"notes":"## Reported\n- 3.16.0b2 (the person knows it)"}`)
	view, _ := body["task"].(map[string]any)
	if res.StatusCode != http.StatusOK || !strings.Contains(fmt.Sprint(view["notes"]), "the person knows it") {
		t.Fatalf("the person's correction: %d %v", res.StatusCode, body)
	}
	versions, _ := view["notes_versions"].([]any)
	if len(versions) != 2 || versions[0].(map[string]any)["by"] != "the person" || versions[1].(map[string]any)["by"] != "run 1" {
		t.Fatalf("the versions: %v", versions)
	}
	if raw, _ := os.ReadFile(notes); string(raw) != "## Reported\n- 3.16.0b2 (the person knows it)\n" {
		t.Fatalf("the file: %q", raw)
	}
	// The chat's agent sees them, and may replace them.
	ep, _ := c.srv.chatToolsEndpoint(parent)
	if res := ep.Call(context.Background(), chattools.ListTasks, nil); res.Error || !strings.Contains(res.Text, "Notes (NOTES.md): ## Reported - 3.16.0b2 (the person knows it)") {
		t.Fatalf("list_recurring_tasks: %+v", res)
	}
	if res := ep.Call(context.Background(), chattools.ChangeTask, json.RawMessage(`{"task":"`+task.ID+`","notes":""}`)); res.Error {
		t.Fatalf("the agent clears the notes: %+v", res)
	}
	if raw, _ := os.ReadFile(notes); len(raw) != 0 {
		t.Fatalf("the file after the agent cleared it: %q", raw)
	}
	again, _ := c.srv.store.GetTask(task.ID)
	if all := c.srv.taskNotesVersions(&again); len(all) != 3 || all[0].By != "the chat's agent" || all[0].Text != "" {
		t.Fatalf("the versions after the agent's change: %+v", all)
	}
	// Too long is refused, and the versions are bounded.
	long := strings.Repeat("x", taskNotesWriteMax+1)
	if res, _ := c.do(t, c.client, "PATCH", "/api/tasks/"+task.ID, `{"notes":"`+long+`"}`); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("notes too long: %d", res.StatusCode)
	}
	for i := 0; i < taskNotesVersions+3; i++ {
		c.do(t, c.client, "PATCH", "/api/tasks/"+task.ID, fmt.Sprintf(`{"notes":"v%d"}`, i))
	}
	if n := len(c.srv.taskNotesVersions(&again)); n != taskNotesVersions {
		t.Fatalf("%d versions kept", n)
	}
}

// A run's first message carries the notes cut to what it may hold, and
// says so.
func TestNotesForARunAreBounded(t *testing.T) {
	if got, cut := notesForRun("  short  "); got != "short" || cut {
		t.Fatalf("short notes: %q %v", got, cut)
	}
	long := strings.Repeat("ä", chattools.MaxNotesInPrompt+10)
	got, cut := notesForRun(long)
	if !cut || utf8.RuneCountInString(got) != chattools.MaxNotesInPrompt+2 {
		t.Fatalf("long notes: %d runes, cut %v", utf8.RuneCountInString(got), cut)
	}
	prompt := chattools.RunPrompt(chattools.RunBrief{Task: "t", Title: "x", N: 2, Ran: true, Notes: got, NotesCut: true})
	if !strings.Contains(prompt, "were cut here: shorten them this run") {
		t.Fatalf("the prompt does not say they were cut")
	}
	if p := chattools.RunPrompt(chattools.RunBrief{Task: "t", Title: "x", N: 1}); !strings.Contains(p, "None yet: you start them") {
		t.Fatalf("no notes yet: %s", p)
	}
}
