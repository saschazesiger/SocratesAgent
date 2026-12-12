//go:build linux

package antigravity

import (
	"strings"
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// agy reads .agents/skills by itself: the chat's other skills are listed in
// its instructions, and one there that is off is named as one to leave.
func TestSkillsGuidance(t *testing.T) {
	list := []agent.SkillChoice{
		{Skill: agent.Skill{Name: "lib", Description: "Library.", Dir: "/data/skills/lib"}, On: true, From: agent.SkillFromAdmin},
		{Skill: agent.Skill{Name: "native", Dir: "/r/.agents/skills/native"}, On: true, Files: []string{"/r/.agents/skills/native/SKILL.md"}},
		{Skill: agent.Skill{Name: "gone", Dir: "/r/.agents/skills/gone"}, Files: []string{"/r/.agents/skills/gone/SKILL.md"}},
	}
	got := skillsGuidance(list)
	if !strings.Contains(got, "- lib: Library. (/data/skills/lib/SKILL.md)") || strings.Contains(got, "- native") ||
		!strings.Contains(got, "do not use them: gone.") {
		t.Fatalf("guidance = %q", got)
	}
	if skillsGuidance(nil) != "" {
		t.Fatal("guidance without skills")
	}
}
