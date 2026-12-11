package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// A recurring task is a job a chat's agent hands to Socrates: instructions
// that a fresh agent carries out again and again, at an interval, until one
// of those runs says the job is done or the person stops it
// (docs/design/TASKS.md). Each run is a chat of its own that nobody sees in
// the lists; what it has to tell goes to the chat that made the task.
//
// A task lives in the kv table under taskPrefix as one JSON document, as a
// board does: a few kilobytes read and written whole, a handful per
// installation, and no schema version to raise - a build rolled back after
// this one simply does not read them. Being in the database, tasks are in
// every backup.

// taskPrefix starts the kv key of a task.
const taskPrefix = "task:"

// The life of a task.
const (
	// TaskActive runs at its interval.
	TaskActive = "active"
	// TaskPaused does not run until somebody resumes it.
	TaskPaused = "paused"
	// TaskDone ended because a run said its job was done (finish_task).
	TaskDone = "done"
	// TaskStopped ended because the person or the agent of its chat stopped it.
	TaskStopped = "stopped"
	// TaskExpired ended on its end date (EndsAt): a new end runs it again.
	TaskExpired = "expired"
)

// How a run ended.
const (
	// RunCompleted is a turn that ended normally.
	RunCompleted = "completed"
	// RunFinished is a run that ended the task (finish_task).
	RunFinished = "finished"
	// RunFailed is a turn that failed for good: its retries were used up,
	// or the error was not one worth trying again.
	RunFailed = "failed"
	// RunTimedOut is a run that was still going when its time was up.
	RunTimedOut = "timed_out"
	// RunNotStarted is a run whose chat could not be made or sent its
	// instructions.
	RunNotStarted = "not_started"
	// RunStopped is a run the person stopped (the task was stopped or
	// deleted while it ran, or its turn was interrupted).
	RunStopped = "stopped"
)

// TaskHistory is how many finished runs a task remembers, and TaskPosts how
// many of its updates.
const (
	TaskHistory = 30
	TaskPosts   = 5
)

// Task is one recurring task as it is stored.
type Task struct {
	ID string `json:"id"`
	// Chat is the chat that made the task, which its updates go to.
	Chat         string `json:"chat"`
	Title        string `json:"title"`
	Instructions string `json:"instructions"`
	// EveryS is the interval in seconds: a run starts this long after the
	// last one started, and never while one still runs.
	EveryS int64 `json:"every_s"`
	// Harness, Model and Effort are what every run's agent is.
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// MCP is the parent chat's MCP choices, which every run's chat gets.
	MCP json.RawMessage `json:"mcp,omitempty"`
	// Workdir is the folder every run works in, which stays from run to
	// run: what one run leaves there (its notes) the next one finds.
	Workdir string `json:"workdir"`

	State     string `json:"state"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	// NextRunAt is when the next run is due (Unix ms); 0 while the task
	// does not run.
	NextRunAt int64 `json:"next_run_at,omitempty"`
	// Runs counts the runs started, Failures the runs in a row that failed.
	Runs     int `json:"runs"`
	Failures int `json:"failures,omitempty"`
	// Run is the run going on now, nil when none is.
	Run *TaskRun `json:"run,omitempty"`
	// History is the last TaskHistory finished runs, oldest first.
	History []TaskRun `json:"history,omitempty"`
	// Posts is the last TaskPosts updates the runs posted, oldest first,
	// and Posted how many there were in all.
	Posts  []TaskPost `json:"posts,omitempty"`
	Posted int        `json:"posted,omitempty"`
	// EndsAt is when the task ends by itself (Unix ms): no task runs for
	// ever. 0 only in a task of the first builds, which the clock gives one.
	EndsAt int64 `json:"ends_at,omitempty"`
	// EndedAt and EndReason say when and why the task stopped running:
	// done, stopped or paused.
	EndedAt   int64  `json:"ended_at,omitempty"`
	EndReason string `json:"end_reason,omitempty"`
	// EndRun is the run that finished the task (finish_recurring_task).
	EndRun int `json:"end_run,omitempty"`
	// Quiet says the task's updates go to the person alone: shown in the
	// chat and pushed, without waking the chat's agent, which reads them
	// with its next message (TASKS.md, quiet updates). False - also in a
	// task of the builds before it - is an update that starts a turn of the
	// chat's agent.
	Quiet bool `json:"quiet,omitempty"`
	// AutoPaused says Socrates paused it after failed runs, and AutoPauses
	// counts how often it did.
	AutoPaused bool `json:"auto_paused,omitempty"`
	AutoPauses int  `json:"auto_pauses,omitempty"`
}

// TaskRun is one run of a task.
type TaskRun struct {
	N         int    `json:"n"`
	Chat      string `json:"chat"`
	StartedAt int64  `json:"started_at"`
	EndedAt   int64  `json:"ended_at,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
	// Posted is how many updates the run posted.
	Posted int `json:"posted,omitempty"`
	// Asked says Socrates asked the run once whether it had news, after it
	// ended without posting and without saying that nothing was new.
	Asked bool `json:"asked,omitempty"`
	// FinishAsked says the run called finish_recurring_task once and was
	// asked to make sure; its next call ends the task.
	FinishAsked bool `json:"finish_asked,omitempty"`
	// Summary is the end of what the run's agent said last, and Error why
	// it failed.
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
}

// TaskPost is one update a run posted.
type TaskPost struct {
	At   int64  `json:"at"`
	Run  int    `json:"run"`
	Text string `json:"text"`
}

// Running is whether a run of the task is going on.
func (t *Task) Running() bool { return t.Run != nil }

// Live is whether the task may still run: active or paused.
func (t *Task) Live() bool { return t.State == TaskActive || t.State == TaskPaused }

// Finish ends the run going on with outcome, keeps it in the history and
// returns it; nil when no run was going on.
func (t *Task) Finish(outcome, summary, failure string, at int64) *TaskRun {
	if t.Run == nil {
		return nil
	}
	r := *t.Run
	t.Run = nil
	r.EndedAt, r.Outcome = at, outcome
	if summary != "" {
		r.Summary = summary
	}
	if failure != "" {
		r.Error = failure
	}
	t.History = append(t.History, r)
	if over := len(t.History) - TaskHistory; over > 0 {
		t.History = append([]TaskRun(nil), t.History[over:]...)
	}
	return &r
}

// AddPost keeps an update the run going on posted.
func (t *Task) AddPost(text string, at int64) {
	run := 0
	if t.Run != nil {
		run = t.Run.N
		t.Run.Posted++
	}
	t.Posted++
	t.Posts = append(t.Posts, TaskPost{At: at, Run: run, Text: text})
	if over := len(t.Posts) - TaskPosts; over > 0 {
		t.Posts = append([]TaskPost(nil), t.Posts[over:]...)
	}
}

// ErrTaskGone is a change to a task that is not there (any more).
var ErrTaskGone = errors.New("there is no such task")

// CreateTask stores a new task.
func (s *Store) CreateTask(t *Task) error {
	if strings.TrimSpace(t.ID) == "" {
		return errors.New("a task needs an id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now()
	t.CreatedAt, t.UpdatedAt = at, at
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`INSERT INTO kv(key, value) VALUES(?, ?) ON CONFLICT(key) DO NOTHING`, taskPrefix+t.ID, string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("a task with this id exists already")
	}
	s.bump()
	return nil
}

// GetTask returns a task, or ErrNotFound.
func (s *Store) GetTask(id string) (Task, error) {
	return getTask(s.db, id)
}

func getTask(q interface {
	QueryRow(string, ...any) *sql.Row
}, id string) (Task, error) {
	var raw string
	err := q.QueryRow(`SELECT value FROM kv WHERE key = ?`, taskPrefix+id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	var t Task
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return Task{}, err
	}
	t.ID = id
	return t, nil
}

// ListTasks returns every task, oldest first. A document that cannot be
// read is left out rather than failing the list.
func (s *Store) ListTasks() ([]Task, error) {
	rows, err := s.db.Query(`SELECT key, value FROM kv WHERE key >= ? AND key < ?`, taskPrefix, taskPrefix+"\xff")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		var t Task
		if json.Unmarshal([]byte(raw), &t) != nil {
			continue
		}
		t.ID = strings.TrimPrefix(key, taskPrefix)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateTask changes a task in one transaction: change gets the task as it
// is stored and changes it in place; an error from it changes nothing and
// is returned. A task that is not there is ErrTaskGone. It returns the task
// as stored.
func (s *Store) UpdateTask(id string, change func(*Task) error) (Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	t, err := getTask(tx, id)
	if errors.Is(err, ErrNotFound) {
		return Task{}, ErrTaskGone
	}
	if err != nil {
		return Task{}, err
	}
	if err := change(&t); err != nil {
		return t, err
	}
	t.ID = id
	t.UpdatedAt = now()
	raw, err := json.Marshal(t)
	if err != nil {
		return Task{}, err
	}
	if _, err := tx.Exec(`UPDATE kv SET value = ? WHERE key = ?`, string(raw), taskPrefix+id); err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, err
	}
	s.bump()
	return t, nil
}

// DeleteTask removes a task; one that is not there is no error.
func (s *Store) DeleteTask(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM kv WHERE key = ?`, taskPrefix+id); err != nil {
		return err
	}
	s.bump()
	return nil
}
