package server

// Recurring tasks (docs/design/TASKS.md): a chat's agent hands Socrates a job
// that a fresh agent does again and again, at an interval, until a run finds
// it done or somebody stops it. A task is a document in the store
// (store.Task); a run is an ordinary chat of its own - the same host, agent,
// accounts, automatic retry and switch at a limit as any other - that the
// lists leave out (its options' "task"), filed in the background so that it
// interrupts nobody. What a run has to tell goes to the chat that made the
// task as a message (post_task_update), which wakes its agent; a run that
// finds the job done ends the task (finish_recurring_task).
//
// The task clock is a loop like the chats' clock (schedule.go): every pass
// reads the tasks again, starts the runs that are due and looks after the
// runs going on, so everything it acts on survives a restart - the task's
// document says which run goes on, the run's journal how it stands. A run is
// claimed in the same write that moves the next one on (one run at a time,
// never two), a time that fell due while the server was down runs once at
// the first pass, and a run that does not end in time is stopped.
//
//	GET    /api/tasks                → {"tasks": [taskView…]}  ?chat= only that chat's
//	GET    /api/tasks/{id}           → {"task": taskView}       with the instructions and every run
//	POST   /api/tasks/{id}/run       → {"task"}  the next run now
//	POST   /api/tasks/{id}/pause     → {"task"}
//	POST   /api/tasks/{id}/resume    → {"task"}  its next run now
//	POST   /api/tasks/{id}/stop      → {"task"}  for good; a run going on is stopped
//	PATCH  /api/tasks/{id}           → {"task"}  title, instructions, every, model, effort
//	DELETE /api/tasks/{id}           → 204       the task, its runs' chats and its folder

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/agenthost"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/store"
	"github.com/saschazesiger/SocratesAgent/internal/termux"
)

// The task clock's rules.
const (
	// taskTick is the longest the clock sleeps between two passes.
	taskTick = 10 * time.Second
	// taskRunLimit is how long a run may take, retries after errors and a
	// switch at a limit included, before it is stopped.
	taskRunLimit = 3 * time.Hour
	// taskStartLimit is how long a run's instructions may wait to reach its
	// agent: a host that does not come up in that time will not.
	taskStartLimit = 15 * time.Minute
	// taskLimitGrace is how long a run that a usage limit stopped is given
	// to go on on another account (the automatic switch) before it counts
	// as ended.
	taskLimitGrace = 2 * time.Minute
	// taskMaxFailures is how many runs in a row may fail before the task
	// pauses and its chat is told, and taskMaxAutoPauses how often it may
	// pause so before it stops for good.
	taskMaxFailures   = 5
	taskMaxAutoPauses = 3
	// taskKeepRuns is how many of a task's last runs keep their chat, to be
	// read; older ones are deleted.
	taskKeepRuns = 5
	// taskPostsPerRun is how many updates one run may post.
	taskPostsPerRun = 5
	// tasksPerChat and tasksInAll bound the tasks that may run.
	tasksPerChat = 10
	tasksInAll   = 50
	// taskTitleRunes bounds a task's title.
	taskTitleRunes = 80
	// taskSummaryRunes is how much of a run's last words its history keeps.
	taskSummaryRunes = 600
)

// taskClock runs the recurring tasks.
type taskClock struct {
	srv *Server
	// clock is the time a test set (setNow), read while tool calls and
	// passes run on other goroutines; time.Now without one.
	clock atomic.Value
	wake  chan struct{}
	// runLimit, startLimit and limitGrace are the rules above, fields so
	// that a test can run them fast.
	runLimit   time.Duration
	startLimit time.Duration
	limitGrace time.Duration
	// mu keeps two passes (the loop's and one a test runs) from acting on
	// the same run at once.
	mu sync.Mutex
}

func newTaskClock(s *Server) *taskClock {
	return &taskClock{srv: s, wake: make(chan struct{}, 1),
		runLimit: taskRunLimit, startLimit: taskStartLimit, limitGrace: taskLimitGrace}
}

// now is the clock's time.
func (tc *taskClock) now() time.Time {
	if f, ok := tc.clock.Load().(func() time.Time); ok {
		return f()
	}
	return time.Now()
}

// setNow sets the clock a test runs the tasks on.
func (tc *taskClock) setNow(f func() time.Time) { tc.clock.Store(f) }

// poke makes the clock look again now.
func (tc *taskClock) poke() {
	if tc == nil {
		return
	}
	select {
	case tc.wake <- struct{}{}:
	default:
	}
}

// start runs the clock until ctx ends. The first pass runs at once.
func (tc *taskClock) start(ctx context.Context) {
	go func() {
		for {
			tc.pass(ctx)
			wait := taskTick
			if next := tc.nextDue(); next > 0 {
				wait = min(wait, max(time.UnixMilli(next).Sub(tc.now()), scheduleMinWait))
			}
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			case <-tc.wake:
				timer.Stop()
			}
		}
	}()
}

// nextDue is the earliest time a run is due, or zero.
func (tc *taskClock) nextDue() int64 {
	tasks, err := tc.srv.store.ListTasks()
	if err != nil {
		return 0
	}
	var next int64
	for _, t := range tasks {
		if t.State == store.TaskActive && t.Run == nil && t.NextRunAt > 0 && (next == 0 || t.NextRunAt < next) {
			next = t.NextRunAt
		}
	}
	return next
}

// pass looks after the runs going on and starts the runs that are due.
func (tc *taskClock) pass(ctx context.Context) {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	tasks, err := tc.srv.store.ListTasks()
	if err != nil {
		log.Printf("tasks: could not read them: %v", err)
		return
	}
	for i := range tasks {
		if ctx.Err() != nil {
			return
		}
		t := &tasks[i]
		if t.Run != nil {
			tc.watchRun(ctx, t)
			continue
		}
		if t.Live() && tc.expire(ctx, t) {
			continue
		}
		if t.State == store.TaskActive && t.NextRunAt > 0 && t.NextRunAt <= tc.now().UnixMilli() {
			tc.startRun(ctx, t)
		}
	}
	tc.sweepOrphans(ctx, tasks)
}

// expire ends a live task whose end date has come, and tells its chat; a
// task of the first builds, which has none, is given its end first. It
// reports whether the task ended. A run going on finishes first (the pass
// does not get here while one does).
func (tc *taskClock) expire(ctx context.Context, due *store.Task) bool {
	now := tc.now()
	if due.EndsAt == 0 {
		if _, err := tc.srv.store.UpdateTask(due.ID, func(t *store.Task) error {
			if t.EndsAt == 0 {
				t.EndsAt = max(t.CreatedAt+chattools.DefaultEndsDays*24*3600*1000, now.Add(24*time.Hour).UnixMilli())
			}
			return nil
		}); err == nil {
			tc.srv.events.poke()
		}
		return false
	}
	if due.EndsAt > now.UnixMilli() {
		return false
	}
	t, err := tc.srv.store.UpdateTask(due.ID, func(t *store.Task) error {
		if !t.Live() || t.Run != nil || t.EndsAt == 0 || t.EndsAt > now.UnixMilli() {
			return errNotDue
		}
		t.State, t.NextRunAt, t.EndedAt = store.TaskExpired, 0, now.UnixMilli()
		t.EndReason = "Ended on its end date, " + endWords(t.EndsAt) + "."
		return nil
	})
	if err != nil {
		return false
	}
	log.Printf("tasks: %s ended on its end date", t.ID)
	tc.srv.events.poke()
	tc.srv.tellTaskChat(ctx, &t, fmt.Sprintf("taskexpired-%s-%d", t.ID, t.EndsAt), "ended",
		fmt.Sprintf("The recurring task “%s” reached its end date and stopped, after %d run(s) and %d update(s).",
			t.Title, t.Runs, t.Posted),
		"Your recurring task “"+t.Title+"” (id "+t.ID+") reached its end date and stopped; its job may not be done. Tell "+
			"your person in a sentence. Only if they want it to go on, give it a new end with "+chattools.ChangeTask+
			` ({"ends": "..."}): it runs again then.`)
	return true
}

// sweepOrphans deletes the chats of runs whose task is gone: a run started
// in the moment its task was deleted.
func (tc *taskClock) sweepOrphans(ctx context.Context, tasks []store.Task) {
	known := make(map[string]bool, len(tasks))
	for _, t := range tasks {
		known[t.ID] = true
	}
	rows, err := tc.srv.store.ListSessions()
	if err != nil {
		return
	}
	for i := range rows {
		if o := taskOfRow(&rows[i]); o != nil && !known[o.Task] {
			if _, err := tc.srv.store.GetTask(o.Task); !errors.Is(err, store.ErrNotFound) {
				continue
			}
			log.Printf("tasks: run chat %s: its task %s is gone; deleting it", rows[i].ID, o.Task)
			if err := tc.srv.deleteSession(ctx, rows[i].ID); err == nil {
				tc.srv.hub.endSession(rows[i].ID, "This run of a recurring task was deleted.")
			}
			if dir := rows[i].Workdir; tc.srv.ownTaskFolder(dir) {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

/* --------------------------------------------------------------- a run */

// runOptions is what a run's chat says about the run it is.
type runOptions struct {
	Task string `json:"id"`
	N    int    `json:"run"`
}

// taskOfRow is the run a chat is, nil for a chat that is none.
func taskOfRow(row *store.Session) *runOptions {
	if row == nil || len(row.Options) == 0 {
		return nil
	}
	var o struct {
		Task *runOptions `json:"task"`
	}
	if json.Unmarshal(row.Options, &o) != nil || o.Task == nil || o.Task.Task == "" {
		return nil
	}
	return o.Task
}

// errNotDue is a claim of a run that is not due any more.
var errNotDue = errors.New("not due")

// startRun claims the task's next run and starts it: a chat of its own, its
// first message the run's instructions.
func (tc *taskClock) startRun(ctx context.Context, due *store.Task) {
	srv := tc.srv
	now := tc.now()
	id := termux.NewID()
	t, err := srv.store.UpdateTask(due.ID, func(t *store.Task) error {
		if t.State != store.TaskActive || t.Run != nil || t.NextRunAt <= 0 || t.NextRunAt > now.UnixMilli() {
			return errNotDue
		}
		t.Runs++
		t.Run = &store.TaskRun{N: t.Runs, Chat: id, StartedAt: now.UnixMilli()}
		t.NextRunAt = now.Add(time.Duration(t.EveryS) * time.Second).UnixMilli()
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNotDue) && !errors.Is(err, store.ErrTaskGone) {
			log.Printf("tasks: %s: could not claim its run: %v", due.ID, err)
		}
		return
	}
	srv.events.poke()
	if err := srv.makeRunChat(ctx, &t, id); err != nil {
		log.Printf("tasks: %s: run %d did not start: %v", t.ID, t.Run.N, err)
		if row, gerr := srv.store.GetSession(id); gerr == nil {
			_ = srv.deleteSession(ctx, row.ID)
		}
		tc.endRun(ctx, t.ID, id, store.RunNotStarted, "", err.Error(), true)
		return
	}
	log.Printf("tasks: %s: run %d started in chat %s", t.ID, t.Run.N, id)
}

// makeRunChat makes a run's chat and sends it the run's instructions.
func (s *Server) makeRunChat(ctx context.Context, t *store.Task, id string) error {
	settings := s.Settings()
	if refused := checkChatHarness(t.Harness, settings); refused != nil {
		return errors.New(refused.msg)
	}
	if err := os.MkdirAll(t.Workdir, 0o755); err != nil {
		return fmt.Errorf("its folder: %w", err)
	}
	// A run names no account, so it needs one Socrates may use by itself
	// (accountHub.pick); it switches at a limit to another such, and always
	// goes on by itself when the limit renews: nobody waits on it.
	if err := s.accounts.automaticRefusal(t.Harness); err != nil {
		return err
	}
	opts := withChatAccount(nil, "", true)
	opts = withAutoContinue(opts, true)
	if len(t.MCP) > 0 && string(t.MCP) != "null" {
		opts = withOption(opts, "mcp", t.MCP)
	}
	opts = withOption(opts, "task", runOptions{Task: t.ID, N: t.Run.N})
	row := &store.Session{
		ID: id, ClientID: "task-" + t.ID + "-run-" + strconv.Itoa(t.Run.N),
		Title:       fmt.Sprintf("%s · run %d", t.Title, t.Run.N),
		TitleSource: store.TitleUser, Harness: t.Harness, Model: t.Model, Effort: t.Effort,
		Workdir: t.Workdir, WorkdirMode: store.WorkdirCustom,
		Kind: store.KindChat, State: store.StateRunning, Options: opts,
	}
	if err := s.store.CreateSession(row); err != nil {
		return err
	}
	if row.ID != id {
		return errors.New("its chat was made twice")
	}
	// The task may have been deleted or stopped while this run started.
	if now, err := s.store.GetTask(t.ID); err != nil || now.Run == nil || now.Run.Chat != id || !now.Live() {
		return errors.New("the task was deleted or stopped while the run started")
	}
	// A run interrupts nobody: no push, no question in the person's way,
	// and the other chats do not see it (chattools.go awake).
	if err := s.store.SetSessionStatus(id, store.StatusBackground); err != nil {
		return err
	}
	if _, err := agenthost.MakePages(s.dataDir, id); err != nil {
		log.Printf("tasks: run chat %s: could not make its pages folder: %v", id, err)
	}
	p, err := s.chats.peer(id)
	if err != nil {
		return err
	}
	p.report()
	one, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	code, answer := p.command(one, agenthost.Command{Op: agenthost.OpSend, ClientID: row.ClientID,
		Text: s.runPrompt(t), Notice: agent.NoticeTaskRun,
		Reason: fmt.Sprintf("Run %d of the recurring task “%s”, started by Socrates.", t.Run.N, t.Title)})
	if code >= 300 && code != http.StatusAccepted {
		return fmt.Errorf("its instructions could not be sent: %v", answer["error"])
	}
	s.events.poke()
	return nil
}

// watchRun looks at a run going on: ended, it is put down in the task's
// history; past its time, it is stopped.
func (tc *taskClock) watchRun(ctx context.Context, t *store.Task) {
	srv := tc.srv
	run := t.Run
	row, err := srv.store.GetSession(run.Chat)
	if errors.Is(err, store.ErrNotFound) {
		tc.endRun(ctx, t.ID, run.Chat, store.RunStopped, "", "Its chat was deleted.", false)
		return
	}
	age := tc.now().Sub(time.UnixMilli(run.StartedAt))
	if err != nil {
		// The store did not answer: the run waits, but never past its time.
		if age > tc.runLimit {
			tc.endRun(ctx, t.ID, run.Chat, store.RunTimedOut, "", "Its chat could not be read: "+err.Error(), true)
		}
		return
	}
	if !t.Live() && !(t.State == store.TaskDone && t.EndRun == run.N) {
		// The task was stopped: this run goes. One that finished the task
		// ends its turn by itself.
		tc.stopRun(ctx, row.ID)
		tc.endRun(ctx, t.ID, row.ID, store.RunStopped, srv.runSummary(row.ID), "", false)
		return
	}
	if age > tc.runLimit {
		tc.stopRun(ctx, row.ID)
		// A run whose own turn completed and that was only asked for its
		// news did its work.
		tc.endRun(ctx, t.ID, row.ID, store.RunTimedOut, srv.runSummary(row.ID),
			fmt.Sprintf("It was still going after %s and was stopped.", tc.runLimit), !run.Asked)
		return
	}
	p, err := srv.chats.peer(row.ID)
	if err != nil {
		return
	}
	sum := p.summary()
	if !sum.Asked {
		if age > tc.startLimit {
			reason := "Its agent did not take up the instructions."
			if why := p.hostFailure(); why != "" {
				reason += " " + why
			}
			// Nothing to read in it, and its instructions would start an
			// agent whenever a host came up: the chat goes.
			tc.endRun(ctx, t.ID, row.ID, store.RunNotStarted, "", reason, true)
			if err := srv.deleteSession(ctx, row.ID); err == nil {
				srv.hub.endSession(row.ID, "This run of a recurring task did not start, and was deleted.")
			}
		}
		return
	}
	// An agent that stopped working after it took the instructions up says
	// so by its process, not by a turn's end.
	if sum.Process == agent.ProcessFailed && !sum.TurnRunning && sum.LastAt > 0 &&
		tc.now().Sub(time.UnixMilli(sum.LastAt)) > tc.startLimit {
		why := "Its agent stopped working."
		if detail := p.hostFailure(); detail != "" {
			why += " " + detail
		}
		tc.stopRun(ctx, row.ID)
		tc.endRun(ctx, t.ID, row.ID, store.RunFailed, srv.runSummary(row.ID), why, true)
		return
	}
	if sum.TurnRunning || sum.Queued > 0 || sum.LastOutcome == "" {
		return
	}
	// Background work of the agent's (a shell, a subagent) may still
	// report and post: the run goes on until it is done, within its time.
	if sum.LastOutcome == agent.OutcomeCompleted && (sum.Tasks > 0 || sum.Agents > 0) {
		return
	}
	if pending, err := srv.store.Outbox(row.ID); err != nil || len(pending) > 0 {
		// A message, a switch or a continue is on its way to the agent.
		return
	}
	brief, _ := srv.chats.briefOfChat(row.ID)
	// The run's own turn completed, and it was asked for its news: however
	// that question's turn ended, the run did its work.
	if run.Asked && sum.LastOutcome != agent.OutcomeCompleted && !(sum.LastOutcome == agent.OutcomeFailed && srv.willRetry(row.ID)) {
		tc.endRun(ctx, t.ID, row.ID, store.RunCompleted, srv.runSummary(row.ID), "", false)
		return
	}
	switch sum.LastOutcome {
	case agent.OutcomeCompleted:
		summary := srv.runSummary(row.ID)
		if tc.askForNews(ctx, t, row.ID, summary) {
			return
		}
		tc.endRun(ctx, t.ID, row.ID, store.RunCompleted, summary, "", false)
	case agent.OutcomeInterrupted:
		tc.endRun(ctx, t.ID, row.ID, store.RunStopped, srv.runSummary(row.ID), "Its turn was stopped.", false)
	case agent.OutcomeFailed:
		if srv.willRetry(row.ID) {
			return
		}
		tc.endRun(ctx, t.ID, row.ID, store.RunFailed, srv.runSummary(row.ID), srv.runFailure(row.ID), true)
	case agent.OutcomeLimited:
		// The automatic switch carries the turn on on another account; a
		// run with none left ends, and the next one tries again.
		if ended := sum.LastAt; ended > 0 && tc.now().Sub(time.UnixMilli(ended)) < tc.limitGrace {
			return
		}
		why := "A usage limit stopped it, and no other account had room."
		if brief.Limit != nil && brief.Limit.RenewsAt > 0 {
			why += " The limit renews " + time.UnixMilli(brief.Limit.RenewsAt).Format("2006-01-02 15:04") + "."
		}
		tc.endRun(ctx, t.ID, row.ID, store.RunFailed, srv.runSummary(row.ID), why, true)
	}
}

// askForNews asks a run that ended without posting, without ending the task
// and without saying that nothing was new, once, whether it had news: a small
// model writes its news into its answer, which nobody reads. It reports
// whether it asked (the run goes on with that turn).
func (tc *taskClock) askForNews(ctx context.Context, t *store.Task, chatID, summary string) bool {
	run := t.Run
	if run.Asked || run.Posted > 0 || !t.Live() || saysNothingNew(summary) {
		return false
	}
	if _, err := tc.srv.store.UpdateTask(t.ID, func(t *store.Task) error {
		// What the pass read may be old: a post or a finish in the meantime
		// is news told.
		if t.Run == nil || t.Run.Chat != chatID || t.Run.Asked || t.Run.Posted > 0 || !t.Live() {
			return errNotDue
		}
		t.Run.Asked = true
		return nil
	}); err != nil {
		return false
	}
	p, err := tc.srv.chats.peer(chatID)
	if err != nil {
		return false
	}
	one, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	code, answer := p.command(one, agenthost.Command{Op: agenthost.OpSend, ClientID: fmt.Sprintf("task-%s-run-%d-ask", t.ID, run.N),
		Text: chattools.AskNews, Notice: agent.NoticeTaskRun, Reason: "Socrates asked the run whether it had news."})
	if code >= 300 && code != http.StatusAccepted {
		log.Printf("tasks: %s: run %d could not be asked for its news: %v", t.ID, run.N, answer["error"])
		return false
	}
	log.Printf("tasks: %s: run %d said nothing; asked it for its news", t.ID, run.N)
	return true
}

// saysNothingNew is chattools.SaysNothingNew.
func saysNothingNew(summary string) bool { return chattools.SaysNothingNew(summary) }

// hostFailure is why the chat's host could not be brought up, "" when
// nothing says.
func (p *chatPeer) hostFailure() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hostErr
}

// stopRun stops a run's agent: its turn is interrupted and its host goes.
func (tc *taskClock) stopRun(ctx context.Context, chatID string) {
	p, err := tc.srv.chats.peer(chatID)
	if err != nil {
		return
	}
	p.mu.Lock()
	running := p.brief.Summary.TurnRunning
	p.mu.Unlock()
	if running {
		one, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, _ = p.command(one, agenthost.Command{Op: agenthost.OpInterrupt, ClientID: "task-stop-" + chatID})
		cancel()
	}
	// Nothing on its way reaches it any more, and its agent goes now rather
	// than once it is idle.
	if err := tc.srv.store.ClearOutbox(chatID); err != nil {
		log.Printf("tasks: run chat %s: could not clear its outbox: %v", chatID, err)
	}
	one, cancel := context.WithTimeout(ctx, 10*time.Second)
	p.stopHost(one)
	cancel()
}

// endRun puts the run in chatID down in its task's history with how it
// ended. failed counts it against the task: after taskMaxFailures in a row
// the task pauses, and its chat is told. The run's chat is filed done (so
// that nothing continues it), its agent is put to rest, and the chats of
// runs older than the last taskKeepRuns go.
func (tc *taskClock) endRun(ctx context.Context, taskID, chatID, outcome, summary, failure string, failed bool) {
	srv := tc.srv
	at := tc.now().UnixMilli()
	paused := false
	t, err := srv.store.UpdateTask(taskID, func(t *store.Task) error {
		if t.Run == nil || t.Run.Chat != chatID {
			return errNotDue
		}
		if outcome == store.RunCompleted && t.State == store.TaskDone && t.EndRun == t.Run.N {
			outcome = store.RunFinished
		}
		t.Finish(outcome, cutRunes(strings.TrimSpace(summary), taskSummaryRunes), failure, at)
		switch {
		case failed:
			t.Failures++
		case outcome == store.RunCompleted || outcome == store.RunFinished:
			t.Failures = 0
		}
		if t.State == store.TaskActive && t.Failures >= taskMaxFailures {
			t.AutoPauses++
			t.NextRunAt, t.EndedAt = 0, at
			if t.AutoPauses >= taskMaxAutoPauses {
				// Resumed and failing again and again: it ends here, and
				// only a new task starts it over.
				t.State = store.TaskStopped
				t.EndReason = fmt.Sprintf("Stopped after %d failed runs in a row, paused %d times before. The last: %s",
					t.Failures, t.AutoPauses-1, failure)
			} else {
				t.State, t.AutoPaused = store.TaskPaused, true
				t.EndReason = fmt.Sprintf("Paused after %d failed runs in a row. The last: %s", t.Failures, failure)
			}
			paused = true
		}
		return nil
	})
	if err != nil {
		if !errors.Is(err, errNotDue) && !errors.Is(err, store.ErrTaskGone) {
			log.Printf("tasks: %s: could not put its run down: %v", taskID, err)
		}
		return
	}
	log.Printf("tasks: %s: run in chat %s ended: %s %s", taskID, chatID, outcome, failure)
	// What the run left in the task's notes is kept as a version of its own.
	if n := lastRunN(&t); n > 0 {
		srv.keepNotesVersion(&t, "run-"+strconv.Itoa(n))
	}
	if row, err := srv.store.GetSession(chatID); err == nil {
		if row.Status != store.StatusDone {
			if err := srv.store.SetSessionStatus(chatID, store.StatusDone); err != nil {
				log.Printf("tasks: run chat %s: could not file it done: %v", chatID, err)
			}
		}
		srv.chats.park(chatID)
	}
	srv.pruneRuns(ctx, &t)
	srv.events.poke()
	if paused && t.State == store.TaskStopped {
		srv.tellTaskChat(ctx, &t, fmt.Sprintf("taskpaused-%s-%d", t.ID, t.Runs), "stopped",
			fmt.Sprintf("The recurring task “%s” failed %d times in a row again and is stopped for good. The last run: %s",
				t.Title, t.Failures, failure),
			"Socrates stopped your recurring task “"+t.Title+"” (id "+t.ID+"): it kept failing after it was resumed. "+
				"Tell your person briefly why, if you can tell. Do not make it again unless they ask you to.")
	} else if paused {
		srv.tellTaskChat(ctx, &t, fmt.Sprintf("taskpaused-%s-%d", t.ID, t.Runs), "paused",
			fmt.Sprintf("The recurring task “%s” failed %d times in a row and is paused. The last run: %s",
				t.Title, t.Failures, failure),
			"Socrates paused your recurring task “"+t.Title+"” (id "+t.ID+"): its last runs failed. Tell your person "+
				"briefly why, if you can tell, and what would fix it. Do not resume it by yourself: the person resumes "+
				"it, or you do with new instructions that fix what failed ("+chattools.ChangeTask+
				` with {"paused": false, "instructions": "..."}).`)
	}
}

// runSummary is the end of what a run's agent said in its last turn.
func (s *Server) runSummary(chatID string) string {
	p, err := s.chats.peer(chatID)
	if err != nil {
		return ""
	}
	var out string
	_ = p.view(func(proj *agent.Projection) {
		if proj.LastTurn != nil {
			out = turnAnswer(proj, proj.LastTurn.ID)
		}
	})
	if r := []rune(out); len(r) > taskSummaryRunes {
		out = "…" + string(r[len(r)-taskSummaryRunes:])
	}
	return out
}

// runFailure is why a run's last turn failed, in the turn's own words.
func (s *Server) runFailure(chatID string) string {
	p, err := s.chats.peer(chatID)
	if err != nil {
		return "Its turn failed."
	}
	why := ""
	_ = p.view(func(proj *agent.Projection) {
		if proj.LastTurn != nil {
			why = strings.TrimSpace(proj.LastTurn.Error)
		}
	})
	if why == "" {
		return "Its turn failed."
	}
	return "Its turn failed: " + cutRunes(why, 300)
}

// pruneRuns deletes the chats of a task's runs older than its last
// taskKeepRuns, and every one of them when the task is gone (t nil, taskID
// the task's id then).
func (s *Server) pruneRuns(ctx context.Context, t *store.Task) {
	s.deleteRunChats(ctx, t.ID, func(n int) bool {
		return t.Run == nil || n != t.Run.N
	}, taskKeepRuns)
}

// deleteRunChats deletes the chats of a task's runs that drop says may go,
// keeping the newest keep of them.
func (s *Server) deleteRunChats(ctx context.Context, taskID string, drop func(n int) bool, keep int) {
	rows, err := s.store.ListSessions()
	if err != nil {
		return
	}
	type runChat struct {
		id string
		n  int
	}
	var runs []runChat
	for i := range rows {
		if o := taskOfRow(&rows[i]); o != nil && o.Task == taskID && drop(o.N) {
			runs = append(runs, runChat{rows[i].ID, o.N})
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].n > runs[j].n })
	for i, r := range runs {
		if i < keep {
			continue
		}
		if err := s.deleteSession(ctx, r.id); err != nil {
			log.Printf("tasks: %s: could not delete the chat of run %d: %v", taskID, r.n, err)
			continue
		}
		s.hub.endSession(r.id, "This run of a recurring task was deleted.")
	}
}

/* ------------------------------------------------------ the run's prompt */

// runPrompt is the first message of a run: what the task is, its
// instructions, what earlier runs did, and how a run goes about it.
func (s *Server) runPrompt(t *store.Task) string {
	parent := "a chat that is gone"
	if row, err := s.store.GetSession(t.Chat); err == nil {
		parent = "the chat “" + row.Title + "”"
	}
	b := chattools.RunBrief{
		Task: t.ID, Title: t.Title, N: t.Run.N, Every: everyWords(t.EveryS), Next: nextRunWords(t.EveryS),
		Parent: parent, Made: time.UnixMilli(t.CreatedAt).Format("2006-01-02"),
		Started:      time.UnixMilli(t.Run.StartedAt).Format("2006-01-02 15:04 MST"),
		Instructions: t.Instructions, Workdir: t.Workdir, Ran: len(t.History) > 0, Ends: endWords(t.EndsAt), Quiet: t.Quiet,
		NotesBy: s.notesBy(t),
	}
	b.Notes, b.NotesCut = notesForRun(s.taskNotes(t))
	for _, post := range t.Posts {
		b.Posts = append(b.Posts, fmt.Sprintf("%s, run %d: %s", time.UnixMilli(post.At).Format("2006-01-02 15:04"), post.Run,
			flat(cutRunes(post.Text, 1500))))
	}
	for _, r := range t.History[max(0, len(t.History)-5):] {
		line := fmt.Sprintf("Run %d, %s: %s", r.N, time.UnixMilli(r.StartedAt).Format("2006-01-02 15:04"), runOutcomeWords(r.Outcome))
		if r.Posted > 0 {
			line += fmt.Sprintf(", posted %d update(s)", r.Posted)
		}
		if r.Error != "" {
			line += ". " + flat(r.Error)
		}
		if r.Summary != "" {
			line += ". It said at the end: " + flat(r.Summary)
		}
		b.Runs = append(b.Runs, line)
	}
	return chattools.RunPrompt(b)
}

// flat is text on one line.
func flat(text string) string { return strings.Join(strings.Fields(text), " ") }

func runOutcomeWords(outcome string) string {
	switch outcome {
	case store.RunCompleted:
		return "completed"
	case store.RunFinished:
		return "finished the task"
	case store.RunFailed:
		return "failed"
	case store.RunTimedOut:
		return "timed out"
	case store.RunNotStarted:
		return "did not start"
	case store.RunStopped:
		return "was stopped"
	}
	return outcome
}

/* -------------------------------------------------------- the intervals */

var everyPart = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(minutes?|mins?|m|hours?|hrs?|h|days?|d|weeks?|w)`)

// parseEvery reads an interval as an agent writes it: "30m", "6h", "1d",
// "1h30m", "2 days", or a bare number of minutes.
func parseEvery(text string) (time.Duration, error) {
	return parseSpan(text, chattools.MaxEveryMinutes)
}

// parseSpan reads a span as parseEvery does, of at most maxMinutes.
func parseSpan(text string, maxMinutes float64) (time.Duration, error) {
	text = strings.TrimSpace(strings.ToLower(text))
	if text == "" {
		return 0, errors.New("say how often, such as \"6h\"")
	}
	if n, err := strconv.ParseFloat(text, 64); err == nil {
		if math.IsNaN(n) || n < 0 || n > maxMinutes {
			return 0, fmt.Errorf("%q is not a span: a number of minutes up to %s", text, spanWords(int64(maxMinutes*60), false))
		}
		return time.Duration(n * float64(time.Minute)), nil
	}
	rest := everyPart.ReplaceAllString(text, "")
	if strings.Trim(rest, " ,and") != "" {
		return 0, fmt.Errorf("%q is not an interval: write a number and a unit, such as \"30m\", \"6h\" or \"1d\"", text)
	}
	var total time.Duration
	for _, m := range everyPart.FindAllStringSubmatch(text, -1) {
		n, _ := strconv.ParseFloat(m[1], 64)
		if n > maxMinutes {
			return 0, fmt.Errorf("%q is longer than %s", text, spanWords(int64(maxMinutes*60), false))
		}
		unit := time.Minute
		switch m[2][0] {
		case 'h':
			unit = time.Hour
		case 'd':
			unit = 24 * time.Hour
		case 'w':
			unit = 7 * 24 * time.Hour
		}
		total += time.Duration(n * float64(unit))
	}
	if total > time.Duration(maxMinutes*float64(time.Minute)) {
		return 0, fmt.Errorf("%q is longer than %s", text, spanWords(int64(maxMinutes*60), false))
	}
	return total, nil
}

// endsAt is when a task ends that is given an end: a span from now ("2w")
// or a day ("2026-12-31", the end of that day here) - within MaxEndsDays,
// and in the future. Nothing given is DefaultEndsDays from now.
func endsAt(text string, now time.Time) (int64, error) {
	text = strings.TrimSpace(text)
	limit := now.Add(chattools.MaxEndsDays * 24 * time.Hour)
	if text == "" {
		return now.Add(chattools.DefaultEndsDays * 24 * time.Hour).UnixMilli(), nil
	}
	var at time.Time
	slack := time.Duration(0)
	if day, err := time.ParseInLocation("2006-01-02", text, time.Local); err == nil {
		// The end of that day; a day a year ahead is still a year.
		at, slack = day.AddDate(0, 0, 1).Add(-time.Second), 24*time.Hour
	} else if moment, err := time.Parse(time.RFC3339, text); err == nil {
		at = moment
	} else if _, err := strconv.ParseFloat(text, 64); err == nil {
		return 0, fmt.Errorf("%q has no unit: write a span such as \"30d\" or \"2w\", or a date such as \"2026-12-31\"", text)
	} else {
		span, err := parseSpan(text, chattools.MaxEndsDays*24*60)
		if err != nil {
			return 0, fmt.Errorf("%v, or a date such as \"2026-12-31\"", err)
		}
		at = now.Add(span)
	}
	switch {
	case !at.After(now.Add(time.Minute)):
		return 0, errors.New("the end has to be in the future")
	case at.After(limit.Add(slack)):
		return 0, fmt.Errorf("a task runs at most %d days", chattools.MaxEndsDays)
	}
	return at.UnixMilli(), nil
}

// untilWords is " until <its end>", "" for a task without one yet.
func untilWords(at int64) string {
	if at <= 0 {
		return ""
	}
	return " until " + endWords(at)
}

// endWords is a task's end as a run and the agent are told it.
func endWords(at int64) string {
	if at <= 0 {
		return ""
	}
	return time.UnixMilli(at).Format("2006-01-02 15:04 MST")
}

// checkEvery is an interval a task may have.
func checkEvery(text string) (time.Duration, error) {
	d, err := parseEvery(text)
	if err != nil {
		return 0, err
	}
	if d < chattools.MinEveryMinutes*time.Minute {
		return 0, fmt.Errorf("a task runs at most every %d minutes", chattools.MinEveryMinutes)
	}
	if d > chattools.MaxEveryMinutes*time.Minute {
		return 0, errors.New("a task runs at least every 30 days")
	}
	return d.Round(time.Minute), nil
}

// everyWords is an interval in words: "every 6 hours", "every day".
func everyWords(seconds int64) string {
	return "every " + spanWords(seconds, true)
}

// nextRunWords is when the next run starts, after one that starts now.
func nextRunWords(seconds int64) string {
	return "in " + spanWords(seconds, false)
}

func spanWords(seconds int64, every bool) string {
	d := time.Duration(seconds) * time.Second
	var parts []string
	unit := func(n int64, one string) {
		if n == 1 {
			parts = append(parts, "1 "+one)
		} else if n > 1 {
			parts = append(parts, fmt.Sprintf("%d %ss", n, one))
		}
	}
	days := int64(d / (24 * time.Hour))
	hours := int64(d % (24 * time.Hour) / time.Hour)
	minutes := int64(d % time.Hour / time.Minute)
	if every && days == 1 && hours == 0 && minutes == 0 {
		return "day"
	}
	if every && days == 0 && hours == 1 && minutes == 0 {
		return "hour"
	}
	unit(days, "day")
	unit(hours, "hour")
	unit(minutes, "minute")
	if len(parts) == 0 {
		return "minute"
	}
	return strings.Join(parts, " ")
}

/* ---------------------------------------------------------- the tools */

// newTaskID is a task's id: short enough for an agent to pass around.
func newTaskID() string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return "task_" + hex.EncodeToString(b[:])
}

// taskArgs is the arguments of the task tools.
type taskArgs struct {
	Task         string  `json:"task"`
	Title        string  `json:"title"`
	Instructions string  `json:"instructions"`
	Every        string  `json:"every"`
	FirstRunIn   string  `json:"first_run_in"`
	Model        string  `json:"model"`
	Effort       string  `json:"effort"`
	Ends         string  `json:"ends"`
	OnUpdate     string  `json:"on_update"`
	Notes        *string `json:"notes"`
	Paused       *bool   `json:"paused"`
	Reason       string  `json:"reason"`
	Text         string  `json:"text"`
	Update       string  `json:"update"`
}

// taskTool answers a call of one of the task tools; ok is false for a tool
// that is not one of them.
func (t *chatToolServer) taskTool(ctx context.Context, row *store.Session, tool string, raw json.RawMessage) (chattools.Response, bool) {
	var a taskArgs
	_ = json.Unmarshal(raw, &a)
	s := t.srv
	run := taskOfRow(row)
	fail := func(text string) (chattools.Response, bool) { return chattools.Response{Text: text, Error: true}, true }
	switch tool {
	case chattools.PostUpdate, chattools.FinishTask:
		if run == nil {
			return fail("This chat is no run of a recurring task.")
		}
		if tool == chattools.PostUpdate {
			return s.postUpdate(ctx, row, run, a.Text), true
		}
		// The first call of a run only asks the run to make sure: a small
		// model takes "this run is over" for "the task is done", and fills
		// in any yes a schema offers it.
		if _, refused := s.currentRun(row, run); refused != "" {
			return fail(refused)
		}
		first := false
		if _, err := s.store.UpdateTask(run.Task, func(t *store.Task) error {
			if t.Run == nil || t.Run.Chat != row.ID || t.Run.FinishAsked {
				return errNotDue
			}
			t.Run.FinishAsked, first = true, true
			return nil
		}); err == nil && first {
			return chattools.Response{Text: chattools.FinishCheck}, true
		}
		return s.finishTask(ctx, row, run, a.Reason, a.Update), true
	case chattools.CreateTask, chattools.ListTasks, chattools.ChangeTask, chattools.StopTask:
		if run != nil {
			return fail("A run of a recurring task makes and changes no tasks.")
		}
	default:
		return chattools.Response{}, false
	}
	switch tool {
	case chattools.CreateTask:
		return s.createTask(row, a), true
	case chattools.ListTasks:
		return s.listTasks(row), true
	case chattools.ChangeTask:
		return s.changeTask(row, a), true
	}
	return s.stopTaskTool(ctx, row, a), true
}

// createTask is create_recurring_task.
func (s *Server) createTask(row *store.Session, a taskArgs) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	title := flat(a.Title)
	instructions := strings.TrimSpace(a.Instructions)
	switch {
	case title == "":
		return fail("Give the task a title.")
	case instructions == "":
		return fail("Give the task its instructions: what every run does.")
	case len([]rune(instructions)) > chattools.MaxInstructions:
		return fail(fmt.Sprintf("The instructions are longer than %d characters.", chattools.MaxInstructions))
	}
	title = cutRunes(title, taskTitleRunes)
	every, err := checkEvery(a.Every)
	if err != nil {
		return fail("every: " + err.Error() + ".")
	}
	var wait time.Duration
	if strings.TrimSpace(a.FirstRunIn) != "" {
		if wait, err = parseEvery(a.FirstRunIn); err != nil {
			return fail("first_run_in: " + err.Error() + ".")
		}
		if wait < 0 || wait > chattools.MaxEveryMinutes*time.Minute {
			return fail("first_run_in: at most 30 days.")
		}
	}
	tasks, err := s.store.ListTasks()
	if err != nil {
		return fail(err.Error())
	}
	mine, all := 0, 0
	for _, t := range tasks {
		if t.Live() {
			all++
			if t.Chat == row.ID {
				mine++
			}
		}
	}
	if mine >= tasksPerChat {
		return fail(fmt.Sprintf("This chat has %d recurring tasks already, the most it may: stop one first (%s).", mine, chattools.StopTask))
	}
	if all >= tasksInAll {
		return fail(fmt.Sprintf("Socrates runs %d recurring tasks already, the most it may. Tell the person.", all))
	}
	settings := s.Settings()
	if refused := checkChatHarness(row.Harness, settings); refused != nil {
		return fail(refused.msg)
	}
	model, effort := row.Model, row.Effort
	if p, err := s.chats.peer(row.ID); err == nil {
		if sum := p.summary(); sum.Model != "" {
			model, effort = sum.Model, sum.Effort
		}
	}
	if strings.TrimSpace(a.Model) != "" || strings.TrimSpace(a.Effort) != "" {
		if strings.TrimSpace(a.Model) == "" {
			a.Model = model
		}
		if model, effort, err = s.taskModel(row.Harness, a.Model, a.Effort); err != nil {
			return fail(err.Error())
		}
	}
	quiet, err := quietOf(a.OnUpdate, false)
	if err != nil {
		return fail(err.Error())
	}
	id := newTaskID()
	workdir, err := harnesses.ResolveWorkdir(settings, harnesses.WorkdirDynamic, "", "task", id[len("task_"):])
	if err != nil {
		return fail("Its folder could not be made: " + err.Error())
	}
	now := s.tasks.now()
	ends, err := endsAt(a.Ends, now)
	if err != nil {
		return fail("ends: " + err.Error() + ".")
	}
	if ends <= now.Add(wait).UnixMilli() {
		return fail("ends: the task would end before its first run.")
	}
	task := &store.Task{
		ID: id, Chat: row.ID, Title: title, Instructions: instructions, EveryS: int64(every / time.Second),
		Harness: row.Harness, Model: model, Effort: effort, MCP: chatOption(row.Options, "mcp"), Workdir: workdir,
		State: store.TaskActive, NextRunAt: now.Add(wait).UnixMilli(), EndsAt: ends, Quiet: quiet,
	}
	if err := s.store.CreateTask(task); err != nil {
		return fail(err.Error())
	}
	s.tasks.poke()
	s.events.poke()
	when := "The first run starts now"
	if wait > 0 {
		when = "The first run starts " + nextRunWords(int64(wait/time.Second))
	}
	log.Printf("tasks: %s made by chat %s: %q %s", id, row.ID, title, everyWords(task.EveryS))
	endNote := ""
	if strings.TrimSpace(a.Ends) == "" {
		endNote = fmt.Sprintf(" It ends after the default %d days: if the person said how long it should run, give it "+
			"that end now (%s with ends).", chattools.DefaultEndsDays, chattools.ChangeTask)
	}
	return chattools.Response{Text: fmt.Sprintf("Made the recurring task “%s” (id %s): it runs %s on %s%s.%s %s; "+
		"the person sees it in this chat. %s - do not wait for them: tell the person "+
		"it is set up, and end your turn.", title, id, everyWords(task.EveryS), modelOr(model), untilWords(ends), endNote, when,
		updatesWords(quiet, strings.TrimSpace(a.OnUpdate) == ""))}
}

// quietOf reads a task tool's on_update: whether the task's updates go to
// the person alone (chattools.OnUpdateNotify) or wake the chat's agent
// (OnUpdateWake); left out, it is as.
func quietOf(onUpdate string, as bool) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(onUpdate)) {
	case "":
		return as, nil
	case chattools.OnUpdateNotify:
		return true, nil
	case chattools.OnUpdateWake:
		return false, nil
	}
	return as, fmt.Errorf("on_update: say %q (an update goes straight to the person, without waking you) or %q "+
		"(every update starts a turn of yours).", chattools.OnUpdateNotify, chattools.OnUpdateWake)
}

// updatesWords is what a task's updates do, for the agent that made or
// changed it; unsaid is a task made without on_update, which wakes.
func updatesWords(quiet, unsaid bool) string {
	switch {
	case quiet:
		return "Its updates go straight to the person, as a notification and into this chat, without waking you (on_update " +
			chattools.OnUpdateNotify + "): you read them with the next message you get. If you told the person you would do " +
			"or say something once it happens, make it " + chattools.OnUpdateWake + " now with " + chattools.ChangeTask +
			", or you will not be woken to do it"
	case unsaid:
		return "Every update starts a turn of yours (on_update " + chattools.OnUpdateWake + ", as none was given): if the " +
			"person only wants to be told, make it " + chattools.OnUpdateNotify + " now with " + chattools.ChangeTask
	}
	return "Every update arrives here as a message and starts a turn of yours (on_update " + chattools.OnUpdateWake + ")"
}

func modelOr(model string) string {
	if model == "" {
		return "the agent's default model"
	}
	return model
}

// chatOption is one option of a chat's, raw; nil when it has none.
func chatOption(raw json.RawMessage, key string) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields[key]
}

// listTasks is list_recurring_tasks.
func (s *Server) listTasks(row *store.Session) chattools.Response {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return chattools.Response{Text: err.Error(), Error: true}
	}
	var b strings.Builder
	n := 0
	for _, t := range tasks {
		if t.Chat != row.ID {
			continue
		}
		n++
		fmt.Fprintf(&b, "\n- id %s: “%s”, %s, runs %s on %s, %d run(s), %d update(s) posted", t.ID, t.Title,
			taskStateWords(&t, s.tasks.now()), everyWords(t.EveryS), modelOr(t.Model), t.Runs, t.Posted)
		if t.Live() && t.EndsAt > 0 {
			b.WriteString(", ends " + endWords(t.EndsAt))
		}
		if t.Live() {
			if t.Quiet {
				b.WriteString(", updates notify the person without waking you (on_update " + chattools.OnUpdateNotify + ")")
			} else {
				b.WriteString(", updates wake you (on_update " + chattools.OnUpdateWake + ")")
			}
		}
		if t.EndReason != "" {
			b.WriteString(". " + flat(t.EndReason))
		}
		if len(t.History) > 0 {
			last := t.History[len(t.History)-1]
			fmt.Fprintf(&b, ". Last run (%d, %s): %s", last.N, time.UnixMilli(last.StartedAt).Format("2006-01-02 15:04"), runOutcomeWords(last.Outcome))
			if last.Error != "" {
				b.WriteString(", " + flat(last.Error))
			}
			if last.Summary != "" {
				b.WriteString(", said: " + strings.TrimRight(flat(cutRunes(last.Summary, 300)), ". "))
			}
		}
		if len(t.Posts) > 0 {
			post := t.Posts[len(t.Posts)-1]
			fmt.Fprintf(&b, ". Last update (%s): %s", time.UnixMilli(post.At).Format("2006-01-02 15:04"), flat(cutRunes(post.Text, 300)))
		}
		b.WriteString("\n  Instructions: " + flat(cutRunes(t.Instructions, 500)))
		if notes := strings.TrimSpace(s.taskNotes(&t)); notes != "" {
			b.WriteString("\n  Notes (" + chattools.NotesFile + "): " + flat(cutRunes(notes, 800)))
		}
	}
	if n == 0 {
		return chattools.Response{Text: "This chat has no recurring tasks."}
	}
	return chattools.Response{Text: fmt.Sprintf("This chat has %d recurring task(s):", n) + b.String()}
}

// taskStateWords is how a task stands, for its chat's agent.
func taskStateWords(t *store.Task, now time.Time) string {
	switch {
	case t.Run != nil && t.Live():
		return fmt.Sprintf("active, run %d going on now", t.Run.N)
	case t.State == store.TaskActive && t.NextRunAt > 0:
		left := time.UnixMilli(t.NextRunAt).Sub(now)
		if left <= 0 {
			return "active, its next run starting now"
		}
		return "active, its next run " + nextRunWords(int64(left/time.Second))
	case t.State == store.TaskPaused:
		return "paused"
	case t.State == store.TaskDone:
		return "done"
	case t.State == store.TaskStopped:
		return "stopped"
	case t.State == store.TaskExpired:
		return "ended on its end date"
	}
	return t.State
}

// ownTask is a task of the chat row, or the words of the refusal.
func (s *Server) ownTask(row *store.Session, id string) (store.Task, string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.Task{}, "Name the task: its id, as list_recurring_tasks gives it."
	}
	t, err := s.store.GetTask(id)
	if err != nil || t.Chat != row.ID {
		return store.Task{}, fmt.Sprintf("This chat has no recurring task %q; list_recurring_tasks names those it has.", id)
	}
	return t, ""
}

// changeTask is change_recurring_task.
func (s *Server) changeTask(row *store.Session, a taskArgs) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	current, refused := s.ownTask(row, a.Task)
	if refused != "" {
		return fail(refused)
	}
	if a.Paused != nil && !*a.Paused && current.AutoPaused && strings.TrimSpace(a.Instructions) == "" {
		return fail("Socrates paused this task because its runs failed. Resume it only with new instructions that fix " +
			"what failed, or leave it to the person (they resume it in the chat).")
	}
	edit := taskEdit{Title: a.Title, Instructions: a.Instructions, Every: a.Every, Model: a.Model,
		Effort: a.Effort, Ends: a.Ends, Paused: a.Paused, Notes: a.Notes, notesBy: "agent"}
	if strings.TrimSpace(a.OnUpdate) != "" {
		quiet, err := quietOf(a.OnUpdate, current.Quiet)
		if err != nil {
			return fail(err.Error())
		}
		edit.Quiet = &quiet
	}
	t, err := s.editTask(current.ID, edit, "Paused by the agent of its chat.")
	if err != nil {
		return fail(err.Error())
	}
	return chattools.Response{Text: fmt.Sprintf("Changed the recurring task “%s” (id %s): it is %s and runs %s on %s%s. %s.",
		t.Title, t.ID, taskStateWords(&t, s.tasks.now()), everyWords(t.EveryS), modelOr(t.Model), untilWords(t.EndsAt),
		updatesWords(t.Quiet, false))}
}

// taskEdit is a change to a task, by its agent's tool or the person's form:
// what is empty stays as it is.
type taskEdit struct {
	Title        string `json:"title"`
	Instructions string `json:"instructions"`
	Every        string `json:"every"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Ends         string `json:"ends"`
	Paused       *bool  `json:"paused"`
	// Quiet is whether the task's updates go to the person alone
	// (store.Task.Quiet); nil leaves it.
	Quiet *bool `json:"quiet"`
	// Notes replaces the task's notes (tasknotes.go), "" clears them; nil
	// leaves them. notesBy is who wrote them: "person" or "agent".
	Notes   *string `json:"notes"`
	notesBy string
}

// errEdit is a change refused for what it asks, in words for whoever asked.
type errEdit struct {
	text string
	// status is the HTTP status the person's form is answered with; 0 is
	// 400.
	status int
}

func (e errEdit) Error() string { return e.text }

// editTask checks a change and makes it. A task that ended takes none.
func (s *Server) editTask(id string, e taskEdit, pausedBy string) (store.Task, error) {
	current, err := s.store.GetTask(id)
	if err != nil {
		return current, errEdit{"There is no such task.", http.StatusNotFound}
	}
	revive := current.State == store.TaskExpired && strings.TrimSpace(e.Ends) != ""
	if !current.Live() && !revive {
		if current.State == store.TaskExpired {
			return current, errEdit{"The task reached its end date. Give it a new end (ends) to run it again.", http.StatusConflict}
		}
		return current, errEdit{"The task is " + current.State + ": it does not run any more. Make a new one instead.", http.StatusConflict}
	}
	if revive && current.AutoPaused && pausedBy != "" && strings.TrimSpace(e.Instructions) == "" {
		// The agent's own change (pausedBy says whose): a task Socrates paused
		// for failing runs comes back only with instructions that fix them.
		return current, errEdit{"Socrates had paused this task because its runs failed. Give it a new end only with new " +
			"instructions that fix what failed, or leave it to the person.", http.StatusConflict}
	}
	now := s.tasks.now()
	var ends int64
	if strings.TrimSpace(e.Ends) != "" {
		if ends, err = endsAt(e.Ends, now); err != nil {
			return current, errEdit{"ends: " + err.Error() + ".", 0}
		}
	}
	var every time.Duration
	if strings.TrimSpace(e.Every) != "" {
		if every, err = checkEvery(e.Every); err != nil {
			return current, errEdit{"every: " + err.Error() + ".", 0}
		}
	}
	instructions := strings.TrimSpace(e.Instructions)
	if len([]rune(instructions)) > chattools.MaxInstructions {
		return current, errEdit{fmt.Sprintf("The description is longer than %d characters.", chattools.MaxInstructions), 0}
	}
	model, effort := current.Model, current.Effort
	if strings.TrimSpace(e.Model) != "" || strings.TrimSpace(e.Effort) != "" {
		want := strings.TrimSpace(e.Model)
		if want == "" {
			want = current.Model
		}
		if model, effort, err = s.taskModel(current.Harness, want, e.Effort); err != nil {
			return current, errEdit{err.Error(), 0}
		}
	}
	t, err := s.store.UpdateTask(id, func(t *store.Task) error {
		if e.Paused != nil && !*e.Paused && ends == 0 && t.EndsAt > 0 && t.EndsAt <= now.UnixMilli() {
			return errEdit{"The task is past its end date: give it a new end (ends) to run it again.", http.StatusConflict}
		}
		if title := flat(e.Title); title != "" {
			t.Title = cutRunes(title, taskTitleRunes)
		}
		if instructions != "" {
			t.Instructions = instructions
		}
		t.Model, t.Effort = model, effort
		if e.Quiet != nil {
			t.Quiet = *e.Quiet
		}
		if ends > 0 {
			t.EndsAt = ends
			if t.State == store.TaskExpired {
				t.State, t.NextRunAt, t.EndedAt, t.EndReason, t.Failures = store.TaskActive, now.UnixMilli(), 0, "", 0
				t.AutoPaused, t.AutoPauses = false, 0
			}
		}
		if every > 0 {
			t.EveryS = int64(every / time.Second)
			if t.State == store.TaskActive {
				t.NextRunAt = s.tasks.nextAfterChange(t)
			}
		}
		if e.Paused != nil {
			s.tasks.setPaused(t, *e.Paused, pausedBy)
		}
		// An end that comes before the next run would end the task
		// without it.
		if ends > 0 && t.State == store.TaskActive && t.Run == nil && t.NextRunAt > 0 && ends <= t.NextRunAt {
			return errEdit{"ends: the task would end before its next run (" + endWords(t.NextRunAt) + ").", 0}
		}
		return nil
	})
	if err != nil {
		return t, err
	}
	if e.Notes != nil {
		by := e.notesBy
		if by == "" {
			by = "person"
		}
		if err := s.writeTaskNotes(&t, *e.Notes, by); err != nil {
			return t, err
		}
	}
	s.tasks.poke()
	s.events.poke()
	return t, nil
}

// taskModels is the models a task of the harness may run on, as the agent is
// told about them: the person's favourites first, then what the agent
// reported. None when the catalogue does not know (Codex lists none).
func (s *Server) taskModels(harness string, wait bool) []harnesses.Model {
	if s.catalog == nil {
		return nil
	}
	snap, ok := s.catalog.Cached()
	if !ok && wait {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		snap = s.catalog.Get(ctx)
		cancel()
	}
	a, found := snap.Agent(harness)
	if !found {
		return nil
	}
	seen := map[string]bool{}
	var out []harnesses.Model
	for _, list := range [][]harnesses.Model{a.Picks, a.Models} {
		for _, m := range list {
			if m.ID != "" && !seen[m.ID] {
				seen[m.ID] = true
				out = append(out, m)
			}
		}
	}
	return out
}

// toolModels is taskModels as the chat tools carry them, cut to what the
// tool's description lists and a little more.
func (s *Server) toolModels(harness string) []chattools.TaskModel {
	var out []chattools.TaskModel
	// A launch does not wait for a discovery: without a list, the tool
	// says what an id is, and the server checks it when it comes.
	for _, m := range s.taskModels(harness, false) {
		if len(out) == chattools.MaxTaskModels+20 {
			break
		}
		out = append(out, chattools.TaskModel{ID: m.ID, Label: m.Label, Hint: m.Hint, Efforts: m.Efforts})
	}
	return out
}

// taskModel is the model and effort a task runs on, from what was asked: a
// model by its id or its name ("Sonnet"), and an effort it offers - its own
// default when none is asked for. A harness whose models are not known
// takes any id.
func (s *Server) taskModel(harness, want, effort string) (string, string, error) {
	want, effort = strings.TrimSpace(want), strings.ToLower(strings.TrimSpace(effort))
	models := s.taskModels(harness, true)
	if len(models) == 0 {
		return want, effort, nil
	}
	if want == "" {
		// No model: the agent's own default, with the effort asked for.
		return "", effort, nil
	}
	found, _ := findModel(models, want)
	if found == nil {
		var ids []string
		for i, m := range models {
			if i == chattools.MaxTaskModels {
				ids = append(ids, "…")
				break
			}
			ids = append(ids, m.ID)
		}
		return "", "", fmt.Errorf("model: %q is none of this agent's models; take one of %s", want, strings.Join(ids, ", "))
	}
	switch {
	case effort == "":
		effort = found.DefaultEffort
	case len(found.Efforts) > 0 && !slices.Contains(found.Efforts, effort):
		return "", "", fmt.Errorf("effort: %s takes %s, not %q", found.ID, strings.Join(found.Efforts, ", "), effort)
	case len(found.Efforts) == 0:
		effort = ""
	}
	return found.ID, effort, nil
}

// findModel is the model of models that want names: by its id or its name
// ("Sonnet"), else by a word only one model has ("opus 1m", "flash"), else by
// a full id whose words contain exactly one listed id (the claude-haiku-5-5
// an agent knows its models by is the list's haiku). exact says it was its id
// or its name; nil when none or more than one fits.
func findModel(models []harnesses.Model, want string) (*harnesses.Model, bool) {
	want = strings.TrimSpace(want)
	var found *harnesses.Model
	lower := strings.ToLower(want)
	if want == "" {
		return nil, false
	}
	for i := range models {
		if strings.EqualFold(models[i].ID, want) {
			return &models[i], true
		}
	}
	if found == nil {
		for i := range models {
			if strings.EqualFold(models[i].Label, want) {
				return &models[i], true
			}
		}
	}
	// The same words, written another way ("GPT 6.2 Sol" is gpt-6.2-sol).
	if in := dashedWords(want); in != "--" {
		for i := range models {
			if dashedWords(models[i].ID) == in || dashedWords(models[i].Label) == in {
				return &models[i], true
			}
		}
	}
	if found == nil {
		// A name that is part of exactly one model's ("opus 1m", "flash").
		var hits []*harnesses.Model
		for i := range models {
			if lower != "" && (strings.Contains(strings.ToLower(models[i].ID), lower) || strings.Contains(strings.ToLower(models[i].Label), lower)) {
				hits = append(hits, &models[i])
			}
		}
		if len(hits) == 1 {
			found = hits[0]
		}
	}
	if found == nil {
		// A full id that names exactly one model's id among its words: the
		// claude-haiku-5-5 an agent knows its models by is the list's haiku.
		in := dashedWords(want)
		var hits []*harnesses.Model
		for i := range models {
			if id := dashedWords(models[i].ID); len(id) >= 5 && strings.Contains(in, id) {
				hits = append(hits, &models[i])
			}
		}
		if len(hits) == 1 {
			found = hits[0]
		}
	}
	return found, false
}

// dashedWords is a name's letters and digits in lower case, each run of them
// between dashes: "GPT 6.2 Sol" and "gpt-6.2-sol" are both "-gpt-6-2-sol-".
func dashedWords(v string) string {
	return "-" + strings.Join(strings.FieldsFunc(strings.ToLower(v), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), "-") + "-"
}

// nextAfterChange is when a task runs next once its interval changed: an
// interval after its last run started, now at the earliest.
func (tc *taskClock) nextAfterChange(t *store.Task) int64 {
	now := tc.now().UnixMilli()
	last := int64(0)
	switch {
	case t.Run != nil:
		last = t.Run.StartedAt
	case len(t.History) > 0:
		last = t.History[len(t.History)-1].StartedAt
	}
	if last == 0 {
		return max(now, t.NextRunAt)
	}
	return max(now, last+t.EveryS*1000)
}

// setPaused pauses or resumes a live task; a resumed task runs at once.
func (tc *taskClock) setPaused(t *store.Task, paused bool, reason string) {
	now := tc.now().UnixMilli()
	switch {
	case paused && t.State == store.TaskActive:
		t.State, t.NextRunAt, t.EndedAt, t.EndReason = store.TaskPaused, 0, now, reason
	case !paused && t.State == store.TaskPaused:
		t.State, t.NextRunAt, t.EndedAt, t.EndReason, t.Failures, t.AutoPaused = store.TaskActive, now, 0, "", 0, false
	}
}

// stopTaskTool is stop_recurring_task.
func (s *Server) stopTaskTool(ctx context.Context, row *store.Session, a taskArgs) chattools.Response {
	current, refused := s.ownTask(row, a.Task)
	if refused != "" {
		return chattools.Response{Text: refused, Error: true}
	}
	reason := flat(a.Reason)
	if reason == "" {
		reason = "Stopped by the agent of its chat."
	}
	t, err := s.stopTask(ctx, current.ID, reason)
	if err != nil {
		return chattools.Response{Text: err.Error(), Error: true}
	}
	return chattools.Response{Text: fmt.Sprintf("Stopped the recurring task “%s” (id %s): no run follows.", t.Title, t.ID)}
}

// stopTask ends a task for good; a run going on is stopped at the clock's
// next pass, which is poked at once.
func (s *Server) stopTask(ctx context.Context, id, reason string) (store.Task, error) {
	t, err := s.store.UpdateTask(id, func(t *store.Task) error {
		if !t.Live() {
			return nil
		}
		t.State, t.NextRunAt, t.EndedAt, t.EndReason = store.TaskStopped, 0, s.tasks.now().UnixMilli(), reason
		return nil
	})
	if err != nil {
		return t, err
	}
	s.tasks.poke()
	s.events.poke()
	return t, nil
}

// currentRun is the task a run's chat belongs to, when that chat is the run
// going on, or the words of the refusal.
func (s *Server) currentRun(row *store.Session, run *runOptions) (store.Task, string) {
	t, err := s.store.GetTask(run.Task)
	if err != nil {
		return t, "The recurring task of this run is gone: nothing can be posted. End your turn."
	}
	if t.Run == nil || t.Run.Chat != row.ID {
		return t, "This run has ended: nothing it posts reaches anyone any more. End your turn."
	}
	return t, ""
}

// postUpdate is post_task_update: the text goes to the task's chat as a
// message, from the task.
func (s *Server) postUpdate(ctx context.Context, row *store.Session, run *runOptions, text string) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	text = strings.TrimSpace(text)
	if text == "" {
		return fail(`The update is empty: post_task_update takes {"text": "the update, in Markdown"}.`)
	}
	if len([]rune(text)) > chattools.MaxUpdate {
		return fail(fmt.Sprintf("The update is longer than %d characters: say it shorter.", chattools.MaxUpdate))
	}
	if _, refused := s.currentRun(row, run); refused != "" {
		return fail(refused)
	}
	// The update's number is taken in the same write that counts it: two
	// posts at once are two messages, never one taken for the other.
	tooMany := false
	t, err := s.store.UpdateTask(run.Task, func(t *store.Task) error {
		if t.Run == nil || t.Run.Chat != row.ID {
			return errNotDue
		}
		if t.Run.Posted >= taskPostsPerRun {
			tooMany = true
			return errNotDue
		}
		t.AddPost(text, s.tasks.now().UnixMilli())
		return nil
	})
	switch {
	case tooMany:
		return fail(fmt.Sprintf("This run has posted %d updates, the most one run may. End your turn.", taskPostsPerRun))
	case err != nil:
		return fail("This run has ended: nothing it posts reaches anyone any more. End your turn.")
	}
	if code, msg := s.deliverUpdate(ctx, &t, text, t.Run.Posted, ""); code >= 300 && code != http.StatusAccepted {
		return fail("The update could not be posted: " + msg)
	}
	s.events.poke()
	if t.Quiet {
		return chattools.Response{Text: "Posted. The person has it, as a notification and in the chat that made the task."}
	}
	return chattools.Response{Text: "Posted. The agent of the chat that made the task has it and tells the person."}
}

// finishTask is finish_recurring_task: the task is done, no run follows; the
// task's chat hears why, with the last update when there is one.
func (s *Server) finishTask(ctx context.Context, row *store.Session, run *runOptions, reason, update string) chattools.Response {
	fail := func(text string) chattools.Response { return chattools.Response{Text: text, Error: true} }
	reason, update = flat(reason), strings.TrimSpace(update)
	if reason == "" {
		return fail(`Say why the task is done: finish_recurring_task takes {"reason": "...", "update": "..."}.`)
	}
	if len([]rune(update)) > chattools.MaxUpdate {
		return fail(fmt.Sprintf("The update is longer than %d characters: say it shorter.", chattools.MaxUpdate))
	}
	t, refused := s.currentRun(row, run)
	if refused != "" {
		return fail(refused)
	}
	if !t.Live() {
		return fail("The task is " + t.State + " already. End your turn.")
	}
	now := s.tasks.now().UnixMilli()
	t, err := s.store.UpdateTask(t.ID, func(t *store.Task) error {
		if t.Run == nil || t.Run.Chat != row.ID {
			return errNotDue
		}
		t.State, t.NextRunAt, t.EndedAt, t.EndReason, t.EndRun = store.TaskDone, 0, now, reason, t.Run.N
		if update != "" {
			t.AddPost(update, now)
		} else {
			// The word that it is done is a message too, with a number of
			// its own.
			t.Run.Posted++
		}
		return nil
	})
	if err != nil {
		return fail("The task could not be finished: " + err.Error())
	}
	text := update
	if text == "" {
		text = "The task is done: " + reason
	}
	if t.Quiet && update != "" {
		// A quiet post carries no note: what it means is in its words,
		// for the person and for the agent that reads it later.
		text += "\n\n*The task is done (" + reason + "): no run follows.*"
	}
	if code, msg := s.deliverUpdate(ctx, &t, text, t.Run.Posted, reason); code >= 300 && code != http.StatusAccepted {
		log.Printf("tasks: %s: the word that it is done did not reach its chat: %s", t.ID, msg)
	}
	s.events.poke()
	return chattools.Response{Text: "The task is finished: no run follows. Its chat has been told. End your turn."}
}

// deliverUpdate sends an update of the run going on into the task's chat,
// as a message from the task; finished is the reason the task ended with
// it, "" while it goes on. It answers as sendMessage does.
func (s *Server) deliverUpdate(ctx context.Context, t *store.Task, text string, k int, finished string) (int, string) {
	note := fmt.Sprintf("This message is not from your person: it is an update that run %d of your recurring task “%s” "+
		"(id %s, runs %s) posted. Tell your person what they need to know of it, briefly and in your own words, and do "+
		"what they asked you to do once this happened.", t.Run.N, t.Title, t.ID, everyWords(t.EveryS))
	if finished != "" {
		note += " The run ended the task with it (" + finished + "): no run follows."
	} else {
		note += " The task goes on: stop it (" + chattools.StopTask + ") once your person no longer needs it, and " +
			"change it (" + chattools.ChangeTask + ") when its updates are not what they want."
	}
	note += "\nThe update, in the run's words:"
	reason := fmt.Sprintf("An update from the recurring task “%s”.", t.Title)
	if finished != "" {
		reason = fmt.Sprintf("The recurring task “%s” is done.", t.Title)
	}
	return s.tellChat(ctx, t.Chat, &chatMessageBody{
		ClientID: fmt.Sprintf("task-%s-run-%d-post-%d", t.ID, t.Run.N, k), Text: text,
		Notice: agent.NoticeTaskUpdate, Reason: reason, Note: note,
		Sender: &agent.Sender{Chat: t.Run.Chat, Title: t.Title, Harness: t.Harness, Task: t.ID, Run: t.Run.N},
	}, t.Quiet)
}

// tellTaskChat sends the task's chat a message of Socrates' own about the
// task (it paused), keyed so that it goes once.
func (s *Server) tellTaskChat(ctx context.Context, t *store.Task, key, what, text, note string) {
	if code, msg := s.tellChat(ctx, t.Chat, &chatMessageBody{
		ClientID: key, Text: text, Notice: agent.NoticeTaskUpdate,
		Reason: fmt.Sprintf("The recurring task “%s” %s.", t.Title, what), Note: note + "\nWhat Socrates says:",
		Sender: &agent.Sender{Chat: lastRunChat(t), Title: t.Title, Harness: t.Harness, Task: t.ID},
	}, t.Quiet); code >= 300 && code != http.StatusAccepted {
		log.Printf("tasks: %s: its chat could not be told: %s", t.ID, msg)
	}
}

// tellChat sends a message to a chat that its person has not seen: unlike
// sendMessage it leaves the chat unread, and it picks a chat filed done up
// again in the same way.
//
// quiet is a recurring task's word for the person alone (store.Task.Quiet):
// the chat shows it as the task's line, it counts as unread and is pushed as
// an update, and the chat's agent is not woken - its host hands it the word
// with the next message it gets (agenthost.OpPost). A host of an older build
// does not know that and takes the message as before: the turn it starts is
// the news then.
func (s *Server) tellChat(ctx context.Context, chatID string, m *chatMessageBody, quiet bool) (int, string) {
	row, err := s.store.GetSession(chatID)
	if err != nil || !row.IsChat() {
		return http.StatusNotFound, "the chat that made the task is gone"
	}
	p, err := s.chats.peer(chatID)
	if err != nil {
		return http.StatusInternalServerError, err.Error()
	}
	// A chat filed done is picked up again by a message that wakes its
	// agent; a quiet post wakes nobody, and the chat stays where the person
	// put it.
	if row.Status == store.StatusDone && (!quiet || !p.takesPosts()) {
		if err := s.store.SetSessionStatus(chatID, store.StatusInProgress); err != nil {
			log.Printf("chat %s: could not pick it up again: %v", chatID, err)
		}
	}
	one, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	op := agenthost.OpSend
	if quiet {
		op = agenthost.OpPost
	}
	code, answer := p.command(one, agenthost.Command{Op: op, ClientID: m.ClientID, Text: m.Text,
		Notice: m.Notice, Reason: m.Reason, Note: m.Note, Sender: m.Sender})
	s.events.poke()
	msg, _ := answer["error"].(string)
	return code, msg
}

// updateNews tells the person an update that reached a chat without a turn
// of its agent - a quiet post, as the chat's journal has it (chatPeer.apply):
// the chat is unread, and its words go out as a push and as the page's own
// notification, as a turn's end does. A chat filed in the background
// interrupts nobody, here as there.
func (s *Server) updateNews(row *store.Session, text string) {
	if s.manager != nil {
		s.manager.MarkUnread(row.ID)
	}
	if row.Status == store.StatusBackground {
		return
	}
	body := updateWord
	if line := firstLine(text); line != "" {
		body = oneLine(updateWord+" · "+line, pushBodyRunes)
	}
	s.push.notify(row.ID, row.Title, body, pushFinished)
	s.events.publish(map[string]any{"t": "news", "id": row.ID, "body": body, "kind": pushFinished})
}

/* ------------------------------------------------- chats that are deleted */

// tasksOfDeletedChat ends what a deleted chat leaves: the tasks it made are
// deleted with their runs.
func (s *Server) tasksOfDeletedChat(ctx context.Context, chatID string) {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t.Chat == chatID {
			s.removeTask(ctx, t.ID)
		}
	}
}

// removeTask deletes a task, the chats of its runs and its folder.
func (s *Server) removeTask(ctx context.Context, id string) {
	t, err := s.store.GetTask(id)
	if err != nil {
		return
	}
	if err := s.store.DeleteTask(id); err != nil {
		log.Printf("tasks: %s: could not delete it: %v", id, err)
		return
	}
	s.deleteRunChats(ctx, id, func(int) bool { return true }, 0)
	if dir := t.Workdir; dir != "" && s.ownTaskFolder(dir) {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("tasks: %s: could not remove its folder: %v", id, err)
		}
	}
	s.events.poke()
	log.Printf("tasks: %s deleted", id)
}

// ownTaskFolder is whether dir is a folder Socrates made for a task: in the
// workspace, named as ResolveWorkdir names it.
func (s *Server) ownTaskFolder(dir string) bool {
	root := filepath.Clean(s.Settings().Workspace.Root)
	clean := filepath.Clean(dir)
	return root != "" && filepath.Dir(clean) == root && strings.HasPrefix(filepath.Base(clean), "task-")
}

/* ------------------------------------------------------------ the views */

// taskView is a task as the page sees it.
type taskView struct {
	ID        string `json:"id"`
	Chat      string `json:"chat"`
	Title     string `json:"title"`
	EveryS    int64  `json:"every_s"`
	Every     string `json:"every"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	Harness   string `json:"harness"`
	State     string `json:"state"`
	CreatedAt int64  `json:"created_at"`
	NextRunAt int64  `json:"next_run_at,omitempty"`
	Runs      int    `json:"runs"`
	Posted    int    `json:"posted"`
	Failures  int    `json:"failures,omitempty"`
	EndsAt    int64  `json:"ends_at,omitempty"`
	EndedAt   int64  `json:"ended_at,omitempty"`
	EndReason string `json:"end_reason,omitempty"`
	// Quiet is a task whose updates go to the person without waking the
	// chat's agent (store.Task.Quiet).
	Quiet bool `json:"quiet,omitempty"`
	// Run is the run going on, Last the last that ended.
	Run  *runView `json:"run,omitempty"`
	Last *runView `json:"last,omitempty"`
	// LastPost is the last update a run posted, its text cut to a line.
	LastPost *store.TaskPost `json:"last_post,omitempty"`
	// Instructions, History and Posts come with one task (GET
	// /api/tasks/{id}), not with the lists.
	Instructions string           `json:"instructions,omitempty"`
	Workdir      string           `json:"workdir,omitempty"`
	History      []runView        `json:"history,omitempty"`
	Posts        []store.TaskPost `json:"posts,omitempty"`
	// Notes is the task's notes now, and NotesVersions the kept versions,
	// newest first (tasknotes.go).
	Notes         string         `json:"notes,omitempty"`
	NotesVersions []notesVersion `json:"notes_versions,omitempty"`
}

// runView is a run as the page sees it: Open says its chat is still there.
type runView struct {
	store.TaskRun
	Open bool `json:"open,omitempty"`
}

func (s *Server) viewTask(t *store.Task, full bool, chats map[string]bool) taskView {
	v := taskView{ID: t.ID, Chat: t.Chat, Title: t.Title, EveryS: t.EveryS, Every: everyWords(t.EveryS), Model: t.Model,
		Effort: t.Effort, Harness: t.Harness,
		State: t.State, CreatedAt: t.CreatedAt, NextRunAt: t.NextRunAt, Runs: t.Runs, Posted: t.Posted,
		Failures: t.Failures, EndsAt: t.EndsAt, EndedAt: t.EndedAt, EndReason: t.EndReason, Quiet: t.Quiet}
	run := func(r store.TaskRun) *runView { return &runView{TaskRun: r, Open: chats[r.Chat]} }
	if t.Run != nil {
		v.Run = run(*t.Run)
	}
	if n := len(t.History); n > 0 {
		v.Last = run(t.History[n-1])
	}
	if n := len(t.Posts); n > 0 {
		last := t.Posts[n-1]
		last.Text = firstLine(last.Text)
		v.LastPost = &last
	}
	if full {
		v.Instructions, v.Workdir, v.Posts = t.Instructions, t.Workdir, t.Posts
		v.Notes, v.NotesVersions = s.taskNotes(t), s.taskNotesVersions(t)
		for i := len(t.History) - 1; i >= 0; i-- {
			v.History = append(v.History, *run(t.History[i]))
		}
	}
	return v
}

// chatIDs is the ids of every chat there is.
func (s *Server) chatIDs() map[string]bool {
	rows, err := s.store.ListSessions()
	out := map[string]bool{}
	if err != nil {
		return out
	}
	for i := range rows {
		out[rows[i].ID] = true
	}
	return out
}

// tasksByChat is every task in its list view, by the chat that made it: what
// the session list carries (sessionView.Tasks).
func (s *Server) tasksByChat(rows []store.Session) map[string][]taskView {
	tasks, err := s.store.ListTasks()
	if err != nil || len(tasks) == 0 {
		return nil
	}
	chats := make(map[string]bool, len(rows))
	for i := range rows {
		chats[rows[i].ID] = true
	}
	out := map[string][]taskView{}
	for i := range tasks {
		out[tasks[i].Chat] = append(out[tasks[i].Chat], s.viewTask(&tasks[i], false, chats))
	}
	return out
}

/* ------------------------------------------------------------ the routes */

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.store.ListTasks()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	chat := r.URL.Query().Get("chat")
	chats := s.chatIDs()
	out := []taskView{}
	for i := range tasks {
		if chat == "" || tasks[i].Chat == chat {
			out = append(out, s.viewTask(&tasks[i], false, chats))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, err := s.store.GetTask(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "there is no such task")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": s.viewTask(&t, true, s.chatIDs())})
}

// handleTaskAction is the task's buttons: run, pause, resume, stop.
func (s *Server) handleTaskAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	var refusal string
	var t store.Task
	var err error
	switch action {
	case "stop":
		t, err = s.stopTask(r.Context(), id, "Stopped by the person.")
	case "run", "pause", "resume":
		t, err = s.store.UpdateTask(id, func(t *store.Task) error {
			switch {
			case !t.Live():
				refusal = "the task is " + t.State + ": it does not run any more"
			case action == "pause":
				s.tasks.setPaused(t, true, "Paused by the person.")
			case (action == "resume" || action == "run") && t.EndsAt > 0 && t.EndsAt <= s.tasks.now().UnixMilli():
				refusal = "the task is past its end date: give it a new end (Edit) to run it again"
			case action == "resume":
				s.tasks.setPaused(t, false, "")
			case t.Run != nil:
				refusal = "a run of the task is going on"
			default:
				s.tasks.setPaused(t, false, "")
				t.NextRunAt = s.tasks.now().UnixMilli()
			}
			if refusal != "" {
				return errNotDue
			}
			return nil
		})
	default:
		writeError(w, http.StatusNotFound, "there is no such action")
		return
	}
	switch {
	case refusal != "":
		writeError(w, http.StatusConflict, refusal)
		return
	case errors.Is(err, store.ErrTaskGone):
		writeError(w, http.StatusNotFound, "there is no such task")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.tasks.poke()
	s.events.poke()
	writeJSON(w, http.StatusOK, map[string]any{"task": s.viewTask(&t, true, s.chatIDs())})
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.store.GetTask(id); err != nil {
		writeError(w, http.StatusNotFound, "there is no such task")
		return
	}
	// A run going on is stopped before its chat goes.
	if t, err := s.stopTask(r.Context(), id, "Deleted by the person."); err == nil && t.Run != nil {
		s.tasks.stopRun(r.Context(), t.Run.Chat)
	}
	s.removeTask(r.Context(), id)
	w.WriteHeader(http.StatusNoContent)
}

// runTools is what a run's chat is told about the run it is, for its tools
// (chattools.Endpoint.Run).
func (s *Server) runTools(run *runOptions) *chattools.Run {
	r := &chattools.Run{Task: run.Task, N: run.N, Title: "a recurring task", Every: "at an interval"}
	if t, err := s.store.GetTask(run.Task); err == nil {
		r.Title, r.Every = t.Title, everyWords(t.EveryS)
	}
	return r
}

// lastRunChat is the chat of the task's last run, "" when it had none.
func lastRunChat(t *store.Task) string {
	if n := len(t.History); n > 0 {
		return t.History[n-1].Chat
	}
	return ""
}

// hasLiveTasks says whether a chat made a task that still runs.
func (s *Server) hasLiveTasks(chatID string) bool {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return true
	}
	for _, t := range tasks {
		if t.Chat == chatID && t.Live() {
			return true
		}
	}
	return false
}

// wearsRecurringMark is whether a chat has a task that runs on - active, or
// with a run going - as the sidebar's mark and Recurring shelf count it
// (tasks.js recurringOf).
func (s *Server) wearsRecurringMark(chatID string) bool {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return false
	}
	for _, t := range tasks {
		if t.Chat == chatID && (t.State == store.TaskActive || t.Running()) {
			return true
		}
	}
	return false
}

// handleEditTask is the person's form: the title, the description, how
// often and the model, any of them.
func (s *Server) handleEditTask(w http.ResponseWriter, r *http.Request) {
	var body taskEdit
	if !readJSON(w, r, &body) {
		return
	}
	body.Paused = nil
	t, err := s.editTask(r.PathValue("id"), body, "")
	var refused errEdit
	switch {
	case errors.As(err, &refused):
		status := refused.status
		if status == 0 {
			status = http.StatusBadRequest
		}
		writeError(w, status, refused.text)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": s.viewTask(&t, true, s.chatIDs())})
}
