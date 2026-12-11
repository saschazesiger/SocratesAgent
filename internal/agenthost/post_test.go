//go:build linux

package agenthost

import (
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// A post (OpPost) is a quiet update of a recurring task: the host journals
// it as a notice with the task as its sender, once per client_id, and starts
// no turn. The next message the agent is given carries it in its note, and
// the one after that does not carry it again.
func TestHostJournalsAPostAndHandsItWithTheNextMessage(t *testing.T) {
	r := newRig(t, time.Hour)
	r.launch()
	cl := r.dial(0)
	cl.send("m1", "hello")
	cl.ack("m1", 5*time.Second)
	cl.until(5*time.Second, isType(agent.TypeTurnEnded))

	sender := &agent.Sender{Chat: "c_run", Title: "Qwen watch", Task: "task_1", Run: 2}
	post := Command{Op: OpPost, ClientID: "p1", Text: "**Qwen 4** is out", Sender: sender,
		Notice: agent.NoticeTaskUpdate, Reason: "An update from the recurring task “Qwen watch”.", Note: "for an older host"}
	if err := cl.c.Send(post); err != nil {
		t.Fatal(err)
	}
	first := cl.ack("p1", 5*time.Second)
	if first.Op != OpPost || first.Seq == 0 {
		t.Fatalf("the post's ack: %+v", first)
	}
	delete(cl.acks, "p1")
	if err := cl.c.Send(post); err != nil {
		t.Fatal(err)
	}
	if again := cl.ack("p1", 5*time.Second); !again.Dup || again.Seq != first.Seq {
		t.Fatalf("a repeated post: %+v", again)
	}
	// A post with nobody to be from is refused.
	if err := cl.c.Send(Command{Op: OpPost, ClientID: "p2", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if f := cl.fail("p2", 5*time.Second); f.Code != CodeBadRequest {
		t.Fatalf("a post without its task: %+v", f)
	}

	var posts, turns int
	for _, ev := range r.journal() {
		switch {
		case ev.Type == agent.TypeNotice && ev.Code == agent.NoticeTaskPost:
			posts++
			if ev.Text != "**Qwen 4** is out" || ev.Sender == nil || ev.Sender.Task != "task_1" || ev.Sender.Run != 2 || ev.ClientID != "p1" {
				t.Fatalf("the journaled post: %+v", ev)
			}
		case ev.Type == agent.TypeTurnStarted:
			turns++
		case ev.Type == agent.TypeNotice && ev.Code == agent.NoticeTaskUpdate:
			t.Fatalf("the post was journaled as the send it replaces: %+v", ev)
		}
	}
	if posts != 1 || turns != 1 {
		t.Fatalf("%d posts and %d turns in the journal", posts, turns)
	}

	// A shell line goes without it: a word before it would make it prose.
	cl.send("m-shell", "!ls")
	shell := cl.ack("m-shell", 5*time.Second)
	cl.until(5*time.Second, func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded && ev.Seq > shell.Seq })
	// The next message carries it, before the note the message came with.
	if err := cl.c.Send(Command{Op: OpSend, ClientID: "m2", Text: "and?", Note: "From “API”."}); err != nil {
		t.Fatal(err)
	}
	m2 := cl.ack("m2", 5*time.Second)
	cl.until(5*time.Second, func(ev agent.Event) bool { return ev.Type == agent.TypeTurnEnded && ev.Seq > m2.Seq })
	cl.send("m3", "more")
	cl.ack("m3", 5*time.Second)
	notes := map[string]agent.Event{}
	for _, ev := range r.journal() {
		if ev.Type == agent.TypeMessage && ev.Role == agent.RoleUser {
			notes[ev.ClientID] = ev
		}
	}
	if shell := notes["m-shell"]; shell.PostsSeen != 0 || shell.Note != "" {
		t.Fatalf("a shell line carried the update: %+v", shell)
	}
	second := notes["m2"]
	if second.PostsSeen != first.Seq || !strings.Contains(second.Note, "Run 2 of the recurring task “Qwen watch” (id task_1)") ||
		!strings.Contains(second.Note, "**Qwen 4** is out") || !strings.HasSuffix(second.Note, "From “API”.") {
		t.Fatalf("the message after the post: seen %d, note %q", second.PostsSeen, second.Note)
	}
	if third := notes["m3"]; third.PostsSeen != 0 || third.Note != "" {
		t.Fatalf("the message after that carries it again: %+v", third)
	}
	if p := agent.Fold(r.journal()); len(p.Posts) != 0 {
		t.Fatalf("posts still owed: %+v", p.Posts)
	}
}

// A host of a build before PostProtocol does not know a post: it is sent
// the send a post replaces, so the update wakes its agent as updates did. A
// host that knows posts gets it without the send's words.
func TestForProtoSendsAnOlderHostThePostAsAMessage(t *testing.T) {
	post := Command{Op: OpPost, ClientID: "p", Text: "news", Sender: &agent.Sender{Chat: "run", Task: "task_1", Run: 1},
		Notice: agent.NoticeTaskUpdate, Reason: "An update.", Note: "This message is not from your person."}
	if got := ForProto(post, PostProtocol); got.Op != OpPost || got.Notice != "" || got.Reason != "" || got.Note != "" ||
		got.Text != "news" || got.Sender == nil {
		t.Fatalf("a host that knows posts: %+v", got)
	}
	got := ForProto(post, MCPProtocol)
	if got.Op != OpSend || got.Notice != agent.NoticeTaskUpdate || got.Note != post.Note || got.Text != "news" {
		t.Fatalf("an older host: %+v", got)
	}
	if got := ForProto(post, AskProtocol); got.Op != OpSend || got.Note != "" || got.Text != agent.AgentText(post.Note, "news", "") {
		t.Fatalf("a host before notes: %+v", got)
	}
	send := Command{Op: OpSend, ClientID: "c", Text: "go on", Note: "n"}
	if got := ForProto(send, Protocol); got.Op != OpSend || got.Note != "n" {
		t.Fatalf("a send: %+v", got)
	}
}

// fail reads frames until the host refuses the command with clientID.
func (cl *client) fail(clientID string, timeout time.Duration) Fail {
	cl.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case f, open := <-cl.frames:
			if !open {
				cl.t.Fatal("the connection closed while waiting for a refusal")
			}
			if f.Ack != nil {
				cl.acks[f.Ack.ClientID] = *f.Ack
			}
			if f.Event != nil {
				cl.events = append(cl.events, *f.Event)
			}
			if f.Fail != nil && f.Fail.ClientID == clientID {
				return *f.Fail
			}
		case <-deadline:
			cl.t.Fatalf("no refusal for %s", clientID)
		}
	}
}
