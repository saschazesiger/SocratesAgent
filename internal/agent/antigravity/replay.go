//go:build !windows

package antigravity

import (
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// replay is a session/load's history as the journal gets it back (a
// rebuild, AGENT-HOST.md §5): agy replays the conversation as
// session/updates before it answers the load, the person's messages as
// user_message_chunk and the rest as in a turn. Each user message opens a
// turn; every turn is closed.
type replay struct {
	a     *Adapter
	turns []*replayTurn
}

type replayTurn struct {
	user  strings.Builder
	t     *turnState
	evs   []agent.Event
	userN int
}

func newReplay(a *Adapter) *replay { return &replay{a: a} }

// add takes one replayed update. It is called with a.mu held.
func (r *replay) add(u update) {
	switch u.SessionUpdate {
	case "user_message_chunk":
		var c contentBlock
		if json.Unmarshal(u.Content, &c) != nil {
			return
		}
		cur := r.last()
		if cur == nil || cur.t.n > 0 || len(cur.t.toolOrder) > 0 {
			cur = r.open()
		}
		if c.Type == "text" {
			cur.user.WriteString(c.Text)
		}
	case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan":
		cur := r.last()
		if cur == nil {
			cur = r.open()
		}
		r.into(cur, func() {
			switch u.SessionUpdate {
			case "agent_message_chunk":
				r.a.chunkLocked(cur.t, agent.PartText, u.Content)
			case "agent_thought_chunk":
				r.a.chunkLocked(cur.t, agent.PartReasoning, u.Content)
			case "plan":
				r.a.planLocked(cur.t, u.Entries)
			default:
				r.a.toolLocked(cur.t, u)
			}
		})
	}
}

func (r *replay) last() *replayTurn {
	if len(r.turns) == 0 {
		return nil
	}
	return r.turns[len(r.turns)-1]
}

func (r *replay) open() *replayTurn {
	t := &turnState{id: newTurnID(), answer: newMessageID(), texts: map[string]*strings.Builder{}, tools: map[string]*toolPart{},
		shown: true}
	rt := &replayTurn{t: t}
	r.turns = append(r.turns, rt)
	return rt
}

// into runs fn with the adapter's emitter collecting into the turn's events.
func (r *replay) into(rt *replayTurn, fn func()) {
	c := &collector{}
	r.a.out.redirect(c)
	defer r.a.out.redirect(nil)
	fn()
	rt.evs = append(rt.evs, c.events...)
}

// switchEmitter is the adapter's emitter: the host's, or for a moment a
// replay's collector. The field holding it never changes after Start, so the
// goroutines that emit without the adapter's lock read it safely.
type switchEmitter struct {
	mu   sync.Mutex
	base agent.Emitter
	to   agent.Emitter
}

func (e *switchEmitter) target() agent.Emitter {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.to != nil {
		return e.to
	}
	return e.base
}

func (e *switchEmitter) redirect(to agent.Emitter) {
	e.mu.Lock()
	e.to = to
	e.mu.Unlock()
}

func (e *switchEmitter) Emit(events ...agent.Event) { e.target().Emit(events...) }
func (e *switchEmitter) Delta(messageID, partID, text string) {
	e.target().Delta(messageID, partID, text)
}
func (e *switchEmitter) Exited(err error) { e.target().Exited(err) }

// events is the history: per turn the user message, the turn's start, the
// answer and its parts, and the turn's end, every part closed.
func (r *replay) events() []agent.Event {
	var out []agent.Event
	for _, rt := range r.turns {
		t := rt.t
		user := ""
		if text := agent.StripModelNote(rt.user.String()); strings.TrimSpace(text) != "" {
			user = "u_" + randomHex(8)
			out = append(out, agent.Event{Type: agent.TypeMessage, MessageID: user, Role: agent.RoleUser,
				State: agent.MessageDelivered, Text: text})
		}
		out = append(out,
			agent.Event{Type: agent.TypeTurnStarted, TurnID: t.id, MessageID: user},
			agent.Event{Type: agent.TypeMessage, MessageID: t.answer, Role: agent.RoleAssistant, State: agent.MessageStreaming, TurnID: t.id})
		// Deltas became the parts' texts: a rebuilt part is written whole.
		for _, ev := range rt.evs {
			if ev.Type == agent.TypePart && (ev.Kind == agent.PartText || ev.Kind == agent.PartReasoning) && ev.State == agent.PartStreaming {
				continue
			}
			out = append(out, ev)
		}
		if t.open != "" {
			out = append(out, agent.Event{Type: agent.TypePart, MessageID: t.answer, PartID: t.open, Kind: t.openKind,
				State: agent.PartDone, Text: t.texts[t.open].String()})
		}
		for _, id := range t.toolOrder {
			tp := t.tools[id]
			if !tp.finished() {
				tp.state, tp.ended = agent.PartInterrupted, time.Time{}
				out = append(out, tp.event(t.answer))
			}
		}
		out = append(out,
			agent.Event{Type: agent.TypeMessageState, MessageID: t.answer, State: agent.MessageDone},
			agent.Event{Type: agent.TypeTurnEnded, TurnID: t.id, Outcome: agent.OutcomeCompleted, Usage: &agent.Usage{}})
	}
	return out
}

// collector is an Emitter that keeps what it is given, deltas folded into
// nothing (a replayed part is written whole at its end).
type collector struct{ events []agent.Event }

func (c *collector) Emit(events ...agent.Event)           { c.events = append(c.events, events...) }
func (c *collector) Delta(messageID, partID, text string) {}
func (c *collector) Exited(error)                         {}
