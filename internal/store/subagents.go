package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
)

// A subagent is an agent that the agent of a chat starts for one job, on any
// harness and model Socrates has (docs/design/SUBAGENTS.md): an ordinary chat
// of its own, filed in the background, that works in the folder of the chat
// that started it. What it answers at the end of its turn is its report,
// which goes back to that chat's agent exactly once.
//
// A subagent lives in the kv table under subagentPrefix as one JSON document,
// as a recurring task does: no schema version to raise, and in every backup.

// subagentPrefix starts the kv key of a subagent.
const subagentPrefix = "subagent:"

// The states of a subagent.
const (
	// SubagentRunning works on its job.
	SubagentRunning = "running"
	// SubagentDone ended its turn normally: its last answer is its report.
	SubagentDone = "done"
	// SubagentFailed ended in an error it could not get past (its retries
	// used up, no account left at a limit, past its time, never started).
	SubagentFailed = "failed"
	// SubagentStopped was stopped: by the agent that started it, by the
	// person, or because its chat went.
	SubagentStopped = "stopped"
)

// How a subagent's report reached the agent that started it.
const (
	// DeliveredTool: as the answer of a call that waited for it.
	DeliveredTool = "tool"
	// DeliveredMessage: as a message into its chat.
	DeliveredMessage = "message"
	// DeliveredNobody: nobody was left to tell (the chat that started it
	// is gone, or it was stopped by that agent itself).
	DeliveredNobody = "nobody"
)

// Subagent is one subagent as it is stored.
type Subagent struct {
	ID string `json:"id"`
	// Chat is the chat whose agent started it, which its report goes to.
	Chat string `json:"chat"`
	// Child is the subagent's own chat.
	Child string `json:"child"`
	Title string `json:"title"`
	// Prompt is the job it was given first.
	Prompt  string `json:"prompt"`
	Harness string `json:"harness"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	Workdir string `json:"workdir"`

	State     string `json:"state"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	// Jobs counts what it was given: its prompt, then every follow-up
	// message (message_subagent). TurnAt is when the latest started.
	Jobs   int   `json:"jobs"`
	TurnAt int64 `json:"turn_at"`
	// EndedAt is when the latest job ended, 0 while it runs.
	EndedAt int64 `json:"ended_at,omitempty"`
	// Report is what it answered at the end of its latest job, Error why
	// that job failed or was stopped.
	Report string `json:"report,omitempty"`
	Error  string `json:"error,omitempty"`
	// Delivered is how the latest job's report reached the agent that
	// started it; "" while it has not.
	Delivered   string `json:"delivered,omitempty"`
	DeliveredAt int64  `json:"delivered_at,omitempty"`
}

// Running is whether the subagent works on a job now.
func (a *Subagent) Running() bool { return a.State == SubagentRunning }

// Undelivered is whether its latest job ended and its report has not
// reached anyone yet.
func (a *Subagent) Undelivered() bool { return !a.Running() && a.Delivered == "" }

// ErrSubagentGone is a change to a subagent that is not there (any more).
var ErrSubagentGone = errors.New("there is no such subagent")

// CreateSubagent stores a new subagent.
func (s *Store) CreateSubagent(a *Subagent) error {
	if strings.TrimSpace(a.ID) == "" {
		return errors.New("a subagent needs an id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now()
	a.CreatedAt, a.UpdatedAt = at, at
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`INSERT INTO kv(key, value) VALUES(?, ?) ON CONFLICT(key) DO NOTHING`, subagentPrefix+a.ID, string(raw))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("a subagent with this id exists already")
	}
	s.bump()
	return nil
}

// GetSubagent returns a subagent, or ErrNotFound.
func (s *Store) GetSubagent(id string) (Subagent, error) {
	return getSubagent(s.db, id)
}

func getSubagent(q interface {
	QueryRow(string, ...any) *sql.Row
}, id string) (Subagent, error) {
	var raw string
	err := q.QueryRow(`SELECT value FROM kv WHERE key = ?`, subagentPrefix+id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Subagent{}, ErrNotFound
	}
	if err != nil {
		return Subagent{}, err
	}
	var a Subagent
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return Subagent{}, err
	}
	a.ID = id
	return a, nil
}

// ListSubagents returns every subagent, oldest first. A document that
// cannot be read is left out rather than failing the list.
func (s *Store) ListSubagents() ([]Subagent, error) {
	rows, err := s.db.Query(`SELECT key, value FROM kv WHERE key >= ? AND key < ?`, subagentPrefix, subagentPrefix+"\xff")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subagent
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, err
		}
		var a Subagent
		if json.Unmarshal([]byte(raw), &a) != nil {
			continue
		}
		a.ID = strings.TrimPrefix(key, subagentPrefix)
		out = append(out, a)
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

// UpdateSubagent changes a subagent in one transaction, as UpdateTask does
// a task: an error from change changes nothing and is returned, and a
// subagent that is not there is ErrSubagentGone.
func (s *Store) UpdateSubagent(id string, change func(*Subagent) error) (Subagent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return Subagent{}, err
	}
	defer tx.Rollback()
	a, err := getSubagent(tx, id)
	if errors.Is(err, ErrNotFound) {
		return Subagent{}, ErrSubagentGone
	}
	if err != nil {
		return Subagent{}, err
	}
	if err := change(&a); err != nil {
		return a, err
	}
	a.ID = id
	a.UpdatedAt = now()
	raw, err := json.Marshal(a)
	if err != nil {
		return Subagent{}, err
	}
	if _, err := tx.Exec(`UPDATE kv SET value = ? WHERE key = ?`, string(raw), subagentPrefix+id); err != nil {
		return Subagent{}, err
	}
	if err := tx.Commit(); err != nil {
		return Subagent{}, err
	}
	s.bump()
	return a, nil
}

// DeleteSubagent removes a subagent; one that is not there is no error.
func (s *Store) DeleteSubagent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM kv WHERE key = ?`, subagentPrefix+id); err != nil {
		return err
	}
	s.bump()
	return nil
}
