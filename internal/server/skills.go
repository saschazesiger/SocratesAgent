package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
	"github.com/saschazesiger/SocratesAgent/internal/config"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/paths"
	"github.com/saschazesiger/SocratesAgent/internal/skills"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// A chat's skills (docs/design/SKILLS.md) are Admin's library
// (internal/skills) and its folder's .claude/skills, .agents/skills and
// .opencode/skills (agent.ReadFolderSkills), each on as the chat chose or
// else by its default (agent.ChatSkills). The chat's choices are its
// options' "skills": {name: on}, as "mcp" is for its MCP servers.

func (s *Server) newSkillLibrary() *skills.Library {
	return &skills.Library{Dir: filepath.Join(s.dataDir, paths.Skills), KV: s.store}
}

// readSkillChoices is the skills a row's options switch on or off by name.
func readSkillChoices(raw json.RawMessage) map[string]bool {
	var o struct {
		Skills map[string]bool `json:"skills"`
	}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	if len(o.Skills) == 0 {
		return nil
	}
	return o.Skills
}

// skillsSpec puts the chat's skills into its launch spec: the library's
// and the chat's choices. The folder's the host reads itself, at every
// start.
func (p *chatPeer) skillsSpec(row *store.Session, spec *agenthost.Spec) {
	spec.SkillChoices = readSkillChoices(row.Options)
	spec.Skills = p.hub.srv.skills.Shared()
}

// skillView is one skill of a chat as the browser sees it.
type skillView struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	From        string `json:"from"`
	// Where is a folder skill's folder, relative to the chat's.
	Where   string `json:"where,omitempty"`
	Default bool   `json:"default"`
	On      bool   `json:"on"`
}

func skillViews(list []agent.SkillChoice, workdir string) []skillView {
	out := make([]skillView, 0, len(list))
	for _, c := range list {
		v := skillView{Name: c.Name, Description: c.Description, From: c.From, Default: c.Default, On: c.On}
		if c.From == agent.SkillFromFolder && workdir != "" {
			if rel, err := filepath.Rel(workdir, c.Dir); err == nil {
				v.Where = filepath.ToSlash(rel)
			}
		}
		out = append(out, v)
	}
	return out
}

func nonNil(problems []string) []string {
	if problems == nil {
		return []string{}
	}
	return problems
}

// chatSkillsList is every skill a chat may have, as its choices have them.
func (s *Server) chatSkillsList(workdir string, choices map[string]bool) ([]agent.SkillChoice, []string) {
	folder, problems := agent.ReadFolderSkills(workdir)
	list, more := agent.ChatSkills(s.skills.Shared(), folder, choices)
	return list, append(problems, more...)
}

// chatSkillsView is the answer of GET and POST …/skills.
func (s *Server) chatSkillsView(row *store.Session) map[string]any {
	list, problems := s.chatSkillsList(row.Workdir, readSkillChoices(row.Options))
	return map[string]any{"skills": skillViews(list, row.Workdir), "problems": nonNil(problems)}
}

// handleSessionSkills is the skills a chat may have, for its Skills dialog:
//
//	GET /api/sessions/{id}/skills
//	  {"skills":[{"name","description","from":"admin"|"folder","where","default","on"}…],"problems":["…"]}
func (s *Server) handleSessionSkills(w http.ResponseWriter, r *http.Request) {
	row, ok := s.session(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.chatSkillsView(row))
}

// handleChatSkills switches one skill on or off in a chat, or gives it back
// to its default. Like an MCP server it is a launch setting of the CLI: the
// agent is parked as soon as it is idle and the next message resumes the
// conversation with it.
//
//	POST /api/chats/{id}/skills   {"name":…,"on":bool|null}   the GET's answer
func (s *Server) handleChatSkills(w http.ResponseWriter, r *http.Request) {
	row, p, ok := s.chatOf(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
		On   *bool  `json:"on"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "which skill?")
		return
	}
	if body.On != nil {
		list, _ := s.chatSkillsList(row.Workdir, nil)
		have := false
		for _, c := range list {
			have = have || c.Name == name
		}
		if !have {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("this chat has no skill %q", name))
			return
		}
	}
	changed, err := s.store.UpdateChatOptions(row.ID, func(raw json.RawMessage) json.RawMessage {
		choices := readSkillChoices(raw)
		if choices == nil {
			choices = map[string]bool{}
		}
		if body.On == nil {
			delete(choices, name)
		} else {
			choices[name] = *body.On
		}
		if len(choices) == 0 {
			return withOption(raw, "skills", nil)
		}
		return withOption(raw, "skills", choices)
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if changed {
		s.events.poke()
		s.chats.park(p.id)
	}
	next, err := s.store.GetSession(row.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.chatSkillsView(next))
}

// newChatSkills is the skills a chat about to be made in a folder may have,
// looked at as newChatMCP looks at its MCP servers.
func (s *Server) newChatSkills(ctx context.Context, settings config.Settings, mode, workdir, repo, base string) ([]agent.SkillChoice, []string, string) {
	dir := ""
	if strings.TrimSpace(repo) != "" {
		dir = s.previewRepo(ctx, repo, base).dir
	} else if d, err := harnesses.CheckWorkdir(settings, mode, workdir); err == nil && d != "" {
		dir = d
	}
	list, problems := s.chatSkillsList(dir, nil)
	return list, problems, dir
}

// newChatSkillChoices is what a new chat keeps of the sheet's skill
// switches: only a skill it may have, and only where the choice differs
// from that skill's default (as newChatMCPChoices).
func newChatSkillChoices(list []agent.SkillChoice, chosen map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, c := range list {
		if on, ok := chosen[c.Name]; ok && on != c.Default {
			out[c.Name] = on
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// handleNewChatSkills is the skills a chat would have in a folder, for the
// new session sheet:
//
//	GET /api/skills?workdir_mode=…&workdir=…
//	GET /api/skills?repo=<owner/name>&base=<branch>
//	  {"skills":[…],"problems":["…"]}
func (s *Server) handleNewChatSkills(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, problems, dir := s.newChatSkills(r.Context(), s.Settings(), strings.TrimSpace(q.Get("workdir_mode")),
		strings.TrimSpace(q.Get("workdir")), q.Get("repo"), q.Get("base"))
	writeJSON(w, http.StatusOK, map[string]any{"skills": skillViews(list, dir), "problems": nonNil(problems)})
}

/* ------------------------------------------------------------ Admin */

// libraryView is the library as Admin shows it.
func (s *Server) libraryView() map[string]any {
	list, problems := s.skills.List()
	return map[string]any{"skills": list, "problems": nonNil(problems)}
}

// handleSkillLibrary is Admin's skill library:
//
//	GET /api/skills/library
//	  {"skills":[{"name","description","source","default","updated","files","bytes"}…],"problems":["…"]}
func (s *Server) handleSkillLibrary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.libraryView())
}

// handleSkillImport brings a skill in from GitHub, or replaces the one of
// the same name:
//
//	POST /api/skills/library/import   {"url":"https://github.com/<owner>/<repo>/tree/<ref>/<folder>"}
//	  {"skill":{…},"skills":[…],"problems":[…]}
func (s *Server) handleSkillImport(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	files, source, err := skills.FromGitHub(r.Context(), body.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.installSkill(w, files, source)
}

// handleSkillUpload brings a skill in from a ZIP file, the request's body:
//
//	POST /api/skills/library/upload   (application/zip)
func (s *Server) handleSkillUpload(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, skills.MaxArchive+1))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the file is larger than %d MB", skills.MaxArchive>>20))
		return
	}
	files, err := skills.FromZip(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.installSkill(w, files, skills.SourceUpload)
}

func (s *Server) installSkill(w http.ResponseWriter, files []skills.File, source string) {
	entry, err := s.skills.Install(files, source)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.events.poke()
	out := s.libraryView()
	out["skill"] = entry
	writeJSON(w, http.StatusOK, out)
}

// handleSkillGet is one skill of the library with its SKILL.md:
//
//	GET /api/skills/library/{name}   {"skill":{…},"body":"…"}
func (s *Server) handleSkillGet(w http.ResponseWriter, r *http.Request) {
	entry, body, err := s.skills.Get(r.PathValue("name"))
	if err != nil {
		skillError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"skill": entry, "body": body})
}

// handleSkillSet sets a skill's In every chat:
//
//	POST /api/skills/library/{name}   {"default":bool}   the library
func (s *Server) handleSkillSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Default *bool `json:"default"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Default == nil {
		writeError(w, http.StatusBadRequest, "default is missing")
		return
	}
	if err := s.skills.SetDefault(r.PathValue("name"), *body.Default); err != nil {
		skillError(w, err)
		return
	}
	s.events.poke()
	writeJSON(w, http.StatusOK, s.libraryView())
}

// handleSkillUpdate brings a skill in again from where it came from:
//
//	POST /api/skills/library/{name}/update   {"skill":{…},"skills":[…]}
func (s *Server) handleSkillUpdate(w http.ResponseWriter, r *http.Request) {
	entry, _, err := s.skills.Get(r.PathValue("name"))
	if err != nil {
		skillError(w, err)
		return
	}
	if entry.Source == "" || entry.Source == skills.SourceUpload {
		writeError(w, http.StatusBadRequest, "this skill was uploaded: upload it again to change it")
		return
	}
	files, source, err := skills.FromGitHub(r.Context(), entry.Source)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.installSkill(w, files, source)
}

// handleSkillDelete removes a skill from the library:
//
//	DELETE /api/skills/library/{name}   the library
func (s *Server) handleSkillDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.skills.Remove(r.PathValue("name")); err != nil {
		skillError(w, err)
		return
	}
	s.events.poke()
	writeJSON(w, http.StatusOK, s.libraryView())
}

func skillError(w http.ResponseWriter, err error) {
	if errors.Is(err, skills.ErrNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}
