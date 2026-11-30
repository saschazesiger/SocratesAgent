package agent

import "strings"

// Sender is the chat a user message came from when the agent of another chat
// sent it (chattools send_to_chat), as that chat was called then. A message
// with a Sender is not the person's: the chat shows it as the other agent's.
type Sender struct {
	Chat    string `json:"chat"`
	Title   string `json:"title,omitempty"`
	Harness string `json:"harness,omitempty"`
	// Task is the recurring task whose run sent it (post_task_update): Chat
	// is then the run's chat and Title the task's.
	Task string `json:"task,omitempty"`
	// Run is the number of that run.
	Run int `json:"run,omitempty"`
}

// The tags Socrates' note to the agent is wrapped in (AgentText), so that a
// transcript read back (StripModelNote) shows the message without it.
const (
	agentNoteOpen  = "<socrates-note>"
	agentNoteClose = "</socrates-note>"
)

// AgentText is a user message as its agent is given it: Socrates' notes for
// the agent alone around the text - before it (Message.Note: who sent it,
// which other chats work beside it), and after it (Message.NoteAfter: the
// agent's open questions, read right after the words that may settle them).
// The journal and the chat keep the text without them.
func AgentText(note, text, after string) string {
	if note = strings.TrimSpace(note); note != "" {
		text = WithNote(agentNoteOpen+"\n"+note+"\n"+agentNoteClose, text)
	}
	if after = strings.TrimSpace(after); after != "" {
		text += "\n\n" + agentNoteOpen + "\n" + after + "\n" + agentNoteClose
	}
	return text
}
