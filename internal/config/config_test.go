package config

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNormalizeFillsDefaults(t *testing.T) {
	s := Settings{}
	s.Normalize()
	if s.OpenRouter.BaseURL != DefaultOpenRouterBaseURL {
		t.Errorf("base url = %q", s.OpenRouter.BaseURL)
	}
	// OpenRouter transcribes and writes titles and does nothing else, so the
	// two models it still has are the two that must always be filled in.
	if s.OpenRouter.TranscribeModel != DefaultTranscribeModel {
		t.Errorf("transcribe model = %q", s.OpenRouter.TranscribeModel)
	}
	if s.OpenRouter.TitleModel != DefaultTitleModel {
		t.Errorf("title model = %q", s.OpenRouter.TitleModel)
	}
	if s.Workspace.Root == "" {
		t.Error("workspace root was left empty")
	}
	if s.Workspace.DefaultHarness != HarnessClaude || !IsHarness(s.Workspace.DefaultHarness) {
		t.Errorf("default harness = %q", s.Workspace.DefaultHarness)
	}
	// A terminal with no scrollback and no font size is a form that was never
	// filled in, not a terminal anybody wants.
	if s.Terminal.WindowSize != "manual" || s.Terminal.Scrollback == 0 || s.Terminal.FontSize == 0 || s.Terminal.HistoryLimit == 0 {
		t.Errorf("terminal defaults = %#v", s.Terminal)
	}
	// Reading an answer out loud takes no configuration at all now, so the
	// voice section is a language and a pace and nothing else.
	if s.Voice.Language != DefaultLanguage || s.Voice.TTSRate != 1 {
		t.Errorf("voice defaults = %#v", s.Voice)
	}
}

// The default workspace root is under the data directory the process was
// started on, -data included, unless SOCRATES_WORKSPACE_ROOT names one.
func TestTheWorkspaceRootFollowsTheDataDirectory(t *testing.T) {
	t.Setenv("SOCRATES_WORKSPACE_ROOT", "")
	t.Setenv("SOCRATES_DATA_DIR", "/srv/from-the-environment")
	t.Cleanup(func() { UseDataDir("") })
	if got := Default().Workspace.Root; got != filepath.Join("/srv/from-the-environment", "workspaces") {
		t.Fatalf("without -data the root is %q", got)
	}
	UseDataDir("/tmp/trial")
	if got := Default().Workspace.Root; got != filepath.Join("/tmp/trial", "workspaces") {
		t.Fatalf("with -data /tmp/trial the root is %q", got)
	}
	t.Setenv("SOCRATES_WORKSPACE_ROOT", "/srv/work")
	if got := Default().Workspace.Root; got != "/srv/work" {
		t.Fatalf("with SOCRATES_WORKSPACE_ROOT the root is %q", got)
	}
}

// A fresh installation offers all four session kinds. Whether one of them is
// actually on this machine is not a setting - discovery reports that - so the
// default is on and the dashboard is where it is switched off.
func TestHarnessesDefaultToEnabled(t *testing.T) {
	s := Default()
	for _, id := range KnownHarnesses {
		entry, ok := s.Harnesses.Entry(id)
		if !ok {
			t.Fatalf("%s is not a known harness", id)
		}
		if !entry.Enabled {
			t.Errorf("%s is off by default", id)
		}
		if entry.Binary != "" || len(entry.Models) != 0 {
			t.Errorf("%s ships with an override: %#v", id, entry)
		}
	}
	if _, ok := s.Harnesses.Entry("invented"); ok {
		t.Error("a harness nobody ships was reported as known")
	}
	// What used to be a page of terminal switches is now fixed policy in the
	// launchers, so a fresh document says nothing about a model or an effort
	// either: a session that was started without a choice of its own gets the
	// program's own default.
	if s.Harnesses.Claude.DefaultModel != "" || s.Harnesses.Claude.DefaultEffort != "" ||
		s.Harnesses.Codex.DefaultModel != "" || s.Harnesses.Codex.DefaultEffort != "" ||
		s.Harnesses.OpenCode.DefaultModel != "" {
		t.Errorf("a fresh installation ships with a model or an effort: %#v", s.Harnesses)
	}
}

// Normalize only tidies the harness section - it does not fill it in. An
// upgraded installation keeps its switches anyway, because the server decodes
// its stored document into config.Default() rather than into a zero value.
func TestHarnessNormalizeTidiesWithoutFillingIn(t *testing.T) {
	var s Settings
	s.Normalize()
	if s.Harnesses.Claude.Enabled {
		t.Error("Normalize turned a switch on by itself")
	}
	s.Harnesses.Claude.Binary = "  /usr/local/bin/claude  "
	s.Harnesses.Claude.DefaultModel = "  sonnet  "
	s.Normalize()
	if s.Harnesses.Claude.Binary != "/usr/local/bin/claude" {
		t.Errorf("binary was not trimmed: %q", s.Harnesses.Claude.Binary)
	}
	if s.Harnesses.Claude.DefaultModel != "sonnet" {
		t.Errorf("model was not trimmed: %q", s.Harnesses.Claude.DefaultModel)
	}
}

// A stored document written before the dashboard was cut back is read without
// complaint: the settings that are now fixed policy decode into nothing at
// all, and what is left of the harness section survives untouched.
func TestOldHarnessKeysAreIgnored(t *testing.T) {
	old := []byte(`{"harnesses":{"claude":{"enabled":true,"binary":"/opt/claude",
		"default_model":"sonnet","default_effort":"high","permission_mode":"plan",
		"skip_permissions":"force","remote_control":true,"extra_args":["--verbose"],
		"extra_env":["FOO=bar"],"settings_overrides":"{not json"},
		"codex":{"enabled":true,"sandbox":"danger-full-access","approval":"never",
		"remote_addr":"ws://example.test","config_overrides":["not-an-assignment"]},
		"opencode":{"enabled":true,"auto":true,"permission_json":"[","tui_theme":"nord"},
		"shell":{"enabled":true,"login":false}}}`)
	s := Default()
	if err := json.Unmarshal(old, &s); err != nil {
		t.Fatalf("an old document would not decode: %v", err)
	}
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatalf("an old document was refused: %v", err)
	}
	if s.Harnesses.Claude.Binary != "/opt/claude" || s.Harnesses.Claude.DefaultModel != "sonnet" ||
		s.Harnesses.Claude.DefaultEffort != "high" {
		t.Errorf("the settings that are still settings were lost: %#v", s.Harnesses.Claude)
	}
	if !s.Harnesses.Shell.Enabled || !s.Harnesses.OpenCode.Enabled {
		t.Errorf("a harness was turned off by the migration: %#v", s.Harnesses)
	}
}

// The closed lists in the dashboard are only closed if the server says so too:
// the API takes whatever is sent to it.
func TestHarnessClosedListsFallBack(t *testing.T) {
	s := Default()
	s.Harnesses.Codex.DefaultEffort = "ludicrous"
	s.Harnesses.Claude.DefaultEffort = "ludicrous"
	s.Terminal.WindowSize = "whatever"
	s.Normalize()
	// Codex does not validate the effort itself, so a typo would reach the
	// model as configuration and be quietly ignored.
	if s.Harnesses.Codex.DefaultEffort != "" {
		t.Errorf("codex effort = %q", s.Harnesses.Codex.DefaultEffort)
	}
	if s.Harnesses.Claude.DefaultEffort != "" {
		t.Errorf("claude effort = %q", s.Harnesses.Claude.DefaultEffort)
	}
	if s.Terminal.WindowSize != "manual" {
		t.Errorf("window size = %q", s.Terminal.WindowSize)
	}
}

// A preset with no path is not a place; one with no label is named after the
// directory it points at, so the picker never shows a blank row.
func TestWorkspacePresetsAreTidied(t *testing.T) {
	s := Default()
	s.Workspace.Presets = []PresetDir{
		{Path: " /srv/socrates "},
		{Label: "  ", Path: ""},
		{Label: "Repo", Path: "/srv/repo"},
		{Label: "Again", Path: "/srv/repo"},
	}
	s.Normalize()
	if len(s.Workspace.Presets) != 2 {
		t.Fatalf("presets = %#v", s.Workspace.Presets)
	}
	if s.Workspace.Presets[0] != (PresetDir{Label: "socrates", Path: "/srv/socrates"}) {
		t.Errorf("first preset = %#v", s.Workspace.Presets[0])
	}
	if s.Workspace.Presets[1].Label != "Repo" {
		t.Errorf("second preset = %#v", s.Workspace.Presets[1])
	}
}

func TestNormalizeTrimsBaseURL(t *testing.T) {
	s := Settings{}
	s.OpenRouter.BaseURL = "https://example.com/v1/"
	s.Normalize()
	if s.OpenRouter.BaseURL != "https://example.com/v1" {
		t.Errorf("base url = %q", s.OpenRouter.BaseURL)
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Claude Code":  "claude-code",
		"  Weird__ID ": "weird-id",
		"???":          "",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

// A done session is kept for the default when nothing was chosen, and never
// for longer than MaxDoneDays.
func TestNormalizeDoneDays(t *testing.T) {
	for _, tc := range []struct{ in, want int }{
		{0, DefaultDoneDays}, {-3, DefaultDoneDays}, {1, 1}, {30, 30}, {10000, MaxDoneDays},
	} {
		s := Settings{Workspace: WorkspaceSettings{DoneDays: tc.in}}
		s.Normalize()
		if s.Workspace.DoneDays != tc.want {
			t.Fatalf("done_days %d normalized to %d, want %d", tc.in, s.Workspace.DoneDays, tc.want)
		}
	}
	if Default().Workspace.DoneDays != DefaultDoneDays {
		t.Fatalf("the default document keeps done sessions %d days", Default().Workspace.DoneDays)
	}
}

func TestNormalizeDefaultsTheLanguage(t *testing.T) {
	s := Settings{}
	s.Normalize()
	if s.Voice.Language != DefaultLanguage {
		t.Fatalf("language = %q", s.Voice.Language)
	}
	if LanguageName(s.Voice.Language) != "English" {
		t.Fatalf("default = %q", LanguageName(s.Voice.Language))
	}
}

// There are two languages and no third state, so everything else has to land
// on one of them.
func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]string{
		"de":       LanguageDE,
		"DE":       LanguageDE,
		" de-CH ":  LanguageDE,
		"de_DE":    LanguageDE,
		"en":       LanguageEN,
		"en-GB":    LanguageEN,
		"":         DefaultLanguage,
		"fr":       DefaultLanguage,
		"deutsch":  DefaultLanguage,
		"-":        DefaultLanguage,
		"nonsense": DefaultLanguage,
	}
	for in, want := range cases {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
		// Every language a settings document can hold has a name, because it
		// goes out to a model unchecked.
		if LanguageName(in) == "" {
			t.Errorf("%q has no name", in)
		}
	}
}

// The model short list keeps the order a person arranged, drops repeats and
// blanks, and maps every effort onto a level the harnesses understand.
func TestModelPicksAreNormalized(t *testing.T) {
	var s Settings
	s.Normalize()
	s.Harnesses.OpenCode.Models = []ModelPick{
		{ID: " openai|gpt-5.6 ", Effort: "HIGH"},
		{ID: "", Effort: "low"},
		{ID: "opencode|big-pickle", Effort: "bogus"},
		{ID: "openai|gpt-5.6", Effort: "low"},
	}
	s.Normalize()
	got := s.Harnesses.OpenCode.Models
	if len(got) != 2 {
		t.Fatalf("picks = %#v", got)
	}
	if got[0] != (ModelPick{ID: "openai|gpt-5.6", Effort: EffortHigh}) {
		t.Errorf("first pick = %#v", got[0])
	}
	if got[1] != (ModelPick{ID: "opencode|big-pickle", Effort: EffortDefault}) {
		t.Errorf("second pick = %#v", got[1])
	}
	if s.Harnesses.Claude.Models != nil {
		t.Errorf("an empty list became %#v", s.Harnesses.Claude.Models)
	}
}

// A favourite's instructions are kept trimmed and cut to the most a
// command line takes, on a character's edge, and only the favourites with
// some are handed to a chat.
func TestModelInstructionsAreNormalized(t *testing.T) {
	var s Settings
	s.Harnesses.Claude.Models = []ModelPick{
		{ID: "opus", Instructions: "  Plan before you edit.\n\n "},
		{ID: "haiku"},
		{ID: "sonnet", Instructions: strings.Repeat("ä", MaxModelInstructions)},
	}
	s.Normalize()
	got := s.Harnesses.Claude.Models
	if got[0].Instructions != "Plan before you edit." {
		t.Errorf("instructions = %q", got[0].Instructions)
	}
	if long := got[2].Instructions; len(long) != MaxModelInstructions || !utf8.ValidString(long) {
		t.Errorf("long instructions are %d bytes, valid UTF-8 %v", len(long), utf8.ValidString(long))
	}
	notes := s.Harnesses.ModelInstructions(HarnessClaude)
	if len(notes) != 2 || notes["opus"] != "Plan before you edit." || notes["haiku"] != "" {
		t.Errorf("handed to a chat: %q", notes)
	}
	if s.Harnesses.ModelInstructions(HarnessCodex) != nil {
		t.Error("a harness without instructions has some")
	}
}

// There is nothing left in the harness section for a person to type wrong.
// Every field is a switch, a path, a model id or a value Normalize closes onto
// a known list, so a fresh document and a filled-in one both validate.
func TestHarnessSettingsAlwaysValidate(t *testing.T) {
	s := Default()
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Fatalf("a fresh installation does not validate: %v", err)
	}
	s.Harnesses.Claude.Binary = "/usr/local/bin/claude"
	s.Harnesses.Claude.DefaultModel = "sonnet"
	s.Harnesses.Claude.DefaultEffort = "high"
	s.Harnesses.Codex.DefaultEffort = "xhigh"
	s.Harnesses.OpenCode.DefaultModel = "anthropic/claude-sonnet-4-5"
	s.Normalize()
	if err := s.Validate(); err != nil {
		t.Errorf("a filled-in document was refused: %v", err)
	}
}

// The Status button, the namer and the judge of a chat's turn each pick their
// own model, and none may be left without one: an empty field is a form
// nobody filled in, and a button that answers "pick a model first" is a setup
// step nobody asked for.
func TestAssistModelsAreDefaulted(t *testing.T) {
	s := Settings{}
	s.Normalize()
	if s.OpenRouter.StatusModel != DefaultStatusModel {
		t.Errorf("status model = %q", s.OpenRouter.StatusModel)
	}
	if s.OpenRouter.TitleModel != DefaultTitleModel {
		t.Errorf("title model = %q", s.OpenRouter.TitleModel)
	}
	if s.OpenRouter.HomeModel != "anthropic/claude-haiku-5.5" {
		t.Errorf("home model = %q", s.OpenRouter.HomeModel)
	}
	if d := Default(); d.OpenRouter.HomeModel != DefaultHomeModel {
		t.Errorf("a fresh document is not seeded with them: %#v", d.OpenRouter)
	}

	// A model chosen under the current revision is kept.
	s = Settings{}
	s.OpenRouter.StatusModel, s.OpenRouter.TitleModel = "someone/cheap", "someone/quick"
	s.OpenRouter.HomeModel = "someone/glance"
	s.OpenRouter.ModelsRev = AssistModelsRev
	s.Normalize()
	if s.OpenRouter.StatusModel != "someone/cheap" || s.OpenRouter.TitleModel != "someone/quick" ||
		s.OpenRouter.HomeModel != "someone/glance" {
		t.Errorf("a chosen model was replaced: %#v", s.OpenRouter)
	}
}

// A document saved before the text models moved to Haiku has them replaced
// once, whatever was picked: the stored document is decoded over the
// defaults, as the server does it, and carries no revision of its own.
func TestOlderTextModelsMoveToTheAssistModelOnce(t *testing.T) {
	s := Default()
	if err := json.Unmarshal([]byte(`{"openrouter":{"title_model":"z-ai/glm-5.3-flash",`+
		`"status_model":"z-ai/glm-5.3-flash","home_model":"google/gemini-3.5-flash",`+
		`"transcribe_model":"openai/gpt-transcribe"}}`), &s); err != nil {
		t.Fatal(err)
	}
	s.Normalize()
	o := s.OpenRouter
	if o.TitleModel != DefaultAssistModel || o.StatusModel != DefaultAssistModel || o.HomeModel != DefaultAssistModel {
		t.Fatalf("the text models were not moved: %#v", o)
	}
	if o.TranscribeModel != "openai/gpt-transcribe" || o.ModelsRev != AssistModelsRev {
		t.Fatalf("transcription is not a text model, and the revision is kept: %#v", o)
	}
	if !o.Outcomes {
		t.Fatalf("an older document does not have the outcomes turned on: %#v", o)
	}
	o.Outcomes = false
	o.TitleModel = "someone/quick"
	s.OpenRouter = o
	s.Normalize()
	if s.OpenRouter.TitleModel != "someone/quick" || s.OpenRouter.Outcomes {
		t.Fatalf("a choice made after the move was replaced: %#v", s.OpenRouter)
	}
}

// The dashboard's Default model and Default effort are each agent's own, and
// a program that has none of them says so with nothing.
func TestHarnessDefaultsAreEachAgentsOwn(t *testing.T) {
	h := DefaultHarnesses()
	h.Claude.DefaultModel, h.Claude.DefaultEffort = "opus", "high"
	h.Codex.DefaultModel, h.Codex.DefaultEffort = "gpt-5.6-terra", "xhigh"
	h.OpenCode.DefaultModel = "anthropic/claude-sonnet-4-5"
	for _, tc := range []struct{ id, model, effort string }{
		{HarnessClaude, "opus", "high"},
		{HarnessCodex, "gpt-5.6-terra", "xhigh"},
		{HarnessOpenCode, "anthropic/claude-sonnet-4-5", ""},
		{HarnessShell, "", ""},
		{"fake", "", ""},
	} {
		if model, effort := h.Defaults(tc.id); model != tc.model || effort != tc.effort {
			t.Errorf("%s: %q %q, want %q %q", tc.id, model, effort, tc.model, tc.effort)
		}
	}
}

// A compaction threshold is Claude Code's own (0) or at least its smallest
// window; idle compaction is on from 200,000 tokens unless switched off.
func TestCompactionThresholds(t *testing.T) {
	if d := Default(); d.Chats.CompactAt != 0 || d.Chats.IdleCompactAt != DefaultIdleCompactAt {
		t.Fatalf("defaults: %+v", d.Chats)
	}
	s := Default()
	s.Chats.CompactAt, s.Chats.IdleCompactAt = 5000, -1
	s.Normalize()
	if s.Chats.CompactAt != MinCompactTokens || s.Chats.IdleCompactAt != 0 {
		t.Fatalf("normalized: %+v", s.Chats)
	}
}

// A document from before revision 3 has the cleanup of dictation turned on
// and the retired transcription model replaced, once; a model picked by hand
// stays, and so does a cleanup turned off afterwards.
func TestRevisionThreeTurnsCleanupOnAndRetiresTheOldTranscriber(t *testing.T) {
	s := Default()
	if err := json.Unmarshal([]byte(`{"openrouter":{"models_rev":2,"outcomes":true,`+
		`"transcribe_model":"google/gemini-2.5-flash"},"voice":{"language":"de"}}`), &s); err != nil {
		t.Fatal(err)
	}
	s.Voice.Cleanup = false // what a stored document without the field decodes to
	s.OpenRouter.CleanupModel = ""
	s.Normalize()
	if !s.Voice.Cleanup || s.OpenRouter.TranscribeModel != DefaultTranscribeModel ||
		s.OpenRouter.CleanupModel != DefaultCleanupModel {
		t.Fatalf("revision 3 was not applied: voice %#v, openrouter %#v", s.Voice, s.OpenRouter)
	}
	s.Voice.Cleanup = false
	s.Normalize()
	if s.Voice.Cleanup {
		t.Fatal("a cleanup turned off after the move was turned back on")
	}

	picked := Default()
	if err := json.Unmarshal([]byte(`{"openrouter":{"models_rev":2,"transcribe_model":"openai/whisper-large-v3-turbo"}}`), &picked); err != nil {
		t.Fatal(err)
	}
	picked.Normalize()
	if picked.OpenRouter.TranscribeModel != "openai/whisper-large-v3-turbo" {
		t.Fatalf("a transcription model picked by hand was replaced: %q", picked.OpenRouter.TranscribeModel)
	}
}
