package agent

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// A favourite model can carry instructions of the person's own, per harness
// (Admin; config.ModelPick.Instructions): what a chat on that model is to
// be told, and only while it runs on that model. Each adapter gives the agent
// the instructions of the model the chat runs on in the agent's own
// instructions where the CLI takes them anew: Claude Code's system prompt at
// every start, OpenCode's system on every prompt, Codex's developer
// instructions when a thread is started (a thread keeps those for good; a
// resume cannot change them). Where they cannot change - a switch of model
// while Claude Code runs, any change to a Codex thread - the next message
// carries the new instructions in a note (ModelNotes.Switch).

// InstructionsFor is what StartSpec.Instructions holds for model, "" for none.
func (s StartSpec) InstructionsFor(model string) string {
	return strings.TrimSpace(s.Instructions[strings.TrimSpace(model)])
}

// ModelPrompt is the instructions of model as part of an agent's own
// instructions, "" when there are none.
func ModelPrompt(model, text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	return "The person's instructions for " + model + ", the model this chat runs on:\n\n" + text
}

// The tags a note is wrapped in, so that a transcript read back
// (StripModelNote) shows the person's message without it.
const (
	modelNoteOpen  = "<model-instructions>"
	modelNoteClose = "</model-instructions>"
)

// modelNotesFile is where LoadModelNotes keeps, in the adapter's state
// directory, which instructions the conversation has.
const modelNotesFile = "model-instructions.json"

// ModelNotes is which model's instructions an agent has been given.
type ModelNotes struct {
	all  map[string]string
	path string // where they are kept, "" for not at all
	// Model is the model whose instructions the agent has, and Text those
	// instructions, "" for none.
	Model string `json:"model"`
	Text  string `json:"text"`
	// Concise is whether the agent was told to keep its replies short
	// (concise.go), and wantConcise whether the setting asks for that now.
	Concise     bool `json:"concise,omitempty"`
	wantConcise bool
}

// NewModelNotes is the instructions of a CLI that takes its own anew at
// every start (Claude Code): the agent has those of spec.Model, which the
// adapter put into the system prompt.
func NewModelNotes(spec StartSpec) *ModelNotes {
	m := strings.TrimSpace(spec.Model)
	return &ModelNotes{all: spec.Instructions, Model: m, Text: spec.InstructionsFor(m), Concise: spec.Concise, wantConcise: spec.Concise}
}

// LoadModelNotes is the instructions of a CLI whose conversation keeps the
// ones it was started with (Codex), kept in spec.StateDir across starts. A
// resumed conversation has what was kept, none when nothing was (a chat from
// before there were any); a new one gets its own with Fresh. The same holds
// for short replies: a resumed conversation is told of a change in a note.
func LoadModelNotes(spec StartSpec) *ModelNotes {
	n := &ModelNotes{all: spec.Instructions, wantConcise: spec.Concise}
	if spec.StateDir != "" {
		n.path = filepath.Join(spec.StateDir, modelNotesFile)
	}
	if spec.ResumeID != "" && n.path != "" {
		if raw, err := os.ReadFile(n.path); err == nil {
			_ = json.Unmarshal(raw, n)
		}
	}
	return n
}

// Fresh is the part of a new conversation's own instructions the
// instructions of model and the rule for short replies are, "" for none; the
// agent has them from here on.
func (n *ModelNotes) Fresh(model string) string {
	if n == nil {
		return ""
	}
	model = strings.TrimSpace(model)
	n.set(model, strings.TrimSpace(n.all[model]), n.wantConcise)
	return WithConcise(ModelPrompt(n.Model, n.Text), n.Concise)
}

// Switch is the note the next message carries when the chat runs on model:
// the model's instructions, or that the ones the agent has no longer apply,
// and a change to short replies. It is "" when the agent already has what
// applies; a model "" (the CLI's own choice) is no change of model. The agent
// counts as told from here on.
func (n *ModelNotes) Switch(model string) string {
	if n == nil {
		return ""
	}
	model = strings.TrimSpace(model)
	old, oldText := n.Model, n.Text
	text := oldText
	if model != "" {
		text = strings.TrimSpace(n.all[model])
	} else {
		model = old
	}
	concise := n.Concise != n.wantConcise
	n.set(model, text, n.wantConcise)
	var parts []string
	if text != oldText {
		var b strings.Builder
		switch {
		case model != old:
			b.WriteString("This chat now runs on " + model + ".")
			if oldText != "" {
				b.WriteString(" The person's instructions for " + old + " no longer apply.")
			}
			if text != "" {
				b.WriteString(" The person's instructions for " + model + ":\n\n" + text)
			}
		case text != "":
			b.WriteString("The person changed their instructions for " + model + ", the model this chat runs on. " +
				"They are now:\n\n" + text)
		default:
			b.WriteString("The person withdrew their instructions for " + model + ", the model this chat runs on: " +
				"they no longer apply.")
		}
		parts = append(parts, b.String())
	}
	if concise {
		if n.Concise {
			parts = append(parts, conciseOn)
		} else {
			parts = append(parts, conciseOff)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return modelNoteOpen + "\n" + strings.Join(parts, "\n\n") + "\n" + modelNoteClose
}

func (n *ModelNotes) set(model, text string, concise bool) {
	if n.Model == model && n.Text == text && n.Concise == concise {
		return
	}
	n.Model, n.Text, n.Concise = model, text, concise
	if n.path == "" {
		return
	}
	raw, _ := json.Marshal(n)
	err := os.MkdirAll(filepath.Dir(n.path), 0o700)
	if err == nil {
		err = os.WriteFile(n.path, raw, 0o600)
	}
	if err != nil {
		log.Printf("model instructions: %v", err)
	}
}

// WithNote is a message's text with a note before it.
func WithNote(note, text string) string {
	if note == "" {
		return text
	}
	return note + "\n\n" + text
}

// StripModelNote is a user message's text as read back from a CLI's
// transcript, without the notes put around it: an adapter's model
// instructions and Socrates' own note before it, and Socrates' note after it
// (AgentText).
func StripModelNote(text string) string {
	for _, tag := range [][2]string{{modelNoteOpen, modelNoteClose}, {agentNoteOpen, agentNoteClose}} {
		if !strings.HasPrefix(text, tag[0]) {
			continue
		}
		end := strings.Index(text, tag[1])
		if end < 0 {
			return text
		}
		text = strings.TrimLeft(text[end+len(tag[1]):], "\n")
	}
	if trimmed := strings.TrimRight(text, "\n"); strings.HasSuffix(trimmed, agentNoteClose) {
		if at := strings.LastIndex(trimmed, "\n\n"+agentNoteOpen); at >= 0 {
			text = trimmed[:at]
		}
	}
	return text
}
