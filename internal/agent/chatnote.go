package agent

import (
	"fmt"
	"strings"
	"time"
)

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
	// Subagent is the subagent whose report it is (the server's
	// subagents.go): Chat is then the subagent's chat; or, on a job a
	// subagent is given, the subagent it is, Chat the chat that started it.
	Subagent string `json:"subagent,omitempty"`
	// Model is the model of the agent that sent it, when it says.
	Model string `json:"model,omitempty"`
	// Job is, on a job a subagent is given, its number: 1 the first, a
	// higher one a follow-up (message_subagent).
	Job int `json:"job,omitempty"`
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

// Post is one quiet update of a recurring task in the chat that made it
// (NoticeTaskPost): what a run posted for the person alone.
type Post struct {
	Seq    int64   `json:"seq"`
	At     int64   `json:"at"`
	Text   string  `json:"text"`
	Sender *Sender `json:"sender,omitempty"`
}

// MaxPosts is how many quiet updates a chat keeps for its agent, and
// maxPostRunes how much of each the note hands it: a task that posts often
// in a chat nobody writes to must not grow the next message without bound.
const (
	MaxPosts     = 10
	maxPostRunes = 2000
)

// PostsNote is what an agent is told, with the next message it is given, of
// the quiet updates its recurring tasks posted meanwhile: its person has
// them, it was not woken for them, and now it knows what they know. Empty
// for no posts.
func PostsNote(posts []Post) string {
	if len(posts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Since your last turn your recurring tasks posted the updates below. Each went straight to your " +
		"person - shown in this chat and sent as a notification - and you were not woken for it. Your person knows " +
		"them: do not repeat them, and act on them only where the message below or what your person asked before " +
		"calls for it.")
	for _, post := range posts {
		who := "A recurring task"
		if s := post.Sender; s != nil && s.Task != "" {
			who = fmt.Sprintf("Recurring task “%s” (id %s)", s.Title, s.Task)
			if s.Run > 0 {
				who = fmt.Sprintf("Run %d of the recurring task “%s” (id %s)", s.Run, s.Title, s.Task)
			}
		}
		text := strings.TrimSpace(post.Text)
		if r := []rune(text); len(r) > maxPostRunes {
			text = string(r[:maxPostRunes]) + "…"
		}
		fmt.Fprintf(&b, "\n\n%s, %s:\n%s", who, time.UnixMilli(post.At).UTC().Format("2006-01-02 15:04 UTC"), text)
	}
	return b.String()
}

// JoinNotes is two notes for the agent as one, either of which may be empty.
func JoinNotes(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n\n" + b
}
