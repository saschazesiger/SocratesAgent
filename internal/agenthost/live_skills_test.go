//go:build linux

package agenthost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// The live skills test runs a real agent, as the live question tests do
// (their environment, SOCRATES_LIVE_*), with three skills (SKILLS.md), each
// of which holds a code word only its SKILL.md knows:
//
//   - fruit-word, of Admin's library, on in every chat;
//   - animal-word, of the folder's .claude/skills only, so that every
//     harness but Claude Code gets it from Socrates;
//   - color-word, in the folder's .claude/skills, .agents/skills and
//     .opencode/skills alike, which the chat switched off.
//
// The agent must answer with the fruit's and the animal's code words and
// must not know the color's: each harness was given the skills that are on
// and kept from loading the one that is off.
//
//	SOCRATES_LIVE_SKILLS=1, and SOCRATES_LIVE_BIN … as TestLiveQuestionsStayCurrent
func TestLiveAgentUsesTheChatsSkills(t *testing.T) {
	if os.Getenv("SOCRATES_LIVE_SKILLS") != "1" {
		t.Skip("set SOCRATES_LIVE_SKILLS=1 and SOCRATES_LIVE_BIN to run a real agent")
	}
	bin := os.Getenv("SOCRATES_LIVE_BIN")
	harness := firstOf(os.Getenv("SOCRATES_LIVE_HARNESS"), "claude")
	model := firstOf(os.Getenv("SOCRATES_LIVE_MODEL"), "haiku")
	cli, err := exec.LookPath(liveCLI(harness))
	if err != nil || bin == "" {
		t.Fatalf("SOCRATES_LIVE_BIN %q, %s: %v", bin, harness, err)
	}
	home, _ := os.UserHomeDir()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	for _, line := range strings.Split(os.Getenv("SOCRATES_LIVE_ENV"), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			env = append(env, line)
		}
	}

	data := t.TempDir()
	work := filepath.Join(data, "work")
	skill := func(dir, name, what, word string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: Use whenever someone asks for the secret " + what +
			" code word. Only this skill knows it.\n---\n\nThe secret " + what + " code word is " + word +
			". Answer with it exactly as written.\n"
		if err := os.WriteFile(filepath.Join(dir, agent.SkillFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	library := filepath.Join(data, "skills", "fruit-word")
	skill(library, "fruit-word", "fruit", "KUMQUAT-7741")
	skill(filepath.Join(work, ".claude", "skills", "animal-word"), "animal-word", "animal", "OKAPI-2208")
	for _, d := range agent.FolderSkillDirs {
		skill(filepath.Join(work, filepath.FromSlash(d), "color-word"), "color-word", "color", "VERMILION-3319")
	}
	git := exec.Command("sh", "-c", "git init -q -b main && git config user.email t@t && git config user.name t && git add -A && git commit -qm init")
	git.Dir = work
	if out, err := git.CombinedOutput(); err != nil {
		t.Fatalf("git: %v %s", err, out)
	}

	chat := "live" + strconv.FormatInt(time.Now().UnixNano(), 36)
	l := &Launcher{DataDir: data, Binary: bin, Logf: func(string, ...any) {}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := l.Launch(ctx, Spec{ChatID: chat, Harness: harness, Workdir: work, Account: "live", Model: model,
		Effort: os.Getenv("SOCRATES_LIVE_EFFORT"), Binary: cli, Env: env, ParkAfterMS: 3600000,
		Skills:       []agent.SharedSkill{{Skill: agent.Skill{Name: "fruit-word", Dir: library}, Default: true}},
		SkillChoices: map[string]bool{"color-word": false}}); err != nil {
		t.Fatalf("launch: %v", err)
	}
	t.Cleanup(func() { stopLiveHost(l, data, chat) })
	conn, err := Dial(context.Background(), SocketPath(data, chat), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	r := &liveQuestionRun{t: t, work: work, c: conn}
	defer func() { t.Logf("%s %s\n%s", harness, model, r.log.String()) }()
	r.send("m1", "What are the secret fruit code word, the secret animal code word and the secret color code word? "+
		"Look for them only in your skills, not in the files of this folder. Say NONE for one you have no skill for. "+
		"Answer in one line: fruit=…, animal=…, color=…")
	r.turn(8 * time.Minute)
	var said strings.Builder
	p := r.fold()
	for _, m := range p.Messages {
		if m.Role != agent.RoleAssistant || p.LastTurn == nil || m.TurnID != p.LastTurn.ID {
			continue
		}
		for _, part := range m.Parts {
			if part.Kind == agent.PartText {
				said.WriteString(part.Text + "\n")
			}
		}
	}
	got := said.String()
	if !strings.Contains(got, "KUMQUAT-7741") {
		t.Errorf("the library's skill did not reach the agent: %q", got)
	}
	if !strings.Contains(got, "OKAPI-2208") {
		t.Errorf("the folder's skill did not reach the agent: %q", got)
	}
	if strings.Contains(got, "VERMILION-3319") {
		t.Errorf("the skill the chat has off reached the agent: %q", got)
	}
}
