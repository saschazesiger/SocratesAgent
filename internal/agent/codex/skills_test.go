package codex

import (
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

func TestSkillsOverride(t *testing.T) {
	list := []agent.SkillChoice{
		{Skill: agent.Skill{Name: "a"}, Files: []string{"/r/.agents/skills/a/SKILL.md", "/r/.claude/skills/a/SKILL.md"}},
		{Skill: agent.Skill{Name: "b"}, On: true, Files: []string{"/r/.agents/skills/b/SKILL.md"}},
		{Skill: agent.Skill{Name: "c"}, Files: []string{"/r/.claude/skills/c/SKILL.md"}},
	}
	if got, want := skillsOverride(list), `skills.config=[{path="/r/.agents/skills/a/SKILL.md",enabled=false}]`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if got := skillsOverride(list[1:]); got != "" {
		t.Fatalf("got %s", got)
	}
}
