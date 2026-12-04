package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/catalog"
	"github.com/saschazesiger/SocratesAgent/internal/config"
	"github.com/saschazesiger/SocratesAgent/internal/googletts"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/openrouter"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

func orLocal(url string) string {
	if url == "" {
		return "http://127.0.0.1:8080"
	}
	return url
}

// handlePreferences exposes the few settings the session page needs at
// runtime. They are the ones the browser applies to itself - how the terminal
// is drawn, and how the voice behaves - rather than the whole document, which
// only the dashboard is allowed to read.
func (s *Server) handlePreferences(w http.ResponseWriter, r *http.Request) {
	settings := s.Settings()
	writeJSON(w, http.StatusOK, map[string]any{
		"language": settings.Voice.Language,
		// Whether a key is set, never the key: dictation and Status say they
		// need one before anything is recorded or sent (voice.js voiceKey).
		"openrouter": strings.TrimSpace(settings.OpenRouter.APIKey) != "",
		// The same for Text-to-Speech: Read aloud says it needs a key
		// before anything is sent (voice.js ttsKey).
		"tts": googletts.New(settings.Voice.GoogleAPIKey).Configured(),
		"terminal": map[string]any{
			"scrollback": settings.Terminal.Scrollback,
			"font_size":  settings.Terminal.FontSize,
			"webgl":      settings.Terminal.WebGL,
		},
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	settings := s.Settings()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":  settings,
		"defaults":  config.Default(),
		"version":   Version,
		"local_url": s.LocalURL(),
		// Admin's Folders that are not on this server (yet): a row says so.
		"missing_folders": missingFolders(settings),
	})
}

// missingFolders is the paths of Admin's Folders that are not a folder on
// this server right now: a mount that is down, a sync that has not run yet.
func missingFolders(settings config.Settings) []string {
	missing := []string{}
	for _, folder := range settings.Workspace.Presets {
		if info, err := os.Stat(folder.Path); err != nil || !info.IsDir() {
			missing = append(missing, folder.Path)
		}
	}
	return missing
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	// The decode starts from the live document, not from a zero value. A
	// section the request leaves out - an older dashboard, a curl call, a
	// field this page has never heard of - keeps what it has; decoded into a
	// zero value it would arrive with every switch off, and Normalize does not
	// put switches back. That is how Shell would vanish from the picker and
	// Codex would come up blocked on its trust prompt, with nothing logged.
	// A list or a map the request carries replaces the live one (Overlay):
	// decoded over it, a deleted MCP server's token went to the next one.
	var body struct {
		Settings json.RawMessage `json:"settings"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	next := s.Settings()
	if err := next.Overlay(body.Settings); len(body.Settings) > 0 && err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	next.Normalize()
	if err := next.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The workspace root is the one path the server has to be able to use, so
	// it is refused here rather than saved and discovered later by somebody
	// pressing Start.
	if !filepath.IsAbs(next.Workspace.Root) {
		writeError(w, http.StatusBadRequest, "the workspace root has to be an absolute path")
		return
	}
	if err := writableDir(next.Workspace.Root); err != nil {
		writeError(w, http.StatusBadRequest, "the workspace root cannot be used: "+err.Error())
		return
	}
	// A folder chats may work in is an absolute path, and never one of the
	// places an agent is not given (harnesses.CheckFolder).
	for _, folder := range next.Workspace.Presets {
		if _, err := harnesses.CheckFolder(folder.Path); err != nil {
			writeError(w, http.StatusBadRequest, "Folders: "+folder.Label+": "+err.Error())
			return
		}
	}
	previous := s.Settings().Terminal
	// settings.github is written by the GitHub endpoints only (github.go):
	// a page loaded before GitHub was connected would otherwise disconnect
	// it by saving anything else.
	s.githubFlow.edit.Lock()
	next.GitHub = s.Settings().GitHub
	err := s.saveSettings(next)
	s.githubFlow.edit.Unlock()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	saved := s.Settings()

	// A folder that does not exist is a warning and not a refusal: a mount
	// that is not up yet is the ordinary reason, and refusing the save would
	// take the other nine folders with it.
	warnings := []string{}
	missing := missingFolders(saved)
	for _, folder := range saved.Workspace.Presets {
		if slices.Contains(missing, folder.Path) {
			warnings = append(warnings, folder.Label+": "+folder.Path+" is not there yet")
		}
	}
	if terminalChanged(previous, saved.Terminal) {
		if err := s.applyTerminal(r.Context(), saved.Terminal); err != nil {
			warnings = append(warnings,
				"the terminal settings were saved, but tmux would not take them live: "+err.Error())
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": saved, "warnings": warnings, "missing_folders": missing})
}

// terminalChanged reports whether anything the tmux server holds has moved.
// The browser-side settings - the scrollback, the font, the renderer - are
// applied by the page itself and are no business of tmux's.
func terminalChanged(a, b config.TerminalSettings) bool {
	return a.WindowSize != b.WindowSize || a.HistoryLimit != b.HistoryLimit ||
		a.Mouse != b.Mouse || a.ExtendedKeys != b.ExtendedKeys
}

// applyTerminal rewrites the generated tmux configuration and applies live
// what tmux will take live. What it cannot apply - the terminal type, the
// pane that stays after its program exits - reaches the sessions started from
// now on, which is what the card's hint says.
func (s *Server) applyTerminal(ctx context.Context, terminal config.TerminalSettings) error {
	return s.manager.ApplyTerminal(ctx, termux.ConfOptions{
		HistoryLimit: terminal.HistoryLimit,
		Mouse:        terminal.Mouse,
		ExtendedKeys: terminal.ExtendedKeys,
	}, terminal.WindowSize)
}

// checkResult is one row of the setup check. It is split in two because
// §E.10.3 is a rule about this list as much as about the session page: the
// verdict a person reads is short and plain, and the version, the path, the
// socket and the error text live behind the row's "i".
type checkResult struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// Summary is the visible half: three or four words, no paths, no
	// versions, no stderr.
	Summary string `json:"summary"`
	// Detail is the hover-only half. It may be empty, and then the row has no
	// "i" at all.
	Detail string `json:"detail"`
}

// handleDiagnostics powers the "check my setup" button in the admin
// dashboard. It is §F.7's list, in its order: the terminal engine first,
// because nothing works without it, then the place sessions run, then the four
// programs and the credentials each of them needs, and finally the disk they
// all write to.
func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	settings := s.Settings()
	results := []checkResult{}
	add := func(name string, ok bool, summary, detail string) {
		results = append(results, checkResult{Name: name, OK: ok, Summary: summary, Detail: detail})
	}

	results = append(results, s.tmuxChecks(r.Context())...)

	// Where sessions work. Creating it is the check: a root that cannot be
	// made is a new-session sheet that fails on Start.
	root := settings.Workspace.Root
	if err := writableDir(root); err != nil {
		add("Workspace", false, "not writable", err.Error())
	} else {
		add("Workspace", true, "writable", root)
	}

	// The programs. Which accounts the agents are signed in to is the
	// Accounts card's to say, each account on its own row.
	snapshot := s.catalog.Get(r.Context())
	for _, id := range config.KnownHarnesses {
		agent, ok := snapshot.Agent(id)
		if !ok {
			continue
		}
		results = append(results, harnessCheck(agent))
	}

	// OpenRouter. Since Socrates became a harness this key answers nothing but
	// dictation, so its row and the transcription row below are one story told
	// twice.
	openrouterOK := false
	if strings.TrimSpace(settings.OpenRouter.APIKey) == "" {
		add("OpenRouter", false, "no API key", "")
	} else {
		client := openrouter.New(settings.OpenRouter.BaseURL, settings.OpenRouter.APIKey)
		if info, err := client.CheckKey(r.Context()); err != nil {
			add("OpenRouter", false, "the key was refused", err.Error())
		} else {
			openrouterOK = true
			add("OpenRouter", true, "the key works", info.Label)
		}
	}
	transcribe := strings.TrimSpace(settings.OpenRouter.TranscribeModel)
	switch {
	case !openrouterOK:
		add("Speech to text", false, "waiting on OpenRouter",
			"it listens through OpenRouter, so that check has to pass first")
	case transcribe == "":
		add("Speech to text", false, "no model picked", "")
	default:
		add("Speech to text", true, "ready", "OpenRouter · "+transcribe)
	}
	results = append(results, voiceCheck(s.Settings().Voice))

	// Remote access, the updater that keeps all of the above current, and
	// then the disk everything above writes to.
	results = append(results, s.tunnelCheck())
	results = append(results, s.updatesCheck(r.Context()))
	results = append(results, diskCheck(s.dataDir))

	writeJSON(w, http.StatusOK, map[string]any{"checks": results})
}

// tmuxChecks are the terminal engine's three rows: the binary and its version,
// the socket this Socrates owns, and how many sessions are on it.
func (s *Server) tmuxChecks(ctx context.Context) []checkResult {
	report := s.tmuxAdmin.detect(ctx)
	engine := checkResult{Name: "tmux", OK: report.OK}
	switch {
	case report.OK:
		engine.Summary = "ready"
		engine.Detail = clean(report.Version) + " · " + report.Path
	case report.Installed:
		engine.Summary = "too old"
		engine.Detail = report.Reason
	default:
		engine.Summary = "not installed"
		engine.Detail = report.Reason
	}
	out := []checkResult{engine}

	socket := checkResult{Name: "tmux socket", Detail: s.manager.Socket()}
	if err := s.manager.Available(); err != nil {
		socket.Summary = "no server"
		socket.Detail = err.Error()
		return append(out, socket, s.recoveredCheck())
	}
	names, err := s.manager.LiveSessionNames(ctx)
	if err != nil {
		socket.Summary = "unreachable"
		socket.Detail = s.manager.Socket() + " · " + err.Error()
		return append(out, socket, s.recoveredCheck())
	}
	socket.OK = true
	socket.Summary = fmt.Sprintf("%d session%s", len(names), plural(len(names)))
	socket.Detail = s.manager.Socket()
	return append(out, socket, s.recoveredCheck())
}

// recoveredCheck reports the sessions Socrates found running on its socket
// with no row of their own and took in rather than killed. They are not a
// failure - taking them in is the point - but they are the one thing on this
// machine nobody asked for by name, so the dashboard says how many there are
// and leaves their ids behind the "i".
func (s *Server) recoveredCheck() checkResult {
	row := checkResult{Name: "Recovered sessions", OK: true, Summary: "none"}
	sessions, err := s.store.ListSessions()
	if err != nil {
		row.OK, row.Summary, row.Detail = false, "unreadable", err.Error()
		return row
	}
	var ids []string
	for _, session := range sessions {
		if session.Title == termux.RecoveredTitle {
			ids = append(ids, session.ID)
		}
	}
	if len(ids) == 0 {
		return row
	}
	row.Summary = fmt.Sprintf("%d taken in", len(ids))
	row.Detail = strings.Join(ids, " · ")
	return row
}

// harnessCheck is one program: is it here, which build, and can its model list
// be reached at all.
func harnessCheck(agent catalog.Agent) checkResult {
	row := checkResult{Name: agent.Label}
	switch {
	case !agent.Enabled:
		row.OK = true
		row.Summary = "turned off"
	case !agent.Installed:
		row.Summary = "not installed"
		row.Detail = agent.Error
	default:
		row.OK = true
		row.Summary = "ready"
		row.Detail = clean(agent.Version)
		if agent.Path != "" {
			row.Detail += " · " + agent.Path
		}
		// A Shell and VS Code have no model step: "ready" is all there is
		// to say about them, not a model list that failed to come.
		if agent.ID == config.HarnessShell || agent.ID == config.HarnessVSCode {
			break
		}
		count := len(agent.Models)
		switch {
		case agent.Error != "":
			row.OK = false
			row.Summary = "no model list"
			row.Detail += " · " + agent.Error
		case count == 0:
			row.OK = false
			row.Summary = "no models reported"
		default:
			row.Summary = fmt.Sprintf("ready, %d model%s", count, plural(count))
			if agent.Static {
				row.Summary += " (curated)"
			}
		}
	}
	return row
}

// clean is what stands between a program's idea of `--version` and this page.
// A CLI that prints a colour query or an escape sequence into its version -
// which the suite's own fake does - would otherwise put raw escapes into the
// dashboard, and a very long line into every row it appears in.
func clean(text string) string {
	text = strings.TrimSpace(StripANSI(text))
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, text)
	if len(text) > 120 {
		text = strings.TrimSpace(text[:120]) + "…"
	}
	return text
}

// tunnelCheck is the remote-access row.
func (s *Server) tunnelCheck() checkResult {
	st := s.app.Tunnel().Status()
	var detail []string
	if st.PublicURL != "" {
		detail = append(detail, st.PublicURL)
	}
	if st.Cloudflared.Version != "" {
		detail = append(detail, clean(st.Cloudflared.Version))
	}
	if st.Error != "" {
		detail = append(detail, st.Error)
	}
	switch {
	case !st.Configured && st.Partial:
		return checkResult{Name: "Remote access", OK: false, Summary: "set up half way",
			Detail: "run the setup again in Admin → Remote access, or remove it"}
	case !st.Configured:
		return checkResult{Name: "Remote access", OK: true, Summary: "tunnel off",
			Detail: "reachable at " + orLocal(s.LocalURL())}
	case st.Connected && st.Verified && st.Error == "":
		return checkResult{Name: "Remote access", OK: true, Summary: "running", Detail: strings.Join(detail, " · ")}
	case st.Connected:
		return checkResult{Name: "Remote access", OK: st.Error == "", Summary: "connected, not checked from outside yet",
			Detail: strings.Join(detail, " · ")}
	default:
		return checkResult{Name: "Remote access", OK: false, Summary: "not connected", Detail: strings.Join(detail, " · ")}
	}
}

// diskCheck is how much room the journals, the generated files and the
// database have left. A terminal that fills the disk stops recording what it
// showed, which is the one failure nobody notices until they need the replay.
func diskCheck(dir string) checkResult {
	// A data directory that does not exist yet - a Socrates that has never
	// started a session - is still on a disk, and that disk is the answer.
	probe := dir
	for probe != "" {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	free, total, err := diskFree(probe)
	if err != nil {
		return checkResult{Name: "Disk", Summary: "unknown", Detail: err.Error()}
	}
	// Half a gigabyte is roughly one full journal plus room to write the
	// database out; below that a session is one long paste from failing.
	return checkResult{
		Name:    "Disk",
		OK:      free >= 512<<20,
		Summary: humanBytes(free) + " free",
		Detail:  fmt.Sprintf("%s of %s under %s", humanBytes(free), humanBytes(total), dir),
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// humanBytes is a size somebody reads rather than counts.
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, exp := float64(n)/unit, 0
	for value >= unit && exp < 4 {
		value /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", value, "KMGTP"[exp])
}

// writableDir makes a directory if it is not there and proves it can be
// written to, which is the only claim worth making about one.
func writableDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("no directory is configured")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	probe := filepath.Join(dir, ".socrates-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return err
	}
	return os.Remove(probe)
}

// voiceCheck says whether an answer can be read out loud at all. It asks
// nothing of Google: a setup list that made a paid API call every time it was
// drawn would be a surprise on somebody's bill, and the one thing this row can
// know for free - is there a key, and is the voice one of the free ones - is
// also the one thing that is usually wrong. The "Check key" button in the
// voice card is what actually talks to Google.
func voiceCheck(voice config.VoiceSettings) checkResult {
	if strings.TrimSpace(voice.GoogleAPIKey) == "" {
		return checkResult{Name: "Text to speech", OK: false,
			Summary: "no API key",
			Detail:  notConfigured}
	}
	name := voice.GoogleVoice(voice.Language)
	detail := "Google Cloud Text-to-Speech, speaking as " + name + "."
	if !googletts.IsStandardVoice(name) {
		detail += " That is not a Standard voice, so it is outside the 4M-character free tier."
	}
	return checkResult{Name: "Text to speech", OK: true, Summary: "configured", Detail: detail}
}

// escape sequence parser states.
const (
	stText = iota
	stEsc
	stCSI
	stOSC
	stOSCEsc
	stCharset
)

// stripper removes terminal escape sequences from a byte stream that arrives
// in arbitrary chunks, which is why it has to remember where it stopped. The
// pseudo terminal it was written for is gone; a coding agent that prints its
// version with a colour in it is what is left, and that is enough to keep it.
type stripper struct {
	state int
}

func (s *stripper) filter(in string) string {
	var out strings.Builder
	out.Grow(len(in))
	for _, r := range in {
		switch s.state {
		case stText:
			switch r {
			case 0x1b:
				s.state = stEsc
			case 0x00, 0x07:
				// NUL and BEL carry no text.
			default:
				out.WriteRune(r)
			}
		case stEsc:
			switch r {
			case '[':
				s.state = stCSI
			case ']':
				s.state = stOSC
			case 'P', '^', '_': // DCS, PM, APC all end like an OSC string
				s.state = stOSC
			case '(', ')', '*', '+': // character set selection, one more byte
				s.state = stCharset
			default:
				s.state = stText
			}
		case stCSI:
			// Parameter and intermediate bytes, then a final byte.
			if r >= 0x40 && r <= 0x7e {
				s.state = stText
			}
		case stOSC:
			switch r {
			case 0x07:
				s.state = stText
			case 0x1b:
				s.state = stOSCEsc
			}
		case stOSCEsc:
			// ESC \ terminates the string; anything else was part of it.
			s.state = stText
			if r != '\\' {
				s.state = stOSC
			}
		case stCharset:
			s.state = stText
		}
	}
	return out.String()
}

// StripANSI removes escape sequences from a complete string.
func StripANSI(s string) string {
	var st stripper
	return st.filter(s)
}
