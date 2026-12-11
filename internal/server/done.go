package server

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/config"
	"github.com/saschazesiger/SocratesAgent/internal/harnesses"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// doneRetention is how long a session is kept once it is done
// (workspace.done_days). Its terminal is closed the moment it is marked, so
// what the retention keeps is the row, the scrollback and the conversation id
// - enough to take it out of done again and carry on where it stopped. It is
// read whenever it is needed, so a changed setting moves the deletion of
// every done session at once. A document that was never normalized must not
// make the sweep delete every done session, so zero is the default.
func (s *Server) doneRetention() time.Duration {
	days := s.Settings().Workspace.DoneDays
	if days <= 0 {
		days = config.DefaultDoneDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// sweepEvery is how often done sessions are looked at. A deletion a minute
// late is nobody's problem, and a sweep is one read of the session table.
const sweepEvery = time.Minute

// park closes the terminal of a session that is done and tells every tab
// watching it that it is gone.
func (s *Server) park(ctx context.Context, id string) error {
	if row, err := s.store.GetSession(id); err == nil && row.IsChat() {
		// A chat has no terminal to close: its host parks as soon as it is
		// idle, and the next message resumes it.
		s.chats.park(id)
		// A chat in a repository has its branch pushed and its worktree
		// taken away once the host has parked (repoDone); the sweep comes
		// back here every minute until it has.
		if row.Repo != "" {
			go s.repoDone(s.chats.ctx, row)
		}
		return nil
	}
	if err := s.manager.Park(ctx, id); err != nil {
		return err
	}
	s.hub.endSession(id, "This session is done, so its terminal was closed.")
	s.events.poke()
	return nil
}

// deleteSession removes a session and everything Socrates kept for it except
// the working directory. It is what the Delete button and the sweep share.
func (s *Server) deleteSession(ctx context.Context, id string) error {
	// A title run writing into a row that is being removed is nothing good.
	s.titles.forget(id)
	s.subtitles.forget(id)
	s.push.forget(id)
	row, err := s.store.GetSession(id)
	if err == nil && row.IsChat() {
		s.chats.remove(ctx, id)
	}
	// An editor's settings outlive it; nothing else of it does.
	if err == nil && row.Harness == config.HarnessVSCode {
		if err := harnesses.SyncVSCodeProfile(s.dataDir, id); err != nil {
			log.Printf("vscode: could not keep the settings of editor %s: %v", id, err)
		}
	}
	if err := s.manager.Delete(ctx, id); err != nil {
		return err
	}
	s.ides.forget(id)
	// The host is gone: a chat in a repository leaves its work on GitHub
	// and its worktree goes (repoDelete).
	if row != nil && row.IsChat() && row.Repo != "" {
		go s.repoDelete(row)
	}
	// After the delete rather than before it, so that a turn the detector
	// commits in between cannot start a verdict on a session that is going.
	s.digests.forget(id)
	// The recurring tasks a chat made go with it (tasks.go).
	if row != nil && row.IsChat() && s.tasks != nil {
		s.tasksOfDeletedChat(ctx, id)
	}
	// So do the subagents it started, and a subagent's own chat that goes
	// ends its job (subagents.go).
	if row != nil && row.IsChat() && s.subs != nil {
		s.subagentsOfDeletedChat(ctx, id)
		s.subs.poke()
	}
	s.events.poke()
	return nil
}

// startSweep runs the sweep once straight away and then every sweepEvery,
// until ctx ends.
func (s *Server) startSweep(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(sweepEvery)
		defer ticker.Stop()
		for {
			s.sweep(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// sweep deletes the done sessions whose retention has run out, and closes
// the terminal of any done session that still has one. The second is what an
// upgrade from the archive needs - archived sessions kept running, and they
// are done now - and it is also the retry for a park that failed half way.
// Both are read from the row, so neither is lost to a restart.
func (s *Server) sweep(ctx context.Context, now time.Time) {
	rows, err := s.store.ListSessions()
	if err != nil {
		log.Printf("sweep: could not read the sessions: %v", err)
		return
	}
	retention := s.doneRetention().Milliseconds()
	for _, row := range rows {
		if row.Status != store.StatusDone {
			continue
		}
		one, cancel := context.WithTimeout(ctx, 30*time.Second)
		// A chat whose recurring tasks still run is where their updates go:
		// it stays until they end (tasks.go).
		// So does one whose subagents still work (subagents.go).
		if now.UnixMilli() >= row.StatusAt+retention && !(row.IsChat() && (s.hasLiveTasks(row.ID) || s.hasRunningSubagents(row.ID))) {
			if err := s.deleteSession(one, row.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("sweep: could not delete done session %s: %v", row.ID, err)
			} else {
				s.hub.endSession(row.ID, "This session was deleted.")
			}
		} else if row.State == store.StateRunning || row.State == store.StateStarting {
			if err := s.park(one, row.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("sweep: could not close the terminal of done session %s: %v", row.ID, err)
			}
		}
		cancel()
	}
}
