//go:build !windows

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

func init() { agent.Register(Harness, func() agent.Adapter { return New() }) }

// The adapter's clock.
const (
	// initWait covers a cold start: agy unpacks its builtin skills and
	// migrates its state on the first run of an account.
	initWait = 90 * time.Second
	// sessionWait bounds opening a session: a load replays its history.
	sessionWait = 3 * time.Minute
	// callWait bounds the short calls (a model, a mode).
	callWait = 30 * time.Second
	// cancelWait is how long a cancelled prompt has to answer before the
	// turn is ended anyway.
	cancelWait = 15 * time.Second
	// stopGrace is how long agy has to exit after its stdin closed, and
	// again after SIGTERM.
	stopGrace = 5 * time.Second
	// drainWait is how long agy's output may stay open after it exited
	// (something it started still holding the pipe) before it is closed.
	drainWait = 3 * time.Second
	// maxImage is the largest image sent inline.
	maxImage = 20 << 20
)

// Notice codes this adapter writes.
const (
	NoticePermission = "permission_allowed"
	NoticeMode       = "mode"
	NoticeRetry      = "retry"
	NoticeCompacted  = "compacted"
	NoticeAuth       = "auth"
	NoticeHandoff    = "antigravity_handoff"
)

// Adapter drives one chat's `agy acp`.
type Adapter struct {
	out   *switchEmitter
	spec  agent.StartSpec
	bin   string
	waits agent.Waits

	mu   sync.Mutex
	proc *process
	// gen counts the processes this adapter started.
	gen     int
	session string
	model   string
	effort  string
	mode    string
	ending  bool
	// started is set once Start has succeeded.
	started bool
	version string
	// options is the session's settings as agy last said them.
	options []configOption
	models  *modelState
	modes   *modeState
	// commands are the slash commands agy offers (available_commands_update).
	commands []command
	notes    *agent.ModelNotes
	// plan is the account's plan as agy names it (Google AI Pro).
	plan string
	// asks are agy's questions that wait for the person, by ask id: their
	// payloads, for Answer to tell what a form cannot carry back.
	asks map[string]*pendingAsk

	// replay collects a session/load's history; nil when no load runs.
	replay *replay

	// prompting is whether a session/prompt waits for its answer, and
	// promptFor the turn it was sent for (which a cancel that agy did not
	// answer may have ended already).
	prompting bool
	promptFor *turnState
	turn      *turnState
	queue     []job
	// held is the turn the account's limit ended (AGENT-HOST.md §5.3,
	// agent.Outgoing.AfterTurn): the queue waits until a message written
	// after it, or a new adapter on another account, lets it go.
	held string
	// usage is the context as the last usage_update said it.
	usage agent.Usage
	state persisted
	// limitText is the last thing agy said about a limit, for the turn's
	// end.
	said map[string]bool
}

// New is an adapter, unstarted.
func New() *Adapter { return &Adapter{said: map[string]bool{}, asks: map[string]*pendingAsk{}} }

// process is one running `agy acp`.
type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	conn  *conn
	err   *tail
	done  chan struct{}
	werr  error
	// resume is whether agy resumes a session without replaying it.
	resume bool
}

// job is one thing that becomes a turn: a message, or a command agy runs as
// a prompt (/compact).
type job struct {
	msg     agent.Outgoing
	text    string
	display string
}

// persisted is what the adapter keeps beside the journal.
type persisted struct {
	Session string `json:"session,omitempty"`
	// Model and Effort are what the session was last set to, so that a
	// resume that does not restore them sets them again.
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	Mode   string `json:"mode,omitempty"`
}

func (a *Adapter) statePath() string { return filepath.Join(a.spec.StateDir, "antigravity.json") }

func (a *Adapter) loadState() {
	if a.spec.StateDir == "" {
		return
	}
	if raw, err := os.ReadFile(a.statePath()); err == nil {
		_ = json.Unmarshal(raw, &a.state)
	}
}

// saveState writes the state, atomically. Called with mu held.
func (a *Adapter) saveState() {
	if a.spec.StateDir == "" {
		return
	}
	raw, _ := json.Marshal(a.state)
	if err := os.MkdirAll(a.spec.StateDir, 0o700); err != nil {
		log.Printf("antigravity: %v", err)
		return
	}
	tmp := a.statePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		if err := os.Rename(tmp, a.statePath()); err != nil {
			log.Printf("antigravity: %v", err)
		}
	}
}

// ------------------------------------------------------------------ start

// Start brings agy up on the chat's session: the one spec.ResumeID names,
// or a new one.
func (a *Adapter) Start(ctx context.Context, spec agent.StartSpec, out agent.Emitter) error {
	a.out, a.spec = &switchEmitter{base: out}, spec
	a.model, a.effort = spec.Model, spec.Effort
	a.held = spec.Held
	if len(spec.Env) == 0 {
		// exec would pass the host's own environment.
		return errors.New("antigravity: the chat has no environment")
	}
	home := envValue(spec.Env, HomeEnv)
	if home == "" {
		return errors.New("antigravity: the account's folder is not known (" + HomeEnv + ")")
	}
	bin, err := agent.ResolveBinary(spec.Env, "agy", spec.Binary, envValue(spec.Env, BinaryEnv))
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	a.bin = bin
	a.loadState()
	// agy takes the appended system prompt anew at every session/new,
	// resume and load (verified against 1.5.22): the instructions of the
	// model the chat starts on go there, as Claude Code's do.
	a.notes = agent.NewModelNotes(spec)
	if err := a.startProcess(ctx, GeminiDir(home)); err != nil {
		return err
	}
	if err := a.openSession(ctx); err != nil {
		a.stopProcess(true)
		return err
	}
	a.mu.Lock()
	a.started = true
	a.mu.Unlock()
	a.emitInfo()
	if spec.First != nil {
		if err := a.Send(ctx, *spec.First); err != nil {
			a.out.Emit(agent.Event{Type: agent.TypeError, Code: "send_failed", MessageID: spec.First.MessageID, Text: err.Error()})
		}
	}
	return nil
}

// spawner is StartSpec.Spawn, or, for a spec without one (tests), a plain
// start in a process group of its own.
func (a *Adapter) spawner() func(*exec.Cmd) error {
	if a.spec.Spawn != nil {
		return a.spec.Spawn
	}
	return func(cmd *exec.Cmd) error {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd.Start()
	}
}

// startProcess starts `agy acp` for the account and initializes it; an
// API-key account is authenticated with its key.
func (a *Adapter) startProcess(ctx context.Context, geminiDir string) error {
	if err := os.MkdirAll(geminiDir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(a.bin, cliArgs(geminiDir)...)
	cmd.Dir = a.spec.Workdir
	cmd.Env = processEnv(a.spec.Env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	// stdout is a pipe of our own rather than StdoutPipe, so that agy's
	// exit is seen even when something it started still holds the pipe:
	// the read end is closed drainWait after the exit (as Claude's reap).
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	cmd.Stdout = stdoutW
	// A grandchild holding stderr must not hold Wait either.
	cmd.WaitDelay = drainWait
	p := &process{cmd: cmd, stdin: stdin, err: &tail{}, done: make(chan struct{})}
	cmd.Stderr = p.err
	if err := a.spawner()(cmd); err != nil {
		_ = stdout.Close()
		_ = stdoutW.Close()
		return fmt.Errorf("antigravity: start %s: %w", a.bin, err)
	}
	_ = stdoutW.Close()
	p.conn = newConn(stdin)
	a.mu.Lock()
	a.gen++
	gen := a.gen
	a.proc = p
	a.mu.Unlock()
	read := make(chan error, 1)
	go func() {
		read <- p.conn.read(stdout, func(fr *frame) { a.handle(gen, p, fr) })
	}()
	go func() {
		p.werr = cmd.Wait()
		var err error
		select {
		case err = <-read:
		case <-time.After(drainWait):
			_ = stdout.Close()
			err = <-read
		}
		_ = stdout.Close()
		if err == nil {
			err = errClosed
		}
		// done first: a turn that the closed connection ends must find the
		// process gone, and leave the queue to the adapter the host starts
		// next.
		close(p.done)
		p.conn.close(err)
		a.exited(gen, p)
	}()

	ictx, cancel := context.WithTimeout(ctx, initWait)
	defer cancel()
	var init initializeResult
	params := initializeParams{
		ProtocolVersion: protocolVersion,
		ClientInfo:      clientInfo{Name: "socrates", Title: "Socrates", Version: Version},
		ClientCapabilities: clientCapabilities{
			Elicitation: &elicitCaps{Form: &struct{}{}},
		},
	}
	if err := p.conn.call(ictx, "initialize", params, &init); err != nil {
		a.killProcess(p)
		return fmt.Errorf("antigravity: initialize: %w%s", err, lastWords(p))
	}
	a.mu.Lock()
	a.version = init.AgentInfo.Version
	p.resume = init.AgentCapabilities.SessionCapabilities.Resume != nil
	a.mu.Unlock()
	if key := envValue(a.spec.Env, KeyEnv); key != "" {
		if err := p.conn.call(ictx, "authenticate", map[string]any{
			"methodId": "gemini-api-key",
			"_meta":    map[string]any{"api-key": key, "apiKey": key},
		}, nil); err != nil {
			a.killProcess(p)
			return fmt.Errorf("antigravity: the API key was refused: %w", err)
		}
	}
	return nil
}

// lastWords is what a process said on stderr last, for an error.
func lastWords(p *process) string {
	if p == nil {
		return ""
	}
	if s := p.err.last(); s != "" {
		return " (" + s + ")"
	}
	return ""
}

// exited reports the process's end when nobody asked for it, and ends what
// waited on it.
func (a *Adapter) exited(gen int, p *process) {
	a.mu.Lock()
	// An exit before Start succeeded is Start's error, and one Park, Stop
	// or a restart caused is no news.
	expected := a.ending || a.gen != gen || !a.started
	t := a.turn
	if !expected && t != nil {
		t.failure = "The Antigravity CLI exited" + lastWords(p)
	}
	a.mu.Unlock()
	if expected {
		return
	}
	a.mu.Lock()
	a.endTurnLocked("")
	a.mu.Unlock()
	err := p.werr
	if err == nil {
		err = errors.New("exited")
	}
	a.out.Exited(fmt.Errorf("agy acp: %v%s", err, lastWords(p)))
}

// openSession creates the chat's session or opens the one to resume.
func (a *Adapter) openSession(ctx context.Context) error {
	p := a.current()
	servers, problems := sessionServers(a.spec)
	if len(problems) > 0 {
		a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: agent.NoticeMCP, Text: strings.Join(problems, "\n")})
	}
	sctx, cancel := context.WithTimeout(ctx, sessionWait)
	defer cancel()
	id := strings.TrimSpace(a.spec.ResumeID)
	if id == "" {
		prompt := a.systemPrompt(agent.WithConcise(agent.ModelPrompt(a.notes.Model, a.notes.Text), a.notes.Concise))
		var res sessionResult
		if err := p.conn.call(sctx, "session/new", newSessionParams{CWD: a.spec.Workdir, MCPServers: servers,
			Meta: metaAppend(prompt)}, &res); err != nil {
			return a.sessionError("start a session", err, p)
		}
		if res.SessionID == "" {
			return errors.New("antigravity: session/new named no session")
		}
		a.mu.Lock()
		a.session = res.SessionID
		a.state = persisted{Session: res.SessionID}
		a.saveState()
		a.applySessionLocked(res)
		a.mu.Unlock()
		a.out.Emit(agent.Event{Type: agent.TypeConversation, ConversationID: res.SessionID})
		return a.applyModel(sctx)
	}
	prompt := a.systemPrompt(agent.WithConcise(agent.ModelPrompt(a.notes.Model, a.notes.Text), a.notes.Concise))
	params := loadSessionParams{SessionID: id, CWD: a.spec.Workdir, MCPServers: servers, Meta: metaAppend(prompt)}
	conversation := agent.Event{Type: agent.TypeConversation, ConversationID: id}
	var res sessionResult
	var err error
	// A resume goes on without replaying the conversation; a load replays
	// it, which a rebuild reads and anything else drops. agy's resume
	// answers a session it cannot read with an error that does not say
	// whether it exists ("Failed to read session …; retry, or load it with
	// session/load"), and its load says "Session not found" (-32002): a
	// resume that fails is tried again as a load.
	resumed := false
	if !a.spec.Rebuild && a.canResume() {
		err = p.conn.call(sctx, "session/resume", params, &res)
		resumed = err == nil
	}
	var r *replay
	if !resumed {
		a.mu.Lock()
		a.replay = newReplay(a)
		a.mu.Unlock()
		err = p.conn.call(sctx, "session/load", params, &res)
		a.mu.Lock()
		r = a.replay
		a.replay = nil
		a.mu.Unlock()
	}
	if err != nil {
		var rerr *rpcError
		if errors.As(err, &rerr) && rerr.Code == codeSessionNotFound {
			return fmt.Errorf("antigravity: %s: %w: %v", id, agent.ErrConversationNotFound, err)
		}
		return a.sessionError("resume the session "+id, err, p)
	}
	res.SessionID = id
	a.mu.Lock()
	a.session = id
	a.state.Session = id
	a.saveState()
	a.applySessionLocked(res)
	a.mu.Unlock()
	if a.spec.Rebuild {
		events := r.events()
		events = append(events, agent.Event{Type: agent.TypeNotice, Code: agent.NoticeRebuilt,
			Text: "The chat history was read back from the Antigravity CLI's conversation."}, conversation)
		a.out.Emit(events...)
	} else {
		a.out.Emit(conversation)
	}
	return a.applyModel(sctx)
}

// codeSessionNotFound is agy's error code for a session it does not have.
const codeSessionNotFound = -32002

// canResume reports whether agy resumes a session without replaying it
// (sessionCapabilities.resume).
func (a *Adapter) canResume() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.proc != nil && a.proc.resume
}

// sessionError is a failed session/new, load or resume as Start reports it:
// a session agy does not know wraps ErrConversationNotFound, a missing
// sign-in says so.
func (a *Adapter) sessionError(what string, err error, p *process) error {
	msg := strings.ToLower(err.Error())
	switch {
	// Only words about the session itself: a load that fails on anything
	// else (a file, an MCP server not found) must not start the chat afresh.
	case strings.Contains(msg, "session not found"), strings.Contains(msg, "no such session"),
		strings.Contains(msg, "unknown session"), strings.Contains(msg, "invalid session"),
		strings.Contains(msg, "conversation not found"):
		return fmt.Errorf("antigravity: %s: %w: %v", what, agent.ErrConversationNotFound, err)
	case isAuthError(err):
		a.out.Emit(agent.Event{Type: agent.TypeError, Code: agent.ErrorAuth,
			Text: "The Antigravity CLI is not signed in on this account: " + err.Error()})
	}
	return fmt.Errorf("antigravity: %s: %w%s", what, err, lastWords(p))
}

// applySessionLocked takes what a session's opening said: its options,
// models and modes.
func (a *Adapter) applySessionLocked(res sessionResult) {
	if len(res.ConfigOptions) > 0 {
		a.options = res.ConfigOptions
	}
	if res.Models != nil {
		a.models = res.Models
	}
	if res.Modes != nil {
		a.modes = res.Modes
		a.mode = res.Modes.CurrentModeID
	}
	if tier := strings.TrimSpace(res.Meta.Antigravity.Tier.Name); tier != "" {
		a.plan = tier
	}
}

func (a *Adapter) current() *process {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.proc
}

// ------------------------------------------------------------------ park

// Park ends agy cleanly: the session is on disk and the next Start resumes
// it.
func (a *Adapter) Park(context.Context) error {
	a.stopProcess(false)
	return nil
}

// Stop ends agy now.
func (a *Adapter) Stop() error {
	a.stopProcess(true)
	return nil
}

// Release ends agy at once for another process to take the session over
// (agent.Releaser).
func (a *Adapter) Release(context.Context) error {
	a.stopProcess(true)
	return nil
}

// stopProcess ends the process: its stdin closed first (agy saves and
// exits), SIGTERM to its group after stopGrace, SIGKILL after another. now
// skips the grace.
func (a *Adapter) stopProcess(now bool) {
	a.mu.Lock()
	a.ending = true
	p := a.proc
	a.mu.Unlock()
	a.waits.Withdraw(func(string, string) bool { return true })
	if p == nil {
		return
	}
	if now {
		a.killProcess(p)
		return
	}
	_ = p.stdin.Close()
	select {
	case <-p.done:
		killGroup(p, syscall.SIGKILL)
		return
	case <-time.After(stopGrace):
	}
	killGroup(p, syscall.SIGTERM)
	select {
	case <-p.done:
		killGroup(p, syscall.SIGKILL)
		return
	case <-time.After(stopGrace):
	}
	a.killProcess(p)
}

func (a *Adapter) killProcess(p *process) {
	killGroup(p, syscall.SIGKILL)
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(stopGrace):
	}
}

// killGroup signals the process's group: agy, and what its commands left.
func killGroup(p *process, sig syscall.Signal) {
	if p == nil || p.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, sig)
}

// Background is nothing: agy's own background work ends with its turn, or
// is a subagent the turn waits for.
func (a *Adapter) Background() int { return 0 }

// PID is agy's process id.
func (a *Adapter) PID() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.proc == nil || a.proc.cmd.Process == nil {
		return 0
	}
	return a.proc.cmd.Process.Pid
}
