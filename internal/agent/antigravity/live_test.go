//go:build linux

package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// TestLiveAntigravity runs the installed agy on a real Google account. It is
// off unless SOCRATES_REAL_AGY=1:
//
//	SOCRATES_REAL_AGY=1           run it
//	SOCRATES_REAL_AGY_HOME=<dir>  the account's folder: its .gemini holds a
//	                              login made by `agy acp --login --gemini-dir`
//	SOCRATES_REAL_AGY_MODEL=<m>   the model (default gemini-4-hydrogen, low)
//
// It makes about a dozen model calls on the account's quota.
func TestLiveAntigravity(t *testing.T) {
	if os.Getenv("SOCRATES_REAL_AGY") != "1" {
		t.Skip("SOCRATES_REAL_AGY=1 runs the real agy")
	}
	home := os.Getenv("SOCRATES_REAL_AGY_HOME")
	if home == "" || !SignedIn(home) {
		t.Fatalf("SOCRATES_REAL_AGY_HOME (%q) has no agy login", home)
	}
	model := os.Getenv("SOCRATES_REAL_AGY_MODEL")
	if model == "" {
		model = "gemini-4-hydrogen"
	}
	data := t.TempDir()
	if err := PrepareHome(home, filepath.Join(filepath.Dir(home), "shared")); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, data: data, work: work, home: home,
		env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", HomeEnv + "=" + home}}
	spec := r.spec("")
	spec.Model, spec.Effort = model, "low"
	// A stand-in for `socrates mcp-ask`: ask_user and list_chats that
	// answer at once.
	spec.AskCommand = []string{"python3", "-I", writeFakeMCP(t, data)}
	start := time.Now()
	if err := r.start(spec); err != nil {
		t.Fatalf("start: %v", err)
	}
	sid := r.conversation()
	t.Logf("started in %s, session %s", time.Since(start), sid)
	wait := func(n int) string {
		t.Helper()
		eventually(t, 4*time.Minute, "turn", func() bool { return len(r.rec.turns()) >= n })
		return r.rec.turns()[n-1]
	}
	info := func() map[string]any {
		var out map[string]any
		r.rec.view(func(p *agent.Projection, _ []agent.Event) { _ = json.Unmarshal(p.Agent, &out) })
		return out
	}

	// 1. A plain answer, its usage, the palette and the plan.
	r.send("Reply with exactly the word PONG and nothing else.")
	if o := wait(1); o != agent.OutcomeCompleted {
		t.Fatalf("turn 1: %s", o)
	}
	if !strings.Contains(strings.ToUpper(r.lastText()), "PONG") {
		t.Fatalf("turn 1 text %q", r.lastText())
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		u := p.LastTurn.Usage
		if u == nil || u.Input+u.CacheRead == 0 || u.Output == 0 || u.Window == 0 {
			t.Fatalf("usage %+v", u)
		}
		t.Logf("turn 1 usage %+v; palette %d commands", *u, len(p.Palette()))
	})
	t.Logf("agent.info %v", info())

	// 2. A command and a file, as parts.
	r.send("Run the shell command `echo socrates-live-check` and then create the file live.txt containing the single line: hello. Reply in one short sentence.")
	if o := wait(2); o != agent.OutcomeCompleted {
		t.Fatalf("turn 2: %s", o)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		cmd := findPart(p, func(part *agent.Part) bool {
			return part.Kind == agent.PartTool && strings.Contains(string(part.Content), "socrates-live-check")
		})
		if cmd == nil || cmd.State != agent.PartDone || !strings.Contains(cmd.Text, "socrates-live-check") {
			t.Fatalf("command part %+v", cmd)
		}
		diff := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartDiff })
		if diff == nil || !strings.Contains(string(diff.Content), "+hello") {
			t.Fatalf("diff part %+v", diff)
		}
	})

	// 3. ask_user, through the MCP server, by its name.
	r.send("Ask me which colour I like, with the options red and blue. Then stop.")
	if o := wait(3); o != agent.OutcomeCompleted {
		t.Fatalf("turn 3: %s", o)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		ask := findPart(p, func(part *agent.Part) bool {
			return part.Kind == agent.PartTool && strings.Contains(string(part.Content), "mcp_socrates_ask_user")
		})
		if ask == nil {
			t.Fatalf("no ask_user call")
		}
		t.Logf("ask_user called with %s", ask.Content)
	})

	// 4. The task list.
	r.send("Make a task list of exactly two steps (\"Count to three (~30s)\" and \"Say done (~30s)\"), work through it, keeping the list current, then reply done.")
	if o := wait(4); o != agent.OutcomeCompleted {
		t.Fatalf("turn 4: %s", o)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		todo := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartTodo })
		if todo == nil {
			t.Fatalf("no task list")
		}
		t.Logf("task list %s", todo.Content)
	})

	// 5. An interrupt while a command runs.
	r.send("Run the shell command `sleep 45` and wait for it to finish.")
	eventually(t, 2*time.Minute, "the sleep running", func() bool {
		found := false
		r.rec.view(func(p *agent.Projection, _ []agent.Event) {
			found = findPart(p, func(part *agent.Part) bool {
				return part.Kind == agent.PartTool && part.State == agent.PartRunning && strings.Contains(string(part.Content), "sleep 45")
			}) != nil
		})
		return found
	})
	if err := r.a.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if o := wait(5); o != agent.OutcomeInterrupted {
		t.Fatalf("turn 5: %s", o)
	}

	// 6. Another model, then a park and a resume that remembers.
	if err := r.a.SetModel(context.Background(), "gemini-4-neon", "medium"); err != nil {
		t.Fatal(err)
	}
	r.send("Remember the word TANGERINE. Reply OK.")
	if o := wait(6); o != agent.OutcomeCompleted {
		t.Fatalf("turn 6: %s", o)
	}
	if err := r.a.Park(context.Background()); err != nil {
		t.Fatal(err)
	}
	spec = r.spec(sid)
	spec.Model, spec.Effort = model, "low"
	if err := r.start(spec); err != nil {
		t.Fatalf("resume: %v", err)
	}
	r.send("Which word did I ask you to remember? Reply with the word only.")
	if o := wait(1); o != agent.OutcomeCompleted {
		t.Fatalf("resumed turn: %s", o)
	}
	if !strings.Contains(strings.ToUpper(r.lastText()), "TANGERINE") {
		t.Fatalf("resumed text %q", r.lastText())
	}
	_ = r.a.Park(context.Background())

	// 7. A lost journal, rebuilt from agy's conversation.
	spec = r.spec(sid)
	spec.Rebuild = true
	if err := r.start(spec); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		users := 0
		for _, m := range p.Messages {
			if m.Role == agent.RoleUser {
				users++
			}
		}
		if users < 6 {
			t.Fatalf("rebuilt %d user messages", users)
		}
		t.Logf("rebuilt %d messages", len(p.Messages))
	})
	_ = r.a.Park(context.Background())

	// 8. An unknown session.
	if err := r.start(r.spec("00000000-1111-2222-3333-444444444444")); err == nil || !strings.Contains(err.Error(), agent.ErrConversationNotFound.Error()) {
		t.Fatalf("unknown session: %v", err)
	}

	// 9. An API key Google refuses, on an account folder with no login: agy
	// takes it, and the first turn fails as a refused sign-in.
	keyHome := filepath.Join(data, "keyaccount")
	if err := PrepareHome(keyHome, filepath.Join(data, "shared")); err != nil {
		t.Fatal(err)
	}
	r.home = keyHome
	r.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", HomeEnv + "=" + keyHome,
		// Not shaped like a real key, so that no secret scanner takes it for one.
		KeyEnv + "=not-a-real-gemini-key-socrates-live-test"}
	if err := r.start(r.spec("")); err != nil {
		t.Fatalf("start on a key: %v", err)
	}
	r.send("Reply with OK.")
	if o := wait(1); o != agent.OutcomeFailed {
		t.Fatalf("the turn on a bad key: %s", o)
	}
	if n := r.rec.count(agent.TypeError, func(ev agent.Event) bool { return ev.Code == agent.ErrorAuth }); n != 1 {
		t.Fatalf("%d auth errors on a bad key", n)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) { t.Logf("bad key: %s", p.LastTurn.Error) })
	_ = r.a.Park(context.Background())
}

// writeFakeMCP writes a stdio MCP server with ask_user and list_chats that
// answer at once, and answers its path.
func writeFakeMCP(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fakemcp.py")
	src := `import sys, json
for line in sys.stdin:
    m = json.loads(line)
    if 'id' not in m: continue
    meth = m['method']
    if meth == 'initialize':
        r = {'protocolVersion': '2025-06-18', 'capabilities': {'tools': {}}, 'serverInfo': {'name': 'socrates', 'version': '1'}}
    elif meth == 'tools/list':
        r = {'tools': [{'name': 'ask_user', 'description': 'Put one question to the person. It returns at once.',
                        'inputSchema': {'type': 'object', 'properties': {'question': {'type': 'string'}, 'options': {'type': 'array', 'items': {'type': 'object'}}}, 'required': ['question']}}]}
    elif meth == 'tools/call':
        r = {'content': [{'type': 'text', 'text': 'Question ask_1 is now with the person; the answer arrives later as a message.'}]}
    else:
        r = {}
    sys.stdout.write(json.dumps({'jsonrpc': '2.0', 'id': m['id'], 'result': r}) + '\n'); sys.stdout.flush()
`
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLiveAntigravitySwitch moves a conversation from one Google account to
// another, as the account picker does: the second account's agy goes on
// with what the first one's said. SOCRATES_REAL_AGY=1, with
// SOCRATES_REAL_AGY_HOME and SOCRATES_REAL_AGY_HOME2 two account folders,
// side by side (they share the folder "shared" beside them).
func TestLiveAntigravitySwitch(t *testing.T) {
	if os.Getenv("SOCRATES_REAL_AGY") != "1" {
		t.Skip("SOCRATES_REAL_AGY=1 runs the real agy")
	}
	homes := []string{os.Getenv("SOCRATES_REAL_AGY_HOME"), os.Getenv("SOCRATES_REAL_AGY_HOME2")}
	for _, h := range homes {
		if h == "" || !SignedIn(h) {
			t.Skipf("two signed-in account folders are needed (%q)", homes)
		}
		if err := PrepareHome(h, filepath.Join(filepath.Dir(homes[0]), "shared")); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	on := func(home string) *rig {
		return &rig{t: t, data: data, work: work, home: home,
			env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", HomeEnv + "=" + home}}
	}
	wait := func(r *rig, n int) string {
		t.Helper()
		eventually(t, 4*time.Minute, "turn", func() bool { return len(r.rec.turns()) >= n })
		return r.rec.turns()[n-1]
	}
	r := on(homes[0])
	spec := r.spec("")
	spec.Model, spec.Effort = "gemini-4-hydrogen", "low"
	if err := r.start(spec); err != nil {
		t.Fatal(err)
	}
	sid := r.conversation()
	r.send("Remember the word PAPAYA. Reply OK.")
	if o := wait(r, 1); o != agent.OutcomeCompleted {
		t.Fatalf("turn on the first account: %s", o)
	}
	_ = r.a.Park(context.Background())

	r2 := on(homes[1])
	spec = r2.spec(sid)
	spec.Model, spec.Effort = "gemini-4-hydrogen", "low"
	if err := r2.start(spec); err != nil {
		t.Fatalf("resume on the second account: %v", err)
	}
	r2.send("Which word did I ask you to remember? Reply with the word only.")
	if o := wait(r2, 1); o != agent.OutcomeCompleted {
		t.Fatalf("turn on the second account: %s", o)
	}
	if !strings.Contains(strings.ToUpper(r2.lastText()), "PAPAYA") {
		t.Fatalf("the second account's answer %q", r2.lastText())
	}
	_ = r2.a.Park(context.Background())
}

// TestLiveAntigravityDurability is the real agy under what a server does to
// it on a bad day: two chats of one account at once, agy killed in the middle
// of a turn and the chat resumed, messages queued behind a running turn, and
// a turn of many tool calls. SOCRATES_REAL_AGY=1 and SOCRATES_REAL_AGY_HOME.
func TestLiveAntigravityDurability(t *testing.T) {
	if os.Getenv("SOCRATES_REAL_AGY") != "1" {
		t.Skip("SOCRATES_REAL_AGY=1 runs the real agy")
	}
	home := os.Getenv("SOCRATES_REAL_AGY_HOME")
	if home == "" || !SignedIn(home) {
		t.Fatalf("SOCRATES_REAL_AGY_HOME (%q) has no agy login", home)
	}
	if err := PrepareHome(home, filepath.Join(filepath.Dir(home), "shared")); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	newLive := func(chat string) *rig {
		work := filepath.Join(data, chat)
		if err := os.MkdirAll(work, 0o700); err != nil {
			t.Fatal(err)
		}
		return &rig{t: t, data: filepath.Join(data, chat+"-state"), work: work, home: home,
			env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", HomeEnv + "=" + home}}
	}
	spec := func(r *rig, resume string) agent.StartSpec {
		s := r.spec(resume)
		s.ChatID = filepath.Base(r.work)
		s.Model, s.Effort = "gemini-4-hydrogen", "low"
		return s
	}
	wait := func(r *rig, n int) []string {
		t.Helper()
		eventually(t, 4*time.Minute, fmt.Sprintf("%d turns", n), func() bool { return len(r.rec.turns()) >= n })
		return r.rec.turns()
	}

	// 1. Two chats of one account at once.
	a, b := newLive("chat-a"), newLive("chat-b")
	if err := a.start(spec(a, "")); err != nil {
		t.Fatal(err)
	}
	if err := b.start(spec(b, "")); err != nil {
		t.Fatal(err)
	}
	a.send("Remember the word KIWI. Reply OK.")
	b.send("Remember the word LYCHEE. Reply OK.")
	if got := wait(a, 1); got[0] != agent.OutcomeCompleted {
		t.Fatalf("chat a: %v", got)
	}
	if got := wait(b, 1); got[0] != agent.OutcomeCompleted {
		t.Fatalf("chat b: %v", got)
	}

	// 2. Three messages queued behind a running turn run in order, each
	// its own turn.
	a.send("Run the shell command `sleep 8` and then reply FIRST.")
	a.send("Reply with exactly SECOND.")
	a.send("Reply with exactly THIRD.")
	got := wait(a, 4)
	for i, o := range got[1:4] {
		if o != agent.OutcomeCompleted {
			t.Fatalf("queued turn %d: %v", i, got)
		}
	}
	if !strings.Contains(strings.ToUpper(a.lastText()), "THIRD") {
		t.Fatalf("the last of the queue said %q", a.lastText())
	}

	// 3. agy killed in the middle of a turn: the turn fails, the exit is
	// reported, and the chat resumed on a new process remembers.
	sid := b.conversation()
	b.send("Run the shell command `sleep 40` and wait for it.")
	eventually(t, 2*time.Minute, "the sleep running", func() bool {
		found := false
		b.rec.view(func(p *agent.Projection, _ []agent.Event) {
			found = findPart(p, func(part *agent.Part) bool {
				return part.Kind == agent.PartTool && part.State == agent.PartRunning && strings.Contains(string(part.Content), "sleep 40")
			}) != nil
		})
		return found
	})
	if err := syscall.Kill(-b.a.PID(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case <-b.rec.exited:
	case <-time.After(20 * time.Second):
		t.Fatal("the kill was not reported")
	}
	if got := wait(b, 2); got[1] != agent.OutcomeFailed {
		t.Fatalf("the killed turn: %v", got)
	}
	if err := b.start(spec(b, sid)); err != nil {
		t.Fatalf("resume after the kill: %v", err)
	}
	b.send("Which word did I ask you to remember? Reply with the word only.")
	if got := wait(b, 1); got[0] != agent.OutcomeCompleted || !strings.Contains(strings.ToUpper(b.lastText()), "LYCHEE") {
		t.Fatalf("after the kill: %v %q", got, b.lastText())
	}

	// 4. A turn of many tool calls: every part ends, none stays running.
	a.send("Create the files one.txt, two.txt and three.txt containing 1, 2 and 3, then run `cat one.txt two.txt three.txt` and `wc -l *.txt`, then reply DONE.")
	if got := wait(a, 5); got[4] != agent.OutcomeCompleted {
		t.Fatalf("the long turn: %v", got)
	}
	a.rec.view(func(p *agent.Projection, _ []agent.Event) {
		tools, diffs := 0, 0
		for _, m := range p.Messages {
			for _, part := range m.Parts {
				if part.State == agent.PartRunning || part.State == agent.PartStreaming {
					t.Errorf("a part still %s after the turn: %s %s", part.State, part.Kind, part.Content)
				}
				switch part.Kind {
				case agent.PartTool:
					tools++
				case agent.PartDiff:
					diffs++
				}
			}
		}
		if diffs < 3 || tools < 2 {
			t.Errorf("the long turn: %d diffs, %d tools", diffs, tools)
		}
		if u := p.LastTurn.Usage; u == nil || u.Output == 0 {
			t.Errorf("the long turn's usage %+v", u)
		}
	})
	_ = a.a.Park(context.Background())
	_ = b.a.Park(context.Background())
}

// TestLiveAntigravityPlan: plan mode on the real agy - its plan becomes the
// plan card (an ask answered as the next message), and the approval, sent
// as the host sends it, has agy carry the plan out.
func TestLiveAntigravityPlan(t *testing.T) {
	if os.Getenv("SOCRATES_REAL_AGY") != "1" {
		t.Skip("SOCRATES_REAL_AGY=1 runs the real agy")
	}
	home := os.Getenv("SOCRATES_REAL_AGY_HOME")
	if home == "" || !SignedIn(home) {
		t.Fatalf("SOCRATES_REAL_AGY_HOME (%q) has no agy login", home)
	}
	if err := PrepareHome(home, filepath.Join(filepath.Dir(home), "shared")); err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, data: data, work: work, home: home,
		env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", HomeEnv + "=" + home}}
	spec := r.spec("")
	spec.Model, spec.Effort = "gemini-4-hydrogen", "low"
	if err := r.start(spec); err != nil {
		t.Fatal(err)
	}
	if err := r.a.Command(context.Background(), "mode", "plan"); err != nil {
		t.Fatal(err)
	}
	r.send("Plan how to add a README.md to this empty project that says what the project is (a demo). Keep the plan very short.")
	eventually(t, 4*time.Minute, "the turn", func() bool { return len(r.rec.turns()) >= 1 })
	ask, ok := r.rec.first(agent.TypeAsk, nil)
	if !ok || ask.Via != agent.ViaMessage || !strings.Contains(string(ask.Payload), `"kind":"plan"`) {
		t.Fatalf("no plan card: %+v", ask)
	}
	r.rec.view(func(p *agent.Projection, _ []agent.Event) {
		plan := findPart(p, func(part *agent.Part) bool { return part.Kind == agent.PartPlan })
		if plan == nil || strings.TrimSpace(plan.Text) == "" {
			t.Fatalf("no plan part")
		}
		t.Logf("plan card: %.300s", plan.Text)
	})
	// The approval as the host sends it, with the chat still in plan mode.
	r.send(askuser.MessageText(ask.AskID, ask.Payload, json.RawMessage(`{"decision":"approve"}`)))
	eventually(t, 4*time.Minute, "the second turn", func() bool { return len(r.rec.turns()) >= 2 })
	if _, err := os.Stat(filepath.Join(work, "README.md")); err != nil {
		t.Fatalf("the approved plan was not carried out: %v; said %q", err, r.lastText())
	}
	_ = r.a.Park(context.Background())
}
