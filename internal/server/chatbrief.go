package server

// A chat's brief: what the server keeps of a chat whose history it does not
// hold in memory. Home, the badge, the push and the pump decide by a handful
// of facts - the activity, whether a turn runs, the line and the question -
// and a server with a few hundred chats that read every journal into memory
// to know them would start slowly and hold every conversation for good
// (AGENT-HOST.md §10). So the facts are kept apart, in the brief, and the
// history is read only for what needs it: an open chat, a command, a turn
// running, a name to be found, a turn to be judged. A chat nobody has looked
// at for a while gives its history back.
//
// The brief is kept on disk beside the journal (chats/<id>/summary.json) with
// the seq it is true at. It is only ever believed when the journal still ends
// at that seq: the host is the journal's only writer, and a chat whose
// history the server does not hold has no host, so a journal that moved on
// is one a host wrote while this server was not running - and is read again.

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
	"github.com/saschazesiger/SocratesAgent/internal/paths"
)

const (
	// defaultChatUnloadAfter is how long a chat nobody uses keeps its history
	// in memory: going back to a chat one was just in is not a read of its
	// journal.
	defaultChatUnloadAfter = 10 * time.Minute
	// chatJanitorEvery is how often the chats are looked over for one to
	// unload.
	chatJanitorEvery = time.Minute
	// chatLineGap is the least time between two readings of one chat that
	// differ only in the words of its line: a turn that streams changes it
	// four times a second, and every page would be told each time.
	chatLineGap = time.Second
)

// briefVersion is the shape of a brief this build writes. A brief of
// another one is not believed, and the journal is read again: a brief from
// before a fact was added does not have it.
const briefVersion = 3

// chatBrief is a chat in a few facts, true as of Seq.
type chatBrief struct {
	V       int           `json:"v"`
	Seq     int64         `json:"seq"`
	Summary agent.Summary `json:"summary"`
	// Line is what Home says the chat is doing (chatLine), and Question
	// what it asks, while it asks (chatQuestion).
	Line     string          `json:"line,omitempty"`
	Question *digestQuestion `json:"question,omitempty"`
	// News is what a notification about the chat says now: the push's words
	// and the page's (newsOf).
	News string `json:"news,omitempty"`
	// Update says the turn that ended last was started by an update of one
	// of the chat's recurring tasks (updateTurn): every such end is news,
	// also in a chat nobody has read since the last one. Post says a quiet
	// update is the last thing that happened in the chat (lastPost): told
	// when it came, and said "Update" where the chat's state is said.
	Update bool `json:"update,omitempty"`
	Post   bool `json:"post,omitempty"`
	// Limit is a chat whose last turn a usage limit stopped, and that
	// nobody has done anything with since: what the automatic continue waits
	// on (schedule.go).
	Limit *chatLimit `json:"limit,omitempty"`
	// Failure is a chat whose last turn failed on an error worth trying
	// again, and that nobody has done anything with since: what the
	// automatic retry waits on (retry.go).
	Failure *chatFailure `json:"failure,omitempty"`
}

// chatLimit is the turn a limit stopped and when the limit renews, in
// milliseconds (0 when no usage window said).
type chatLimit struct {
	Turn     string `json:"turn"`
	EndedAt  int64  `json:"ended_at"`
	RenewsAt int64  `json:"renews_at,omitempty"`
}

// briefOf is the brief of a projection.
func briefOf(p *agent.Projection) chatBrief {
	b := chatBrief{V: briefVersion, Seq: p.LastSeq, Summary: p.Summary(), Line: chatLine(p), Question: chatQuestion(waitingAsk(p))}
	b.News = newsOf(p, b.Question)
	b.Update = b.Question == nil && b.News != "" && updateTurn(p)
	b.Post = b.Question == nil && lastPost(p) != nil
	b.Limit = limitOf(p)
	b.Failure = failureOf(p)
	return b
}

// limitOf is the limit a chat stands at: its last turn ended at a usage
// limit, nothing runs, nobody has written to it since, and it is still on
// the account the limit stopped it on (an automatic switch goes on with
// another account by itself). It renews when limitRenews says - the time the
// limit card says.
func limitOf(p *agent.Projection) *chatLimit {
	t := p.LastTurn
	if p.Turn != nil || t == nil || t.Outcome != agent.OutcomeLimited {
		return nil
	}
	if t.Account != "" && p.Account != "" && p.Account != t.Account {
		return nil
	}
	for _, m := range p.Messages {
		if m.Role == agent.RoleUser && m.ID != t.MessageID && m.At >= t.EndedAt {
			return nil
		}
	}
	return &chatLimit{Turn: t.ID, EndedAt: t.EndedAt, RenewsAt: limitRenews(t.EndedAt, t.RenewsAt, p.RateLimits)}
}

// limitRenews is when a limit that stopped a turn at ended (ms) renews, in
// milliseconds: when the agent said, refusing - Claude names the window that
// refused, which is the five hours far more often than the week - else when
// the latest of the windows read as used up renews. The readings are the
// account's the chat is on (agent.Projection.RateLimits): a week another
// account used up is not this one's. Zero when neither says a time after
// the turn's end.
func limitRenews(ended, said int64, limits map[string]agent.RateLimit) int64 {
	if said*1000 > ended {
		return said * 1000
	}
	var renews int64
	for _, l := range limits {
		if l.Used >= 1 && l.ResetsAt*1000 > renews {
			renews = l.ResetsAt * 1000
		}
	}
	if renews <= ended {
		return 0
	}
	return renews
}

// newsOf is what a notification about a chat says: what it asks while it
// waits, and between turns how its last one ended (turnNews) - nothing for a
// turn the person stopped themselves, or while it works. Nor for a turn its
// account's limit stopped, when the journal names the account: the accounts
// tell that one (accountHub.onLimit), with when the limit renews and on which
// account, once per account, and not at all when the chat goes on with
// another account by itself.
func newsOf(p *agent.Projection, q *digestQuestion) string {
	if q != nil {
		return oneLine(firstQuestion(q), pushBodyRunes)
	}
	if limitTold(p) {
		return ""
	}
	if words, news := turnNews(p); news {
		return words
	}
	return ""
}

// limitTold is whether the chat's last turn ended at its account's limit on
// an account the journal names: news the accounts tell (newsOf).
func limitTold(p *agent.Projection) bool {
	return p.Turn == nil && p.LastTurn != nil && p.LastTurn.Outcome == agent.OutcomeLimited && p.Account != ""
}

func briefPath(dataDir, id string) string {
	return filepath.Join(agenthost.ChatDir(dataDir, id), paths.ChatSummary)
}

// readBrief is the brief kept for a chat, and whether it is still the
// journal's: one that ends at another seq, or is not there, is no brief.
func readBrief(dataDir, id string) (chatBrief, bool) {
	raw, err := os.ReadFile(briefPath(dataDir, id))
	if err != nil {
		return chatBrief{}, false
	}
	var b chatBrief
	if json.Unmarshal(raw, &b) != nil || b.Seq <= 0 || b.V != briefVersion {
		return chatBrief{}, false
	}
	last, err := agent.LastSeq(agenthost.JournalPath(dataDir, id))
	if err != nil || last != b.Seq {
		return chatBrief{}, false
	}
	return b, true
}

// writeBrief keeps a brief, atomically. A chat with nothing in its journal
// has nothing to keep.
func writeBrief(dataDir, id string, b chatBrief) error {
	if b.Seq <= 0 {
		return nil
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	path := briefPath(dataDir, id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// loadLocked brings the chat's history into memory, its journal read and
// folded, if it is not there. Called with the lock held.
func (p *chatPeer) loadLocked() error {
	p.used = time.Now()
	if p.proj != nil {
		return nil
	}
	dataDir := p.hub.srv.dataDir
	h, err := readHistory(dataDir, p.id)
	if err != nil {
		return err
	}
	p.hub.folds.Add(1)
	p.feed, p.proj, p.base = agent.NewFeed(h.events), agent.Fold(h.events), h.base
	p.brief = briefOf(p.proj)
	// A long read is made short for the next time, beside this one: a new
	// snapshot, of what is in memory now, takes effect when the history is
	// read again (the base moves then, not under a stream).
	if h.tail >= snapshotFrom {
		events := h.events
		go func() {
			if err := writeSnapshot(dataDir, p.id, events, h.good); err != nil {
				log.Printf("chats: %s: %v", p.id, err)
			}
			p.mu.Lock()
			gone := p.gone
			p.mu.Unlock()
			if gone {
				_ = os.Remove(snapshotPath(dataDir, p.id))
			}
		}()
	}
	return nil
}

// view runs fn on the chat's projection, reading the history first if it is
// not in memory.
func (p *chatPeer) view(fn func(*agent.Projection)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.loadLocked(); err != nil {
		return err
	}
	fn(p.proj)
	return nil
}

// subscribe is a reader of the chat's events, with the history in memory for
// as long as it reads, and the seq up to which they are compacted.
func (p *chatPeer) subscribe() (*agent.Feed, *agent.Sub, int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.loadLocked(); err != nil {
		return nil, nil, 0, err
	}
	return p.feed, p.feed.Subscribe(), p.base, nil
}

// idleLocked is whether the chat's history can go: nothing uses it - no
// host connection or pump, no request waiting for an ack, no stream, no line
// waiting to be told - and nobody has for a while. Called with the lock held.
func (p *chatPeer) idleLocked(now time.Time) bool {
	return p.proj != nil && !p.pumping && p.conn == nil && len(p.waiters) == 0 && p.lineTimer == nil &&
		p.feed.Subscribers() == 0 && now.Sub(p.used) >= p.hub.unloadAfter
}

// unloadLocked keeps the brief and lets the history go. Called with the lock
// held.
func (p *chatPeer) unloadLocked() {
	p.saveBriefLocked()
	p.feed, p.proj = nil, nil
}

// saveBriefLocked keeps the brief on disk, unless the chat was deleted.
// Called with the lock held, which a delete takes before it removes the
// chat's folder, so a brief is never written into a folder that is gone.
func (p *chatPeer) saveBriefLocked() {
	if p.gone {
		return
	}
	if err := writeBrief(p.hub.srv.dataDir, p.id, p.brief); err != nil {
		log.Printf("chats: %s: could not keep its summary: %v", p.id, err)
	}
}

// janitor unloads the chats nobody uses, until the hub closes.
func (h *chatHub) janitor() {
	t := time.NewTicker(chatJanitorEvery)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
			h.unloadIdle(time.Now())
		}
	}
}

// unloadIdle lets go of the history of every chat nobody uses.
func (h *chatHub) unloadIdle(now time.Time) {
	for _, p := range h.peers() {
		p.mu.Lock()
		if p.idleLocked(now) {
			p.unloadLocked()
		}
		p.mu.Unlock()
	}
}

// peers is every chat the hub knows.
func (h *chatHub) peers() []*chatPeer {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]*chatPeer, 0, len(h.chats))
	for _, p := range h.chats {
		out = append(out, p)
	}
	return out
}

// loaded is how many chats hold their history in memory.
func (h *chatHub) loaded() int {
	n := 0
	for _, p := range h.peers() {
		p.mu.Lock()
		if p.proj != nil {
			n++
		}
		p.mu.Unlock()
	}
	return n
}

/* --------------------------------------------------------- Home's reading */

// readingLocked is the chat as Home's digests say it: its line as the
// summary, its question, the limit it stands at, and the activity they are
// true in. Called with the lock held.
func (p *chatPeer) readingLocked(rev int64, at time.Time) digest {
	return digest{SessionID: p.id, Rev: rev, Phase: digestReady, State: p.brief.Summary.Activity,
		MadeAt: at.UnixMilli(), Summary: p.brief.Line, Question: p.brief.Question, News: p.brief.News, Update: p.brief.Update, Post: p.brief.Post,
		Limit: p.brief.Limit}
}

// sameReading is whether two readings say the same thing.
func sameReading(a, b digest) bool {
	return a.Summary == b.Summary && a.State == b.State && a.News == b.News && a.Update == b.Update && a.Post == b.Post && reflect.DeepEqual(a.Question, b.Question) &&
		reflect.DeepEqual(a.Limit, b.Limit)
}

// publishReadingLocked tells every page when what the chat's reading says
// has changed. A new question, a new state or a limit goes at once; a line whose
// words changed while the rest stayed goes at most once a chatLineGap, and
// the last one always does. Called with the lock held, so two readings reach
// every page in the order they were made.
func (p *chatPeer) publishReadingLocked() {
	if p.gone {
		return
	}
	now := time.Now()
	next := p.readingLocked(p.shown.Rev, now)
	if p.shown.Rev != 0 && sameReading(p.shown, next) {
		return
	}
	if wait := chatLineGap - now.Sub(p.shownAt); p.shown.Rev != 0 && wait > 0 && next.State == p.shown.State &&
		reflect.DeepEqual(next.Question, p.shown.Question) && reflect.DeepEqual(next.Limit, p.shown.Limit) {
		if p.lineTimer == nil {
			p.lineTimer = time.AfterFunc(wait, func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.lineTimer = nil
				p.publishReadingLocked()
			})
		}
		return
	}
	if p.lineTimer != nil {
		p.lineTimer.Stop()
		p.lineTimer = nil
	}
	next.Rev = p.hub.nextRev()
	p.shown, p.shownAt = next, now
	p.hub.srv.events.publish(map[string]any{"t": "digest", "id": p.id, "digest": next.clone()})
}

// reading is the chat's reading as it was last told, for a hello.
func (p *chatPeer) reading() digest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shown.Rev == 0 {
		p.shown, p.shownAt = p.readingLocked(p.hub.nextRev(), time.Now()), time.Now()
	}
	return p.shown.clone()
}

// nextRev numbers the readings. It starts from the clock in microseconds, as
// the digester's revs do, so that a page that held a reading from before a
// restart never takes a new one for an older.
func (h *chatHub) nextRev() int64 {
	for {
		prev := h.rev.Load()
		next := max(prev+1, time.Now().UnixMicro())
		if h.rev.CompareAndSwap(prev, next) {
			return next
		}
	}
}

// readings is every chat's reading, for a hello.
func (h *chatHub) readings() map[string]digest {
	out := map[string]digest{}
	for _, p := range h.peers() {
		out[p.id] = p.reading()
	}
	return out
}

// briefOfChat is a chat's brief, and false for a chat the hub does not know.
func (h *chatHub) briefOfChat(id string) (chatBrief, bool) {
	h.mu.Lock()
	p := h.chats[id]
	h.mu.Unlock()
	if p == nil {
		return chatBrief{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.brief, true
}

/* -------------------------------------------------------- push and badge */

// askWords is what a chat asks, in one line, while it asks: what a push about
// the question says.
func (h *chatHub) askWords(id string) string {
	b, ok := h.briefOfChat(id)
	if !ok {
		return ""
	}
	return firstQuestion(b.Question)
}

// turnWords is what a push about a chat's ended turn says, and false for a
// turn that is no news (newsOf), by its brief.
func (h *chatHub) turnWords(id string) (string, bool) {
	b, ok := h.briefOfChat(id)
	if !ok {
		return "Finished", true
	}
	return b.News, b.News != ""
}

// updateTurn is whether a chat's news is an update of one of its recurring
// tasks, by its brief (chatBrief.Update).
func (h *chatHub) updateTurn(id string) bool {
	b, ok := h.briefOfChat(id)
	return ok && b.Update
}

// judgeable is whether a chat's ended turn gets a verdict, by its brief: not
// one the person stopped themselves - they know how it ended, and the
// verdict would be a notification nobody sends - but one its account's limit
// stopped is, although the accounts tell that one (newsOf): how far the turn
// got is still worth knowing.
func (h *chatHub) judgeable(id string) bool {
	b, ok := h.briefOfChat(id)
	return !ok || b.News != "" || b.Summary.LastOutcome == agent.OutcomeLimited
}

// waiting is whether a chat waits for the person, by its brief: an open ask
// it is stopped on, or an ask_user question while it works on
// (agent.Summary.PersonWaits).
func (h *chatHub) waiting(id string) bool {
	b, ok := h.briefOfChat(id)
	return ok && b.Summary.PersonWaits()
}

/* ------------------------------------------------- the namer and Status */

// firstExchange is a chat's first message, with what the agent has answered
// to it so far: what the chat is named after.
func (h *chatHub) firstExchange(id string) (first, answer string) {
	p, err := h.peer(id)
	if err != nil {
		return "", ""
	}
	_ = p.view(func(proj *agent.Projection) {
		for _, m := range proj.Messages {
			if m.Role != agent.RoleUser || m.AnswerTo != "" {
				continue
			}
			first = messageWords(m)
			for _, t := range []*agent.Turn{proj.Turn, proj.LastTurn} {
				if t != nil && t.MessageID == m.ID {
					answer = clipRunes(turnAnswer(proj, t.ID), chatPromptRunes)
				}
			}
			return
		}
	})
	return first, answer
}

// latestExchange is the last thing the person said to a chat and what the
// agent answered, in words a model reads.
func (h *chatHub) latestExchange(id string) string {
	p, err := h.peer(id)
	if err != nil {
		return ""
	}
	text := ""
	_ = p.view(func(proj *agent.Projection) {
		t := proj.Turn
		if t == nil {
			t = proj.LastTurn
		}
		if t == nil {
			return
		}
		turn := readChatTurn(proj, t)
		if turn.Prompt != "" {
			text = "The user: " + turn.Prompt + "\n"
		}
		if turn.Answer != "" {
			text += "The answer: " + turn.Answer
		}
	})
	return strings.TrimSpace(text)
}

// reportOf is a chat's record as the Status analysis reads it
// (readChatReport), at now.
func (h *chatHub) reportOf(id string, now time.Time) (chatReport, bool) {
	p, err := h.peer(id)
	if err != nil {
		return chatReport{}, false
	}
	var report chatReport
	if p.view(func(proj *agent.Projection) { report = readChatReport(proj, now) }) != nil {
		return chatReport{}, false
	}
	return report, true
}
