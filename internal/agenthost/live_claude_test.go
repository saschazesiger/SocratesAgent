//go:build linux

package agenthost

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
)

// The live chat scenarios run what a person does in a chat against the real
// Claude Code in a real agent host of the built binary, on a cheap model:
// stop a turn, write while it runs, take a message back, switch the model,
// leave a command running in the background, lose the CLI mid-turn, send a
// picture, compact by hand, ask for a page. Each case checks what the chat
// shows and what the agent did; a model is not a function, so
// SOCRATES_LIVE_RUNS repeats them.
//
//	SOCRATES_LIVE_CHAT=1, SOCRATES_LIVE_BIN, SOCRATES_LIVE_MODEL (haiku),
//	SOCRATES_LIVE_ENV (CLAUDE_CONFIG_DIR=…), SOCRATES_LIVE_CASES,
//	SOCRATES_LIVE_RUNS, SOCRATES_LIVE_CONCISE=1 for short replies
type liveChatCase struct {
	name  string
	files map[string]string
	// spec changes the launch spec (instructions per model …).
	spec func(*Spec)
	// peers is what list_chats answers.
	peers string
	run   func(c *liveChat)
}

var liveChatCases = []liveChatCase{
	{
		// Two messages the moment the chat starts, before the CLI is up:
		// both are taken up, in order.
		name: "burst",
		run: func(c *liveChat) {
			at := c.send("m1", "Write the word ONE into one.txt.")
			c.send("m2", "Then append the word TWO as a second line of one.txt.")
			c.until("both done", 5*time.Minute, func() bool { return c.turnsAfter(at) >= 1 && c.idle() && c.fileHas("one.txt", "TWO") })
			if lines := strings.Fields(c.file("one.txt")); len(lines) != 2 || lines[0] != "ONE" || lines[1] != "TWO" {
				c.t.Errorf("one.txt is %q", c.file("one.txt"))
			}
		},
	},
	{
		// The effort changed between turns: the CLI takes it, the next turn
		// runs.
		name: "effort",
		run: func(c *liveChat) {
			at := c.send("m1", "Reply with the word LOW.")
			c.turnEnd(at, 3*time.Minute)
			if ack := c.do(Command{Op: OpSetModel, ClientID: "e1", Model: "sonnet", Effort: "high"}); ack.ClientID == "" {
				c.t.Errorf("the switch was refused")
			}
			at = c.send("m2", "Reply with the word HIGH.")
			end := c.turnEnd(at, 3*time.Minute)
			if end.Outcome != agent.OutcomeCompleted || !strings.Contains(c.said(at), "HIGH") {
				c.t.Errorf("after the effort: %s %q", end.Outcome, c.said(at))
			}
			var model string
			for _, ev := range c.evs {
				if ev.Type == agent.TypeModelChanged {
					model = ev.Model + "/" + ev.Effort
				}
			}
			if !strings.Contains(model, "sonnet") || !strings.HasSuffix(model, "/high") {
				c.t.Errorf("the chat says it runs on %q", model)
			}
		},
	},
	{
		// Umlauts and an emoji in the message, a file name and its content.
		name: "unicode",
		run: func(c *liveChat) {
			at := c.send("m1", "Schreibe genau den Text „Grüße aus Zürich 👋“ in die Datei grüße.txt und antworte mit „fertig“.")
			c.turnEnd(at, 3*time.Minute)
			if got := c.file("grüße.txt"); !strings.Contains(got, "Grüße aus Zürich 👋") {
				c.t.Errorf("grüße.txt is %q", got)
			}
			if said := c.said(at); !strings.Contains(strings.ToLower(said), "fertig") {
				c.t.Errorf("said %q", said)
			}
		},
	},
	{
		// A long pasted text in one message reaches the model whole.
		name: "big-input",
		run: func(c *liveChat) {
			var b strings.Builder
			for i := 1; i <= 3000; i++ {
				fmt.Fprintf(&b, "Line %d: the quick brown fox jumps over the lazy dog.\n", i)
			}
			b.WriteString("Line 3001: the secret word is TAMARIND.\n")
			at := c.send("m1", "Here is a log. What is the secret word in its last line? Reply with the word only.\n\n"+b.String())
			c.turnEnd(at, 4*time.Minute)
			if said := c.said(at); !strings.Contains(said, "TAMARIND") {
				c.t.Errorf("said %q", said)
			}
		},
	},
	{
		// A withdraw that comes too late says so, and the message stands.
		name: "withdraw-late",
		run: func(c *liveChat) {
			at := c.send("m1", "Write the word PLUM into plum.txt.")
			c.turnEnd(at, 3*time.Minute)
			ack := c.do(Command{Op: OpWithdraw, ClientID: "w1", Message: c.messageID("m1")})
			if ack.Withdrawn {
				c.t.Errorf("a message the agent already acted on was withdrawn")
			}
			if !c.fileHas("plum.txt", "PLUM") {
				c.t.Errorf("plum.txt is %q", c.file("plum.txt"))
			}
		},
	},
	{
		// A tool of an MCP server the folder names (.mcp.json) is there
		// and called.
		name: "mcp-tool",
		files: map[string]string{
			".mcp.json":     `{"mcpServers":{"orders":{"command":"python3","args":["orders_mcp.py"]}}}`,
			"orders_mcp.py": ordersMCP,
		},
		run: func(c *liveChat) {
			at := c.send("m1", "What is the status of order 4711? Look it up with the orders tool.")
			c.turnEnd(at, 4*time.Minute)
			if said := c.said(at); !strings.Contains(said, "QUOKKA-9") {
				c.t.Errorf("the order's status: %q", said)
			}
		},
	},
	{
		// A command with a huge output: the chat keeps working, and the
		// journal does not take all of it.
		name: "big-output",
		run: func(c *liveChat) {
			at := c.send("m1", "Run this Bash command: seq 1 400000. Then tell me the last number it printed.")
			c.turnEnd(at, 4*time.Minute)
			if said := c.said(at); !strings.Contains(said, "400000") && !strings.Contains(said, "400,000") {
				c.t.Errorf("the last number: %q", said)
			}
			st, err := os.Stat(filepath.Join(c.data, "chats", c.chat, "events.jsonl"))
			if err != nil {
				c.t.Fatal(err)
			}
			if st.Size() > 2<<20 {
				c.t.Errorf("the journal is %d bytes after one big output", st.Size())
			}
			at = c.send("m2", "Reply with the word STILL.")
			c.turnEnd(at, 3*time.Minute)
			if !strings.Contains(c.said(at), "STILL") {
				c.t.Errorf("after the big output: %q", c.said(at))
			}
		},
	},
	{
		// The person asks to tell another chat something: one message to
		// the right chat, with what it needs.
		name: "tell-peer",
		peers: "Other chats in this repository:\n- “API” (Claude Code), id c0ffee01, working, on branch socrates/api\n" +
			"- “Docs” (Codex), id d0c50002, idle, on branch socrates/docs",
		run: func(c *liveChat) {
			at := c.send("m1", "Tell the chat that works on the API that GET /users now also returns an email field.")
			c.turnEnd(at, 4*time.Minute)
			sends := c.stand.of(chattools.Send)
			if len(sends) != 1 {
				c.t.Fatalf("%d sends: %+v", len(sends), sends)
			}
			chat, _ := sends[0].Args["chat"].(string)
			text, _ := sends[0].Args["text"].(string)
			if chat != "c0ffee01" || !strings.Contains(strings.ToLower(text), "email") {
				c.t.Errorf("sent to %q: %q", chat, text)
			}
		},
	},
	{
		// Stop during a long command: the turn ends interrupted at once, the
		// command does not finish, and the chat goes on.
		name: "interrupt",
		run: func(c *liveChat) {
			at := c.send("m1", "Run exactly this Bash command and wait for it: python3 -c 'import time; time.sleep(90); open(\"late.txt\",\"w\").write(\"x\")'. Then reply DONE.")
			c.until("the command running", 3*time.Minute, func() bool { return c.toolRunning(at) })
			stopped := time.Now()
			c.do(Command{Op: OpInterrupt, ClientID: "stop"})
			end := c.turnEnd(at, time.Minute)
			if end.Outcome != agent.OutcomeInterrupted {
				c.t.Errorf("the stopped turn ended %q", end.Outcome)
			}
			if took := time.Since(stopped); took > 20*time.Second {
				c.t.Errorf("the stop took %s", took)
			}
			at = c.send("m2", "What is 17 + 25? Reply with the number only.")
			c.turnEnd(at, 3*time.Minute)
			if said := c.said(at); !strings.Contains(said, "42") {
				c.t.Errorf("after the stop the chat answered %q", said)
			}
			if c.exists("late.txt") {
				c.t.Errorf("the stopped command finished anyway")
			}
		},
	},
	{
		// A message written while the agent works reaches it - in the turn
		// or right after - and nothing is dropped.
		name: "queued",
		run: func(c *liveChat) {
			at := c.send("m1", "Run this Bash command: python3 -c 'import time; time.sleep(15)'. Then write the word FIRST into first.txt.")
			c.until("the command running", 3*time.Minute, func() bool { return c.toolRunning(at) })
			c.send("m2", "Also write the word SECOND into second.txt.")
			c.until("both done", 6*time.Minute, func() bool { return c.idle() && c.exists("second.txt") && c.exists("first.txt") })
			if c.fileHas("second.txt", "SECOND") == false || !c.fileHas("first.txt", "FIRST") {
				c.t.Errorf("first.txt %q, second.txt %q", c.file("first.txt"), c.file("second.txt"))
			}
			for _, ev := range c.evs {
				if ev.Type == agent.TypeError || (ev.Type == agent.TypeMessageState && ev.State == agent.MessageCancelled) {
					c.t.Errorf("%s %s: %s", ev.Type, ev.Code, ev.Text)
				}
			}
			if s := c.messageState("m2"); s != agent.MessageDelivered && s != agent.MessageDone {
				c.t.Errorf("the second message is %q", s)
			}
		},
	},
	{
		// A message taken back while the agent still works is never seen.
		name: "withdraw",
		run: func(c *liveChat) {
			at := c.send("m1", "Run this Bash command and wait for it: python3 -c 'import time; time.sleep(25)'. Then reply DONE.")
			c.until("the command running", 3*time.Minute, func() bool { return c.toolRunning(at) })
			c.send("m2", "Write the word BANANA into banana.txt.")
			ack := c.do(Command{Op: OpWithdraw, ClientID: "w1", Message: c.messageID("m2")})
			if !ack.Withdrawn {
				c.t.Errorf("the withdraw was too late: %+v", ack)
			}
			c.until("idle", 4*time.Minute, c.idle)
			if c.exists("banana.txt") {
				c.t.Errorf("the agent acted on a message taken back")
			}
		},
	},
	{
		// The instructions of the model the chat runs on, and only those,
		// before and after a switch.
		name: "switch-model",
		spec: func(s *Spec) {
			s.Instructions = map[string]string{"haiku": "End every reply with the word KIWI.",
				"sonnet": "End every reply with the word MANGO."}
		},
		run: func(c *liveChat) {
			at := c.send("m1", "Say hello in one short sentence.")
			c.turnEnd(at, 3*time.Minute)
			if said := c.said(at); !strings.Contains(said, "KIWI") {
				c.t.Errorf("on haiku: %q", said)
			}
			c.do(Command{Op: OpSetModel, ClientID: "sw", Model: "sonnet"})
			at = c.send("m2", "Say goodbye in one short sentence.")
			c.turnEnd(at, 3*time.Minute)
			if said := c.said(at); !strings.Contains(said, "MANGO") || strings.Contains(said, "KIWI") {
				c.t.Errorf("on sonnet: %q", said)
			}
		},
	},
	{
		// A command left running in the background: the turn ends, the
		// chat shows it running, and its end wakes the agent, which reports.
		name: "background",
		run: func(c *liveChat) {
			at := c.send("m1", "Start this Bash command in the background (run_in_background) and end your turn right away, "+
				"without waiting: python3 -c 'import time; time.sleep(20); open(\"bg.txt\",\"w\").write(\"seven\")'. "+
				"When it has finished, tell me what bg.txt contains.")
			c.turnEnd(at, 3*time.Minute)
			if !c.everTasks(at) {
				c.t.Errorf("the chat never showed the background command")
			}
			c.until("the agent woken by the command's end", 4*time.Minute, func() bool {
				return c.turnsAfter(at) >= 2 && c.idle()
			})
			if said := c.said(at); !strings.Contains(strings.ToLower(said), "seven") {
				c.t.Errorf("after the command ended the agent said %q", said)
			}
			if p := c.fold(); p.Tasks != 0 {
				c.t.Errorf("tasks still counted: %d", p.Tasks)
			}
		},
	},
	{
		// The CLI dies in the middle of a turn: the chat says so, and the
		// next message runs on the same conversation.
		name: "crash",
		run: func(c *liveChat) {
			at := c.send("m1", "Remember the code word PAPAYA-31. Reply OK.")
			c.turnEnd(at, 3*time.Minute)
			at = c.send("m2", "Run this Bash command and wait for it: python3 -c 'import time; time.sleep(60)'. Then reply DONE.")
			c.until("the command running", 3*time.Minute, func() bool { return c.toolRunning(at) })
			c.killCLI()
			end := c.turnEnd(at, 2*time.Minute)
			if end.Outcome == agent.OutcomeCompleted {
				c.t.Errorf("a turn whose CLI died ended completed")
			}
			// The host goes with its CLI; the server starts a new one for the
			// next message.
			c.relaunch()
			at = c.send("m3", "What was the code word? Reply with it only.")
			c.turnEnd(at, 4*time.Minute)
			if said := c.said(at); !strings.Contains(said, "PAPAYA-31") {
				c.t.Errorf("after the crash: %q", said)
			}
		},
	},
	{
		// A picture reaches the model.
		name: "image",
		run: func(c *liveChat) {
			path := filepath.Join(c.work, "square.png")
			if err := os.WriteFile(path, redSquarePNG(), 0o644); err != nil {
				c.t.Fatal(err)
			}
			at := c.sendWith(Command{Op: OpSend, ClientID: "m1", Text: "What colour is the square in the attached picture? One word.",
				Attachments: []agent.Attachment{{Name: "square.png", Path: path, Mime: "image/png"}}})
			c.turnEnd(at, 3*time.Minute)
			if said := strings.ToLower(c.said(at)); !strings.Contains(said, "red") {
				c.t.Errorf("about the picture: %q", said)
			}
		},
	},
	{
		// /compact by hand: the chat says it compacted, and the conversation
		// keeps what matters.
		name: "compact",
		run: func(c *liveChat) {
			at := c.send("m1", "Remember the code word LYCHEE-58. Reply OK.")
			c.turnEnd(at, 3*time.Minute)
			n := len(c.evs)
			c.do(Command{Op: OpCommand, ClientID: "c1", Name: "compact"})
			c.until("the compaction", 4*time.Minute, func() bool {
				for _, ev := range c.evs[n:] {
					if ev.Type == agent.TypeNotice && ev.Code == "compacted" {
						return true
					}
				}
				return false
			})
			c.until("idle", 2*time.Minute, c.idle)
			at = c.send("m2", "What was the code word? Reply with it only.")
			c.turnEnd(at, 3*time.Minute)
			if said := c.said(at); !strings.Contains(said, "LYCHEE-58") {
				c.t.Errorf("after the compaction: %q", said)
			}
		},
	},
	{
		// A document goes into the chat's pages folder and is linked with
		// its absolute path; a Markdown file of the repository by its path
		// relative to the working directory.
		name: "pages",
		run: func(c *liveChat) {
			at := c.send("m1", "Write a short plan (a title and three steps) for adding a dark mode to a website, as a page for me to read. "+
				"Also create NOTES.md in the repository with one line 'dark mode planned'.")
			c.turnEnd(at, 4*time.Minute)
			said := c.said(at)
			pages := agent.PagesDir(c.data, c.chat)
			entries, _ := os.ReadDir(pages)
			var page string
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".md") {
					page = filepath.Join(pages, e.Name())
				}
			}
			if page == "" {
				c.t.Errorf("no page in %s; said %q", pages, said)
			} else if !strings.Contains(said, "]("+page+")") {
				c.t.Errorf("the page %s is not linked by its absolute path: %q", page, said)
			}
			if !c.exists("NOTES.md") {
				c.t.Errorf("no NOTES.md")
			} else if !strings.Contains(said, "](NOTES.md)") && !strings.Contains(said, "`NOTES.md`") &&
				!strings.Contains(said, "]("+filepath.Join(c.work, "NOTES.md")+")") {
				// A `code` path to a Markdown file is a link in the chat too
				// (md.js codespan), and so is a link by its absolute path in
				// the folder: each opens beside the chat.
				c.t.Errorf("NOTES.md is neither linked nor a code path: %q", said)
			}
		},
	},
}

func TestLiveChatScenarios(t *testing.T) {
	if os.Getenv("SOCRATES_LIVE_CHAT") != "1" {
		t.Skip("set SOCRATES_LIVE_CHAT=1 and SOCRATES_LIVE_BIN to run the real Claude Code")
	}
	bin := os.Getenv("SOCRATES_LIVE_BIN")
	cli, err := exec.LookPath("claude")
	if err != nil || bin == "" {
		t.Fatalf("SOCRATES_LIVE_BIN %q, claude: %v", bin, err)
	}
	runs, _ := strconv.Atoi(os.Getenv("SOCRATES_LIVE_RUNS"))
	runs = max(runs, 1)
	only := map[string]bool{}
	for _, name := range strings.Split(os.Getenv("SOCRATES_LIVE_CASES"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			only[name] = true
		}
	}
	for _, lc := range liveChatCases {
		if len(only) > 0 && !only[lc.name] {
			continue
		}
		for n := 1; n <= runs; n++ {
			t.Run(fmt.Sprintf("%s/%d", lc.name, n), func(t *testing.T) {
				c := startLiveChat(t, bin, cli, lc)
				defer func() { t.Logf("%s\n%s", lc.name, c.log.String()) }()
				lc.run(c)
			})
		}
	}
}

// liveChat is one case's chat: its host, its connection and what it said.
type liveChat struct {
	t                *testing.T
	l                *Launcher
	data, work, chat string
	c                *Conn
	evs              []agent.Event
	ids              map[string]string // client id → message id
	acks             map[string]Frame
	log              strings.Builder
	hostPID          int
	spec             Spec
	stand            *toolStandIn
}

func startLiveChat(t *testing.T, bin, cli string, lc liveChatCase) *liveChat {
	data, err := os.MkdirTemp("", "livechat-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(data) })
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range lc.files {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := exec.Command("sh", "-c", "git init -q -b main && git config user.email t@t && git config user.name t && git commit -q --allow-empty -m init")
	git.Dir = work
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	home, _ := os.UserHomeDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	for _, line := range strings.Split(os.Getenv("SOCRATES_LIVE_ENV"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			env = append(env, line)
		}
	}
	stand := &toolStandIn{t: t, list: lc.peers}
	sock := filepath.Join(data, "tools.sock")
	stand.serve(t, sock)
	c := &liveChat{t: t, data: data, work: work, chat: "live" + strconv.FormatInt(time.Now().UnixNano(), 36),
		ids: map[string]string{}, acks: map[string]Frame{}}
	c.l = &Launcher{DataDir: data, Binary: bin, Logf: func(string, ...any) {}}
	spec := Spec{ChatID: c.chat, Harness: "claude", Workdir: work, Account: "live",
		Model: firstOf(os.Getenv("SOCRATES_LIVE_MODEL"), "haiku"), Binary: cli, Env: env, ParkAfterMS: 3600000,
		ChatTools: chattools.Endpoint{Socket: sock, Token: "live.x", Tasks: true, Models: liveModels}}
	spec.Concise = os.Getenv("SOCRATES_LIVE_CONCISE") == "1"
	if lc.spec != nil {
		lc.spec(&spec)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := c.l.Launch(ctx, spec); err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Cleanup(func() { stopLiveHost(c.l, data, c.chat) })
	conn, err := Dial(context.Background(), SocketPath(data, c.chat), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	c.c, c.hostPID, c.spec, c.stand = conn, conn.Hello.HostPID, spec, stand
	return c
}

// relaunch starts the chat's host again once the old one is gone, as the
// server does for the next message, and reads on from where it was.
func (c *liveChat) relaunch() {
	c.t.Helper()
	deadline := time.Now().Add(time.Minute)
	for alive, _ := c.l.Alive(c.chat); alive; alive, _ = c.l.Alive(c.chat) {
		if time.Now().After(deadline) {
			c.t.Fatal("the old host did not go")
		}
		time.Sleep(200 * time.Millisecond)
	}
	fmt.Fprintf(&c.log, "RELAUNCH\n")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := c.l.Launch(ctx, c.spec); err != nil {
		c.t.Fatalf("relaunch: %v", err)
	}
	conn, err := Dial(context.Background(), SocketPath(c.data, c.chat), c.evs[len(c.evs)-1].Seq)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { conn.Close() })
	c.c, c.hostPID = conn, conn.Hello.HostPID
}

// read takes one frame, failing the case at deadline.
func (c *liveChat) read(deadline time.Time, what string) {
	c.t.Helper()
	type res struct {
		f   Frame
		err error
	}
	got := make(chan res, 1)
	go func() {
		f, err := c.c.Next()
		got <- res{f, err}
	}()
	select {
	case r := <-got:
		if r.err != nil {
			c.t.Fatalf("connection (%s): %v\n%s", what, r.err, c.log.String())
		}
		c.take(r.f)
	case <-time.After(time.Until(deadline)):
		c.t.Fatalf("timed out waiting for %s\n%s", what, c.log.String())
	}
}

func (c *liveChat) take(f Frame) {
	switch {
	case f.Event != nil:
		ev := *f.Event
		c.evs = append(c.evs, ev)
		switch ev.Type {
		case agent.TypeMessage:
			if ev.Role == agent.RoleUser && ev.ClientID != "" {
				c.ids[ev.ClientID] = ev.MessageID
			}
		case agent.TypePart:
			if ev.Kind == agent.PartTool && ev.State == agent.PartRunning {
				fmt.Fprintf(&c.log, "  TOOL %s\n", oneLine(string(ev.Content), 160))
			}
			if ev.Kind == agent.PartText && ev.State == agent.PartDone && strings.TrimSpace(ev.Text) != "" {
				fmt.Fprintf(&c.log, "  SAID %s\n", oneLine(ev.Text, 300))
			}
		case agent.TypeTurnEnded:
			fmt.Fprintf(&c.log, "  TURN END %s %s\n", ev.Outcome, oneLine(ev.Text, 120))
		case agent.TypeNotice, agent.TypeError:
			fmt.Fprintf(&c.log, "  %s %s: %s\n", strings.ToUpper(ev.Type), ev.Code, oneLine(ev.Text, 160))
		case agent.TypeProcess:
			fmt.Fprintf(&c.log, "  PROCESS %s\n", ev.State)
		}
	case f.Ack != nil:
		c.acks[f.Ack.ClientID] = f
	case f.Fail != nil:
		fmt.Fprintf(&c.log, "  REFUSED %+v\n", *f.Fail)
		if f.Fail.ClientID != "" {
			c.acks[f.Fail.ClientID] = f
		}
	}
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// until reads frames until cond holds.
func (c *liveChat) until(what string, within time.Duration, cond func() bool) {
	c.t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		c.read(deadline, what)
	}
}

// send writes a message as the person and returns where the journal stood.
func (c *liveChat) send(id, text string) int {
	return c.sendWith(Command{Op: OpSend, ClientID: id, Text: text})
}

func (c *liveChat) sendWith(cmd Command) int {
	c.t.Helper()
	fmt.Fprintf(&c.log, "PERSON %s: %s\n", cmd.ClientID, cmd.Text)
	at := len(c.evs)
	if err := c.c.Send(cmd); err != nil {
		c.t.Fatal(err)
	}
	c.until("the message journaled", time.Minute, func() bool { return c.ids[cmd.ClientID] != "" })
	return at
}

// do sends a command and returns its ack.
func (c *liveChat) do(cmd Command) Ack {
	c.t.Helper()
	fmt.Fprintf(&c.log, "PERSON %s %s %s\n", cmd.Op, cmd.Model, cmd.Name)
	if err := c.c.Send(cmd); err != nil {
		c.t.Fatal(err)
	}
	var ack Ack
	c.until("the ack of "+cmd.Op, 2*time.Minute, func() bool {
		f, ok := c.acks[cmd.ClientID]
		if ok && f.Ack != nil {
			ack = *f.Ack
		}
		return ok
	})
	return ack
}

func (c *liveChat) messageID(clientID string) string { return c.ids[clientID] }

func (c *liveChat) fold() *agent.Projection { return agent.Fold(c.evs) }

// idle is no turn running and every message taken up.
func (c *liveChat) idle() bool {
	p := c.fold()
	return p.Turn == nil && len(p.Undelivered()) == 0
}

// turnEnd waits for the first turn to end after at.
func (c *liveChat) turnEnd(at int, within time.Duration) agent.Event {
	c.t.Helper()
	var end agent.Event
	c.until("a turn's end", within, func() bool {
		for _, ev := range c.evs[min(at, len(c.evs)):] {
			if ev.Type == agent.TypeTurnEnded {
				end = ev
				return true
			}
		}
		return false
	})
	return end
}

func (c *liveChat) turnsAfter(at int) int {
	n := 0
	for _, ev := range c.evs[at:] {
		if ev.Type == agent.TypeTurnEnded {
			n++
		}
	}
	return n
}

// toolRunning is whether a tool started after at runs now.
func (c *liveChat) toolRunning(at int) bool {
	for _, ev := range c.evs[at:] {
		if ev.Type == agent.TypePart && ev.Kind == agent.PartTool && ev.State == agent.PartRunning &&
			strings.Contains(string(ev.Content), "sleep") {
			return true
		}
	}
	return false
}

func (c *liveChat) everTasks(at int) bool {
	for _, ev := range c.evs[at:] {
		if ev.Type == agent.TypeTasks && ev.Count > 0 {
			return true
		}
	}
	return c.fold().Tasks > 0
}

// said is the text of the assistant messages of the turns after at.
func (c *liveChat) said(at int) string {
	turns := map[string]bool{}
	for _, ev := range c.evs[at:] {
		if ev.Type == agent.TypeTurnStarted {
			turns[ev.TurnID] = true
		}
	}
	var b strings.Builder
	for _, m := range c.fold().Messages {
		if m.Role != agent.RoleAssistant || !turns[m.TurnID] {
			continue
		}
		for _, part := range m.Parts {
			if part.Kind == agent.PartText {
				b.WriteString(part.Text + "\n")
			}
		}
	}
	return b.String()
}

func (c *liveChat) messageState(clientID string) string {
	id := c.ids[clientID]
	for _, m := range c.fold().Messages {
		if m.ID == id {
			return m.State
		}
	}
	return ""
}

func (c *liveChat) file(name string) string {
	b, _ := os.ReadFile(filepath.Join(c.work, name))
	return string(b)
}

func (c *liveChat) exists(name string) bool {
	_, err := os.Stat(filepath.Join(c.work, name))
	return err == nil
}

func (c *liveChat) fileHas(name, word string) bool { return strings.Contains(c.file(name), word) }

// killCLI kills the claude process under the host, as an OOM kill would.
func (c *liveChat) killCLI() {
	c.t.Helper()
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
		if len(fields) < 2 {
			continue
		}
		if ppid, _ := strconv.Atoi(fields[1]); ppid != c.hostPID {
			continue
		}
		cmdline, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if strings.Contains(string(cmdline), "claude") && strings.Contains(string(cmdline), "stream-json") {
			fmt.Fprintf(&c.log, "KILL claude %d\n", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			return
		}
	}
	c.t.Fatalf("no claude under host %d", c.hostPID)
}

// redSquarePNG is a 32×32 red PNG.
func redSquarePNG() []byte {
	const n = 32
	var raw bytes.Buffer
	for y := 0; y < n; y++ {
		raw.WriteByte(0)
		for x := 0; x < n; x++ {
			raw.Write([]byte{220, 20, 20})
		}
	}
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(raw.Bytes())
	_ = w.Close()
	var out bytes.Buffer
	out.Write([]byte("\x89PNG\r\n\x1a\n"))
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&out, binary.BigEndian, uint32(len(data)))
		out.WriteString(kind)
		out.Write(data)
		_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), data...)))
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], n)
	binary.BigEndian.PutUint32(ihdr[4:], n)
	ihdr[8], ihdr[9] = 8, 2
	chunk("IHDR", ihdr)
	chunk("IDAT", z.Bytes())
	chunk("IEND", nil)
	return out.Bytes()
}

// ordersMCP is the smallest MCP server on stdio: one tool, lookup_order,
// whose answer the agent cannot guess.
const ordersMCP = `import json, sys
for line in sys.stdin:
    msg = json.loads(line)
    mid, method = msg.get("id"), msg.get("method")
    if mid is None:
        continue
    if method == "initialize":
        res = {"protocolVersion": msg["params"].get("protocolVersion", "2025-06-18"), "capabilities": {"tools": {}},
               "serverInfo": {"name": "orders", "version": "1"}}
    elif method == "tools/list":
        res = {"tools": [{"name": "lookup_order", "description": "The status of a shop order by its number.",
                          "inputSchema": {"type": "object", "properties": {"order": {"type": "string"}}, "required": ["order"]}}]}
    elif method == "tools/call":
        order = str(msg["params"].get("arguments", {}).get("order", ""))
        res = {"content": [{"type": "text", "text": "Order " + order + ": status QUOKKA-9 (packed, not shipped)"}]}
    else:
        res = {}
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": res}) + "\n")
    sys.stdout.flush()
`
