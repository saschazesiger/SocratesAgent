package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Skills (docs/design/SKILLS.md) are folders in the Agent Skills format: a
// SKILL.md with a front matter that names the skill and says when to use
// it, and any files beside it. Every harness reads that one format; they
// differ only in where they look. A chat's skills come from Admin's library
// (SharedSkill) and from its folder (ReadFolderSkills), each on as the chat
// chose or else by its default (ChatSkills), and each adapter hands the
// ones that are on to its CLI in that CLI's own way (LinkSkills, the
// harness's switches for a folder's skill that is off).

// SkillFile is the file that makes a folder a skill.
const SkillFile = "SKILL.md"

// The folders of a chat's folder (and of those above it up to its
// repository's root) whose sub-folders are skills, one for each family of
// harnesses that reads its own: Claude Code reads .claude/skills, Codex and
// Antigravity .agents/skills, OpenCode .opencode/skills.
const (
	SkillsClaude   = ".claude/skills"
	SkillsAgents   = ".agents/skills"
	SkillsOpenCode = ".opencode/skills"
)

// FolderSkillDirs are the folders a chat's folder keeps skills in, in the
// order a name found in more than one of the same folder is taken from.
var FolderSkillDirs = []string{SkillsClaude, SkillsAgents, SkillsOpenCode}

// The places a skill of a chat comes from.
const (
	SkillFromAdmin  = "admin"  // Admin's library, for every chat
	SkillFromFolder = "folder" // the chat folder's .claude/skills, .agents/skills, .opencode/skills
)

// Skill is one skill: its name and description as its SKILL.md says, and
// the folder that holds it.
type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Dir         string `json:"dir"`
}

// SharedSkill is a skill of Admin's library with whether a chat has it
// when nobody switched it on or off there.
type SharedSkill struct {
	Skill
	Default bool `json:"default"`
}

// SkillChoice is one skill a chat may have: where it comes from, whether it
// is on unless the chat says otherwise, and whether it is on in the chat.
type SkillChoice struct {
	Skill
	From    string `json:"from"`
	Default bool   `json:"default"`
	On      bool   `json:"on"`
	// Files are a folder skill's SKILL.md files, every one of that name
	// in the folder and those above it, nearest first: a harness that finds
	// any of them by itself has the skill without Socrates' help, and is
	// told by path or name to leave it alone when it is off.
	Files []string `json:"files,omitempty"`
}

// In is whether a folder skill has a SKILL.md in one of dirs (FolderSkillDirs
// entries): whether a harness that reads those finds it by itself.
func (c SkillChoice) In(dirs ...string) bool {
	for _, f := range c.Files {
		for _, d := range dirs {
			if strings.Contains(filepath.ToSlash(f), "/"+d+"/") {
				return true
			}
		}
	}
	return false
}

// FilesIn is a folder skill's SKILL.md files under one of dirs.
func (c SkillChoice) FilesIn(dirs ...string) []string {
	var out []string
	for _, f := range c.Files {
		for _, d := range dirs {
			if strings.Contains(filepath.ToSlash(f), "/"+d+"/") {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// skillName is a name as the Agent Skills format has it: lower-case letters,
// digits and single hyphens, at most 64 characters. It is a folder's name in
// the library and in a chat's skills folder, and a name every harness takes.
var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckSkillName says what is wrong with a skill's name, nil when nothing.
func CheckSkillName(name string) error {
	if name == "" {
		return errors.New("it has no name")
	}
	if len(name) > 64 || !skillName.MatchString(name) {
		return fmt.Errorf("its name %q is not lower-case letters, digits and hyphens (at most 64)", name)
	}
	return nil
}

// ReadSkill reads the skill in dir from its SKILL.md: the front matter's
// name (the folder's name when it has none) and description.
func ReadSkill(dir string) (Skill, error) {
	data, err := os.ReadFile(filepath.Join(dir, SkillFile))
	if err != nil {
		return Skill{}, err
	}
	name, desc := ParseSkillFile(data)
	if name == "" {
		name = filepath.Base(dir)
	}
	if err := CheckSkillName(name); err != nil {
		return Skill{}, err
	}
	return Skill{Name: name, Description: desc, Dir: dir}, nil
}

// ParseSkillFile is the name and the description of a SKILL.md's front
// matter (YAML between two "---" lines): plain or quoted values, a folded or
// literal block (">", "|") joined into one line. Empty when it has none.
func ParseSkillFile(data []byte) (name, description string) {
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return "", ""
	}
	var key string
	var block []string
	flush := func() {
		if key == "" {
			return
		}
		v := strings.Join(block, " ")
		switch key {
		case "name":
			name = strings.TrimSpace(v)
		case "description":
			description = strings.TrimSpace(v)
		}
		key, block = "", nil
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if key != "" && indented {
			block = append(block, strings.TrimSpace(line))
			continue
		}
		flush()
		k, v, ok := strings.Cut(line, ":")
		if !ok || indented {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k != "name" && k != "description" {
			continue
		}
		key = k
		switch {
		case v == ">" || v == "|" || v == ">-" || v == "|-" || v == "":
		default:
			block = []string{unquoteYAML(v)}
		}
	}
	flush()
	return name, description
}

func unquoteYAML(v string) string {
	if len(v) >= 2 {
		switch {
		case v[0] == '"' && v[len(v)-1] == '"':
			var s string
			if json.Unmarshal([]byte(v), &s) == nil {
				return s
			}
			return v[1 : len(v)-1]
		case v[0] == '\'' && v[len(v)-1] == '\'':
			return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		}
	}
	return v
}

// ReadFolderSkills reads the skills of workdir: the sub-folders with a
// SKILL.md of its FolderSkillDirs and those of the folders above it up to
// the root of its repository (as ReadFolderMCP), the nearer folder winning
// a name and within a folder the earlier of FolderSkillDirs. Each keeps
// every SKILL.md of its name (SkillChoice.Files). A folder that cannot be
// read or a skill with a bad name is left out with a problem.
func ReadFolderSkills(workdir string) (skills []SkillChoice, problems []string) {
	if strings.TrimSpace(workdir) == "" {
		return nil, nil
	}
	byName := map[string]*SkillChoice{}
	var order []string
	for _, dir := range mcpDirs(workdir) {
		for _, sub := range FolderSkillDirs {
			root := filepath.Join(dir, filepath.FromSlash(sub))
			entries, err := os.ReadDir(root)
			if err != nil {
				if !os.IsNotExist(err) && !errors.Is(err, os.ErrNotExist) {
					problems = append(problems, fmt.Sprintf("%s could not be read: %v", root, err))
				}
				continue
			}
			for _, e := range entries {
				skillDir := filepath.Join(root, e.Name())
				if fi, err := os.Stat(filepath.Join(skillDir, SkillFile)); err != nil || fi.IsDir() {
					continue
				}
				s, err := ReadSkill(skillDir)
				if err != nil {
					problems = append(problems, fmt.Sprintf("The skill in %s was left out: %v", skillDir, err))
					continue
				}
				file := filepath.Join(skillDir, SkillFile)
				if have, ok := byName[s.Name]; ok {
					have.Files = append(have.Files, file)
					continue
				}
				byName[s.Name] = &SkillChoice{Skill: s, From: SkillFromFolder, Default: true, Files: []string{file}}
				order = append(order, s.Name)
			}
		}
	}
	for _, name := range order {
		skills = append(skills, *byName[name])
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	return skills, problems
}

// ChatSkills is every skill a chat may have, sorted by name: Admin's and
// its folder's, the folder's winning a name. Each is on as the chat chose
// (choices, by name), else as its default; a folder's skill is on by
// default. A skill of Admin's whose folder is gone or has a bad name is
// left out with a problem.
func ChatSkills(shared []SharedSkill, folder []SkillChoice, choices map[string]bool) (list []SkillChoice, problems []string) {
	byName := map[string]SkillChoice{}
	for _, s := range shared {
		if err := CheckSkillName(s.Name); err != nil {
			problems = append(problems, fmt.Sprintf("The skill %q of Admin was left out: %v", s.Name, err))
			continue
		}
		byName[s.Name] = SkillChoice{Skill: s.Skill, From: SkillFromAdmin, Default: s.Default}
	}
	for _, s := range folder {
		byName[s.Name] = s
	}
	for _, c := range byName {
		c.On = c.Default
		if on, chosen := choices[c.Name]; chosen {
			c.On = on
		}
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, problems
}

// StartSkills is every skill a chat's agent may have as it starts, on or
// off (ChatSkills over its folder's, read now): an adapter needs the ones
// that are off too, to keep its CLI from loading them from the folder.
func StartSkills(workdir string, shared []SharedSkill, choices map[string]bool) ([]SkillChoice, []string) {
	folder, problems := ReadFolderSkills(workdir)
	var have []SharedSkill
	for _, s := range shared {
		if fi, err := os.Stat(filepath.Join(s.Dir, SkillFile)); err != nil || fi.IsDir() {
			if on, chosen := choices[s.Name]; (chosen && on) || (!chosen && s.Default) {
				problems = append(problems, fmt.Sprintf("The skill %q of Admin was left out: its folder is gone", s.Name))
			}
			continue
		}
		have = append(have, s)
	}
	list, more := ChatSkills(have, folder, choices)
	return list, append(problems, more...)
}

// SkillsPlugin is the name of the plugin a chat's skills folder is for
// Claude Code (--plugin-dir): its skills are socrates:<name> there.
const SkillsPlugin = "socrates"

// LinkSkills makes root a chat's skills folder for its CLI, anew: a
// sub-folder skills/ with a link to each skill of list that is on and that
// keep takes (the ones the CLI would not find by itself), and the manifest
// that makes root a Claude Code plugin. It returns root/skills, or "" when
// no skill went in (root is then removed).
func LinkSkills(root string, list []SkillChoice, keep func(SkillChoice) bool) (string, error) {
	if err := os.RemoveAll(root); err != nil {
		return "", err
	}
	var picked []SkillChoice
	for _, c := range list {
		if c.On && (keep == nil || keep(c)) {
			picked = append(picked, c)
		}
	}
	if len(picked) == 0 {
		return "", nil
	}
	dir := filepath.Join(root, "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for _, c := range picked {
		target, err := filepath.Abs(c.Dir)
		if err != nil {
			return "", err
		}
		if err := os.Symlink(target, filepath.Join(dir, c.Name)); err != nil {
			return "", err
		}
	}
	manifest, _ := json.MarshalIndent(map[string]string{
		"name":        SkillsPlugin,
		"description": "The skills Socrates gives this chat",
		"version":     "1.0.0",
	}, "", "  ")
	if err := os.MkdirAll(filepath.Join(root, ".claude-plugin"), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, ".claude-plugin", "plugin.json"), manifest, 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

// SkillsDir is where an adapter makes a chat's skills folder (LinkSkills):
// in the chat's state folder, which only that chat's host writes.
func SkillsDir(spec StartSpec) string {
	if spec.StateDir == "" {
		return ""
	}
	return filepath.Join(spec.StateDir, "skills")
}

// SkillsGuidance is the skills of a chat said in its agent's instructions,
// for a harness that cannot be given a skills folder (Antigravity): each
// skill that is on and that keep takes, with its SKILL.md to read when the
// work fits it. Empty when there is none.
func SkillsGuidance(list []SkillChoice, keep func(SkillChoice) bool) string {
	var b strings.Builder
	for _, c := range list {
		if !c.On || (keep != nil && !keep(c)) {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Skills: these folders hold instructions (and files they name) for particular kinds of work. " +
				"When a task fits a skill's description, read its SKILL.md first and follow it; the paths in it are relative to its folder.\n")
		}
		desc := strings.Join(strings.Fields(c.Description), " ")
		fmt.Fprintf(&b, "- %s: %s (%s)\n", c.Name, desc, filepath.Join(c.Dir, SkillFile))
	}
	return strings.TrimRight(b.String(), "\n")
}
