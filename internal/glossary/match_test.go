package glossary

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func hintsOf(v *Vocabulary, text string) []string {
	var out []string
	for _, h := range v.Match(text) {
		out = append(out, h.Heard+" → "+h.Term)
	}
	return out
}

// A name written as it was heard is found again, however far down the list
// it is; the longest run of words wins; spoken punctuation is dropped.
func TestMatchFindsNamesWrittenAsHeard(t *testing.T) {
	all := []string{"chatview", "make ds-check", "ds-check", "dictation.go", "keybar", "ask_user", "GPT-6.2-Sol",
		"Z-Dash", "OpenRouter", "e2e/run.mjs"}
	v := NewVocabulary([]string{"OpenRouter"}, all)
	for text, want := range map[string][]string{
		"Schau mal im Chat View nach":                 {"Chat View → chatview"},
		"lass danach make DS check laufen":            {"make DS check → make ds-check"},
		"und dann DS Check":                           {"DS Check → ds-check"},
		"steht in Dictation Punkt Go im Server":       {"Dictation Punkt Go → dictation.go"},
		"the file dictation dot go":                   {"dictation dot go → dictation.go"},
		"die Key-Bar ist zu hoch, und die Key Bar":    {"Key-Bar → keybar"},
		"das Tool Ask User, also ask underscore user": {"Ask User → ask_user"},
		"nimm GPT 6.2 Sol":                            {"GPT 6.2 Sol → GPT-6.2-Sol"},
		"mit Open Router.":                            {"Open Router → OpenRouter"},
		"e2e run mjs starten":                         {"e2e run mjs → e2e/run.mjs"},
	} {
		if got := hintsOf(v, text); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// What is written right already, or only differs in case, is no hint;
// short words and words that only begin a name are not matched; a sentence
// of ordinary words gives nothing.
func TestMatchLeavesTheRestAlone(t *testing.T) {
	v := NewVocabulary(nil, []string{"chatview", "OpenRouter", "store", "Code", "ab", "dictation.go", "Datei",
		"Gemini 4 Neon", "gemini-4-neon"})
	for _, text := range []string{
		"nimm Gemini 4 Neon dafür",
		"im chatview und mit OpenRouter",
		"im Chatview und mit openrouter",
		"der Code liegt im store",
		"a b und ab",
		"chat ist offen und view auch",
		"die Datei dictation",
		"Punkt Punkt Punkt",
		"",
		"   ",
	} {
		if got := hintsOf(v, text); len(got) != 0 {
			t.Errorf("%q: %v", text, got)
		}
	}
	var none *Vocabulary
	if none.Match("Chat View") != nil || none.Words() != nil {
		t.Error("no vocabulary has hints")
	}
}

// One transcript is given a handful of hints at most, each term once.
func TestMatchIsBounded(t *testing.T) {
	var all []string
	var text []string
	for i := 0; i < 40; i++ {
		all = append(all, fmt.Sprintf("thing%dname", i))
		text = append(text, fmt.Sprintf("Thing %d Name", i))
	}
	v := NewVocabulary(nil, all)
	if got := v.Match(strings.Join(text, " und ") + " " + strings.Join(text, " ")); len(got) != maxHints {
		t.Errorf("%d hints, want %d", len(got), maxHints)
	}
	if got := hintsOf(v, "Thing 1 Name und Thing 1 Name"); len(got) != 1 {
		t.Errorf("a term twice: %v", got)
	}
}

// Matching a transcript never fails, whatever it holds.
func FuzzMatch(f *testing.F) {
	v := NewVocabulary([]string{"chatview"}, []string{"make ds-check", "dictation.go", "Ünïcödé-Ding"})
	for _, seed := range []string{"Chat View", "make DS check", "Punkt", "\xff\xfe", "ünïcödé ding", strings.Repeat("a ", 200)} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if got := v.Match(text); len(got) > maxHints {
			t.Errorf("%d hints", len(got))
		}
	})
}
