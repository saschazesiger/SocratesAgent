package codex

import (
	"context"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// Codex finds a folder's skills in .agents/skills by itself, from the
// working directory up to the repository's root. The chat's other skills
// that are on (Admin's, and a folder's in .claude/skills or
// .opencode/skills) go in through skills/extraRoots/set, which this one
// app-server keeps for its life and never writes down; a folder's skill in
// .agents/skills that the chat has off is switched off by its path on the
// command line (skillsOverride). Both verified against codex 0.177.3.

// skillsOverride is the -c value that switches the chat's folder skills of
// .agents/skills off that it has off, "" when there is none.
func skillsOverride(list []agent.SkillChoice) string {
	var entries []string
	for _, c := range list {
		if c.On {
			continue
		}
		for _, f := range c.FilesIn(agent.SkillsAgents) {
			entries = append(entries, "{path="+tomlString(f)+",enabled=false}")
		}
	}
	if len(entries) == 0 {
		return ""
	}
	return "skills.config=[" + strings.Join(entries, ",") + "]"
}

// setSkills hands the app-server the chat's skills folder (agent.LinkSkills)
// for the skills it does not find by itself. A codex that cannot take it is
// said in the chat; the agent goes on without them.
func (a *adapter) setSkills(ctx context.Context) {
	dir, err := agent.LinkSkills(agent.SkillsDir(a.spec), a.spec.Skills, func(c agent.SkillChoice) bool { return !c.In(agent.SkillsAgents) })
	if err == nil && dir != "" {
		err = a.rpc.call(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": []string{dir}}, nil)
	}
	if err != nil {
		a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: agent.NoticeSkills,
			Text: "The chat's skills could not be given to Codex: " + err.Error()})
	}
}
