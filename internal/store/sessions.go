package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The life of a session, as the row records it.
//
// A session starts at StateStarting and reaches StateRunning once tmux has it.
// It leaves that state in one of three ways: the program inside it ended
// (StateExited, with the exit status), the machine was rebooted and the tmux
// session it lived in is gone (StateNeedsResume - the CLI can be started again
// in the same directory, on its own session id), or it never got going at all
// (StateFailed, with the reason).
const (
	StateStarting    = "starting"
	StateRunning     = "running"
	StateExited      = "exited"
	StateNeedsResume = "needs_resume"
	StateFailed      = "failed"
	// StatePrestart is a prepared session (PreStart) of an older build:
	// settings and a prompt draft, and nothing else - no tmux session, no
	// directory, no program. Nothing makes one any more. The migrations turn
	// them into chats (drafts.go); until they have, the loops that watch
	// terminals leave them alone.
	StatePrestart = "prestart"
)

// How much Socrates knows about the CLI's own session id - the id that lets
// Claude Code, Codex or OpenCode pick a conversation back up after the machine
// was rebooted.
//
// The distinction between CLINone and CLILost is what stops a resume that
// cannot work: an id that was known and is provably gone must never be passed
// to --resume, because the CLI treats that as an error rather than as a fresh
// start.
const (
	CLINone     = "none"
	CLIPending  = "pending"
	CLIKnown    = "known"
	CLIVerified = "verified"
	CLILost     = "lost"
)

// What a session row is. A terminal is a tmux pane (Shell, VS Code, and the
// agent TUIs until WP10 removes them); a chat is an agent driven through its
// protocol by an agent host, with no pane at all. Every loop that watches
// panes leaves chats alone.
const (
	KindTerminal = "terminal"
	KindChat     = "chat"
)

// How the working directory was chosen.
const (
	WorkdirDynamic = "dynamic"
	WorkdirPreset  = "preset"
	WorkdirCustom  = "custom"
	// WorkdirRepo is a chat's own worktree of its GitHub repository (Repo).
	WorkdirRepo = "repo"
)

// DefaultCols and DefaultRows are the size a session is created at when nobody
// said one. Creating a session is a REST call, so there is no viewer to ask;
// the first attach corrects it a moment later anyway.
const (
	DefaultCols = 120
	DefaultRows = 40
)

// Session is one terminal: a tmux session, the program running in it, and
// everything needed to bring both back after a restart or a reboot.
type Session struct {
	ID string `json:"id"`
	// ClientID is the key the browser generated for the request that created
	// this session. It is what makes creating one safe to retry over a link
	// that drops halfway.
	ClientID string `json:"client_id,omitempty"`
	Title    string `json:"title"`
	// TitleSource says who the name came from: TitleUser for a name a person
	// typed or a rename, TitleAuto once Socrates has had its one go at naming
	// the session, empty for the placeholder a session is created with. It is
	// persisted because "name it once, and never over a name the user chose"
	// has to survive a restart.
	TitleSource string `json:"title_source,omitempty"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	// Workdir is always an absolute path, and WorkdirMode records how it was
	// arrived at, because a dynamic directory is ours to create and a custom
	// one is not.
	Workdir     string `json:"workdir"`
	WorkdirMode string `json:"workdir_mode"`
	// Options is the resolved per harness options as they were at launch. A
	// session keeps the settings it started with: changing the dashboard does
	// not reach into a terminal that is already running.
	Options json.RawMessage `json:"options,omitempty"`

	// TmuxName is stored rather than recomputed, so that a change to the id
	// format can never orphan a running tmux session.
	TmuxName string `json:"-"`
	// CLISessionID is the program's own session id, and CLISessionState says
	// how much is known about it. Neither is any of the browser's business.
	CLISessionID    string `json:"-"`
	CLISessionState string `json:"-"`

	State      string `json:"state"`
	ExitStatus int    `json:"exit_status"`
	FailReason string `json:"fail_reason,omitempty"`
	// Resumed is set while the "resumed after restart" notice has not been
	// seen yet, and ResumeCount is how often it has happened at all.
	Resumed     bool `json:"resumed"`
	ResumeCount int  `json:"resume_count"`
	Cols        int  `json:"cols"`
	Rows        int  `json:"rows"`

	CreatedAt    int64 `json:"created_at"`
	UpdatedAt    int64 `json:"updated_at"`
	LastAttached int64 `json:"last_attached"`
	// ActiveAt is the last moment the session's status changed: it started
	// working, finished, began needing an answer, or its program came up or
	// went down. It is what the list is ordered by, and it is deliberately not
	// UpdatedAt: opening a session to read it, renaming it, or resizing its
	// window are things that happen to the row, not things the session did,
	// and a row that jumped to the top for being looked at is a list that
	// cannot be read.
	ActiveAt int64 `json:"active_at"`
	// Status is where the work in this session stands, as the person sees it:
	// one of the Status constants. It is set by hand, with one exception - a
	// session that starts working again is in progress again - and it is not
	// State: a session can be running and pending, or not running and in
	// progress. StatusAt is when it was last set, which for a done session is
	// the start of the time it is kept for.
	Status   string `json:"status"`
	StatusAt int64  `json:"status_at"`
	// StartAt is when a chat nobody has written to yet sends its draft as
	// its first message by itself, in milliseconds since the epoch, and zero
	// for never. Only a chat has one; the scheduler clears it as it claims
	// the start, so a start that fails is not tried again on its own.
	StartAt int64 `json:"start_at"`
	// Kind is KindTerminal or KindChat. For a chat, CLISessionID is the
	// agent's own conversation id, as the host reported it.
	Kind string `json:"kind"`
	// Repo is the GitHub repository (owner/name) a chat works in, empty for
	// a chat without one and for a chat of a build before repositories, which
	// keeps its folder. Branch is the chat's own branch, checked out in its
	// worktree (Workdir), and Base the branch it was made from and where its
	// work goes back to (docs/design/REPOS.md).
	Repo   string `json:"repo,omitempty"`
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Subtitle is the line under a chat's name while it is filed Background:
	// what it is at or what is still open. SubtitleSource is SubtitleAuto
	// for one Socrates wrote and SubtitleUser for one the person set, and
	// SubtitleFor the state of the chat it was written for (the server's
	// subtitleKey): a change of that state takes the line away, the
	// person's too, and Socrates writes a new one.
	Subtitle       string `json:"subtitle,omitempty"`
	SubtitleSource string `json:"subtitle_source,omitempty"`
	SubtitleFor    string `json:"-"`
}

// Who a subtitle came from.
const (
	SubtitleAuto = "auto"
	SubtitleUser = "user"
)

// IsChat reports whether the row is a chat rather than a terminal.
func (s *Session) IsChat() bool { return s.Kind == KindChat }

// Where the work in a session stands. A done session has had its terminal
// closed and is deleted once its retention runs out. A background session is
// its opposite: a service somebody left running on purpose, which is kept out
// of the way, never refiled by the machine and never deleted. The other three
// keep running and differ only in how the person files them.
//
// StatusUnsorted is not a status anybody sets. It is what an upgrade from the
// build that had flags and an archive leaves on a session that was not
// archived, until the activity detector has seen whether it is working.
const (
	StatusInProgress = "in_progress"
	StatusReview     = "review"
	StatusPending    = "pending"
	StatusDone       = "done"
	StatusBackground = "background"
	StatusUnsorted   = ""
)

// ValidStatus reports whether a status is one a person may set.
func ValidStatus(status string) bool {
	switch status {
	case StatusInProgress, StatusReview, StatusPending, StatusDone, StatusBackground:
		return true
	}
	return false
}

// Where a session's name came from. The empty string is the third value: a
// session still carrying the placeholder it was created with, which is the
// only kind the automatic title may replace.
const (
	TitleUser = "user"
	TitleAuto = "auto"
)

const sessionCols = `id, client_id, title, title_source, harness, model, effort, workdir, workdir_mode,
                     options, tmux_name, cli_session_id, cli_session_state, state, exit_status,
                     fail_reason, resumed, resume_count, cols, rows,
                     created_at, updated_at, last_attached, active_at, status, status_at, start_at, kind,
                     repo, base, branch, subtitle, subtitle_source, subtitle_for`

func scanSession(row interface{ Scan(...any) error }) (*Session, error) {
	s := &Session{}
	var options string
	var resumed int
	err := row.Scan(&s.ID, &s.ClientID, &s.Title, &s.TitleSource, &s.Harness, &s.Model, &s.Effort,
		&s.Workdir, &s.WorkdirMode, &options, &s.TmuxName, &s.CLISessionID, &s.CLISessionState,
		&s.State, &s.ExitStatus, &s.FailReason, &resumed, &s.ResumeCount, &s.Cols, &s.Rows,
		&s.CreatedAt, &s.UpdatedAt, &s.LastAttached, &s.ActiveAt, &s.Status, &s.StatusAt, &s.StartAt, &s.Kind,
		&s.Repo, &s.Base, &s.Branch, &s.Subtitle, &s.SubtitleSource, &s.SubtitleFor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if options != "" {
		s.Options = json.RawMessage(options)
	}
	s.Resumed = resumed == 1
	return s, nil
}

// CreateSession inserts a session, and is idempotent on ClientID: a request
// repeated over a flaky connection finds the row it already made instead of
// making a second one. The row is filled in on the way through, so the caller
// holds what was actually stored.
func (s *Store) CreateSession(sess *Session) error {
	// An options snapshot that is not JSON would be accepted here and then
	// break the encoding of the whole session list, not just its own row.
	if len(sess.Options) > 0 && !json.Valid(sess.Options) {
		return errors.New("session options are not valid JSON")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = now()
	}
	sess.UpdatedAt = sess.CreatedAt
	sess.ActiveAt = sess.CreatedAt
	// Nothing has been attached to yet and nothing has been resumed, whatever
	// the caller's struct says: these are the row's to set, and the caller has
	// to be left holding what was actually stored.
	sess.Status, sess.StatusAt = StatusInProgress, sess.CreatedAt
	sess.Resumed, sess.LastAttached = false, 0
	if sess.State == "" {
		sess.State = StateStarting
	}
	if sess.CLISessionState == "" {
		sess.CLISessionState = CLINone
	}
	if sess.Kind == "" {
		sess.Kind = KindTerminal
	}
	if sess.Cols <= 0 {
		sess.Cols = DefaultCols
	}
	if sess.Rows <= 0 {
		sess.Rows = DefaultRows
	}
	// Nothing has exited yet, and -1 is what "no status" means in this column.
	sess.ExitStatus = -1
	options := "{}"
	if len(sess.Options) > 0 {
		options = string(sess.Options)
	}
	sess.Options = json.RawMessage(options)
	// A schedule is a chat's, and only one in the future means anything.
	if sess.Kind != KindChat || sess.StartAt < 0 {
		sess.StartAt = 0
	}
	_, err := s.db.Exec(`INSERT INTO sessions(`+sessionCols+`)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.ClientID, sess.Title, sess.TitleSource, sess.Harness, sess.Model, sess.Effort,
		sess.Workdir, sess.WorkdirMode, options, sess.TmuxName, sess.CLISessionID,
		sess.CLISessionState, sess.State, sess.ExitStatus, sess.FailReason, 0,
		sess.ResumeCount, sess.Cols, sess.Rows, sess.CreatedAt, sess.UpdatedAt, 0, sess.ActiveAt,
		sess.Status, sess.StatusAt, sess.StartAt, sess.Kind, sess.Repo, sess.Base, sess.Branch,
		sess.Subtitle, sess.SubtitleSource, sess.SubtitleFor)
	if err != nil && sess.ClientID != "" && isUniqueViolation(err) {
		existing, lookupErr := s.sessionByClientID(sess.ClientID)
		if lookupErr != nil {
			return err
		}
		*sess = *existing
		return nil
	}
	if err != nil {
		return err
	}
	s.bump()
	return nil
}

// isUniqueViolation reports whether an insert lost a race with itself. The
// driver has no error code to compare against, so the message is what there
// is; it is checked for the constraint by name.
func isUniqueViolation(err error) bool {
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// GetSession loads one session.
func (s *Store) GetSession(id string) (*Session, error) {
	return scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE id = ?`, id))
}

// SessionByClientID finds the session a browser already created under a key.
func (s *Store) SessionByClientID(clientID string) (*Session, error) {
	return s.sessionByClientID(clientID)
}

func (s *Store) sessionByClientID(clientID string) (*Session, error) {
	if clientID == "" {
		return nil, ErrNotFound
	}
	return scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM sessions WHERE client_id = ?`, clientID))
}

// ListSessions returns every session, most recent status change first.
//
// The order is by ActiveAt, not UpdatedAt: a session moves in the list when
// it did something, never because somebody looked at it. Two sessions whose
// status changed in the same millisecond fall back to the row's own clock.
func (s *Store) ListSessions() ([]Session, error) {
	return s.listSessions("")
}

// TestModeSessions is the ids of the sessions test mode made (a chat whose
// options carry "test": a cell, reviewer or analyst of a test run), which
// went with it (docs/design/CHAT-TESTS.md) and are deleted once when a
// build without it starts. CASE evaluates only the branch it takes, so
// options that are empty or not JSON never reach json_extract, which would
// refuse them (and with them the whole query).
func (s *Store) TestModeSessions() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM sessions WHERE (CASE WHEN options = '' OR NOT json_valid(options) THEN 0 ELSE json_extract(options, '$.test') IS NOT NULL END)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) listSessions(where string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT ` + sessionCols + ` FROM sessions ` + where + ` ORDER BY active_at DESC, updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sess)
	}
	return out, rows.Err()
}

// update runs one statement against one session, bumps updated_at and the
// revision, and reports a session that is not there as such. Every write below
// goes through it, so no write can forget to do those three things.
func (s *Store) update(id, query string, args ...any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	args = append(args, now(), id)
	res, err := s.db.Exec(`UPDATE sessions SET `+query+`, updated_at = ? WHERE id = ?`, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	s.bump()
	return nil
}

// UpdateSessionTitle renames a session. A rename is a person naming it, so it
// also closes the door on the automatic title: a name somebody typed is never
// replaced by one a model wrote.
func (s *Store) UpdateSessionTitle(id, title string) error {
	return s.update(id, `title = ?, title_source = ?`, title, TitleUser)
}

// SetSessionWorkdir points a session at another working directory, and says
// how it was chosen.
func (s *Store) SetSessionWorkdir(id, mode, workdir string) error {
	return s.update(id, `workdir = ?, workdir_mode = ?`, workdir, mode)
}

// SetAutoSessionTitle records the name the title run came up with, and marks
// the session as named so the run never happens again.
//
// It applies only while the session is still nameless. The title run reads the
// row, then spends up to twenty seconds asking a model, and somebody who
// renames the session inside that window has said what it is called: an
// unconditional write would replace their name with the model's, which is
// exactly what "a name somebody typed is never replaced by one a model wrote"
// forbids. `ErrNotFound` back means the door closed while the model was
// thinking, and the caller must not announce a name it did not set.
func (s *Store) SetAutoSessionTitle(id, title string) error {
	return s.updateNameless(id, `title = ?, title_source = ?`, title, TitleAuto)
}

// ReplaceSessionTitle records a name a model came up with because somebody
// asked for a new one, whoever named the session before. It applies only
// while the session is still called was: a rename by hand while the model was
// thinking is the newer wish, and ErrNotFound back means it won.
func (s *Store) ReplaceSessionTitle(id, was, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE sessions SET title = ?, title_source = ?, updated_at = ? WHERE id = ? AND title = ?`,
		title, TitleAuto, now(), id, was)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	s.bump()
	return nil
}

// MarkSessionTitled records that the one automatic naming has happened, for a
// run that produced nothing usable. Without it a model that answers with an
// empty string would be asked again on every later turn.
//
// It is scoped the same way: a rename during the run is the answer, and a
// session somebody has named needs no marking to stop being asked about.
func (s *Store) MarkSessionTitled(id string) error {
	return s.updateNameless(id, `title_source = ?`, TitleAuto)
}

// updateNameless is `update` for the two writes the automatic naming makes: it
// touches the row only while nothing has named it yet.
func (s *Store) updateNameless(id, query string, args ...any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	args = append(args, now(), id)
	res, err := s.db.Exec(`UPDATE sessions SET `+query+`, updated_at = ? WHERE id = ? AND title_source = ''`, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	s.bump()
	return nil
}

// SetSessionState records where a session is in its life. The exit status and
// the reason travel with it, because they are only ever meaningful together
// with the state that explains them.
//
// A state that is actually new is a status change, so it moves the session in
// the list. The same state written twice - the lifecycle poll confirming what
// it already knew - is not, and leaves the order alone.
func (s *Store) SetSessionState(id, state string, exitStatus int, failReason string) error {
	return s.update(id, `active_at = CASE WHEN state <> ? THEN ? ELSE active_at END,
		state = ?, exit_status = ?, fail_reason = ?`, state, now(), state, exitStatus, failReason)
}

// SetSessionStateFrom is SetSessionState for a writer that decided on a state
// it read a moment ago: it writes only while the row is still in `from`, and
// answers ErrNotFound otherwise. The reconciliation loops decide from a
// snapshot of the whole list, and in the time between that read and their
// write a start can fail and put its row back to prepared; an unconditional
// write would then turn a prepared session - prompt and all - into one to
// resume.
func (s *Store) SetSessionStateFrom(id, from, state string, exitStatus int, failReason string) error {
	return s.setStateWhere(id, `state = ?`, from, state, exitStatus, failReason)
}

// SetStartedSessionState is SetSessionState for news about a program that
// was started - a hook saying its pane died, or that its tmux session is
// gone. Such news is about whatever the row is now, as long as it is a
// started session at all: a row that a failed start put back to prepared
// (or that was deleted) is left alone, and answers ErrNotFound.
func (s *Store) SetStartedSessionState(id, state string, exitStatus int, failReason string) error {
	return s.setStateWhere(id, `state <> ?`, StatePrestart, state, exitStatus, failReason)
}

func (s *Store) setStateWhere(id, cond string, condArg any, state string, exitStatus int, failReason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now()
	res, err := s.db.Exec(`UPDATE sessions SET active_at = CASE WHEN state <> ? THEN ? ELSE active_at END,
		state = ?, exit_status = ?, fail_reason = ?, updated_at = ? WHERE id = ? AND `+cond,
		state, at, state, exitStatus, failReason, at, id, condArg)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	s.bump()
	return nil
}

// NoteSessionActivity records that the session's status changed at `at` - it
// started working, finished, or began needing an answer - which is what moves
// it up the list. The detector decides which changes count; this only writes
// the moment down.
func (s *Store) NoteSessionActivity(id string, at int64) error {
	return s.update(id, `active_at = ?`, at)
}

// SetSessionStatus files a session under a status and starts the status's
// clock. It is the row and nothing more: closing the terminal of a session
// that is done is the manager's business, and a status that is not one of
// the five is refused rather than stored.
func (s *Store) SetSessionStatus(id, status string) error {
	if !ValidStatus(status) {
		return fmt.Errorf("%q is not a session status", status)
	}
	if err := s.update(id, `status = ?, status_at = ?`, status, now()); err != nil {
		return err
	}
	s.mu.Lock()
	hook := s.onStatus
	s.mu.Unlock()
	if hook != nil {
		hook(id, status)
	}
	return nil
}

// OnStatus sets what is told, after the write, each time a session is
// filed: the subtitles follow a chat into Background and out of it.
func (s *Store) OnStatus(fn func(id, status string)) {
	s.mu.Lock()
	s.onStatus = fn
	s.mu.Unlock()
}

// ResetSubtitle takes a session's subtitle away, whoever wrote it, and
// records the state it now stands for. It is what a change of the chat's
// state does; for is "" for a session that has no subtitle to have.
func (s *Store) ResetSubtitle(id, forKey string) error {
	return s.update(id, `subtitle = '', subtitle_source = '', subtitle_for = ?`, forKey)
}

// SetAutoSubtitle records the subtitle Socrates wrote for the state forKey.
// It applies only while the session still stands for that state and the
// person has not written one meanwhile; ErrNotFound back means it did not.
func (s *Store) SetAutoSubtitle(id, forKey, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE sessions SET subtitle = ?, subtitle_source = ?, updated_at = ?
		WHERE id = ? AND subtitle_for = ? AND subtitle_source <> ?`,
		text, SubtitleAuto, now(), id, forKey, SubtitleUser)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	s.bump()
	return nil
}

// SetUserSubtitle records the subtitle the person wrote, for the state
// forKey. It stays until the chat's state changes (ResetSubtitle).
func (s *Store) SetUserSubtitle(id, text, forKey string) error {
	return s.update(id, `subtitle = ?, subtitle_source = ?, subtitle_for = ?`, text, SubtitleUser, forKey)
}

// SetSessionCLI records the program's own session id and how much is known
// about it. This is what a resume after a reboot is built on.
func (s *Store) SetSessionCLI(id, cliID, cliState string) error {
	return s.update(id, `cli_session_id = ?, cli_session_state = ?`, cliID, cliState)
}

// SetSessionSize remembers the size the window was last set to, so a session
// opened again in a browser that has not measured itself yet comes back the
// size it was. A size with no area is refused rather than ignored: a caller
// that computed one has a bug, and silently writing nothing is how it stays
// hidden.
func (s *Store) SetSessionSize(id string, cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("session size %dx%d is not a terminal", cols, rows)
	}
	return s.update(id, `cols = ?, rows = ?`, cols, rows)
}

// NoteAttach records that a viewer opened this session.
func (s *Store) NoteAttach(id string) error {
	return s.update(id, `last_attached = ?`, now())
}

// NoteResume records that the program was started again on its old
// conversation, and raises the flag that says so in the browser.
func (s *Store) NoteResume(id string) error {
	return s.update(id, `resume_count = resume_count + 1, resumed = 1`)
}

// ClearResumedFlag lowers that flag once the notice has been seen.
func (s *Store) ClearResumedFlag(id string) error {
	return s.update(id, `resumed = 0`)
}

// DeleteSession removes a session row, and the prompt draft that went with
// it. Killing the tmux session behind it is the caller's business: the store
// knows nothing about terminals.
//
// The two deletes are one transaction, so a draft can never outlive its row.
func (s *Store) DeleteSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`DELETE FROM drafts WHERE session_id = ?`, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bump()
	return nil
}
