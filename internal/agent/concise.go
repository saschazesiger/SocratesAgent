package agent

// Short replies (Admin → Workspace, config.ChatSettings.Concise;
// HARNESS-POLICY.md, "Short replies"): the agent leads with the result and
// leaves out preamble and the narration of its steps, the work as thorough as
// ever. Claude Code has this as its built-in "Concise" output style and gets
// that (outputStyle in --settings) with ConciseScope after it; Codex and
// OpenCode have nothing of the kind and get ConciseGuidance in their own
// instructions.

// ConciseScope keeps short replies to the chat's messages: what the person
// reads without the chat in front of them stays complete.
const ConciseScope = "Short replies apply to your messages in the chat. A question you ask (its context, steps " +
	"and options), the summary that ends a turn, and the files and pages you write keep everything they need."

// ConciseGuidance is the rule for an agent whose CLI has no concise style of
// its own.
const ConciseGuidance = "Reply style: concise. Keep your messages to the person short and direct while doing " +
	"the work just as thoroughly: lead with the result, skip preamble and the narration of each step, and keep " +
	"only what the person needs. Still write in full when they ask for an explanation or more detail, and for " +
	"errors, failing tests, security warnings and confirmations before a destructive action. " + ConciseScope

// conciseOn and conciseOff are the notes a running conversation gets when
// the setting changed since its instructions were written (ModelNotes.Switch).
const (
	conciseOn  = "The person turned on short replies. " + ConciseGuidance
	conciseOff = "The person turned off short replies: the concise reply style no longer applies; answer at " +
		"whatever length the message needs."
)

// WithConcise is prompt with ConciseGuidance after it when on.
func WithConcise(prompt string, on bool) string {
	if !on {
		return prompt
	}
	if prompt == "" {
		return ConciseGuidance
	}
	return prompt + "\n\n" + ConciseGuidance
}
