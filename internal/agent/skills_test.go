package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, name, desc string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\nDo it.\n"
	if err := os.WriteFile(filepath.Join(dir, SkillFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestParseSkillFile(t *testing.T) {
	cases := []struct{ in, name, desc string }{
		{"---\nname: a-b\ndescription: Plain words.\n---\nbody", "a-b", "Plain words."},
		{"\ufeff---\nname: \"q\"\ndescription: 'it''s'\n---\n", "q", "it's"},
		{"---\nname: f\ndescription: >\n  One\n  two.\nlicense: x\n---\n", "f", "One two."},
		{"---\ndescription: |\n  Block\nname: n\n---", "n", "Block"},
		{"no front matter\nname: x", "", ""},
	}
	for _, c := range cases {
		name, desc := ParseSkillFile([]byte(c.in))
		if name != c.name || desc != c.desc {
			t.Errorf("ParseSkillFile(%q) = %q, %q; want %q, %q", c.in, name, desc, c.name, c.desc)
		}
	}
}

func TestCheckSkillName(t *testing.T) {
	for _, ok := range []string{"frontend-design", "a", "x1-2"} {
		if err := CheckSkillName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "A", "a--b", "-a", "a b", "../x", strings.Repeat("a", 65)} {
		if CheckSkillName(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

// A folder's skills come from its .claude, .agents and .opencode skills and
// those above it up to the repository's root, the nearer winning a name;
// each keeps every file of its name, so that each harness knows whether it
// finds it by itself.
func TestReadFolderSkillsAndChat(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "app")
	writeSkill(t, filepath.Join(repo, ".claude/skills/shared"), "shared", "Outer.")
	writeSkill(t, filepath.Join(sub, ".agents/skills/shared"), "shared", "Inner.")
	writeSkill(t, filepath.Join(repo, ".opencode/skills/oc"), "oc", "OpenCode's.")
	writeSkill(t, filepath.Join(repo, ".claude/skills/Bad"), "Bad", "Bad name.")
	if err := os.MkdirAll(filepath.Join(repo, ".claude/skills/empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	folder, problems := ReadFolderSkills(sub)
	if len(problems) != 1 || !strings.Contains(problems[0], "Bad") {
		t.Fatalf("problems = %q", problems)
	}
	if len(folder) != 2 || folder[0].Name != "oc" || folder[1].Name != "shared" {
		t.Fatalf("folder = %+v", folder)
	}
	shared := folder[1]
	if shared.Description != "Inner." || len(shared.Files) != 2 {
		t.Fatalf("shared = %+v", shared)
	}
	if !shared.In(SkillsAgents) || !shared.In(SkillsClaude) || shared.In(SkillsOpenCode) {
		t.Fatalf("shared.In wrong: %v", shared.Files)
	}
	if got := shared.FilesIn(SkillsAgents); len(got) != 1 || !strings.Contains(got[0], "app/.agents/skills/shared") {
		t.Fatalf("FilesIn = %v", got)
	}

	lib := t.TempDir()
	admin := []SharedSkill{
		{Skill: Skill{Name: "shared", Dir: writeSkill(t, filepath.Join(lib, "shared"), "shared", "Admin's.")}, Default: true},
		{Skill: Skill{Name: "design", Dir: writeSkill(t, filepath.Join(lib, "design"), "design", "Design.")}, Default: false},
		{Skill: Skill{Name: "gone", Dir: filepath.Join(lib, "gone")}, Default: true},
	}
	list, problems := StartSkills(sub, admin, map[string]bool{"design": true, "oc": false})
	if len(problems) != 2 || !strings.Contains(strings.Join(problems, "\n"), `"gone"`) {
		t.Fatalf("problems = %q", problems)
	}
	got := map[string]SkillChoice{}
	for _, c := range list {
		got[c.Name] = c
	}
	if len(list) != 3 || got["shared"].From != SkillFromFolder || !got["design"].On || got["design"].Default || got["oc"].On {
		t.Fatalf("list = %+v", list)
	}
}

// LinkSkills makes a plugin folder with a link per skill that is on and
// kept, and nothing at all when none is.
func TestLinkSkills(t *testing.T) {
	lib := t.TempDir()
	a := writeSkill(t, filepath.Join(lib, "a"), "a", "A.")
	b := writeSkill(t, filepath.Join(lib, "b"), "b", "B.")
	list := []SkillChoice{
		{Skill: Skill{Name: "a", Dir: a}, On: true},
		{Skill: Skill{Name: "b", Dir: b}, On: true, From: SkillFromFolder, Files: []string{filepath.Join(b, SkillFile)}},
		{Skill: Skill{Name: "c", Dir: b}, On: false},
	}
	root := filepath.Join(t.TempDir(), "skills")
	dir, err := LinkSkills(root, list, func(c SkillChoice) bool { return c.From != SkillFromFolder })
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join(root, "skills") {
		t.Fatalf("dir = %q", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "a", SkillFile)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b", "c"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Fatalf("%s was linked", name)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".claude-plugin", "plugin.json")); err != nil {
		t.Fatal(err)
	}
	// Again with nothing on: the old folder goes.
	dir, err = LinkSkills(root, list[2:], nil)
	if err != nil || dir != "" {
		t.Fatalf("dir = %q, %v", dir, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("root stayed: %v", err)
	}
}

func TestSkillsGuidance(t *testing.T) {
	list := []SkillChoice{
		{Skill: Skill{Name: "a", Description: "Use  for\nA.", Dir: "/lib/a"}, On: true},
		{Skill: Skill{Name: "b", Dir: "/lib/b"}, On: false},
	}
	got := SkillsGuidance(list, nil)
	if !strings.Contains(got, "- a: Use for A. (/lib/a/SKILL.md)") || strings.Contains(got, "/lib/b") {
		t.Fatalf("guidance = %q", got)
	}
	if SkillsGuidance(list[1:], nil) != "" {
		t.Fatal("guidance without a skill on")
	}
}
