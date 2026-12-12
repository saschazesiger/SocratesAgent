package server

// The subtitle: the line under a chat's name on the Background shelf, which
// says what the chat is at or what is still open (docs/design/SUBTITLES.md).
//
// A chat filed Background is out of the way on purpose - a run of a
// recurring task, a subagent, a service somebody left running - and its name
// says what it is about but not where it stands. So the namer's model writes
// that line, once the chat is filed there and again each time its state
// changes (working, at rest, waiting for the person, work of its own going on
// behind it). The person may write the line by hand instead; theirs stands
// until the chat's state changes, and then, like any other, it is taken away
// and Socrates writes a new one. Out of Background a chat has no subtitle.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

const (
	// subtitleMaxRunes is the longest line kept: two lines of a row on a
	// phone, one and a bit on a desk.
	subtitleMaxRunes = 90
	// subtitleSettle is how long a state has to last before its line is
	// written: a chat that is busy for a second and at rest again is worth
	// one line, not two. A turn that starts waits longer, so the line can
	// say what the answer is doing rather than repeat the message.
	subtitleSettle     = 4 * time.Second
	subtitleSettleBusy = 20 * time.Second
	// subtitleExchangeRunes bounds the latest exchange the model reads.
	subtitleExchangeRunes = 6000
)

// subtitleKey is the state a chat's subtitle stands for: its activity while
// it is a chat filed Background, else "" (no subtitle). An activity nobody
// knows yet (a host coming up) is no state of its own: ok is false, and
// whatever line there is stays.
func subtitleKey(row *store.Session, a termux.Activity) (key string, ok bool) {
	if row == nil || !row.IsChat() || row.Status != store.StatusBackground {
		return "", true
	}
	switch a.State {
	case termux.StateBusy, termux.StateIdle, termux.StateWaiting, termux.StateTasks:
		return string(a.State), true
	}
	return "", false
}

// subtitleDriver keeps the subtitles current. Every change of a chat's
// activity and every filing goes through observe, which takes the line away
// the moment the state it stood for is gone and has a new one written once
// the new state has settled.
type subtitleDriver struct {
	srv *Server

	mu sync.Mutex
	// waiting is the timer of the line a session is to get, per session.
	waiting map[string]*time.Timer
	// live is the run in flight per session, so that deleting a session
	// can stop it.
	live map[string]context.CancelFunc
	// tried is the state a line was last asked for, per session: a model
	// that failed is asked again on the next change, not on every signal of
	// the same state.
	tried map[string]string

	// settle and settleBusy are fields so that a test can run them in
	// milliseconds.
	settle, settleBusy time.Duration
}

func newSubtitleDriver(s *Server) *subtitleDriver {
	return &subtitleDriver{
		srv:        s,
		waiting:    map[string]*time.Timer{},
		live:       map[string]context.CancelFunc{},
		tried:      map[string]string{},
		settle:     subtitleSettle,
		settleBusy: subtitleSettleBusy,
	}
}

// observe looks at a session after its activity changed or it was filed.
// It returns at once: a model is asked later, from a timer.
func (d *subtitleDriver) observe(sessionID string) {
	if d == nil {
		return
	}
	row, err := d.srv.store.GetSession(sessionID)
	if err != nil {
		return
	}
	a := d.srv.manager.ActivityOf(sessionID)
	key, ok := subtitleKey(row, a)
	if !ok {
		return
	}
	if key == row.SubtitleFor {
		// The same state: a line written for it, or one on its way, or the
		// person's, stays. A line that was never written for it (a server
		// that stopped in between) is written now.
		if key != "" && row.Subtitle == "" && !d.pending(sessionID) && !d.triedFor(sessionID, key) {
			d.schedule(sessionID, key)
		}
		return
	}
	if err := d.srv.store.ResetSubtitle(sessionID, key); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("subtitle %s: could not take the line away: %v", sessionID, err)
		}
		return
	}
	d.srv.events.poke()
	if key == "" {
		d.stop(sessionID)
		return
	}
	d.schedule(sessionID, key)
}

// triedFor is whether a line for key was asked for already.
func (d *subtitleDriver) triedFor(sessionID, key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tried[sessionID] == key
}

// pending is whether a line is about to be written or being written.
func (d *subtitleDriver) pending(sessionID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, waits := d.waiting[sessionID]
	_, runs := d.live[sessionID]
	return waits || runs
}

// schedule has the line for key written once the state has lasted. A later
// change replaces the timer; a run in flight for an older state finds its
// state gone and saves nothing (SetAutoSubtitle).
func (d *subtitleDriver) schedule(sessionID, key string) {
	wait := d.settle
	if key == string(termux.StateBusy) {
		wait = d.settleBusy
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tried[sessionID] = key
	if t := d.waiting[sessionID]; t != nil {
		t.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(wait, func() {
		d.mu.Lock()
		if d.waiting[sessionID] != t {
			d.mu.Unlock()
			return
		}
		delete(d.waiting, sessionID)
		if _, running := d.live[sessionID]; running {
			d.mu.Unlock()
			// One run at a time; the one going saves nothing if its state
			// went, and the next change comes back here.
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), titleTimeout)
		d.live[sessionID] = cancel
		d.mu.Unlock()
		go func() {
			defer func() {
				cancel()
				d.mu.Lock()
				delete(d.live, sessionID)
				d.mu.Unlock()
			}()
			d.write(ctx, sessionID, key)
		}()
	})
	d.waiting[sessionID] = t
}

// stop drops the line a session was to get, and stops one being written.
func (d *subtitleDriver) stop(sessionID string) {
	d.mu.Lock()
	t := d.waiting[sessionID]
	delete(d.waiting, sessionID)
	cancel := d.live[sessionID]
	d.mu.Unlock()
	if t != nil {
		t.Stop()
	}
	if cancel != nil {
		cancel()
	}
}

// forget is stop, for a session that is being deleted.
func (d *subtitleDriver) forget(sessionID string) {
	if d == nil {
		return
	}
	d.stop(sessionID)
	d.mu.Lock()
	delete(d.tried, sessionID)
	d.mu.Unlock()
}

// write asks the model for the line of key and saves it while the chat still
// stands for key.
func (d *subtitleDriver) write(ctx context.Context, sessionID, key string) {
	row, err := d.srv.store.GetSession(sessionID)
	if err != nil {
		return
	}
	if now, ok := subtitleKey(row, d.srv.manager.ActivityOf(sessionID)); !ok || now != key || row.SubtitleFor != key {
		return
	}
	if row.SubtitleSource == store.SubtitleUser {
		return
	}
	if d.srv.wearsRecurringMark(sessionID) {
		// On the Recurring shelf, where the line under its name is its next
		// run: a line about its state would not be seen.
		return
	}
	namer, ok := d.srv.titleNamer()
	if !ok {
		// No key: automatic lines are off, as automatic names are.
		return
	}
	first, _ := d.srv.chats.firstExchange(sessionID)
	latest := clipRunes(d.srv.chats.latestExchange(sessionID), subtitleExchangeRunes)
	if first == "" && latest == "" {
		return
	}
	line, problem := namer.askLine(ctx, subtitlePrompt(chatLabel(row.Harness), row.Title, key, first, latest))
	if problem != "" {
		if ctx.Err() != context.Canceled {
			log.Printf("subtitle %s: %s", sessionID, problem)
		}
		return
	}
	if err := d.srv.store.SetAutoSubtitle(sessionID, key, line); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			log.Printf("subtitle %s: could not save the line: %v", sessionID, err)
		}
		return
	}
	d.srv.events.poke()
}

// subtitleStateWords is a chat's state, as the model is told it.
var subtitleStateWords = map[string]string{
	string(termux.StateBusy):    "Its agent is working on a turn right now.",
	string(termux.StateIdle):    "Its agent has finished its turn and waits for the next message.",
	string(termux.StateWaiting): "Its agent waits for an answer from the person: a question, or a permission.",
	string(termux.StateTasks): "Its agent has ended its turn while work it started goes on in the background " +
		"(a shell, a monitor, a subagent); it picks the chat up again once that work reports back.",
}

// subtitlePrompt is the instruction for one line.
func subtitlePrompt(label, title, key, first, latest string) string {
	var b strings.Builder
	b.WriteString("Below is a chat with " + label + " that the person has put aside as a background job, " +
		"titled \"" + title + "\". " + subtitleStateWords[key] + " ")
	b.WriteString("Write the one line shown under its title, so the person sees at a glance where it stands: " +
		"what it is doing now, or what it found and what is still open. " +
		"At most 10 words, in English even if the chat is in another language. " +
		"Do not repeat the title, do not name the program (never mention " + label + "), " +
		"and do not start with \"The agent\". " +
		"Answer with the line and nothing else: no quotation marks, no full stop at the end, " +
		"no markdown, no explanation.")
	if first != "" {
		b.WriteString("\nThe first message:\n" + clipRunes(first, retitlePromptRunes))
	}
	if latest != "" {
		b.WriteString("\nThe latest exchange:\n" + latest)
	}
	return b.String()
}

// askLine has the model answer a subtitle instruction: the line, or why
// there is none.
func (n titleNamer) askLine(ctx context.Context, instruction string) (string, string) {
	return n.askFor(ctx, instruction, cleanSubtitle)
}

// cleanSubtitle is cleanTitle with the subtitle's own length: one line,
// no markdown, no quotes, cut at a word.
func cleanSubtitle(text string) string {
	text = strings.TrimSpace(text)
	if nl := strings.IndexAny(text, "\r\n"); nl >= 0 {
		text = text[:nl]
	}
	text = strings.NewReplacer("**", "", "*", "", "`", "", "#", "").Replace(text)
	text = trimTitleEdges(strings.Join(strings.Fields(text), " "))
	if runes := []rune(text); len(runes) > subtitleMaxRunes {
		cut := string(runes[:subtitleMaxRunes])
		if space := strings.LastIndexByte(cut, ' '); space > subtitleMaxRunes/2 {
			cut = cut[:space]
		}
		text = trimTitleEdges(cut) + "…"
	}
	return text
}

/* ------------------------------------------------- the line written by hand */

// subtitleFor is the state a line written now stands for: the chat's state,
// or the one its line already stands for while its state is not known yet.
func (s *Server) subtitleFor(row *store.Session) string {
	if key, ok := subtitleKey(row, s.manager.ActivityOf(row.ID)); ok {
		return key
	}
	return row.SubtitleFor
}

// handleSetSubtitle is "Edit subtitle": the person's own line for a chat on
// the Background shelf. It stands until the chat's state changes; empty takes
// it away and has Socrates write one.
func (s *Server) handleSetSubtitle(w http.ResponseWriter, r *http.Request) {
	row, ok := s.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Subtitle string `json:"subtitle"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !row.IsChat() || row.Status != store.StatusBackground {
		writeError(w, http.StatusConflict, "only a chat in Background has a subtitle")
		return
	}
	line := strings.Join(strings.Fields(body.Subtitle), " ")
	if runes := []rune(line); len(runes) > 200 {
		line = string(runes[:200])
	}
	if line == "" {
		// Asked for now, whether or not a line was asked for this state
		// before.
		key := s.subtitleFor(row)
		if err := s.store.ResetSubtitle(row.ID, key); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if key != "" {
			s.subtitles.schedule(row.ID, key)
		}
	} else if err := s.store.SetUserSubtitle(row.ID, line, s.subtitleFor(row)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.events.poke()
	s.answerWithSession(w, row.ID)
}
