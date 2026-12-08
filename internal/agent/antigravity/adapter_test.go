//go:build linux

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// TestTurns drives the adapter through the fake agy: a plain answer with its
// thinking and usage, a command, an edit, the plan, and the palette.
func TestTurns(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	if r.conversation() == "" {
		t.Fatal("no conversation")
	}
	id := r.send("hello there")
	if got := r.waitTurns(1); got[0] != agent.OutcomeCompleted {
		t.Fatalf("turn 1: %v", got)
	}
	if r.messageState(id) != agent.MessageDelivered {
		t.Fatalf("message state %s", r.messageState(id))
	}
	if got := r.lastText(); got != "echo: hello there" {
		t.Fatalf("text %q", got)
	}
	r.rec.view(func(p *agent.Projection, events []agent.Event) {
		if p.LastTurn.Usage == nil || p.LastTurn.Usage.Output != 250 || p.LastTurn.Usage.Reasoning != 50 || p.LastTurn.Usage.CacheRead != 200 || p.LastTurn.Usage.Input != 1200 {
			t.Fatalf("usage %+v", p.LastTurn.Usage)
		}
		if p.LastTurn.Usage.Window != 1000000 {
			t.Fatalf("window %+v", p.LastTurn.Usage)
		}
		kinds := map[string]int{}
		for _, m := range p.Messages {
			for _, part := range m.Parts {
				kinds[part.Kind]++
				if part.State == agent.PartStreaming || part.State == agent.PartRunning {
					t.Fatalf("part left open: %+v", part)
				}
			}
		}
		if kinds[agent.PartReasoning] != 1 || kinds[agent.PartText] != 1 {
			t.Fatalf("parts %v", kinds)
		}
		names := map[string]bool{}
		for _, c := range p.Palette() {
			names[c.Name] = true
		}
		if !names["compact"] || !names["review"] || !names["mode"] {
			t.Fatalf("palette %v", p.Palette())
		}
	})

	r.send("/tool")
	r.waitTurns(2)
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		part := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartTool })
		if part == nil || part.State != agent.PartDone || part.Text != "hello" {
			t.Fatalf("tool part %+v", part)
		}
		c := decode[map[string]any](t, part.Content)
		if c["result"] != nil {
			t.Fatalf("the command's output is kept twice: %v", c["result"])
		}
		if c["tool"] != "Command" || c["agy_tool"] != "run_command" || c["command"] != "echo hello" || c["exit_code"] != float64(0) {
			t.Fatalf("tool content %v", c)
		}
	})

	r.send("/edit")
	r.waitTurns(3)
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		part := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartDiff })
		if part == nil || part.State != agent.PartDone {
			t.Fatalf("diff part %+v", part)
		}
		c := decode[struct {
			Files []fileDiff `json:"files"`
		}](t, part.Content)
		if len(c.Files) != 1 || c.Files[0].Additions != 2 || c.Files[0].Status != "added" || !strings.Contains(c.Files[0].Patch, "+line two") {
			t.Fatalf("files %+v", c.Files)
		}
	})

	r.send("/plan")
	r.waitTurns(4)
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		part := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartTodo })
		if part == nil || !strings.Contains(string(part.Content), "Write the fix") {
			t.Fatalf("todo part %+v", part)
		}
		// Done as a part, as Claude Code's list is: a running one would
		// stay running after its turn, and the next Stop would mark it
		// interrupted.
		if part.State != agent.PartDone {
			t.Fatalf("todo part state %q", part.State)
		}
	})

	r.send("/permission")
	r.waitTurns(5)
	if got := r.lastText(); !strings.Contains(got, `"optionId":"always"`) {
		t.Fatalf("permission answered %q", got)
	}
}

// TestQueueAndInterrupt: a message sent during a turn waits in the adapter
// and runs after it; an interrupt ends the turn interrupted; a queued
// message can be withdrawn.
func TestQueueAndInterrupt(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/slow 200")
	eventually(t, 5*time.Second, "streaming", func() bool { return strings.HasPrefix(r.lastText(), "w1") })
	queued := r.send("after the slow one")
	gone := r.send("withdrawn")
	if r.messageState(queued) != agent.MessageQueued {
		t.Fatalf("state %s", r.messageState(queued))
	}
	if ok, err := r.a.Withdraw(context.Background(), gone); !ok || err != nil {
		t.Fatalf("withdraw: %v %v", ok, err)
	}
	if err := r.a.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := r.waitTurns(2)
	if got[0] != agent.OutcomeInterrupted || got[1] != agent.OutcomeCompleted {
		t.Fatalf("outcomes %v", got)
	}
	if r.lastText() != "echo: after the slow one" {
		t.Fatalf("text %q", r.lastText())
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(r.rec.turns()); n != 2 {
		t.Fatalf("%d turns: the withdrawn message ran", n)
	}
}

// TestLimitHolds: a turn the quota ends is limited, and what was queued
// behind it waits until a message written after it lets it go.
func TestLimitHolds(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/slow 5")
	r.send("/limit")
	held := r.send("queued behind the limit")
	got := r.waitTurns(2)
	if got[1] != agent.OutcomeLimited {
		t.Fatalf("outcomes %v", got)
	}
	// "Your quota will reset after 2h0m0s": the turn says when.
	r.rec.view(func(_ *agent.Projection, evs []agent.Event) {
		for _, ev := range evs {
			if ev.Type == agent.TypeTurnEnded && ev.Outcome == agent.OutcomeLimited {
				if left := time.Until(time.Unix(ev.ResetsAt, 0)); left < 119*time.Minute || left > 2*time.Hour {
					t.Fatalf("renews in %s", left)
				}
			}
		}
	})
	time.Sleep(300 * time.Millisecond)
	if r.messageState(held) != agent.MessageQueued || len(r.rec.turns()) != 2 {
		t.Fatalf("the held message ran: %s %v", r.messageState(held), r.rec.turns())
	}
	r.send("go on")
	got = r.waitTurns(4)
	if got[2] != agent.OutcomeCompleted || got[3] != agent.OutcomeCompleted {
		t.Fatalf("outcomes %v", got)
	}
}

// TestErrorsInTheAnswer: an error agy writes into the answer, ending the
// turn as if it were one, is the turn's failure - a refused key, a quota -
// and not the model's words; what the model said before it stays.
func TestErrorsInTheAnswer(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/badkey")
	if got := r.waitTurns(1); got[0] != agent.OutcomeFailed {
		t.Fatalf("outcomes %v", got)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		if p.LastTurn.Error != "API key not valid. Please pass a valid API key. (INVALID_ARGUMENT)" {
			t.Fatalf("the failure %q", p.LastTurn.Error)
		}
		if findPart(p, func(part *agent.Part) bool { return strings.Contains(part.Text, "executor") }) != nil {
			t.Fatal("the error is in the answer")
		}
	})
	if n := r.rec.count(agent.TypeError, func(ev agent.Event) bool { return ev.Code == agent.ErrorAuth }); n != 1 {
		t.Fatalf("%d auth errors", n)
	}
	r.send("/quota")
	if got := r.waitTurns(2); got[1] != agent.OutcomeLimited {
		t.Fatalf("outcomes %v", got)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		if !strings.HasPrefix(p.LastTurn.Error, "Resource has been exhausted") || !strings.HasSuffix(p.LastTurn.Error, "(RESOURCE_EXHAUSTED)") {
			t.Fatalf("the limit %q", p.LastTurn.Error)
		}
		if left := time.Until(time.Unix(p.LastTurn.RenewsAt, 0)); left < 89*time.Minute || left > 90*time.Minute {
			t.Fatalf("renews in %s", left)
		}
	})
	if got := r.lastText(); got != "Working on it." {
		t.Fatalf("the words before it: %q", got)
	}
	r.send("hello again")
	if got := r.waitTurns(3); got[2] != agent.OutcomeCompleted {
		t.Fatalf("outcomes %v", got)
	}
	// Google wanting the account verified is a failure that says where to
	// do it, not a refused sign-in: the account stays signed in.
	r.send("/verify")
	if got := r.waitTurns(4); got[3] != agent.OutcomeFailed {
		t.Fatalf("outcomes %v", got)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		if p.LastTurn.Error != VerifyFailure {
			t.Fatalf("the failure %q", p.LastTurn.Error)
		}
	})
	if n := r.rec.count(agent.TypeError, func(ev agent.Event) bool { return ev.Code == agent.ErrorAuth }); n != 1 {
		t.Fatalf("%d auth errors", n)
	}
}

// What agy says when Google wants an account verified, and the page it
// names (agy 1.5.x, as it printed it).
func TestVerifyWords(t *testing.T) {
	out := "Error: Eligibility check failed: Your current account is not eligible for Antigravity. Verify your account to continue.\n\n" +
		"Please verify your account in your browser to continue:\nhttps://accounts.google.com/v3/signin/continue?plt=AKg&continue=https://developers.google.com/x&sarp=1&authuser\n"
	if !IsVerifyError(out) || !IsVerifyError(`"reason": "VALIDATION_REQUIRED"`) || IsVerifyError("PERMISSION_DENIED (code 403): caller lacks permission") {
		t.Fatal("IsVerifyError")
	}
	if got := VerifyURL(out); got != "https://accounts.google.com/v3/signin/continue?plt=AKg&continue=https://developers.google.com/x&sarp=1&authuser" {
		t.Fatalf("VerifyURL %q", got)
	}
	if VerifyURL("Verify your account to continue.") != "" {
		t.Fatal("a page out of nothing")
	}
}

// TestErrors: a failed prompt, a refused sign-in, and agy dying mid-turn.
func TestErrors(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/fail")
	if got := r.waitTurns(1); got[0] != agent.OutcomeFailed {
		t.Fatalf("outcomes %v", got)
	}
	r.send("/auth")
	r.waitTurns(2)
	if n := r.rec.count(agent.TypeError, func(ev agent.Event) bool { return ev.Code == agent.ErrorAuth }); n != 1 {
		t.Fatalf("%d auth errors", n)
	}
	r.send("/crash")
	select {
	case err := <-r.rec.exited:
		if err == nil {
			t.Fatal("exited without an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no exit reported")
	}
	if got := r.waitTurns(3); got[2] != agent.OutcomeFailed {
		t.Fatalf("outcomes %v", got)
	}
}

// TestResumeAndRebuild: a parked session resumes on a new adapter, and one
// whose journal was lost is rebuilt from agy's replay.
func TestResumeAndRebuild(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	sid := r.conversation()
	r.send("first message")
	r.waitTurns(1)
	if err := r.a.Park(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.mustStart(sid)
	if r.conversation() != sid {
		t.Fatalf("resumed %q, want %q", r.conversation(), sid)
	}
	r.send("second")
	r.waitTurns(1)
	if r.lastText() != "echo: second" {
		t.Fatalf("text %q", r.lastText())
	}
	_ = r.a.Park(context.Background())

	spec := r.spec(sid)
	spec.Rebuild = true
	if err := r.start(spec); err != nil {
		t.Fatal(err)
	}
	r.rec.view(func(p *agent.Projection, events []agent.Event) {
		var users, texts []string
		for _, m := range p.Messages {
			if m.Role == agent.RoleUser {
				users = append(users, m.Text)
			}
			for _, part := range m.Parts {
				if part.Kind == agent.PartText {
					texts = append(texts, part.Text)
				}
			}
		}
		if strings.Join(users, "|") != "first message|second" || strings.Join(texts, "|") != "echo: first message|echo: second" {
			t.Fatalf("rebuilt users %q texts %q", users, texts)
		}
		// The conversation is written after the history it belongs to: a
		// host that dies while it reads leaves a journal the next rebuilds.
		rebuilt, conv := -1, -1
		for i, ev := range events {
			if ev.Type == agent.TypeNotice && ev.Code == agent.NoticeRebuilt {
				rebuilt = i
			}
			if ev.Type == agent.TypeConversation {
				conv = i
			}
		}
		if rebuilt < 0 || conv < rebuilt {
			t.Fatalf("the rebuilt notice at %d, the conversation at %d", rebuilt, conv)
		}
	})

	if err := r.start(r.spec("no-such-session")); err == nil || !strings.Contains(err.Error(), agent.ErrConversationNotFound.Error()) {
		t.Fatalf("unknown session: %v", err)
	}
}

// TestModelAndMode: the start's model and effort reach agy, SetModel
// changes them, and /plan switches the mode.
func TestModelAndMode(t *testing.T) {
	r := newRig(t)
	spec := r.spec("")
	spec.Model, spec.Effort = "gemini-4-hydrogen", "low"
	if err := r.start(spec); err != nil {
		t.Fatal(err)
	}
	r.send("/model")
	r.waitTurns(1)
	if got := r.lastText(); got != "model gemini-4-hydrogen thought low mode default" {
		t.Fatalf("text %q", got)
	}
	if err := r.a.SetModel(context.Background(), "gemini-4-neon", "medium"); err != nil {
		t.Fatal(err)
	}
	if err := r.a.Command(context.Background(), "mode", "plan"); err != nil {
		t.Fatal(err)
	}
	r.send("/model")
	r.waitTurns(2)
	if got := r.lastText(); got != "model gemini-4-neon thought medium mode plan" {
		t.Fatalf("text %q", got)
	}
	if err := r.a.SetModel(context.Background(), "no-such-model", ""); err == nil {
		t.Fatal("an unknown model was taken")
	}
	if err := r.a.Command(context.Background(), "nothing", ""); err != agent.ErrUnknownCommand {
		t.Fatalf("unknown command: %v", err)
	}
	if err := r.a.Command(context.Background(), "compact", ""); err != nil {
		t.Fatal(err)
	}
	r.waitTurns(3)
	// agy compacts without a word: the chat says it, with a notice as for
	// Claude Code. The command's turn makes no message of its own: the
	// host shows the command line, and an empty answer would be a blank
	// bubble.
	r.rec.view(func(_ *agent.Projection, events []agent.Event) {
		noticed := false
		started := false
		for _, ev := range events {
			switch {
			case ev.Type == agent.TypeNotice && ev.Code == NoticeCompacted:
				noticed = true
			case ev.Type == agent.TypeTurnStarted:
				started = ev.MessageID == ""
			case started && ev.Type == agent.TypeMessage:
				t.Fatalf("the command's turn made a message: %+v", ev)
			}
		}
		if !noticed {
			t.Fatal("no notice of the compaction")
		}
	})
}

// TestToolShapes: agy's tools as the chat shows them - a read without its
// text twice, an edit as a diff relative to the chat's folder, a subagent as
// an agent, and a plan agy wants reviewed as the plan card.
func TestToolShapes(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/edit")
	r.send("/read")
	r.send("/replace")
	r.send("/subagent")
	r.send("/planfile")
	r.waitTurns(5)
	var ask agent.Event
	eventually(t, 5*time.Second, "the plan's ask", func() bool {
		var ok bool
		ask, ok = r.rec.first(agent.TypeAsk, nil)
		return ok
	})
	r.rec.view(func(p *agent.Projection, evs []agent.Event) {
		read := findPart(p, func(part *agent.Part) bool { return strings.Contains(string(part.Content), `"agy_tool":"read_file"`) })
		if read == nil {
			t.Fatal("no read")
		}
		c := decode[map[string]any](t, read.Content)
		if c["tool"] != "Read" || c["path"] != "notes.txt" || c["result"] != nil || !strings.Contains(read.Text, "line one") {
			t.Fatalf("read %v %q", c, read.Text)
		}
		replace := findPart(p, func(part *agent.Part) bool { return strings.Contains(string(part.Content), `"agy_tool":"edit_file"`) })
		if replace == nil || replace.Kind != agent.PartDiff || !strings.Contains(string(replace.Content), `"path":"notes.txt"`) ||
			!strings.Contains(string(replace.Content), "+line ONE") {
			t.Fatalf("replace %+v", replace)
		}
		sub := findPart(p, func(part *agent.Part) bool {
			return strings.Contains(string(part.Content), `"agy_tool":"invoke_subagent"`)
		})
		if sub == nil {
			t.Fatal("no subagent")
		}
		sc := decode[map[string]any](t, sub.Content)
		if sc["tool"] != "Agent" || sc["summary"] != "Line Counter" {
			t.Fatalf("subagent %v", sc)
		}
		if ag, _ := sc["agent"].(map[string]any); ag["description"] != "Count the lines of notes.txt." || ag["status"] != "completed" || sub.State != agent.PartDone {
			t.Fatalf("subagent %q, agent %v", sub.State, sc["agent"])
		}
		// agy says the call completed once the subagent is made; it works
		// on while the turn waits for it, so the part runs until then.
		running := 0
		for _, ev := range evs {
			if ev.Type == agent.TypePart && ev.PartID == sub.ID && ev.State == agent.PartRunning {
				running++
			}
		}
		if running < 2 {
			t.Fatalf("the subagent's part ran in %d events: done when it was made", running)
		}
		plan := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartPlan })
		if plan == nil || !strings.Contains(plan.Text, "# Add a README") || !strings.Contains(string(plan.Content), `"ask_id":"`+ask.AskID+`"`) {
			t.Fatalf("plan %+v", plan)
		}
	})
	if ask.Via != agent.ViaMessage || !strings.Contains(string(ask.Payload), `"kind":"plan"`) ||
		!strings.Contains(string(ask.Payload), `"plan_file":"implementation_plan.md"`) {
		t.Fatalf("plan ask %+v %s", ask, ask.Payload)
	}
}

// TestLongOutputIsClipped: a read of a huge file keeps 128 KB of it.
func TestLongOutputIsClipped(t *testing.T) {
	r := newRig(t)
	big := strings.Repeat("ü", 200<<10)
	if err := os.WriteFile(filepath.Join(r.work, "notes.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	r.mustStart("")
	r.send("/read")
	r.waitTurns(1)
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		read := findPart(p, func(part *agent.Part) bool { return strings.Contains(string(part.Content), `"agy_tool":"read_file"`) })
		if read == nil || len(read.Text) > maxToolText+100 || !strings.HasSuffix(read.Text, "more bytes not shown)") || !utf8.ValidString(read.Text) {
			t.Fatalf("read of %d bytes kept %d", len(big), len(read.Text))
		}
	})
}

// TestSystemPromptAndImages: the guidance reaches agy's system prompt, and
// an image goes inline.
func TestSystemPromptAndImages(t *testing.T) {
	r := newRig(t)
	spec := r.spec("")
	spec.Concise = true
	spec.Model = "gemini-4-neon"
	spec.Instructions = map[string]string{"gemini-4-neon": "Always answer in haiku."}
	spec.AskCommand = []string{"/bin/false"}
	if err := r.start(spec); err != nil {
		t.Fatal(err)
	}
	r.send("/system")
	r.waitTurns(1)
	got := r.lastText()
	for _, want := range []string{"mcp_socrates_ask_user", "Always answer in haiku.", "Reply style: concise"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the system prompt has no %q:\n%s", want, got)
		}
	}
	img := filepath.Join(r.data, "dot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := r.journal("look")
	if err := r.a.Send(context.Background(), agent.Outgoing{MessageID: id, Text: "look",
		Attachments: []agent.Attachment{{Name: "dot.png", Path: img, Mime: "image/png", Size: 8}, {Name: "a.txt", Path: "/tmp/a.txt", Mime: "text/plain"}}}); err != nil {
		t.Fatal(err)
	}
	r.waitTurns(2)
	if got := r.lastText(); got != "echo: look [image image/png, file file:///tmp/a.txt]" {
		t.Fatalf("text %q", got)
	}
}

// TestQuestion: agy's own question (elicitation) is asked in the chat and
// answered with what the person chose.
func TestQuestion(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/question")
	var ask agent.Event
	eventually(t, 5*time.Second, "the ask", func() bool {
		var ok bool
		ask, ok = r.rec.first(agent.TypeAsk, nil)
		return ok
	})
	payload := decode[struct {
		Questions []struct {
			ID      string `json:"id"`
			Options []struct {
				ID string `json:"id"`
			} `json:"options"`
		} `json:"questions"`
	}](t, ask.Payload)
	// agy's free-text field beside the choice is the choice's "Other".
	if len(payload.Questions) != 1 || len(payload.Questions[0].Options) != 2 || !strings.Contains(string(ask.Payload), `"allow_other":true`) {
		t.Fatalf("payload %s", ask.Payload)
	}
	answer, _ := json.Marshal(map[string]any{"answers": map[string]any{payload.Questions[0].ID: map[string]any{
		"selected": []string{payload.Questions[0].Options[1].ID}}}})
	if err := r.a.Answer(context.Background(), ask.AskID, answer); err != nil {
		t.Fatal(err)
	}
	r.waitTurns(1)
	if got := r.lastText(); got != `answer: accept {"q1":"2"}` {
		t.Fatalf("text %q", got)
	}
	// An answer in the person's own words goes into agy's field for them.
	r.send("/question")
	eventually(t, 5*time.Second, "the second ask", func() bool { return r.rec.count(agent.TypeAsk, nil) == 2 })
	var second agent.Event
	r.rec.view(func(_ *agent.Projection, events []agent.Event) {
		for _, ev := range events {
			if ev.Type == agent.TypeAsk {
				second = ev
			}
		}
	})
	if err := r.a.Answer(context.Background(), second.AskID, json.RawMessage(`{"answers":{"q1":{"other":"mariadb"}}}`)); err != nil {
		t.Fatal(err)
	}
	r.waitTurns(2)
	if got := r.lastText(); got != `answer: accept {"q1_other":"mariadb"}` {
		t.Fatalf("text %q", got)
	}
}

// TestAPIKey: an API-key account is authenticated with its key in the
// authenticate call, never through agy's environment.
func TestAPIKey(t *testing.T) {
	r := newRig(t)
	if err := os.Remove(filepath.Join(GeminiDir(r.home), appDir, loginFiles[0])); err != nil {
		t.Fatal(err)
	}
	if err := r.start(r.spec("")); err == nil || !strings.Contains(err.Error(), "Authentication required") {
		t.Fatalf("no login: %v", err)
	}
	// agy takes any key; Google refuses a bad one at the first turn, and the
	// account is told to replace it.
	r.env = append(r.env, KeyEnv+"=bad-key")
	r.mustStart("")
	r.send("hi")
	if got := r.waitTurns(1); got[0] != agent.OutcomeFailed {
		t.Fatalf("bad key: %v", got)
	}
	if n := r.rec.count(agent.TypeError, func(ev agent.Event) bool { return ev.Code == agent.ErrorAuth }); n != 1 {
		t.Fatalf("%d auth errors", n)
	}
	r.env = append(r.env, KeyEnv+"=good-key")
	r.mustStart("")
	r.send("hi")
	if got := r.waitTurns(1); got[0] != agent.OutcomeCompleted {
		t.Fatalf("outcomes %v", got)
	}
}

func TestProcessEnv(t *testing.T) {
	env := processEnv([]string{"PATH=/bin", "HOME=/h", HomeEnv + "=/acct", KeyEnv + "=k", "GEMINI_API_KEY=x",
		"DBUS_SESSION_BUS_ADDRESS=unix:x", "AGY_CLI_THEME=dark", "LANG=C"})
	got := strings.Join(env, " ")
	want := "PATH=/bin HOME=/h LANG=C AGY_CLI_DISABLE_AUTO_UPDATE=true AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"
	if got != want {
		t.Fatalf("env %q", got)
	}
	cmd := strings.Join(CommandEnv([]string{"PATH=/bin", "HOME=/h", HomeEnv + "=/acct"}), " ")
	if cmd != "PATH=/bin AGY_CLI_DISABLE_AUTO_UPDATE=true AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 HOME=/acct" {
		t.Fatalf("command env %q", cmd)
	}
}

func TestPrepareHome(t *testing.T) {
	dir := t.TempDir()
	home, shared := filepath.Join(dir, "a"), filepath.Join(dir, "shared")
	conv := filepath.Join(GeminiDir(home), appDir, "conversations")
	if err := os.MkdirAll(conv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conv, "x.pb"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := PrepareHome(home, shared); err != nil {
			t.Fatal(err)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(shared, "conversations", "x.pb")); err != nil || string(raw) != "x" {
		t.Fatalf("moved: %q %v", raw, err)
	}
	if fi, err := os.Lstat(conv); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v", err)
	}
	if SignedIn(home) {
		t.Fatal("signed in without a login")
	}
}

func findPart(p *agent.Projection, match func(*agent.Part) bool) *agent.Part {
	var found *agent.Part
	for _, m := range p.Messages {
		for _, part := range m.Parts {
			if match(part) {
				found = part
			}
		}
	}
	return found
}

func decode[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

// TestRenewsAt reads the wait out of a quota error.
func TestRenewsAt(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	for msg, want := range map[string]int64{
		"RESOURCE_EXHAUSTED: Your quota will reset after 2h17m58s.": 1_000_000 + 2*3600 + 17*60 + 58,
		"quota exceeded; resets in 45s":                             1_000_045,
		"You have exhausted your capacity.":                         0,
		"reset after 900h":                                          0,
	} {
		if got := renewsAt(msg, now); got != want {
			t.Errorf("%q: %d, want %d", msg, got, want)
		}
	}
}

// TestInterruptAnswersAgysQuestion: an interrupt while agy's own question
// waits answers it "cancel", so agy stops the turn at once (rather than the
// adapter ending it after cancelWait), and the next message runs.
func TestInterruptAnswersAgysQuestion(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/question")
	eventually(t, 5*time.Second, "the ask", func() bool {
		_, ok := r.rec.first(agent.TypeAsk, nil)
		return ok
	})
	began := time.Now()
	if err := r.a.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.waitTurns(1); got[0] != agent.OutcomeInterrupted {
		t.Fatalf("outcomes %v", got)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("the interrupt took %s", took)
	}
	r.send("after the interrupt")
	if got := r.waitTurns(2); got[1] != agent.OutcomeCompleted {
		t.Fatalf("outcomes %v", got)
	}
}

// TestStopCutsTheCommandShort: a command running when the person stops the
// turn ends interrupted, not failed, though agy reports it failed.
func TestStopCutsTheCommandShort(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/sleepcmd")
	eventually(t, 5*time.Second, "the command", func() bool {
		found := false
		r.rec.view(func(p *agent.Projection, _ []agent.Event) {
			found = findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartTool }) != nil
		})
		return found
	})
	if err := r.a.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := r.waitTurns(1); got[0] != agent.OutcomeInterrupted {
		t.Fatalf("outcomes %v", got)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		part := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartTool })
		if part.State != agent.PartInterrupted {
			t.Fatalf("the command is %q: %q", part.State, part.Text)
		}
	})
}

// TestCommandOutput: agy's report of a command, as the chat shows it.
func TestCommandOutput(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Created At: 2026-12-02T12:02:50Z\nCompleted At: 2026-12-02T12:02:51Z\nCommand exited with code 0.\n\nCommand output:\nnotes.txt\r\nb.txt\r\n", "notes.txt\nb.txt"},
		{"Created At: 2026-12-02T12:02:50Z\nCompleted At: 2026-12-02T12:02:51Z\nCommand exited with code 2.\n\nCommand output:\nls: cannot access 'x'\r\n", "ls: cannot access 'x'"},
		{"Created At: 2026-12-02T12:02:50Z\nCompleted At: 2026-12-02T12:02:51Z\nCommand exited with code 0.\n\nNo output from the command.", ""},
		{"Command was terminated by signal or canceled.\n\nNo output from the command.", "Command was terminated by signal or canceled."},
		// Output that only looks like the header is the command's own.
		{"Command output:\nmine", "Command output:\nmine"},
		{"plain", "plain"},
	} {
		if got := commandOutput(c.in); got != c.want {
			t.Errorf("commandOutput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestCrashKeepsTheQueue: when agy dies under a turn, the messages queued
// behind it stay queued - not delivered, not failed - for the adapter the
// host starts next.
func TestCrashKeepsTheQueue(t *testing.T) {
	r := newRig(t)
	r.mustStart("")
	r.send("/question")
	eventually(t, 5*time.Second, "the ask", func() bool {
		_, ok := r.rec.first(agent.TypeAsk, nil)
		return ok
	})
	waiting := r.send("queued behind the question")
	eventually(t, 5*time.Second, "queued", func() bool { return r.messageState(waiting) == agent.MessageQueued })
	if err := syscall.Kill(-r.a.PID(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-r.rec.exited:
		if err == nil {
			t.Fatal("exited without an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the exit was not reported")
	}
	if got := r.waitTurns(1); got[0] != agent.OutcomeFailed {
		t.Fatalf("outcomes %v", got)
	}
	time.Sleep(300 * time.Millisecond)
	if st := r.messageState(waiting); st != agent.MessageQueued || len(r.rec.turns()) != 1 {
		t.Fatalf("the queued message is %s after the crash, %d turns", st, len(r.rec.turns()))
	}
}

// TestFailedStartIsNoExit: a start that fails (agy refusing to initialize)
// is Start's error alone, not an exit the host would also act on.
func TestFailedStartIsNoExit(t *testing.T) {
	r := newRig(t)
	r.env = append(r.env, "FAKEAGY_INIT_FAIL=1")
	if err := r.start(r.spec("")); err == nil {
		t.Fatal("the start did not fail")
	}
	select {
	case err := <-r.rec.exited:
		t.Fatalf("a failed start reported an exit: %v", err)
	case <-time.After(time.Second):
	}
}

// TestErrorClassifiers: limits and refused sign-ins by their words and their
// status, not by a number anywhere in an error.
func TestErrorClassifiers(t *testing.T) {
	for msg, want := range map[string][2]bool{
		"Error 429, Message: Resource has been exhausted":           {true, false},
		"RESOURCE_EXHAUSTED: quota":                                 {true, false},
		"Error 400, Message: API key not valid., Status: INVALID":   {false, true},
		"HTTP 401 Unauthorized":                                     {false, true},
		"Internal error, request id 4291-401-77 failed":             {false, false},
		"Error 500, Message: backend error 429 times in a log line": {false, false},
	} {
		err := errors.New(msg)
		if isLimitError(err) != want[0] || isAuthError(err) != want[1] {
			t.Errorf("%q: limit %v auth %v, want %v", msg, isLimitError(err), isAuthError(err), want)
		}
	}
}
