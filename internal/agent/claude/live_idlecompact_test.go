//go:build !windows

package claude

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// Idle compaction on the real claude: a conversation over the threshold
// that sat longer than After without a request is compacted before the next
// message, which the CLI then answers as a turn of its own, knowing what
// came before; the next message right after is not compacted again.
func TestLiveIdleCompaction(t *testing.T) {
	e := liveEnv(t)
	a, r := New(Options{}), newRec()
	spec := e.spec("")
	spec.Effort = ""
	spec.IdleCompact = agent.IdleCompact{At: 1000, After: 20 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := a.Start(ctx, spec, r); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop() })
	send(t, a, "m1", "Remember the code word GUAVA-64. Reply OK.")
	liveWait(t, r, 1, 3*time.Minute)
	time.Sleep(25 * time.Second)
	send(t, a, "m2", "What was the code word? Reply with it only.")
	evs := r.waitFor(t, "the answer after the compaction", func(evs []agent.Event) bool {
		compacted, ended := false, 0
		for _, ev := range evs {
			if ev.Type == agent.TypeNotice && ev.Code == "compacted" {
				compacted = true
			}
			if compacted && ev.Type == agent.TypeTurnEnded {
				ended++
			}
		}
		return compacted && ended >= 1 && count(evs, agent.TypeTurnStarted) == count(evs, agent.TypeTurnEnded) &&
			strings.Contains(replyText(r), "GUAVA")
	})
	var notice string
	for _, ev := range evs {
		if ev.Type == agent.TypeNotice && ev.Code == "compacted" {
			notice = ev.Text
		}
	}
	if !strings.Contains(notice, "after a long pause") {
		t.Errorf("the notice: %q", notice)
	}
	n := len(evs)
	send(t, a, "m3", "Reply with the word AGAIN.")
	evs = r.waitFor(t, "the third answer", func(evs []agent.Event) bool { return strings.Contains(replyText(r), "AGAIN") })
	for _, ev := range evs[n:] {
		if ev.Type == agent.TypeNotice && ev.Code == "compacted" {
			t.Errorf("compacted again right after: %q", ev.Text)
		}
	}
}

func replyText(r *rec) string {
	var text string
	r.view(func(p *agent.Projection) {
		if m := lastAssistant(p); m != nil {
			for _, part := range partsOf(m, agent.PartText) {
				text += part.Text
			}
		}
	})
	return text
}
