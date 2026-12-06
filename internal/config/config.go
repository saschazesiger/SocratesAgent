// Package config holds the runtime settings of the application. Settings are
// stored as a single JSON document in the database so that everything can be
// changed from the admin dashboard without restarting the server.
package config

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/googletts"
	"github.com/saschazesiger/SocratesAgent/internal/openrouter"
)

// Defaults that are used on a fresh installation.
const (
	// Where OpenRouter lives. The address belongs to the client that talks to
	// it, so it is named there and only borrowed here - two copies of a URL
	// are two things to keep in step.
	DefaultOpenRouterBaseURL = openrouter.DefaultBaseURL
	// DefaultTranscribeModel hears the recording. A dedicated transcriber is
	// faster than an audio capable chat model and takes the compressed audio
	// the page sends; what it writes is cleaned up by DefaultCleanupModel.
	DefaultTranscribeModel = "openai/gpt-transcribe"
	// retiredTranscribeModel was the shipped transcription model until
	// OpenRouter stopped serving it; a document that still names it is moved
	// to DefaultTranscribeModel (revision 3).
	retiredTranscribeModel = "google/gemini-2.5-flash"

	// DefaultAssistModel is the model of every call that reads text and
	// writes text: a session's name, its Status and the verdict on a chat's
	// turn. One model for all of them is one price and one behaviour to know;
	// transcribing is not among them, because it hears audio.
	DefaultAssistModel = "anthropic/claude-haiku-5.5"
	DefaultTitleModel  = DefaultAssistModel
	DefaultStatusModel = DefaultAssistModel
	DefaultHomeModel   = DefaultAssistModel
	// DefaultCleanupModel turns a raw transcript into the text that was meant:
	// fillers out, self-corrections applied, punctuation and the words of the
	// vocabulary spelled right. It reads text, so it is the assist model too.
	DefaultCleanupModel = DefaultAssistModel

	// AssistModelsRev is the revision of the shipped model settings. A
	// settings document saved under an older one is brought up to it once
	// (Normalize): revision 1 moved every text call to DefaultAssistModel,
	// models picked by hand before that included; revision 2 turned the
	// turn outcomes on; revision 3 turned the cleanup of dictation on and
	// moved the retired transcription model to the current one. A fresh
	// installation starts at the current revision, with all of it on.
	AssistModelsRev = 3
)

// Settings is the full configuration document.
type Settings struct {
	OpenRouter OpenRouterSettings `json:"openrouter"`
	Voice      VoiceSettings      `json:"voice"`
	Workspace  WorkspaceSettings  `json:"workspace"`
	Terminal   TerminalSettings   `json:"terminal"`
	Harnesses  HarnessSettings    `json:"harnesses"`
	Chats      ChatSettings       `json:"chats"`
	MCP        MCPSettings        `json:"mcp"`
	GitHub     GitHubSettings     `json:"github"`
}

// DefaultParkAfterMinutes is how long a chat may sit idle before its agent
// host parks: the CLI is stopped cleanly, and the next message resumes it
// (REBUILD.md §2.1).
const DefaultParkAfterMinutes = 20

// DefaultTestEvidenceMB is how many megabytes of evidence a chat's tests
// keep (docs/design/CHAT-TESTS.md).
const DefaultTestEvidenceMB = 500

// ChatSettings configures the agent chats.
type ChatSettings struct {
	// ParkAfterMinutes is how long a chat is idle - no turn, no open
	// question, no background task - before its CLI is stopped.
	ParkAfterMinutes int `json:"park_after_minutes"`
	// TestEvidenceMB is how many megabytes of evidence (screenshots, logs,
	// output) a chat's tests may keep in all.
	TestEvidenceMB int `json:"test_evidence_mb"`
	// Concise has every chat's agent answer tersely: the result first, no
	// preamble, no narration of each step, the work as thorough as ever.
	// Claude Code gets its own "Concise" output style, Codex and OpenCode
	// the same rule in their instructions (agent.ConciseGuidance). Off by
	// default; a chat takes a change up when its agent next starts.
	Concise bool `json:"concise"`
	// CompactAt is how full a Claude Code chat's context gets before Claude
	// Code compacts it, in tokens (autoCompactWindow); 0 is Claude Code's
	// own window for the model (about 967,000 for a 1M one). At least
	// MinCompactTokens.
	CompactAt int64 `json:"compact_at"`
	// IdleCompactAt has a Claude Code chat whose context is at least this
	// many tokens compacted before the first message after IdleCompactAfter
	// without a request, when the prompt cache has expired and the whole
	// context would be written anew (agent.IdleCompact); 0 is off.
	IdleCompactAt int64 `json:"idle_compact_at"`
}

// MinCompactTokens is the smallest window Claude Code compacts at.
const MinCompactTokens = 100000

// DefaultIdleCompactAt is Claude Code's own threshold for compacting a
// conversation that sat idle past the prompt cache's hour.
const DefaultIdleCompactAt = 200000

// OpenRouterSettings configures access to the OpenRouter API. Since Socrates
// became a harness, OpenRouter answers nothing: it transcribes what was spoken
// and it writes chat titles. The coding agents bring their own credentials.
type OpenRouterSettings struct {
	APIKey string `json:"api_key"`
	// BaseURL is not a choice the dashboard offers. It exists so that the app
	// can be pointed at a stand in for OpenRouter in its own tests, and it is
	// filled with the real address on every settings document that does not
	// carry one.
	BaseURL         string `json:"base_url"`
	TranscribeModel string `json:"transcribe_model"`
	// CleanupModel rewrites a transcript into the text the person meant to
	// type, when VoiceSettings.Cleanup is on.
	CleanupModel string `json:"cleanup_model"`
	TitleModel   string `json:"title_model"`
	// StatusModel says what a session is doing, from a chat's journal or a
	// Shell's screen. Nothing in the app
	// validates the id: there is no catalogue endpoint left, so it is free
	// text and a model that does not exist is only found out when OpenRouter
	// refuses it.
	StatusModel string `json:"status_model"`
	// HomeModel judges a chat's turn for Home when Outcomes is on. A document
	// from before the chats still carries operator_model, the model of the
	// answer operator that went with the agent terminals; it decodes into
	// nothing and is dropped on the next save.
	HomeModel string `json:"home_model"`
	// Outcomes has the end of every chat's turn judged - complete, partly
	// done, waiting on the person or blocked - with HomeModel. On by
	// default: it sends the chat's last instruction, answer, calls and task
	// list to OpenRouter, and notifications wait for its answer.
	Outcomes bool `json:"outcomes"`
	// ModelsRev is the AssistModelsRev the three text models were last
	// brought up to. Default leaves it at zero: a stored document is decoded
	// over the defaults, and one from before the field must not take the
	// default's revision for its own. A server with no stored document sets
	// it before its first Normalize.
	ModelsRev int `json:"models_rev"`
}

// The languages Socrates speaks. There are two of them and there is no third
// option: no detection, no "whatever the browser thinks". One choice in the
// dashboard decides what every side of the conversation does.
const (
	LanguageEN = "en"
	LanguageDE = "de"

	// DefaultLanguage is what a fresh installation speaks.
	DefaultLanguage = LanguageEN
)

// spokenLanguage is one language the voice pipeline knows by name.
type spokenLanguage struct {
	// Name is the English name of the language, which is what goes into an
	// instruction to a model.
	Name string
}

var spokenLanguages = map[string]spokenLanguage{
	LanguageEN: {Name: "English"},
	LanguageDE: {Name: "German"},
}

// LanguageName is the English name of a language, which is the form a model
// understands in an instruction: "English" or "German".
func LanguageName(code string) string { return spokenLanguages[NormalizeLanguage(code)].Name }

// NormalizeLanguage maps whatever is in the settings document onto one of the
// two languages. A regional tag such as "de-CH" counts as its base language,
// and anything else - an empty field included - becomes the default.
func NormalizeLanguage(code string) string {
	c := strings.ToLower(strings.TrimSpace(code))
	if i := strings.IndexAny(c, "-_"); i > 0 {
		c = c[:i]
	}
	if _, ok := spokenLanguages[c]; ok {
		return c
	}
	return DefaultLanguage
}

// VoiceSettings configures speech to text and text to speech. The recording
// always goes to the transcription model in OpenRouterSettings. Reading an
// answer back is Google Cloud Text-to-Speech, which needs one credential of
// its own - an API key - and picks a voice from the language below.
type VoiceSettings struct {
	// Language is the language Socrates speaks: "en" or "de". One setting
	// drives all three sides of it - which language the transcript is written
	// in, which voice reads the answer out loud, and which language the agent
	// writes that answer in - because a conversation where those three
	// disagree is worse than any of them being wrong alone.
	Language string `json:"language"`

	// STTPrompt is sent with the recording when an audio capable chat model
	// does the transcribing. A dedicated transcription model is given the
	// language instead, which is what it understands.
	STTPrompt string `json:"stt_prompt"`

	// Cleanup has every transcript rewritten by OpenRouterSettings.CleanupModel
	// before it reaches the page: filler words and stutters out, a
	// self-correction ("no wait, ...") applied, punctuation fixed and the
	// vocabulary spelled as written. On by default; when the cleanup fails or
	// is slow, the raw transcript is used.
	Cleanup bool `json:"cleanup"`

	// Vocabulary is the person's own words - names, projects, terms - one per
	// line or separated by commas. The transcriber is given them as a hint and
	// the cleanup spells them exactly like this.
	Vocabulary string `json:"vocabulary"`

	// GoogleAPIKey is the credential for Google Cloud Text-to-Speech. It is
	// stored and handed to the dashboard exactly like the OpenRouter key: the
	// dashboard is already behind the password, and a key it cannot read back
	// is a key nobody can check.
	GoogleAPIKey string `json:"google_api_key"`

	// GoogleVoiceEN and GoogleVoiceDE are the voice names per language. They
	// default to Standard voices, which is the tier with four million
	// characters a month free; a WaveNet, Neural2 or Studio name works here,
	// with a far smaller allowance of its own and a higher price beyond it.
	GoogleVoiceEN string `json:"google_voice_en"`
	GoogleVoiceDE string `json:"google_voice_de"`

	// TTSRate is how fast the answer is read, where 1 is the pace the voice
	// was trained at. It reaches Google as speakingRate, which it accepts
	// between 0.25 and 4.
	TTSRate float64 `json:"tts_rate"`
}

// GoogleVoice is the voice name for a language, falling back to the shipped
// Standard voice when the dashboard left the field empty.
func (v VoiceSettings) GoogleVoice(language string) string {
	name := v.GoogleVoiceEN
	if NormalizeLanguage(language) == LanguageDE {
		name = v.GoogleVoiceDE
	}
	if strings.TrimSpace(name) == "" {
		return googletts.DefaultVoice(language)
	}
	return strings.TrimSpace(name)
}

// WorkspaceSettings decides where a session may work. Root is where a
// "dynamic" session gets its own fresh directory; Presets are Admin's
// Folders, the fixed folders on the server the new-chat sheet offers beside
// the repositories (REPOS.md §4.6); AllowCustom decides whether a path may be
// typed in at all (only through the API, with SOCRATES_FOLDER_CHATS=1),
// because on a machine that is published through a tunnel "anywhere on the
// disk" is a decision and not a default.
type WorkspaceSettings struct {
	Root           string      `json:"root"`
	DefaultHarness string      `json:"default_harness"`
	Presets        []PresetDir `json:"presets"`
	AllowCustom    bool        `json:"allow_custom"`
	// DoneDays is how many days a session filed under done is kept before
	// it is deleted. A done session costs no process, only its files on
	// disk, so the default leaves time to come back to one.
	DoneDays int `json:"done_days"`
}

// DefaultDoneDays is how long a done session is kept, in days.
const DefaultDoneDays = 14

// MaxDoneDays is the longest a done session may be kept: beyond it, done
// would be a second archive rather than a grace period.
const MaxDoneDays = 365

// PresetDir is one of Admin's Folders: a label a person recognises and the
// absolute path it stands for.
type PresetDir struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// TerminalSettings is how the terminal itself behaves - the tmux side of it
// and the xterm.js side, in one place, because to the person changing them
// they are one thing.
//
// There is deliberately no fixed size here. Under the "manual" policy Socrates
// sizes the window to the viewer that owns it, so a fixed size would be a
// setting with nothing to apply it to; the fallback when nobody is connecting
// is a constant.
type TerminalSettings struct {
	// WindowSize is tmux's policy when several browsers watch one session:
	// "manual" (Socrates decides), "latest" (the last one to act) or
	// "largest".
	WindowSize string `json:"window_size"`
	// HistoryLimit is how many lines tmux keeps per pane, Scrollback how many
	// the browser keeps. They are two buffers, and only the first survives a
	// reload.
	HistoryLimit int  `json:"history_limit"`
	Mouse        bool `json:"mouse"`
	ExtendedKeys bool `json:"extended_keys"`
	Scrollback   int  `json:"scrollback"`
	FontSize     int  `json:"font_size"`
	// WebGL renders with the GPU where there is one; the browser falls back on
	// its own when there is not.
	WebGL bool `json:"webgl"`
}

// The tmux window-size policies Socrates offers.
var WindowSizePolicies = []string{"manual", "latest", "largest"}

// The reasoning effort levels. Each agent names its own - Claude Code takes
// low, medium, high, xhigh and max, Codex reports a list per model, OpenCode
// names its effort "variants" per model - and the picker offers exactly what
// the chosen model reports. This list is only what a settings document may
// carry at all; whether a model takes a level is that model's answer.
//
// EffortDefault - the empty string - means "do not say anything about it" and
// leaves the program on whatever it would have chosen for itself.
const (
	EffortDefault = ""
	EffortNone    = "none" // OpenCode's variant that turns reasoning off
	EffortMinimal = "minimal"
	EffortLow     = "low"
	EffortMedium  = "medium"
	EffortHigh    = "high"
	EffortXHigh   = "xhigh"
	EffortMax     = "max"
	EffortUltra   = "ultra"
)

// KnownEfforts is every level above, from least to most.
var KnownEfforts = []string{EffortNone, EffortMinimal, EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax, EffortUltra}

// NormalizeEffort maps whatever is in the settings document onto one of the
// known levels. Anything else - a typo, an empty field - becomes the
// program's own default, which is always safe.
func NormalizeEffort(level string) string {
	level = strings.ToLower(strings.TrimSpace(level))
	for _, known := range KnownEfforts {
		if level == known {
			return known
		}
	}
	return EffortDefault
}

// Default returns a fresh settings document, seeded from the environment where
// that is useful.
func Default() Settings {
	return Settings{
		OpenRouter: OpenRouterSettings{
			APIKey:          os.Getenv("OPENROUTER_API_KEY"),
			BaseURL:         DefaultOpenRouterBaseURL,
			TranscribeModel: DefaultTranscribeModel,
			CleanupModel:    DefaultCleanupModel,
			TitleModel:      DefaultTitleModel,
			StatusModel:     DefaultStatusModel,
			HomeModel:       DefaultHomeModel,
			Outcomes:        true,
		},
		Voice: VoiceSettings{
			Language:      DefaultLanguage,
			STTPrompt:     "Transcribe the spoken audio verbatim. Reply with the transcript only, no commentary, no quotes.",
			Cleanup:       true,
			GoogleAPIKey:  os.Getenv("GOOGLE_TTS_API_KEY"),
			GoogleVoiceEN: googletts.DefaultVoiceEN,
			GoogleVoiceDE: googletts.DefaultVoiceDE,
			TTSRate:       1,
		},
		Workspace: WorkspaceSettings{
			Root:           DefaultWorkspaceRoot(),
			DefaultHarness: HarnessClaude,
			AllowCustom:    true,
			DoneDays:       DefaultDoneDays,
		},
		Terminal: TerminalSettings{
			WindowSize:   "manual",
			HistoryLimit: 20000,
			Mouse:        true,
			Scrollback:   2000,
			FontSize:     14,
			WebGL:        true,
		},
		Harnesses: DefaultHarnesses(),
		Chats: ChatSettings{ParkAfterMinutes: DefaultParkAfterMinutes, TestEvidenceMB: DefaultTestEvidenceMB,
			IdleCompactAt: DefaultIdleCompactAt},
	}
}

// Normalize fills in empty fields with their defaults so that a partially
// written settings document from the admin UI never breaks the server.
func (s *Settings) Normalize() {
	d := Default()
	if strings.TrimSpace(s.OpenRouter.BaseURL) == "" {
		s.OpenRouter.BaseURL = d.OpenRouter.BaseURL
	}
	s.OpenRouter.BaseURL = strings.TrimRight(strings.TrimSpace(s.OpenRouter.BaseURL), "/")
	if strings.TrimSpace(s.OpenRouter.TranscribeModel) == "" {
		s.OpenRouter.TranscribeModel = d.OpenRouter.TranscribeModel
	}
	if s.OpenRouter.ModelsRev < 1 {
		s.OpenRouter.TitleModel = d.OpenRouter.TitleModel
		s.OpenRouter.StatusModel = d.OpenRouter.StatusModel
		s.OpenRouter.HomeModel = d.OpenRouter.HomeModel
	}
	if s.OpenRouter.ModelsRev < 2 {
		s.OpenRouter.Outcomes = true
	}
	if s.OpenRouter.ModelsRev < 3 {
		s.Voice.Cleanup = true
		if strings.TrimSpace(s.OpenRouter.TranscribeModel) == retiredTranscribeModel {
			s.OpenRouter.TranscribeModel = d.OpenRouter.TranscribeModel
		}
	}
	s.OpenRouter.ModelsRev = AssistModelsRev
	// There is no chat model left to fall back to: OpenRouter writes titles and
	// nothing else, so an empty field takes the shipped title model.
	if strings.TrimSpace(s.OpenRouter.TitleModel) == "" {
		s.OpenRouter.TitleModel = d.OpenRouter.TitleModel
	}
	// The model the Status button uses. An empty field is a form that was
	// never filled in, not a request for no model: without one the button
	// would answer "pick a model" on a fresh install, which is a setup step
	// nobody asked for.
	if strings.TrimSpace(s.OpenRouter.StatusModel) == "" {
		s.OpenRouter.StatusModel = d.OpenRouter.StatusModel
	}
	// The same for the judge of a chat's turn: it works wherever there is a
	// key, so it may not need a model picked first.
	if strings.TrimSpace(s.OpenRouter.HomeModel) == "" {
		s.OpenRouter.HomeModel = d.OpenRouter.HomeModel
	}
	// And for the cleanup of a transcript: whether it runs is Voice.Cleanup,
	// an empty model is a form that was never filled in.
	if strings.TrimSpace(s.OpenRouter.CleanupModel) == "" {
		s.OpenRouter.CleanupModel = d.OpenRouter.CleanupModel
	}
	if s.Chats.ParkAfterMinutes <= 0 {
		s.Chats.ParkAfterMinutes = DefaultParkAfterMinutes
	}
	if s.Chats.TestEvidenceMB <= 0 {
		s.Chats.TestEvidenceMB = DefaultTestEvidenceMB
	}
	s.Chats.CompactAt = compactTokens(s.Chats.CompactAt)
	s.Chats.IdleCompactAt = compactTokens(s.Chats.IdleCompactAt)
	s.Voice.Language = NormalizeLanguage(s.Voice.Language)
	if strings.TrimSpace(s.Voice.STTPrompt) == "" {
		s.Voice.STTPrompt = d.Voice.STTPrompt
	}
	s.Voice.GoogleAPIKey = strings.TrimSpace(s.Voice.GoogleAPIKey)
	if strings.TrimSpace(s.Voice.GoogleVoiceEN) == "" {
		s.Voice.GoogleVoiceEN = d.Voice.GoogleVoiceEN
	}
	if strings.TrimSpace(s.Voice.GoogleVoiceDE) == "" {
		s.Voice.GoogleVoiceDE = d.Voice.GoogleVoiceDE
	}
	s.Voice.GoogleVoiceEN = strings.TrimSpace(s.Voice.GoogleVoiceEN)
	s.Voice.GoogleVoiceDE = strings.TrimSpace(s.Voice.GoogleVoiceDE)
	// A rate of zero is a field the admin form left behind, and a negative one
	// is nothing at all; outside Google's range it would be a refused request.
	s.Voice.TTSRate = googletts.ClampRate(s.Voice.TTSRate)
	s.normalizeWorkspace(d)
	s.normalizeTerminal(d)
	s.Harnesses.normalize()
	s.MCP.normalize()
	s.GitHub.normalize()
}

// normalizeWorkspace keeps the two facts a session is created from usable: a
// root it can always fall back to, and a default harness that exists. A preset
// with no path is dropped, and one with no label is named after its path, so
// the picker never shows a blank row.
func (s *Settings) normalizeWorkspace(d Settings) {
	if strings.TrimSpace(s.Workspace.Root) == "" {
		s.Workspace.Root = d.Workspace.Root
	}
	s.Workspace.Root = strings.TrimSpace(s.Workspace.Root)
	if s.Workspace.DoneDays <= 0 {
		s.Workspace.DoneDays = DefaultDoneDays
	}
	s.Workspace.DoneDays = min(s.Workspace.DoneDays, MaxDoneDays)
	if !IsHarness(s.Workspace.DefaultHarness) {
		s.Workspace.DefaultHarness = d.Workspace.DefaultHarness
	}
	var presets []PresetDir
	seen := map[string]bool{}
	for _, p := range s.Workspace.Presets {
		path := strings.TrimSpace(p.Path)
		// A trailing slash is the same folder: the sheet and the sidebar
		// compare the path as the server stores a chat's.
		if filepath.IsAbs(path) {
			path = filepath.Clean(path)
		}
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		label := strings.TrimSpace(p.Label)
		if label == "" {
			label = filepath.Base(path)
		}
		presets = append(presets, PresetDir{Label: label, Path: path})
	}
	s.Workspace.Presets = presets
}

// normalizeTerminal replaces the sizes an empty form leaves behind. A zero
// scrollback or a zero font size is a field that was never filled in, not a
// terminal somebody wants.
func (s *Settings) normalizeTerminal(d Settings) {
	s.Terminal.WindowSize = oneOf(s.Terminal.WindowSize, WindowSizePolicies, d.Terminal.WindowSize)
	if s.Terminal.HistoryLimit < 100 {
		s.Terminal.HistoryLimit = d.Terminal.HistoryLimit
	}
	if s.Terminal.Scrollback < 100 {
		s.Terminal.Scrollback = d.Terminal.Scrollback
	}
	if s.Terminal.FontSize < 8 || s.Terminal.FontSize > 40 {
		s.Terminal.FontSize = d.Terminal.FontSize
	}
}

// Validate reports what is wrong with a settings document that Normalize
// cannot put right on its own. Normalize is total by design - it always
// produces a usable document - so this is where a person's typing is refused
// instead of quietly discarded, and it is what the dashboard answers 400 with.
//
// Call it after Normalize: the two together are what saving a document means.
func (s *Settings) Validate() error {
	if err := s.Harnesses.validate(); err != nil {
		return err
	}
	return s.MCP.validate()
}

// Slug turns arbitrary text into a safe identifier.
func Slug(in string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(in)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
				b.WriteRune('-')
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// DefaultDataDir is where scripts/install.sh puts the data directory, and the
// only place it is without being asked for: a home-directory fallback would
// be a second answer to the one question every script and page relies on.
const DefaultDataDir = "/var/lib/socrates"

// inUse is the data directory this process was started on, once main has
// read -data (UseDataDir).
var inUse string

// UseDataDir makes dir the data directory DataDir answers with, so that what
// is derived from it - the default workspace root - follows a -data the
// environment does not name: a trial `socrates -data /tmp/x` would otherwise
// put its Shells' folders under /var/lib/socrates. main calls it once, before
// anything reads a default.
func UseDataDir(dir string) { inUse = dir }

// DataDir is the directory that holds the database and the workspaces.
func DataDir() string {
	if inUse != "" {
		return inUse
	}
	if v := strings.TrimSpace(os.Getenv("SOCRATES_DATA_DIR")); v != "" {
		return v
	}
	return DefaultDataDir
}

// DefaultWorkspaceRoot is where a session with a dynamic working directory
// gets one.
func DefaultWorkspaceRoot() string {
	if v := strings.TrimSpace(os.Getenv("SOCRATES_WORKSPACE_ROOT")); v != "" {
		return v
	}
	return filepath.Join(DataDir(), "workspaces")
}

// compactTokens is a compaction threshold as Claude Code takes it: 0 for
// none, else at least MinCompactTokens.
func compactTokens(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return max(n, MinCompactTokens)
}
