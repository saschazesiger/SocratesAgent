package glossary

import (
	"strings"
	"unicode"
)

// Vocabulary is the words of a folder: the most telling ones, for a prompt,
// and all of them, for finding the ones a transcript contains.
//
// A prompt has room for a few hundred names and a repository has thousands.
// The transcriber writes a name it does not know as the words it heard -
// "Chat View", "make DS check", "dictation Punkt go" - and those come out of
// the transcript as the name again once spaces, case and punctuation are
// ignored. Match finds them, so the cleanup is told about a name the person
// said even when it was too far down the list to be in its prompt.
type Vocabulary struct {
	// Top is the most telling terms, most telling first.
	Top []string
	// index is every term by its squashed form (squash).
	index map[string][]string
}

// Words is the vocabulary's terms for a prompt; none for no vocabulary.
func (v *Vocabulary) Words() []string {
	if v == nil {
		return nil
	}
	return v.Top
}

// With is the vocabulary with words added to what it matches against, for
// names that come from elsewhere: the person's own list, the agents and their
// models. The vocabulary itself is not changed; nil is an empty one.
func (v *Vocabulary) With(words []string) *Vocabulary {
	out := &Vocabulary{index: map[string][]string{}}
	if v != nil {
		out.Top = v.Top
		for key, terms := range v.index {
			out.index[key] = terms
		}
	}
	out.addAll(words)
	return out
}

// NewVocabulary is a vocabulary with top for its prompt and every term of
// all, and of top, to match against.
func NewVocabulary(top, all []string) *Vocabulary {
	v := &Vocabulary{Top: top, index: map[string][]string{}}
	v.addAll(top)
	v.addAll(all)
	return v
}

func (v *Vocabulary) addAll(terms []string) {
	for _, term := range terms {
		key := squash(term)
		if len(key) < minMatch || hasFold(v.index[key], term) || len(v.index[key]) >= 2 {
			continue
		}
		// A new slice: an index shared by With is never appended to.
		v.index[key] = append(append([]string(nil), v.index[key]...), term)
	}
}

// minMatch is the shortest squashed term matched: below it, too many words
// of any sentence are some file's name.
const minMatch = 4

// maxHints caps what one transcript is told: a hint is about the few names
// in a sentence, not a second glossary.
const maxHints = 12

// maxSpan is the most words one name is heard as.
const maxSpan = 5

// Hint is one place in a transcript that is a term of the vocabulary written
// as it was heard.
type Hint struct {
	Heard string // the transcript's words
	Term  string // the term they spell
}

// Match finds the terms a transcript contains, written as heard: a run of up
// to five words that is a term once case, spaces and punctuation are
// ignored, and spoken punctuation ("Punkt", "dot", "Bindestrich", "dash",
// "Unterstrich", "underscore", "slash") is dropped. Words that are one of the
// terms already but for their case are no hint. The longest run wins.
func (v *Vocabulary) Match(text string) []Hint {
	if v == nil || len(v.index) == 0 {
		return nil
	}
	words := strings.Fields(text)
	for i, w := range words {
		words[i] = strings.Trim(w, ".,;:!?\"'()[]{}<>«»„“”‘’")
	}
	var hints []Hint
	seen := map[string]bool{}
	for i := 0; i < len(words) && len(hints) < maxHints; {
		matched := 0
		for n := min(maxSpan, len(words)-i); n >= 1; n-- {
			span := words[i : i+n]
			if spoken[strings.ToLower(span[0])] || spoken[strings.ToLower(span[n-1])] {
				continue
			}
			key := ""
			for _, w := range span {
				if !spoken[strings.ToLower(w)] {
					key += squash(w)
				}
			}
			terms := v.index[key]
			if len(key) < minMatch || len(terms) == 0 {
				continue
			}
			heard := strings.Join(span, " ")
			matched = n
			// Written as one of the terms already: then the others with the
			// same sound are no hint, they are other names ("Gemini 4 Neon"
			// the model's label, "gemini-4-neon" its id).
			if hasFold(terms, heard) {
				break
			}
			for _, term := range terms {
				if seen[term] {
					continue
				}
				seen[term] = true
				hints = append(hints, Hint{Heard: heard, Term: term})
			}
			break
		}
		i += max(matched, 1)
	}
	if len(hints) > maxHints {
		hints = hints[:maxHints]
	}
	return hints
}

// spoken are the words a person says for a punctuation mark in a name.
var spoken = map[string]bool{
	"punkt": true, "dot": true, "bindestrich": true, "strich": true, "minus": true, "dash": true,
	"unterstrich": true, "underscore": true, "slash": true, "schrägstrich": true,
}

// squash is a term as it sounds: lowercase letters and digits only.
func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hasFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
