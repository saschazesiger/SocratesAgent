//go:build !windows

package antigravity

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// turnState is the turn agy runs: one session/prompt, from its call to its
// answer.
type turnState struct {
	id string
	// user is the journal's user message the turn answers, "" for a
	// command's turn.
	user string
	// answer is the assistant message the turn's parts go into.
	answer string
	n      int
	// open is the text or reasoning part streaming now, and openKind its
	// kind: the next chunk of the same kind goes onto it, anything else
	// closes it.
	open     string
	openKind string
	texts    map[string]*strings.Builder
	tools    map[string]*toolPart
	// toolOrder keeps the calls in the order they started.
	toolOrder []string
	cancelled bool
	limited   bool
	// renews is when the limit that stopped the turn renews, in Unix
	// seconds, when agy said (0 when not).
	renews int64
	// compact is set for the turn of /compact, which says nothing itself.
	compact bool
	failure string
	// agentErr is the error agy wrote into the answer instead of failing
	// the prompt ("⚠ agent executor error: ..."), with what followed it.
	agentErr strings.Builder
	usage    agent.Usage
	cost     float64
	model    string
	effort   string
	// shown is set once the answer message is in the journal. A message's
	// turn shows it at once; a command's only when the command says
	// something, so /compact leaves no empty answer behind.
	shown bool
	ended bool
}

func newTurnID() string { return "t_" + randomHex(8) }

func newMessageID() string { return "a_" + randomHex(8) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// answerLocked is the event that puts the turn's answer message into the
// journal, the first time a part is about to go into it.
func (a *Adapter) answerLocked(t *turnState) []agent.Event {
	if t.shown {
		return nil
	}
	t.shown = true
	return []agent.Event{{Type: agent.TypeMessage, MessageID: t.answer, Role: agent.RoleAssistant,
		State: agent.MessageStreaming, TurnID: t.id, Model: t.model, Effort: t.effort}}
}

// partID is the turn's next part id.
func (t *turnState) partID() string {
	t.n++
	return fmt.Sprintf("%s_p%d", t.answer, t.n)
}

// errStopped is a Send to an adapter that is stopping.
var errStopped = errors.New("the Antigravity CLI is stopping")

// Send hands a message to agy: now when it is free, else after the turns
// before it (agy takes one prompt at a time).
func (a *Adapter) Send(ctx context.Context, msg agent.Outgoing) error {
	j := job{msg: msg, text: msg.Text}
	a.mu.Lock()
	if a.ending {
		a.mu.Unlock()
		return errStopped
	}
	// The person writing after a limit is the person going on with this
	// account: what the limit held goes first, then this. A message the
	// journal has from before the limited turn's end was written while it
	// ran, whenever it arrives: it waits with what the limit held.
	if a.held != "" && msg.AfterTurn != a.held {
		a.queue = append(a.queue, j)
		a.out.Emit(agent.Event{Type: agent.TypeMessageState, MessageID: msg.MessageID, State: agent.MessageQueued})
		a.mu.Unlock()
		return nil
	}
	if a.held != "" {
		a.held = ""
		a.queue = append(a.queue, j)
		if a.prompting || a.turn != nil {
			a.out.Emit(agent.Event{Type: agent.TypeMessageState, MessageID: msg.MessageID, State: agent.MessageQueued})
			a.mu.Unlock()
			return nil
		}
		a.mu.Unlock()
		a.next()
		return nil
	}
	if a.prompting || a.turn != nil || len(a.queue) > 0 {
		a.queue = append(a.queue, j)
		a.out.Emit(agent.Event{Type: agent.TypeMessageState, MessageID: msg.MessageID, State: agent.MessageQueued})
		a.mu.Unlock()
		return nil
	}
	return a.runLocked(j)
}

// next runs the first queued job when the adapter is free for it.
func (a *Adapter) next() {
	a.mu.Lock()
	if a.ending || a.prompting || a.turn != nil || a.held != "" || len(a.queue) == 0 || a.gone() {
		// With agy gone the queue stays as it is: the messages in it are
		// not delivered, and the adapter the host starts next sends them.
		a.mu.Unlock()
		return
	}
	j := a.queue[0]
	a.queue = a.queue[1:]
	if err := a.runLocked(j); err != nil {
		if j.msg.MessageID != "" {
			a.out.Emit(agent.Event{Type: agent.TypeError, Code: "send_failed", MessageID: j.msg.MessageID, Text: err.Error()})
		} else {
			a.out.Emit(agent.Event{Type: agent.TypeError, Code: "command_failed", Text: j.display + ": " + err.Error()})
		}
	}
}

// gone reports whether agy's process has ended (or never was). Called with
// mu held.
func (a *Adapter) gone() bool {
	if a.proc == nil {
		return true
	}
	select {
	case <-a.proc.done:
		return true
	default:
		return false
	}
}

// runLocked starts a job's turn. It is called with mu held and releases it.
func (a *Adapter) runLocked(j job) error {
	p, session := a.proc, a.session
	if p == nil || session == "" {
		a.mu.Unlock()
		return errClosed
	}
	text := j.text
	if j.msg.MessageID != "" {
		// What changed about the model's instructions since the session
		// was told goes with the message.
		text = agent.WithNote(a.notes.Switch(a.model), text)
	}
	blocks, err := promptBlocks(text, j.msg.Attachments)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	t := &turnState{id: newTurnID(), user: j.msg.MessageID, answer: newMessageID(), texts: map[string]*strings.Builder{},
		tools: map[string]*toolPart{}, model: a.model, effort: a.effort}
	t.compact = strings.TrimSpace(j.text) == "/compact"
	a.turn, a.prompting, a.promptFor = t, true, t
	// A command's turn has no user message: the chat shows the command
	// line the host journaled when it was given.
	var events []agent.Event
	if j.msg.MessageID != "" {
		events = append(events, agent.Event{Type: agent.TypeMessageState, MessageID: j.msg.MessageID, State: agent.MessageDelivered})
	}
	events = append(events, agent.Event{Type: agent.TypeTurnStarted, TurnID: t.id, MessageID: t.user})
	if j.msg.MessageID != "" {
		events = append(events, a.answerLocked(t)...)
	}
	a.out.Emit(events...)
	a.mu.Unlock()
	go a.prompt(p, session, t, blocks)
	return nil
}

// prompt runs one session/prompt to its answer and ends the turn with it.
func (a *Adapter) prompt(p *process, session string, t *turnState, blocks []contentBlock) {
	var res promptResult
	err := p.conn.call(context.Background(), "session/prompt", promptParams{SessionID: session, Prompt: blocks}, &res)
	a.mu.Lock()
	if a.promptFor == t {
		a.prompting, a.promptFor = false, nil
	}
	if a.turn != t {
		// The turn was ended already (a cancel agy did not answer in time):
		// what waited behind it goes now.
		a.mu.Unlock()
		go a.next()
		return
	}
	switch {
	case err != nil:
		a.failLocked(t, err)
	case t.agentErr.Len() > 0 && res.StopReason != "cancelled":
		a.failLocked(t, errors.New(strings.TrimSpace(t.agentErr.String())))
	case res.StopReason == "cancelled":
		t.cancelled = true
	case res.StopReason == "refusal":
		t.failure = "The model refused to go on."
	case res.StopReason == "max_tokens":
		t.failure = "The model's answer reached its token limit."
	case res.StopReason == "max_turn_requests":
		t.failure = "The turn reached the most model requests it may make."
	}
	if res.Usage != nil {
		// agy counts as the journal does: the input without what was read
		// from the cache, the output with the thinking in it (inputTokens +
		// outputTokens + cachedReadTokens = totalTokens, verified against
		// 1.5.22).
		t.usage.Input = res.Usage.InputTokens
		t.usage.Output = res.Usage.OutputTokens
		t.usage.Reasoning = res.Usage.ThoughtTokens
		t.usage.CacheRead = res.Usage.CachedReadTokens
		t.usage.CacheWrite = res.Usage.CachedWriteTokens
	}
	a.endTurnLocked("")
	a.mu.Unlock()
	go a.next()
}

// failLocked records why a prompt failed: a limit, Google asking for the
// account to be verified, a refused sign-in, or anything else.
func (a *Adapter) failLocked(t *turnState, err error) {
	said := backendMessage(err.Error())
	switch {
	case errors.Is(err, errClosed):
		t.failure = "The Antigravity CLI exited" + lastWords(a.proc)
	case isLimitError(err):
		t.limited = true
		t.failure = said
		t.renews = renewsAt(err.Error(), time.Now())
	case IsVerifyError(err.Error()):
		// Not a refused sign-in: the login stands, and works again once the
		// account is verified at Google (verify.go).
		t.failure = VerifyFailure
	case isAuthError(err):
		t.failure = said
		a.out.Emit(agent.Event{Type: agent.TypeError, Code: agent.ErrorAuth,
			Text: "The sign-in was refused: " + strings.TrimSuffix(said, ".") + ". Sign in again in Admin → Accounts."})
	default:
		t.failure = said
	}
}

// executorError is how agy marks an error of the model's backend that it
// writes into the answer (and then ends the turn as if it were one):
// "⚠ agent executor error: generating and executing: Error 400, Message: API
// key not valid. ..., Status: INVALID_ARGUMENT, Details: [...]" (1.5.22).
const executorError = "⚠ agent executor error:"

// backendWords picks the message and status out of a Google API error.
var backendWords = regexp.MustCompile(`Message: (.+?), Status: ([A-Z_]+)`)

// backendMessage is an error as the person reads it: a Google API error's
// message and status, without its details; anything else as it is.
func backendMessage(msg string) string {
	if m := backendWords.FindStringSubmatch(msg); m != nil {
		return strings.TrimSpace(m[1]) + " (" + m[2] + ")"
	}
	return strings.TrimSpace(msg)
}

// endTurnLocked closes the running turn: what streams is ended, the
// assistant message closed, and turn.ended written with what the turn cost.
// reason overrides the failure when set.
func (a *Adapter) endTurnLocked(reason string) {
	t := a.turn
	if t == nil || t.ended {
		return
	}
	t.ended = true
	a.turn = nil
	if reason != "" {
		t.failure = reason
	}
	outcome := agent.OutcomeCompleted
	switch {
	case t.limited:
		outcome = agent.OutcomeLimited
	case t.cancelled:
		outcome = agent.OutcomeInterrupted
	case t.failure != "":
		outcome = agent.OutcomeFailed
	}
	var events []agent.Event
	if outcome == agent.OutcomeFailed || outcome == agent.OutcomeLimited {
		// A command that failed says so where every turn's failure is.
		events = append(events, a.answerLocked(t)...)
	}
	events = append(events, a.closeOpenLocked(t, outcome == agent.OutcomeCompleted)...)
	if t.compact && outcome == agent.OutcomeCompleted {
		// agy compacts without a word; the chat says it, as for Claude Code.
		events = append(events, agent.Event{Type: agent.TypeNotice, Code: NoticeCompacted, Text: "The conversation was compacted."})
	}
	for _, id := range t.toolOrder {
		tp := t.tools[id]
		if tp.finished() {
			continue
		}
		tp.state = agent.PartInterrupted
		if tp.launched && outcome == agent.OutcomeCompleted {
			// A subagent the turn waited for has reported: it is done with
			// the turn.
			tp.state = agent.PartDone
		}
		events = append(events, tp.event(t.answer))
	}
	state := agent.MessageDone
	if outcome != agent.OutcomeCompleted {
		state = agent.MessageInterrupted
	}
	usage := t.usage
	if a.usage.Context > 0 {
		usage.Context, usage.Window = a.usage.Context, a.usage.Window
	}
	text := ""
	if outcome == agent.OutcomeFailed || outcome == agent.OutcomeLimited {
		text = t.failure
	}
	if t.shown {
		events = append(events, agent.Event{Type: agent.TypeMessageState, MessageID: t.answer, State: state})
	}
	events = append(events,
		agent.Event{Type: agent.TypeTurnEnded, TurnID: t.id, Outcome: outcome, Usage: &usage, CostUSD: t.cost, Text: text,
			ResetsAt: t.renews})
	a.held = ""
	if outcome == agent.OutcomeLimited {
		a.held = t.id
	}
	a.waits.Withdraw(func(turn, _ string) bool { return turn == t.id })
	a.cancelAsksLocked(t.id)
	a.out.Emit(events...)
}

// closeOpenLocked ends the text or reasoning part that streams.
func (a *Adapter) closeOpenLocked(t *turnState, done bool) []agent.Event {
	if t.open == "" {
		return nil
	}
	id, kind := t.open, t.openKind
	t.open, t.openKind = "", ""
	state := agent.PartDone
	if !done {
		state = agent.PartInterrupted
	}
	return []agent.Event{{Type: agent.TypePart, MessageID: t.answer, PartID: id, Kind: kind, State: state, Text: t.texts[id].String()}}
}

// Withdraw takes a message out of the queue while it waits there
// (agent.MessageWithdrawer); one agy was prompted with is agy's.
func (a *Adapter) Withdraw(_ context.Context, messageID string) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, j := range a.queue {
		if j.msg.MessageID == messageID {
			a.queue = append(a.queue[:i], a.queue[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

// Interrupt cancels the running turn (session/cancel); agy answers the
// prompt with stopReason cancelled. One that does not answer in cancelWait
// is ended here.
func (a *Adapter) Interrupt(context.Context) error {
	a.mu.Lock()
	t, p, session := a.turn, a.proc, a.session
	if t == nil || p == nil {
		a.mu.Unlock()
		return nil
	}
	t.cancelled = true
	// agy's own questions of the turn are answered "cancel": a question
	// left open would hold the prompt, and with it the cancel.
	a.cancelAsksLocked(t.id)
	a.mu.Unlock()
	a.waits.Withdraw(func(turn, _ string) bool { return turn == t.id })
	if err := p.conn.notify("session/cancel", sessionOnly{SessionID: session}); err != nil {
		return err
	}
	go func() {
		time.Sleep(cancelWait)
		a.mu.Lock()
		if a.turn == t {
			a.endTurnLocked("")
		}
		a.mu.Unlock()
		a.next()
		// A prompt agy still has not answered a while later means agy is
		// stuck: it is stopped, and the host starts it again, with the
		// queue (which waits for the prompt meanwhile).
		time.Sleep(cancelWait)
		a.mu.Lock()
		stuck := a.prompting && a.promptFor == t && a.proc == p && !a.ending
		a.mu.Unlock()
		if stuck {
			a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: "agent_restarted",
				Text: "The Antigravity CLI did not stop the turn, so it was restarted."})
			killGroup(p, syscall.SIGKILL)
		}
	}()
	return nil
}

// cancelAsksLocked ends the waits of agy's own questions of a turn, which
// answers each "cancel" to agy. Called with mu held.
func (a *Adapter) cancelAsksLocked(turnID string) {
	for _, q := range a.asks {
		if q.turn == turnID && q.cancel != nil {
			q.cancel()
		}
	}
}

// Answer hands an answer to agy's own question that waits for it
// (elicitation/create).
//
// A form takes only its fields' values: an answer that says more (a note, a
// question back, "You decide") is given to the form as far as it goes and
// reported ErrAskDeferred, so that the whole of it reaches agy as a message
// as well (AGENT-HOST.md §4.4).
func (a *Adapter) Answer(_ context.Context, askID string, answer json.RawMessage) error {
	a.mu.Lock()
	ask := a.asks[askID]
	a.mu.Unlock()
	err := a.waits.Answer(askID, answer)
	// Waits defers an answer in the person's own words to a choice; agy's
	// form has a field for those (mergeOthers), which carried them.
	if errors.Is(err, agent.ErrAskDeferred) && ask != nil && !askuser.SaysMore(ask.payload, withoutOthers(answer, ask.others)) {
		return nil
	}
	return err
}

// pendingAsk is one of agy's questions waiting for the person.
type pendingAsk struct {
	// turn is the turn it was asked in, and cancel ends its wait.
	turn    string
	cancel  context.CancelFunc
	payload json.RawMessage
	// others are the choices whose own words have a field of their own.
	others map[string]string
}

// withoutOthers is an answer without the own words of the choices whose
// words the form carries back in a field of their own (mergeOthers).
func withoutOthers(answer json.RawMessage, others map[string]string) json.RawMessage {
	if len(others) == 0 {
		return answer
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(answer, &doc) != nil {
		return answer
	}
	var answers map[string]json.RawMessage
	if json.Unmarshal(doc["answers"], &answers) != nil {
		return answer
	}
	for base := range others {
		raw, ok := answers[base]
		if !ok {
			continue
		}
		var one map[string]json.RawMessage
		if json.Unmarshal(raw, &one) != nil {
			// A bare value is the person's own words, or the options picked.
			var s string
			if json.Unmarshal(raw, &s) == nil {
				delete(answers, base)
			}
			continue
		}
		delete(one, "other")
		answers[base], _ = json.Marshal(one)
	}
	doc["answers"], _ = json.Marshal(answers)
	out, _ := json.Marshal(doc)
	return out
}

// Command runs one of agy's commands: compact, mode <id>, or a slash command
// agy offers, as a prompt of its own.
func (a *Adapter) Command(ctx context.Context, name, args string) error {
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	args = strings.TrimSpace(args)
	switch name {
	case "compact":
		return a.submitCommand("/compact", args)
	case "mode":
		return a.setMode(ctx, args)
	}
	a.mu.Lock()
	known := false
	for _, c := range a.commands {
		if c.Name == name {
			known = true
			break
		}
	}
	a.mu.Unlock()
	if !known {
		return agent.ErrUnknownCommand
	}
	return a.submitCommand("/"+name, args)
}

// submitCommand runs a slash command as a turn of its own, queued like a
// message.
func (a *Adapter) submitCommand(command, args string) error {
	text := command
	if args != "" {
		text += " " + args
	}
	j := job{text: text, display: text}
	a.mu.Lock()
	if a.ending {
		a.mu.Unlock()
		return errStopped
	}
	if a.prompting || a.turn != nil || len(a.queue) > 0 {
		a.queue = append(a.queue, j)
		a.mu.Unlock()
		return nil
	}
	return a.runLocked(j)
}

// promptBlocks is a message as ACP content: its text, each image inline,
// every other file as a link to its path, which agy reads itself.
func promptBlocks(text string, attachments []agent.Attachment) ([]contentBlock, error) {
	var blocks []contentBlock
	if text != "" {
		blocks = append(blocks, contentBlock{Type: "text", Text: text})
	}
	for _, att := range attachments {
		if att.Path == "" {
			continue
		}
		name := att.Name
		if name == "" {
			name = filepath.Base(att.Path)
		}
		mime := att.Mime
		if strings.HasPrefix(mime, "image/") && att.Size <= maxImage {
			raw, err := os.ReadFile(att.Path)
			if err != nil {
				return nil, fmt.Errorf("read the attachment %s: %w", name, err)
			}
			if len(raw) <= maxImage {
				blocks = append(blocks, contentBlock{Type: "image", MimeType: mime, Data: base64.StdEncoding.EncodeToString(raw)})
				continue
			}
		}
		blocks = append(blocks, contentBlock{Type: "resource_link", URI: "file://" + att.Path, Name: name, MimeType: mime})
	}
	if len(blocks) == 0 {
		blocks = append(blocks, contentBlock{Type: "text", Text: " "})
	}
	return blocks, nil
}

// isLimitError reports a refusal for the account's quota.
func isLimitError(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"quota", "resource_exhausted", "resource exhausted", "rate limit", "rate-limit",
		"ratelimit", "usage limit", "limit reached", "too many requests", "exhausted your", "out of credits"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return statusCode.MatchString(msg) && statusCode.FindStringSubmatch(msg)[1] == "429"
}

// statusCode is an HTTP status as Google's errors give it ("Error 429,",
// "status 429", "code 429", "HTTP 429"), not a number anywhere in the text.
var statusCode = regexp.MustCompile(`(?:error|status|code|http)[ :=]+(\d{3})\b`)

// resetAfter finds the wait in a quota error ("Your quota will reset after
// 2h17m58s.", as Google's backend words it).
var resetAfter = regexp.MustCompile(`(?i)reset(?:s)?\s+(?:after|in)\s+((?:\d+(?:\.\d+)?(?:h|m|s|ms))+)`)

// renewsAt is when the limit an error names renews, in Unix seconds from
// now; 0 when the error does not say.
func renewsAt(msg string, now time.Time) int64 {
	m := resetAfter.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	d, err := time.ParseDuration(m[1])
	if err != nil || d <= 0 || d > 30*24*time.Hour {
		return 0
	}
	return now.Add(d).Unix()
}

// isAuthError reports a missing or refused sign-in.
func isAuthError(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"authentication required", "not authenticated", "unauthenticated", "invalid_grant",
		"sign in again", "log in again", "login required", "invalid api key", "api key not valid", "api_key_invalid"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	if m := statusCode.FindStringSubmatch(msg); m != nil {
		return m[1] == "401"
	}
	return false
}
