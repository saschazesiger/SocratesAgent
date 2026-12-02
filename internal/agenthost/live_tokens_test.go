//go:build linux

package agenthost

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
)

// The live token test runs a short, ordinary chat on a real agent - five
// small turns in a repository, with a park and a resume after the third, the
// way a chat idles and comes back - and logs what every turn cost: tokens
// read fresh, read from the prompt cache, written to it, written out. It is
// the measure of what Socrates adds to a chat's tokens: a turn after the
// first should read nearly everything from the cache, and so should the
// first turn after a resume, when nothing that comes before the conversation
// changed. It fails when a turn after the first reads more than
// SOCRATES_LIVE_MAX_FRESH of its input fresh (0.5 by default).
//
// The environment is the live question tests' (live_questions_test.go):
//
//	SOCRATES_LIVE_TOKENS=1, SOCRATES_LIVE_BIN, SOCRATES_LIVE_HARNESS,
//	SOCRATES_LIVE_MODEL, SOCRATES_LIVE_EFFORT, SOCRATES_LIVE_ENV,
//	SOCRATES_LIVE_CONCISE=1 for short replies, SOCRATES_LIVE_NO_CHAT_TOOLS=1
//	for a chat without the chat tools (what they weigh).
func TestLiveTokens(t *testing.T) {
	if os.Getenv("SOCRATES_LIVE_TOKENS") != "1" {
		t.Skip("set SOCRATES_LIVE_TOKENS=1 and SOCRATES_LIVE_BIN to run a real agent")
	}
	bin := os.Getenv("SOCRATES_LIVE_BIN")
	harness := firstOf(os.Getenv("SOCRATES_LIVE_HARNESS"), "claude")
	model := firstOf(os.Getenv("SOCRATES_LIVE_MODEL"), "haiku")
	cli, err := exec.LookPath(liveCLI(harness))
	if err != nil || bin == "" {
		t.Fatalf("SOCRATES_LIVE_BIN %q, %s: %v", bin, harness, err)
	}
	maxFresh := 0.5
	if v, err := strconv.ParseFloat(os.Getenv("SOCRATES_LIVE_MAX_FRESH"), 64); err == nil {
		maxFresh = v
	}
	home, _ := os.UserHomeDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	for _, line := range strings.Split(os.Getenv("SOCRATES_LIVE_ENV"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			env = append(env, line)
		}
	}
	data, err := os.MkdirTemp("", "livetokens-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(data) })
	work := filepath.Join(data, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if harness == "opencode" {
		h := filepath.Join(data, "home")
		if err := os.MkdirAll(h, 0o700); err != nil {
			t.Fatal(err)
		}
		env = append(env, "HOME="+h)
	}
	if err := os.WriteFile(filepath.Join(work, "notes.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git := exec.Command("sh", "-c", "git init -q -b main && git config user.email t@t && git config user.name t && git add -A && git commit -qm init")
	git.Dir = work
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}
	stand := &toolStandIn{t: t}
	sock := filepath.Join(data, "tools.sock")
	stand.serve(t, sock)
	tools := chattools.Endpoint{Socket: sock, Token: "live.x", Tasks: true, Models: liveModels}
	if os.Getenv("SOCRATES_LIVE_NO_CHAT_TOOLS") == "1" {
		tools = chattools.Endpoint{}
	}
	chat := "live" + strconv.FormatInt(time.Now().UnixNano(), 36)
	l := &Launcher{DataDir: data, Binary: bin, Logf: func(string, ...any) {}}
	spec := Spec{ChatID: chat, Harness: harness, Workdir: work, Account: "live", Model: model,
		Effort: os.Getenv("SOCRATES_LIVE_EFFORT"), Binary: cli, Env: env, ParkAfterMS: 3600000, ChatTools: tools,
		Concise: os.Getenv("SOCRATES_LIVE_CONCISE") == "1"}
	launch := func(since int64) *liveQuestionRun {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := l.Launch(ctx, spec); err != nil {
			t.Fatalf("launch: %v", err)
		}
		conn, err := Dial(context.Background(), SocketPath(data, chat), since)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return &liveQuestionRun{t: t, work: work, c: conn}
	}
	t.Cleanup(func() { stopLiveHost(l, data, chat) })

	type row struct {
		turn  string
		usage agent.Usage
		cost  float64
		tools string
	}
	var rows []row
	var log strings.Builder
	r := launch(0)
	turn := func(id, text string) {
		r.send(id, text)
		r.turn(8 * time.Minute)
		var u agent.Usage
		var cost float64
		for i := len(r.evs) - 1; i >= 0; i-- {
			if ev := r.evs[i]; ev.Type == agent.TypeTurnEnded {
				if ev.Usage != nil {
					u = *ev.Usage
				}
				cost = ev.CostUSD
				break
			}
		}
		toolsLine := ""
		if lines := strings.Split(r.log.String(), "\n"); len(lines) > 0 {
			for _, line := range lines {
				if strings.HasPrefix(strings.TrimSpace(line), "TOOLS") {
					toolsLine = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "TOOLS"))
				}
			}
		}
		log.WriteString(r.log.String())
		r.log.Reset()
		rows = append(rows, row{id, u, cost, toolsLine})
	}
	turn("t1", "What does notes.txt say? One sentence.")
	turn("t2", "Append a line `two` to notes.txt.")
	turn("t3", "Thanks. What is in notes.txt now?")
	last := r.evs[len(r.evs)-1].Seq
	if err := r.c.Send(Command{Op: OpPark, ClientID: "park"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for alive, _ := l.Alive(chat); alive; alive, _ = l.Alive(chat) {
		if time.Now().After(deadline) {
			t.Fatal("the host did not park")
		}
		time.Sleep(200 * time.Millisecond)
	}
	r = launch(last)
	turn("t4", "Add a line `three` as well.")
	turn("t5", "What is in notes.txt now?")

	var table strings.Builder
	fmt.Fprintf(&table, "%s %s concise=%v\n%-4s %9s %10s %11s %7s %7s %9s  %s\n", harness, model, spec.Concise,
		"turn", "fresh", "cache_read", "cache_write", "output", "fresh%", "cost", "tools")
	var total agent.Usage
	var cost float64
	var wrong []string
	for i, x := range rows {
		in := x.usage.Input + x.usage.CacheRead + x.usage.CacheWrite
		share := 0.0
		if in > 0 {
			share = float64(x.usage.Input+x.usage.CacheWrite) / float64(in)
		}
		fmt.Fprintf(&table, "%-4s %9d %10d %11d %7d %6.0f%% %9.4f  %s\n", x.turn, x.usage.Input, x.usage.CacheRead,
			x.usage.CacheWrite, x.usage.Output, share*100, x.cost, x.tools)
		total.Input += x.usage.Input
		total.CacheRead += x.usage.CacheRead
		total.CacheWrite += x.usage.CacheWrite
		total.Output += x.usage.Output
		cost += x.cost
		if i > 0 && share > maxFresh {
			wrong = append(wrong, fmt.Sprintf("%s read %.0f%% of its input fresh", x.turn, share*100))
		}
	}
	fmt.Fprintf(&table, "%-4s %9d %10d %11d %7d %7s %9.4f\n", "all", total.Input, total.CacheRead, total.CacheWrite,
		total.Output, "", cost)
	raw, _ := json.Marshal(stand.calls)
	t.Logf("\n%s\n%s\nchat tool calls: %s", table.String(), log.String(), raw)
	got, _ := os.ReadFile(filepath.Join(work, "notes.txt"))
	if strings.Join(strings.Fields(string(got)), " ") != "one two three" {
		wrong = append(wrong, fmt.Sprintf("notes.txt is %q", got))
	}
	for _, w := range wrong {
		t.Error(w)
	}
}
