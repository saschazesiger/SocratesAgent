package agent

import (
	"strings"
	"testing"
)

// A quiet update of a recurring task (NoticeTaskPost) is owed to the agent
// until a message that carries it is with the agent: delivered, held inside
// the running turn, or the turn it starts has begun. A message taken back
// before that loses none of them.
func TestQuietPostsAreOwedUntilAMessageHandsThem(t *testing.T) {
	post := func(seq int64, text string) Event {
		return Event{Seq: seq, At: seq * 1000, Type: TypeNotice, Code: NoticeTaskPost, Text: text,
			Sender: &Sender{Chat: "run", Title: "Qwen watch", Task: "task_1", Run: int(seq)}}
	}
	p := NewProjection()
	p.Apply(post(1, "Qwen 4 is out"))
	p.Apply(Event{Seq: 2, At: 2000, Type: TypeNotice, Code: NoticeResumed, Text: "resumed"})
	p.Apply(post(3, "Qwen 4.1 is out"))
	if len(p.Posts) != 2 || p.Posts[0].Seq != 1 || p.Posts[1].Text != "Qwen 4.1 is out" || p.Posts[1].Sender.Run != 3 {
		t.Fatalf("the posts owed: %+v", p.Posts)
	}
	// A message that carries them, still pending: they stay owed.
	p.Apply(Event{Seq: 4, At: 4000, Type: TypeMessage, MessageID: "m1", Role: RoleUser, State: MessagePending, Text: "and?", PostsSeen: 3})
	if len(p.Posts) != 2 {
		t.Fatalf("a pending message let go of %d posts", 2-len(p.Posts))
	}
	// It is taken back: the next message carries them again.
	p.Apply(Event{Seq: 5, At: 5000, Type: TypeMessageState, MessageID: "m1", State: MessageWithdrawn})
	if len(p.Posts) != 2 {
		t.Fatalf("a withdrawn message let go of the posts: %+v", p.Posts)
	}
	// A post that comes after the next message was written is not in it.
	p.Apply(Event{Seq: 6, At: 6000, Type: TypeMessage, MessageID: "m2", Role: RoleUser, State: MessagePending, Text: "and?", PostsSeen: 3})
	p.Apply(post(7, "Qwen 5 is out"))
	p.Apply(Event{Seq: 8, At: 8000, Type: TypeMessageState, MessageID: "m2", State: MessageDelivered})
	if len(p.Posts) != 1 || p.Posts[0].Seq != 7 {
		t.Fatalf("after the delivery: %+v", p.Posts)
	}
	// A turn that starts on a message hands what it carried, delivered or not.
	p.Apply(Event{Seq: 9, At: 9000, Type: TypeMessage, MessageID: "m3", Role: RoleUser, State: MessagePending, Text: "more", PostsSeen: 7})
	p.Apply(Event{Seq: 10, At: 10000, Type: TypeTurnStarted, TurnID: "t1", MessageID: "m3"})
	if len(p.Posts) != 0 {
		t.Fatalf("after the turn started: %+v", p.Posts)
	}
	// Only the last MaxPosts are kept.
	for i := int64(0); i < MaxPosts+5; i++ {
		p.Apply(post(20+i, "news"))
	}
	if len(p.Posts) != MaxPosts || p.Posts[0].Seq != 25 {
		t.Fatalf("%d posts kept, the first %d", len(p.Posts), p.Posts[0].Seq)
	}
}

// The note says whose updates they are, that the person has them and that
// the agent was not woken, and cuts a long one.
func TestPostsNote(t *testing.T) {
	if got := PostsNote(nil); got != "" {
		t.Fatalf("no posts: %q", got)
	}
	long := strings.Repeat("ä", maxPostRunes+50)
	note := PostsNote([]Post{
		{Seq: 1, At: 1765461720000, Text: "**Qwen 4** is out", Sender: &Sender{Title: "Qwen watch", Task: "task_1", Run: 2}},
		{Seq: 2, At: 1765461780000, Text: long, Sender: &Sender{Title: "Qwen watch", Task: "task_1"}},
	})
	for _, want := range []string{"went straight to your person", "you were not woken", "do not repeat them",
		"Run 2 of the recurring task “Qwen watch” (id task_1), 2025-12-11 14:02 UTC:\n**Qwen 4** is out",
		"Recurring task “Qwen watch” (id task_1), 2025-12-11 14:03 UTC:\n" + strings.Repeat("ä", maxPostRunes) + "…"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note lacks %q:\n%s", want, note)
		}
	}
	if strings.Contains(note, strings.Repeat("ä", maxPostRunes+1)) {
		t.Fatal("a long update was not cut")
	}
	if got := JoinNotes("a", ""); got != "a" {
		t.Fatalf("JoinNotes: %q", got)
	}
	if got := JoinNotes(" a ", "b"); got != "a\n\nb" {
		t.Fatalf("JoinNotes: %q", got)
	}
}
