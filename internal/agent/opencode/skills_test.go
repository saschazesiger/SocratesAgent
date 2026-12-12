//go:build !windows

package opencode

import (
	"encoding/json"
	"testing"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// The chat's skills folder is a skills path of its own, and a folder skill
// of .opencode/skills that the chat has off is denied by name.
func TestConfigSkills(t *testing.T) {
	spec := agent.StartSpec{Skills: []agent.SkillChoice{
		{Skill: agent.Skill{Name: "off"}, Files: []string{"/r/.opencode/skills/off/SKILL.md"}},
		{Skill: agent.Skill{Name: "off-claude"}, Files: []string{"/r/.claude/skills/off-claude/SKILL.md"}},
	}}
	raw, err := configContentWith(spec, "/state/skills/skills")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Skills     struct{ Paths []string } `json:"skills"`
		Permission map[string]any           `json:"permission"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Skills.Paths) != 1 || doc.Skills.Paths[0] != "/state/skills/skills" {
		t.Fatalf("paths = %v", doc.Skills.Paths)
	}
	skill, _ := doc.Permission["skill"].(map[string]any)
	if len(skill) != 1 || skill["off"] != "deny" {
		t.Fatalf("permission.skill = %v", doc.Permission["skill"])
	}
	raw, _ = configContent(agent.StartSpec{})
	var bare map[string]any
	_ = json.Unmarshal(raw, &bare)
	if _, ok := bare["skills"]; ok {
		t.Fatal("skills without a folder")
	}
}
