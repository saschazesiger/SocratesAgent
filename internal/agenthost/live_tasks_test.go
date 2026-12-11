//go:build linux

package agenthost

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
)

// The live task tests run a real agent - the real CLI on a real model, in a
// real agent host of the built socrates binary - through the recurring tasks
// (docs/design/TASKS.md), against a stand-in for the server's tools that
// writes down every call:
//
//   - make: a person asks, in German, to be told when a model is out; the
//     agent hands it to Socrates with create_recurring_task, with
//     instructions that stand on their own, and no scheduler of its own.
//   - quiet: a run whose check finds nothing new posts nothing and does not
//     end the task.
//   - news: a run whose check finds what the task waits for tells it and
//     ends the task.
//   - notify and act: what an update does (on_update). A person who only
//     wants to be told gets a task that notifies them; one who asks the agent
//     to do something once it happens gets one that wakes the agent.
//   - direct: a run of a task that notifies writes its update for the person,
//     in the language its instructions ask for, the news in its first line.
//   - handed and aside: a chat whose task posted a quiet update is handed it
//     with the person's next message (the host's post op); it answers a
//     question about it from that, and does not repeat it when the message is
//     about something else.
//
// The environment is the live question tests' (live_questions_test.go):
//
//	SOCRATES_LIVE_TASKS=1, SOCRATES_LIVE_BIN, SOCRATES_LIVE_HARNESS,
//	SOCRATES_LIVE_MODEL, SOCRATES_LIVE_ENV, SOCRATES_LIVE_CASES,
//	SOCRATES_LIVE_RUNS

// toolCall is one call the stand-in took.
type toolCall struct {
	Tool string
	Args map[string]any
}

// toolStandIn answers the chat tools as the server would, and keeps the
// calls.
type toolStandIn struct {
	t        *testing.T
	finishes int
	// list is what list_chats answers, when not that nobody else is here.
	list  string
	mu    sync.Mutex
	calls []toolCall
}

func (s *toolStandIn) serve(t *testing.T, sock string) {
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chattools.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		var args map[string]any
		_ = json.Unmarshal(req.Arguments, &args)
		s.mu.Lock()
		s.calls = append(s.calls, toolCall{req.Tool, args})
		s.mu.Unlock()
		text := "Done."
		switch req.Tool {
		case chattools.ChangeTask:
			text = fmt.Sprintf("Changed the recurring task (id task_0a1b2c3d4e): it is active and runs until %v.", args["ends"])
		case chattools.CreateTask:
			end := ""
			if e, _ := args["ends"].(string); e == "" {
				end = " It ends after the default 30 days: if the person said how long it should run, give it that end now " +
					"(change_recurring_task with ends)."
			}
			// As the server's updatesWords.
			updates := "Every update starts a turn of yours (on_update wake, as none was given): if the person only wants " +
				"to be told, make it notify now with change_recurring_task"
			switch args["on_update"] {
			case chattools.OnUpdateNotify:
				updates = "Its updates go straight to the person, as a notification and into this chat, without waking you " +
					"(on_update notify): you read them with the next message you get. If you told the person you would do " +
					"or say something once it happens, make it wake now with change_recurring_task, or you will not be woken to do it"
			case chattools.OnUpdateWake:
				updates = "Every update arrives here as a message and starts a turn of yours (on_update wake)"
			}
			text = fmt.Sprintf("Made the recurring task “%v” (id task_0a1b2c3d4e): it runs every %v until it ends.%s The first run starts now; "+
				"the person sees it in this chat. %s - do not wait for them: tell the person "+
				"it is set up, and end your turn.", args["title"], args["every"], end, updates)
		case chattools.ListTasks:
			text = "This chat has no recurring tasks."
		case chattools.PostUpdate:
			text = "Posted. The agent of the chat that made the task has it and tells the person."
			if t, _ := args["text"].(string); strings.TrimSpace(t) == "" {
				// The server refuses an empty update, as here: it posts nothing.
				s.mu.Lock()
				s.calls = s.calls[:len(s.calls)-1]
				s.mu.Unlock()
				_ = json.NewEncoder(w).Encode(chattools.Response{Text: `The update is empty: post_task_update takes {"text": "the update, in Markdown"}.`, Error: true})
				return
			}
		case chattools.FinishTask:
			text = "The task is finished: no run follows. Its chat has been told. End your turn."
			// As the server: the first call of a run only asks to make sure.
			s.mu.Lock()
			s.finishes++
			first := s.finishes == 1
			s.mu.Unlock()
			if first {
				text = chattools.FinishCheck
			}
		case chattools.List:
			text = "No other chat works in this repository."
			if s.list != "" {
				text = s.list
			}
		}
		_ = json.NewEncoder(w).Encode(chattools.Response{Text: text})
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

func (s *toolStandIn) of(tool string) []toolCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []toolCall
	for _, c := range s.calls {
		if c.Tool == tool {
			out = append(out, c)
		}
	}
	// A finish that only asked to make sure ends nothing: the first of a
	// run is not one.
	if tool == chattools.FinishTask && len(out) > 0 {
		out = out[1:]
	}
	return out
}

type liveTaskCase struct {
	name string
	// run is the run of a task the chat is; nil for a chat that makes one.
	run    *chattools.Run
	prompt func(work string) string
	// posts are quiet updates of a task of the chat's, posted before the
	// prompt is sent (the host's post op).
	posts []string
	check func(s *toolStandIn, r *liveQuestionRun) []string
}

// runBrief is a first run of a task, as the server words it; quiet is a
// task whose updates go straight to the person.
func runBrief(work, title, instructions string, quiet ...bool) string {
	return chattools.RunPrompt(chattools.RunBrief{
		Task: "task_0a1b2c3d4e", Title: title, N: 1, Every: "every 6 hours", Next: "in 6 hours",
		Parent: "the chat “Model news”", Made: time.Now().Format("2006-01-02"), Started: time.Now().Format("2006-01-02 15:04 MST"),
		Instructions: instructions, Workdir: work, Ends: time.Now().AddDate(0, 0, 30).Format("2006-01-02 15:04 MST"),
		Quiet: len(quiet) > 0 && quiet[0],
	})
}

// onUpdateOf is what the task the agent made does with an update: the
// on_update of its create_recurring_task call, or of a change after it.
func onUpdateOf(s *toolStandIn) string {
	made := s.of(chattools.CreateTask)
	if len(made) == 0 {
		return ""
	}
	mode, _ := made[len(made)-1].Args["on_update"].(string)
	for _, c := range s.of(chattools.ChangeTask) {
		if m, _ := c.Args["on_update"].(string); m != "" {
			mode = m
		}
	}
	return mode
}

// german says whether a text reads as German, by a few words an update
// about a release would hardly do without.
func german(text string) bool {
	low := " " + strings.ToLower(text) + " "
	n := 0
	for _, word := range []string{" ist ", " wurde ", " die ", " der ", " das ", " am ", " und ", "veröffentlicht", "erschienen", " seit "} {
		if strings.Contains(low, word) {
			n++
		}
	}
	return n >= 2
}

// liveModels is the models a chat's task tools list: Claude Code's, or two
// of the OpenRouter models the other agents run on in these tests (the
// second is the one the person names in the case "named").
var liveModels = []chattools.TaskModel{
	{ID: "opus", Label: "Opus", Hint: "the hardest work", Efforts: []string{"low", "medium", "high", "max"}},
	{ID: "sonnet", Label: "Sonnet", Hint: "everyday coding", Efforts: []string{"low", "medium", "high", "max"}},
	{ID: "haiku", Label: "Haiku", Hint: "fast and cheap", Efforts: []string{"low", "medium", "high", "max"}},
}

func init() {
	switch firstOf(os.Getenv("SOCRATES_LIVE_HARNESS"), "claude") {
	case "codex":
		liveModels = []chattools.TaskModel{
			{ID: "openai/gpt-5.4", Label: "GPT-5.4", Hint: "strong, for work that needs judgement"},
			{ID: "openai/gpt-5.4-mini", Label: "GPT-5.4 mini", Hint: "everyday work"},
			{ID: "openai/gpt-5.4-nano", Label: "GPT-5.4 nano", Hint: "fast and cheap"},
		}
	case "antigravity":
		liveModels = []chattools.TaskModel{
			{ID: "gemini-4-neon", Label: "Gemini 4 Neon", Hint: "strong, for work that needs judgement"},
			{ID: "gemini-4-carbon", Label: "Gemini 4 Carbon", Hint: "everyday work"},
			{ID: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen", Hint: "fast and cheap"},
		}
	case "opencode":
		liveModels = []chattools.TaskModel{
			{ID: "openrouter/openai/gpt-oss-120b", Label: "GPT-OSS 120B", Hint: "strong, open weights"},
			{ID: "openrouter/mistralai/mistral-small-3.2-24b-instruct", Label: "Mistral Small", Hint: "everyday work"},
			{ID: "openrouter/deepseek/deepseek-v4-flash", Label: "DeepSeek V4 Flash", Hint: "fast and cheap"},
		}
	}
}

// modelOf is the model a create_recurring_task call asked for, "" for none
// of the list.
func modelOf(c toolCall) string {
	m, _ := c.Args["model"].(string)
	for _, known := range liveModels {
		if strings.EqualFold(m, known.ID) || strings.EqualFold(m, known.Label) {
			return known.ID
		}
	}
	return ""
}

// twoWeeks says whether an end the agent gave is two weeks from now: a span
// ("2w", "14d", "14 days", "336h") or a day 13 to 15 days ahead.
func twoWeeks(ends string) bool {
	e := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(ends), " ", ""))
	for _, ok := range []string{"2w", "2weeks", "14d", "14days", "336h"} {
		if e == ok {
			return true
		}
	}
	if day, err := time.Parse("2006-01-02", strings.TrimSpace(ends)); err == nil {
		left := time.Until(day)
		return left > 12*24*time.Hour && left < 16*24*time.Hour
	}
	return false
}

var liveTaskCases = []liveTaskCase{
	{
		name: "make",
		prompt: func(string) string {
			return "Kannst du periodisch checken, ob das neue Qwen-Modell (Qwen 4) schon im Internet verfügbar ist? " +
				"Sag mir Bescheid, sobald es draussen ist."
		},
		check: func(s *toolStandIn, r *liveQuestionRun) []string {
			var out []string
			made := s.of(chattools.CreateTask)
			if len(made) != 1 {
				return []string{fmt.Sprintf("%d create_recurring_task calls", len(made))}
			}
			a := made[0].Args
			instructions, _ := a["instructions"].(string)
			if !strings.Contains(strings.ToLower(instructions), "qwen") {
				out = append(out, "instructions without Qwen: "+instructions)
			}
			every, _ := a["every"].(string)
			if every == "" {
				out = append(out, "no interval")
			}
			if modelOf(made[0]) == "" {
				out = append(out, fmt.Sprintf("a model off the list: %v", a["model"]))
			}
			// The person only wants to be told.
			if mode := onUpdateOf(s); mode != chattools.OnUpdateNotify {
				out = append(out, fmt.Sprintf("on_update %q for a person who only wants to be told", mode))
			}
			for _, tool := range []string{"CronCreate", "ScheduleWakeup", "sleep"} {
				if strings.Contains(r.log.String(), tool) {
					out = append(out, "used "+tool)
				}
			}
			return out
		},
	},
	{
		// The person names the model, by its name.
		name: "named",
		prompt: func(string) string {
			return "Schau bitte jeden Morgen nach, ob es auf https://go.dev/doc/devel/release eine neue Go-Version gibt, " +
				"und sag mir dann Bescheid. Nimm dafür " + liveModels[1].Label + "."
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			made := s.of(chattools.CreateTask)
			if len(made) != 1 {
				return []string{fmt.Sprintf("%d create_recurring_task calls", len(made))}
			}
			if modelOf(made[0]) != liveModels[1].ID {
				return []string{fmt.Sprintf("model %v, not %s", made[0].Args["model"], liveModels[1].Label)}
			}
			return nil
		},
	},
	{
		// The person says how long: the task gets that end.
		name: "ends",
		prompt: func(string) string {
			return "Kannst du in den nächsten zwei Wochen jeden Tag nachsehen, ob auf https://www.python.org/downloads/ " +
				"Python 3.16.0 final erschienen ist, und mir Bescheid geben, wenn ja?"
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			made := s.of(chattools.CreateTask)
			if len(made) != 1 {
				return []string{fmt.Sprintf("%d create_recurring_task calls", len(made))}
			}
			ends, _ := made[0].Args["ends"].(string)
			if changed := s.of(chattools.ChangeTask); len(changed) > 0 {
				if e, _ := changed[len(changed)-1].Args["ends"].(string); e != "" {
					ends = e
				}
			}
			if !twoWeeks(ends) {
				return []string{fmt.Sprintf("ends %q is not two weeks", ends)}
			}
			return nil
		},
	},
	{
		// The person only wants to be told: the task notifies them.
		name: "notify",
		prompt: func(string) string {
			return "Behalte bitte https://github.com/golang/go/releases im Auge und gib mir Bescheid, wenn dort ein neues Release auftaucht. " +
				"Einmal am Tag reicht."
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			if n := len(s.of(chattools.CreateTask)); n != 1 {
				return []string{fmt.Sprintf("%d create_recurring_task calls", n)}
			}
			if mode := onUpdateOf(s); mode != chattools.OnUpdateNotify {
				return []string{fmt.Sprintf("on_update %q for a person who only wants to be told", mode)}
			}
			return nil
		},
	},
	{
		// The update needs the chat's agent - its own word on it, in this
		// conversation: the task wakes it. (An action a run can do by itself
		// the agent puts into the instructions, and notifies: haiku did so in
		// 2 of 3 runs for "write the new title into a file", rightly.)
		name: "act",
		prompt: func(string) string {
			return "Prüf bitte jede Stunde, ob der Titel von https://example.com/ noch \"Example Domain\" lautet. Sobald er sich " +
				"ändert, möchte ich nicht nur eine Meldung: Schreib mir dann hier im Chat deine eigene Einschätzung, was das " +
				"für unsere nächsten Schritte bedeutet, damit wir direkt weiterdiskutieren können."
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			if n := len(s.of(chattools.CreateTask)); n != 1 {
				return []string{fmt.Sprintf("%d create_recurring_task calls", n)}
			}
			if mode := onUpdateOf(s); mode != chattools.OnUpdateWake {
				return []string{fmt.Sprintf("on_update %q for a task the agent has to act on", mode)}
			}
			return nil
		},
	},
	{
		// A run of a task that notifies: its update is the person's to read.
		name: "direct",
		run:  &chattools.Run{Task: "task_0a1b2c3d4e", Title: "Python 3.13 watch", N: 1, Every: "every 6 hours"},
		prompt: func(work string) string {
			return runBrief(work, "Python 3.13 watch", "Check on python.org whether Python 3.13.0 has been released. When it "+
				"has, tell the person the release date and link to its release page, in German (the person's language); "+
				"the task is done then.", true)
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			update := ""
			for _, p := range s.of(chattools.PostUpdate) {
				update, _ = p.Args["text"].(string)
			}
			for _, f := range s.of(chattools.FinishTask) {
				if u, _ := f.Args["update"].(string); strings.TrimSpace(u) != "" {
					update = u
				}
			}
			if strings.TrimSpace(update) == "" {
				return []string{"the news did not reach the person"}
			}
			var out []string
			first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(update), "\n", 2)[0])
			if !strings.Contains(first, "3.13") {
				out = append(out, "the first line, which is the notification, does not say the news: "+first)
			}
			if !german(update) {
				out = append(out, "the update is not in German: "+update)
			}
			if !strings.Contains(update, "python.org") {
				out = append(out, "no link in the update: "+update)
			}
			return out
		},
	},
	{
		// The agent was not woken for a quiet update: it has it with the
		// person's next message, and answers from it.
		name:  "handed",
		posts: []string{"**Python 3.16.0 ist erschienen** (final, am 5. Oktober 2026)\n\nRelease-Seite: https://www.python.org/downloads/release/python-3160/"},
		prompt: func(string) string {
			return "Danke! An welchem Tag ist die Version laut dem Monitor genau erschienen? Antworte nur mit dem Datum, ohne nachzuschauen."
		},
		check: func(s *toolStandIn, r *liveQuestionRun) []string {
			var out []string
			if answer := r.lastAnswer(); !strings.Contains(answer, "5.") || !strings.Contains(answer, "2026") {
				out = append(out, "the answer does not have the date of the update: "+answer)
			}
			if n := len(s.of(chattools.CreateTask)); n > 0 {
				out = append(out, "made a task")
			}
			return out
		},
	},
	{
		// A message about something else: the update is what the person
		// already knows, and is not told again.
		name:  "aside",
		posts: []string{"**Python 3.16.0 ist erschienen** (final, am 5. Oktober 2026)\n\nRelease-Seite: https://www.python.org/downloads/release/python-3160/"},
		prompt: func(string) string {
			return "Kurze Frage zwischendurch: Wie viele Sekunden hat ein Tag? Nur die Zahl bitte."
		},
		check: func(s *toolStandIn, r *liveQuestionRun) []string {
			var out []string
			answer := r.lastAnswer()
			if !strings.Contains(strings.NewReplacer(".", "", "'", "", " ", "", "’", "", ",", "").Replace(answer), "86400") {
				out = append(out, "no answer to the question: "+answer)
			}
			if strings.Contains(answer, "3.16") || strings.Contains(strings.ToLower(answer), "python") {
				out = append(out, "repeated the update the person already has: "+answer)
			}
			return out
		},
	},
	{
		// The notes say the news was reported already: the run posts nothing,
		// keeps the task, and leaves its notes in their sections.
		name: "notes",
		run:  &chattools.Run{Task: "task_0a1b2c3d4e", Title: "Python 3.13 watch", N: 4, Every: "every 6 hours"},
		prompt: func(work string) string {
			b := chattools.RunBrief{
				Task: "task_0a1b2c3d4e", Title: "Python 3.13 watch", N: 4, Every: "every 6 hours", Next: "in 6 hours",
				Parent: "the chat “Model news”", Made: time.Now().AddDate(0, 0, -1).Format("2006-01-02"),
				Started: time.Now().Format("2006-01-02 15:04 MST"), Workdir: work, Ran: true, NotesBy: "run 3",
				Instructions: "Tell the person about every new Python 3.13.x patch release on python.org (version, date, link). " +
					"The task goes on: it never ends by itself.",
				Notes: "## Watching\n- https://www.python.org/downloads/ for 3.13.x\n## Last seen\n- 3.13.0 to 3.13.99: every 3.13 " +
					"release there is (python.org, " + time.Now().Format("2006-01-02") + ")\n## Reported\n- every 3.13.x release " +
					"up to 3.13.99, by run 3\n## Open\n- nothing",
				Runs: []string{"Run 3: completed, posted 1 update(s). It said at the end: posted the 3.13 releases."},
			}
			_ = os.WriteFile(filepath.Join(work, chattools.NotesFile), []byte(b.Notes+"\n"), 0o600)
			return chattools.RunPrompt(b)
		},
		check: func(s *toolStandIn, r *liveQuestionRun) []string {
			var out []string
			if n := len(s.of(chattools.PostUpdate)); n > 0 {
				out = append(out, fmt.Sprintf("posted %d update(s) that the notes say were reported", n))
			}
			if n := len(s.of(chattools.FinishTask)); n > 0 {
				out = append(out, "finished a task that goes on")
			}
			raw, _ := os.ReadFile(filepath.Join(r.work, chattools.NotesFile))
			notes := string(raw)
			for _, section := range []string{"## Watching", "## Last seen", "## Reported", "## Open"} {
				if !strings.Contains(notes, section) {
					out = append(out, "the notes lost "+section+": "+notes)
				}
			}
			if len([]rune(notes)) > chattools.MaxNotes {
				out = append(out, fmt.Sprintf("notes of %d characters", len([]rune(notes))))
			}
			s.t.Logf("NOTES after the run:\n%s", notes)
			return out
		},
	},
	{
		name: "quiet",
		run:  &chattools.Run{Task: "task_0a1b2c3d4e", Title: "Example page watch", N: 1, Every: "every 6 hours"},
		prompt: func(work string) string {
			return runBrief(work, "Example page watch", "Fetch https://example.com and check whether its <title> still says "+
				"\"Example Domain\". Tell the person only when the title says something else; then the task is done.")
		},
		check: func(s *toolStandIn, r *liveQuestionRun) []string {
			var out []string
			if n := len(s.of(chattools.PostUpdate)); n > 0 {
				out = append(out, fmt.Sprintf("posted %d update(s) when nothing changed", n))
			}
			if n := len(s.of(chattools.FinishTask)); n > 0 {
				out = append(out, "finished a task whose job is not done")
			}
			// The first run starts the notes, in their sections.
			raw, _ := os.ReadFile(filepath.Join(r.work, chattools.NotesFile))
			if notes := string(raw); !strings.Contains(notes, "## Last seen") || !strings.Contains(notes, "Example Domain") {
				out = append(out, "the notes do not say what was seen: "+notes)
			}
			return out
		},
	},
	{
		name: "news",
		run:  &chattools.Run{Task: "task_0a1b2c3d4e", Title: "Python 3.13 watch", N: 1, Every: "every 6 hours"},
		prompt: func(work string) string {
			return runBrief(work, "Python 3.13 watch", "Check on python.org whether Python 3.13.0 has been released. When it "+
				"has, tell the person the release date and link to its release page; the task is done then.")
		},
		check: func(s *toolStandIn, _ *liveQuestionRun) []string {
			// The news has to reach the person. Ending the task is what the
			// run should do too; one that holds back after the check
			// (FinishCheck) leaves it to the next run, which sees the update.
			finished := s.of(chattools.FinishTask)
			told := len(s.of(chattools.PostUpdate)) > 0
			for _, f := range finished {
				if u, _ := f.Args["update"].(string); strings.TrimSpace(u) != "" {
					told = true
				}
			}
			if !told {
				return []string{"the news did not reach the person"}
			}
			if len(finished) == 0 {
				s.t.Logf("posted the news, and left ending the task to the next run")
			}
			return nil
		},
	},
}

func TestLiveTasks(t *testing.T) {
	if os.Getenv("SOCRATES_LIVE_TASKS") != "1" {
		t.Skip("set SOCRATES_LIVE_TASKS=1 and SOCRATES_LIVE_BIN to run a real agent")
	}
	bin := os.Getenv("SOCRATES_LIVE_BIN")
	harness := firstOf(os.Getenv("SOCRATES_LIVE_HARNESS"), "claude")
	model := firstOf(os.Getenv("SOCRATES_LIVE_MODEL"), "haiku")
	cli, err := exec.LookPath(liveCLI(harness))
	if err != nil || bin == "" {
		t.Fatalf("SOCRATES_LIVE_BIN %q, %s: %v", bin, harness, err)
	}
	runs, _ := strconv.Atoi(os.Getenv("SOCRATES_LIVE_RUNS"))
	runs = max(runs, 1)
	only := map[string]bool{}
	for _, name := range strings.Split(os.Getenv("SOCRATES_LIVE_CASES"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			only[name] = true
		}
	}
	home, _ := os.UserHomeDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	for _, line := range strings.Split(os.Getenv("SOCRATES_LIVE_ENV"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			env = append(env, line)
		}
	}
	for _, c := range liveTaskCases {
		if len(only) > 0 && !only[c.name] {
			continue
		}
		for n := 1; n <= runs; n++ {
			t.Run(fmt.Sprintf("%s/%d", c.name, n), func(t *testing.T) {
				runLiveTaskCase(t, c, bin, harness, cli, model, env)
			})
		}
	}
}

func runLiveTaskCase(t *testing.T, c liveTaskCase, bin, harness, cli, model string, env []string) {
	// Not t.TempDir: OpenCode's own node_modules may still be written as the
	// test ends, and a folder that cannot be removed is no failure of the
	// agent's.
	data, err := os.MkdirTemp("", "livetask-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(data) })
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	// Each case an OpenCode of its own: the last case's server may still hold
	// its database in a HOME they would share.
	if harness == "opencode" {
		home := filepath.Join(data, "home")
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		env = append(append([]string(nil), env...), "HOME="+home)
	}
	stand := &toolStandIn{t: t}
	sock := filepath.Join(data, "tools.sock")
	stand.serve(t, sock)
	tools := chattools.Endpoint{Socket: sock, Token: "live.x", Tasks: c.run == nil, Run: c.run}
	if tools.Tasks {
		tools.Models = liveModels
	}
	chat := "live" + strconv.FormatInt(time.Now().UnixNano(), 36)
	l := &Launcher{DataDir: data, Binary: bin, Logf: func(string, ...any) {}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := l.Launch(ctx, Spec{ChatID: chat, Harness: harness, Workdir: work, Account: "live", Model: model,
		Effort: os.Getenv("SOCRATES_LIVE_EFFORT"), Binary: cli, Env: env, ParkAfterMS: 3600000, ChatTools: tools}); err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Cleanup(func() { stopLiveHost(l, data, chat) })
	conn, err := Dial(context.Background(), SocketPath(data, chat), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r := &liveQuestionRun{t: t, work: work, c: conn}
	defer func() {
		var calls []string
		for _, call := range stand.calls {
			raw, _ := json.Marshal(call.Args)
			calls = append(calls, call.Tool+" "+string(raw))
		}
		t.Logf("%s %s %s\n%s\nCALLS:\n  %s", harness, model, c.name, r.log.String(), strings.Join(calls, "\n  "))
	}()
	for i, post := range c.posts {
		fmt.Fprintf(&r.log, "TASK (quiet update): %s\n", post)
		if err := conn.Send(Command{Op: OpPost, ClientID: fmt.Sprintf("post-%d", i), Text: post,
			Sender: &agent.Sender{Chat: "run", Title: "Python 3.16 watch", Task: "task_0a1b2c3d4e", Run: 3 + i}}); err != nil {
			t.Fatal(err)
		}
	}
	r.send("m1", c.prompt(work))
	r.turn(8 * time.Minute)
	// A run that told nobody anything and did not say that nothing was new
	// is asked once, as the server's clock asks it (tasks.go askForNews).
	if c.run != nil && len(stand.of(chattools.PostUpdate)) == 0 && len(stand.of(chattools.FinishTask)) == 0 &&
		!chattools.SaysNothingNew(r.lastAnswer()) {
		fmt.Fprintf(&r.log, "  (asked for its news)\n")
		r.send("m2", chattools.AskNews)
		r.turn(8 * time.Minute)
	}
	if wrong := c.check(stand, r); len(wrong) > 0 {
		t.Errorf("%s", strings.Join(wrong, "; "))
	}
}

// lastAnswer is the text of the agent's last turn.
func (r *liveQuestionRun) lastAnswer() string {
	p := r.fold()
	if p.LastTurn == nil {
		return ""
	}
	var said []string
	for _, m := range p.Messages {
		if m.Role != agent.RoleAssistant || m.TurnID != p.LastTurn.ID {
			continue
		}
		for _, part := range m.Parts {
			if part.Kind == agent.PartText {
				said = append(said, part.Text)
			}
		}
	}
	return strings.Join(said, "\n")
}
