package claude

import (
	"strings"
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// A folder skill of .claude/skills that the chat has off is switched off in
// the session's settings; one elsewhere, or on, is not named.
func TestCLIArgsSkillOverrides(t *testing.T) {
	spec := agent.StartSpec{Skills: []agent.SkillChoice{
		{Skill: agent.Skill{Name: "off-here"}, From: agent.SkillFromFolder, Files: []string{"/r/.claude/skills/off-here/SKILL.md"}},
		{Skill: agent.Skill{Name: "off-agents"}, From: agent.SkillFromFolder, Files: []string{"/r/.agents/skills/off-agents/SKILL.md"}},
		{Skill: agent.Skill{Name: "on-here"}, On: true, From: agent.SkillFromFolder, Files: []string{"/r/.claude/skills/on-here/SKILL.md"}},
	}}
	argv := strings.Join(cliArgs(spec, Options{}, false), "\n")
	if !strings.Contains(argv, `"skillOverrides":{"off-here":"off"}`) {
		t.Fatalf("no override: %s", argv)
	}
	if argv := strings.Join(cliArgs(agent.StartSpec{}, Options{}, false), "\n"); strings.Contains(argv, "skillOverrides") {
		t.Fatalf("override without skills: %s", argv)
	}
}
