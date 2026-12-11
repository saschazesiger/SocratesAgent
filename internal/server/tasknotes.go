package server

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// A recurring task's notes (TASKS.md, "Notes"): NOTES.md in the task's
// folder, which every run reads in its first message and rewrites before it
// ends, and which the person reads and edits in the task's dialog and the
// chat's agent through its tools. The file is the record - a run edits it
// with the tools it edits any file with, on every agent - and the server
// keeps a copy of each version that differs from the one before in
// .notes/, the last taskNotesVersions of them, so that what a run changed
// can be seen and an edit that went wrong taken back.

// taskNotesDir is where the versions of a task's notes are kept, in its
// folder, and taskNotesVersions how many.
const (
	taskNotesDir      = ".notes"
	taskNotesVersions = 10
	// taskNotesWriteMax is the most the person or the chat's agent may
	// write; a run is told to keep them under chattools.MaxNotes.
	taskNotesWriteMax = 20000
)

// notesPath is the task's notes file, "" for a task whose folder is not one
// of Socrates' own (it reads and writes nothing then).
func (s *Server) notesPath(t *store.Task) string {
	if t.Workdir == "" || !s.ownTaskFolder(t.Workdir) {
		return ""
	}
	return filepath.Join(t.Workdir, chattools.NotesFile)
}

// taskNotes is what the task's notes say now, "" for none.
func (s *Server) taskNotes(t *store.Task) string {
	path := s.notesPath(t)
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(string(raw), "")
}

// notesForRun is the notes as a run's first message carries them: cut to
// chattools.MaxNotesInPrompt, and whether they were cut.
func notesForRun(notes string) (string, bool) {
	notes = strings.TrimSpace(notes)
	if utf8.RuneCountInString(notes) <= chattools.MaxNotesInPrompt {
		return notes, false
	}
	return string([]rune(notes)[:chattools.MaxNotesInPrompt]) + "\n…", true
}

// keepNotesVersion copies the notes as they are into .notes/ when they
// differ from the newest copy there, named by who left them ("run-3",
// "person-<ms>", "agent-<ms>"), and lets the oldest go. It answers whether
// a new version was kept.
func (s *Server) keepNotesVersion(t *store.Task, by string) bool {
	path := s.notesPath(t)
	if path == "" {
		return false
	}
	now, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	dir := filepath.Join(t.Workdir, taskNotesDir)
	versions := notesVersions(dir)
	if len(versions) > 0 {
		if last, err := os.ReadFile(filepath.Join(dir, versions[len(versions)-1])); err == nil && bytes.Equal(last, now) {
			return false
		}
	} else if len(bytes.TrimSpace(now)) == 0 {
		return false
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false
	}
	name := fmt.Sprintf("%013d-%s.md", s.tasks.now().UnixMilli(), by)
	if err := os.WriteFile(filepath.Join(dir, name), now, 0o600); err != nil {
		return false
	}
	versions = append(versions, name)
	for len(versions) > taskNotesVersions {
		_ = os.Remove(filepath.Join(dir, versions[0]))
		versions = versions[1:]
	}
	return true
}

// notesVersions is the kept versions of a task's notes, oldest first.
func notesVersions(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// notesVersion is one kept version, as the page shows it.
type notesVersion struct {
	At int64 `json:"at"`
	// By is who left it: "run 3", "the person", "the chat's agent".
	By   string `json:"by"`
	Text string `json:"text"`
}

// taskNotesVersions is the kept versions of the task's notes, newest first.
func (s *Server) taskNotesVersions(t *store.Task) []notesVersion {
	if s.notesPath(t) == "" {
		return nil
	}
	dir := filepath.Join(t.Workdir, taskNotesDir)
	names := notesVersions(dir)
	out := make([]notesVersion, 0, len(names))
	for i := len(names) - 1; i >= 0; i-- {
		raw, err := os.ReadFile(filepath.Join(dir, names[i]))
		if err != nil {
			continue
		}
		at, by := versionOf(names[i])
		out = append(out, notesVersion{At: at, By: by, Text: strings.ToValidUTF8(string(raw), "")})
	}
	return out
}

// versionOf reads a version's file name: when and by whom.
func versionOf(name string) (int64, string) {
	stem := strings.TrimSuffix(name, ".md")
	at, who, _ := strings.Cut(stem, "-")
	ms, _ := strconv.ParseInt(at, 10, 64)
	switch {
	case strings.HasPrefix(who, "run-"):
		return ms, "run " + strings.TrimPrefix(who, "run-")
	case who == "person":
		return ms, "the person"
	case who == "agent":
		return ms, "the chat's agent"
	}
	return ms, who
}

// notesBy is who changed the notes last, as a run is told it: "" when
// nobody wrote them yet.
func (s *Server) notesBy(t *store.Task) string {
	if s.notesPath(t) == "" {
		return ""
	}
	names := notesVersions(filepath.Join(t.Workdir, taskNotesDir))
	if len(names) == 0 {
		return ""
	}
	_, by := versionOf(names[len(names)-1])
	return by
}

// writeTaskNotes replaces the task's notes with text, for the person ("person")
// or the chat's agent ("agent"); empty text clears them. The version before
// is kept, and so is the new one.
func (s *Server) writeTaskNotes(t *store.Task, text, by string) error {
	path := s.notesPath(t)
	if path == "" {
		return errEdit{"This task has no folder of its own for notes.", 0}
	}
	if utf8.RuneCountInString(text) > taskNotesWriteMax {
		return errEdit{fmt.Sprintf("The notes are longer than %d characters.", taskNotesWriteMax), 0}
	}
	// What a run left and nobody kept yet is kept first, as the run's.
	if n := lastRunN(t); n > 0 {
		s.keepNotesVersion(t, "run-"+strconv.Itoa(n))
	}
	text = strings.TrimSpace(text)
	if text != "" {
		text += "\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	s.keepNotesVersion(t, by)
	return nil
}

// lastRunN is the number of the task's last run that ended, 0 for none.
func lastRunN(t *store.Task) int {
	if n := len(t.History); n > 0 {
		return t.History[n-1].N
	}
	return 0
}
