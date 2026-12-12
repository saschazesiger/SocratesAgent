// Package skills is Admin's skill library (docs/design/SKILLS.md): skill
// folders in the Agent Skills format, kept in the data directory
// (paths.Skills) and brought in from GitHub or a ZIP file, with whether a
// chat has each when it says nothing (In every chat). The agent package
// decides which of them, and of a chat folder's own skills, a chat's agent
// gets (agent.StartSkills).
package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// MetaKey is where the library's bookkeeping lives in the key/value table:
// {name: Meta}. The files are the folders themselves.
const MetaKey = "skills.library"

// Limits of one skill, as it is brought in.
const (
	MaxFiles = 2000
	MaxBytes = 25 << 20
)

// KV is the part of the store the library keeps its bookkeeping in.
type KV interface {
	GetJSON(key string, out any) error
	SetJSON(key string, in any) error
}

// Meta is what the library knows of a skill besides its files.
type Meta struct {
	// Source is where it was brought in from: a GitHub address it is
	// updated from, or "upload".
	Source string `json:"source,omitempty"`
	// Default is Admin's In every chat: whether a chat has the skill when
	// it does not say otherwise.
	Default bool `json:"default"`
	// Updated is when its files were last brought in, Unix ms.
	Updated int64 `json:"updated,omitempty"`
}

// Entry is one skill of the library as Admin lists it.
type Entry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source,omitempty"`
	Default     bool   `json:"default"`
	Updated     int64  `json:"updated,omitempty"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
}

// SourceUpload is the Source of a skill that was uploaded.
const SourceUpload = "upload"

// Library is the skill library of a data directory.
type Library struct {
	// Dir is <data>/skills.
	Dir string
	KV  KV
	mu  sync.Mutex
}

// File is one file of a skill being brought in: its path inside the skill
// folder (slash separated), its content, and whether it is a program.
type File struct {
	Path string
	Data []byte
	Exec bool
}

// ErrNotFound is a skill the library does not have.
var ErrNotFound = errors.New("the library has no such skill")

func (l *Library) meta() map[string]Meta {
	m := map[string]Meta{}
	if l.KV != nil {
		_ = l.KV.GetJSON(MetaKey, &m)
	}
	return m
}

func (l *Library) saveMeta(m map[string]Meta) error {
	if l.KV == nil {
		return nil
	}
	return l.KV.SetJSON(MetaKey, m)
}

// List is every skill of the library, sorted by name, and what is wrong
// with a folder that is not a skill.
func (l *Library) List() ([]Entry, []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.list()
}

func (l *Library) list() ([]Entry, []string) {
	meta := l.meta()
	entries, err := os.ReadDir(l.Dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []Entry{}, nil
		}
		return []Entry{}, []string{fmt.Sprintf("%s could not be read: %v", l.Dir, err)}
	}
	out := []Entry{}
	var problems []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(l.Dir, e.Name())
		s, err := agent.ReadSkill(dir)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s is not a skill: %v", dir, err))
			continue
		}
		m := meta[e.Name()]
		files, size := countFiles(dir)
		out = append(out, Entry{Name: e.Name(), Description: s.Description, Source: m.Source, Default: m.Default,
			Updated: m.Updated, Files: files, Bytes: size})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, problems
}

// Get is one skill of the library and its SKILL.md.
func (l *Library) Get(name string) (Entry, string, error) {
	entries, _ := l.List()
	for _, e := range entries {
		if e.Name == name {
			body, err := os.ReadFile(filepath.Join(l.Dir, name, agent.SkillFile))
			return e, string(body), err
		}
	}
	return Entry{}, "", ErrNotFound
}

// Shared is the library as the chats have it: each skill's folder and
// whether it is on in every chat.
func (l *Library) Shared() []agent.SharedSkill {
	entries, _ := l.List()
	out := make([]agent.SharedSkill, 0, len(entries))
	for _, e := range entries {
		out = append(out, agent.SharedSkill{Default: e.Default,
			Skill: agent.Skill{Name: e.Name, Description: e.Description, Dir: filepath.Join(l.Dir, e.Name)}})
	}
	return out
}

// SetDefault sets a skill's In every chat.
func (l *Library) SetDefault(name string, on bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, err := os.Stat(filepath.Join(l.Dir, name, agent.SkillFile)); err != nil || agent.CheckSkillName(name) != nil {
		return ErrNotFound
	}
	meta := l.meta()
	m := meta[name]
	m.Default = on
	meta[name] = m
	return l.saveMeta(meta)
}

// Remove deletes a skill from the library. A chat that has it loses it at
// its agent's next start.
func (l *Library) Remove(name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if agent.CheckSkillName(name) != nil {
		return ErrNotFound
	}
	dir := filepath.Join(l.Dir, name)
	if _, err := os.Stat(dir); err != nil {
		return ErrNotFound
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	meta := l.meta()
	delete(meta, name)
	return l.saveMeta(meta)
}

// Install puts a skill's files into the library, replacing the skill of
// the same name (its In every chat stays). The files must hold a SKILL.md
// at their top with a valid name; source is where they came from. A chat
// whose agent runs keeps its link to the folder, which then holds the new
// files.
func (l *Library) Install(files []File, source string) (Entry, error) {
	if len(files) == 0 {
		return Entry{}, errors.New("there are no files")
	}
	if len(files) > MaxFiles {
		return Entry{}, fmt.Errorf("a skill may have at most %d files", MaxFiles)
	}
	var size int64
	var skillMD []byte
	for _, f := range files {
		size += int64(len(f.Data))
		if f.Path == agent.SkillFile {
			skillMD = f.Data
		}
	}
	if size > MaxBytes {
		return Entry{}, fmt.Errorf("a skill may hold at most %d MB", MaxBytes>>20)
	}
	if skillMD == nil {
		return Entry{}, errors.New("it has no SKILL.md at its top")
	}
	name, _ := agent.ParseSkillFile(skillMD)
	if err := agent.CheckSkillName(name); err != nil {
		return Entry{}, fmt.Errorf("its SKILL.md does not name it well: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return Entry{}, err
	}
	stage, err := os.MkdirTemp(l.Dir, ".new-")
	if err != nil {
		return Entry{}, err
	}
	defer os.RemoveAll(stage)
	for _, f := range files {
		rel, err := cleanPath(f.Path)
		if err != nil {
			return Entry{}, err
		}
		target := filepath.Join(stage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return Entry{}, err
		}
		mode := os.FileMode(0o644)
		if f.Exec {
			mode = 0o755
		}
		if err := os.WriteFile(target, f.Data, mode); err != nil {
			return Entry{}, err
		}
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return Entry{}, err
	}
	dir := filepath.Join(l.Dir, name)
	old := ""
	if _, err := os.Stat(dir); err == nil {
		old = filepath.Join(l.Dir, ".old-"+name+fmt.Sprint(time.Now().UnixNano()))
		if err := os.Rename(dir, old); err != nil {
			return Entry{}, err
		}
	}
	if err := os.Rename(stage, dir); err != nil {
		if old != "" {
			_ = os.Rename(old, dir)
		}
		return Entry{}, err
	}
	if old != "" {
		_ = os.RemoveAll(old)
	}
	meta := l.meta()
	m := meta[name]
	m.Source, m.Updated = source, time.Now().UnixMilli()
	meta[name] = m
	if err := l.saveMeta(meta); err != nil {
		return Entry{}, err
	}
	entries, _ := l.list()
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return Entry{}, errors.New("the skill was written but cannot be read")
}

// cleanPath is a file's path inside a skill, or an error for one that
// would leave it.
func cleanPath(p string) (string, error) {
	p = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
	if p == "" || p == "." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") {
		return "", fmt.Errorf("the file %q is outside the skill", p)
	}
	return p, nil
}

func countFiles(dir string) (n int, size int64) {
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		n++
		if fi, err := d.Info(); err == nil {
			size += fi.Size()
		}
		return nil
	})
	return n, size
}
