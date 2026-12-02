package server

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/accounts"
	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/store"
)

// A deleted account (REBUILD.md §4.5). Deleting an account is always
// possible, whatever runs on it: the chats that ran on it are left without
// an account (chatOptions.AccountRemoved, "No account" in their menu) and
// take no new message until the person chooses another; one that works
// finishes its turn and is put to rest. The account's folder - its sign-in,
// the CLI's own settings - goes once no agent runs on it any more: the
// conversations themselves are in the agent's shared folder, so a chat goes
// on with its history on whatever account it gets next.

// codeNoAccount is the code of the refusal a chat without an account answers
// a message with: the page opens the account menu on it.
const codeNoAccount = "no_account"

// errNoAccount is a chat whose account was deleted.
var errNoAccount = errors.New("the chat has no account")

type noAccountError struct{ label string }

func (e noAccountError) Error() string {
	return "This chat has no account: " + e.label + " was deleted. Choose an account in the menu above the chat, then send again."
}

func (e noAccountError) Is(target error) bool { return target == errNoAccount }

// noAccount is the refusal for a chat whose account, label, was deleted.
func noAccount(label string) error { return noAccountError{label: label} }

// refuseWithoutAccount is the refusal for new work on a chat without an
// account, or nil.
func (h *accountHub) refuseWithoutAccount(chatID string) error {
	row, err := h.srv.store.GetSession(chatID)
	if err != nil {
		return nil
	}
	if label := readChatOptions(row.Options).AccountRemoved; label != "" {
		return noAccount(label)
	}
	return nil
}

// leaveAccount takes the account a, about to be deleted, from every chat
// that runs on it, which then has none, and puts the agent of each to rest
// as soon as it is idle. It answers the chats. The caller holds h.mu.
func (h *accountHub) leaveAccount(a *store.Account) ([]string, error) {
	rows, err := h.srv.store.ListSessions()
	if err != nil {
		return nil, err
	}
	chats := []string{}
	for i := range rows {
		if !rows[i].IsChat() || readChatOptions(rows[i].Options).Account != a.ID {
			continue
		}
		id := rows[i].ID
		if _, err := h.srv.store.UpdateChatOptions(id, func(raw json.RawMessage) json.RawMessage {
			return withOption(withOption(raw, "account", nil), "account_removed", a.Label)
		}); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		chats = append(chats, id)
	}
	for _, id := range chats {
		if alive, _ := h.srv.chats.launcher.Alive(id); alive {
			h.srv.chats.park(id)
		}
	}
	return chats, nil
}

// clearNoAccount ends a chat's time without an account: it runs on account
// from now on.
func (s *Server) clearNoAccount(chatID, account string) {
	changed, err := s.store.UpdateChatOptions(chatID, func(raw json.RawMessage) json.RawMessage {
		if readChatOptions(raw).AccountRemoved == "" {
			return raw
		}
		return withOption(withOption(raw, "account_removed", nil), "account", account)
	})
	if err == nil && changed {
		s.events.poke()
	}
}

// accountRemoval is a deleted account's folder that waits for the chats
// that still ran on it: kept in the kv table, so a restart goes on waiting.
type accountRemoval struct {
	Agent string   `json:"agent"`
	ID    string   `json:"id"`
	Link  string   `json:"link,omitempty"`
	Chats []string `json:"chats,omitempty"`
}

// removalsKey holds the removals that wait.
const removalsKey = "accounts.removals"

// removalTick is how often a waiting removal looks at its chats again.
const removalTick = time.Second

// removeAccountFolder removes a deleted account's folder now when no agent
// runs on it, else once none does.
func (h *accountHub) removeAccountFolder(r accountRemoval) error {
	if !h.folderInUse(r) {
		return removeFolder(h.srv.dataDir, r)
	}
	if err := h.keepRemoval(r, true); err != nil {
		return err
	}
	go h.awaitRemoval(r)
	return nil
}

// resumeRemovals goes on waiting for the removals a restart cut short.
func (h *accountHub) resumeRemovals() {
	var list []accountRemoval
	if err := h.srv.store.GetJSON(removalsKey, &list); err != nil {
		return
	}
	for _, r := range list {
		go h.awaitRemoval(r)
	}
}

func (h *accountHub) awaitRemoval(r accountRemoval) {
	ctx := h.srv.chats.ctx
	for h.folderInUse(r) {
		if sleepFor(ctx, h.removalTick) != nil {
			return
		}
	}
	if err := removeFolder(h.srv.dataDir, r); err != nil {
		log.Printf("accounts: the folder of the deleted account %s: %v", r.ID, err)
		return
	}
	if err := h.keepRemoval(r, false); err != nil {
		log.Printf("accounts: %v", err)
	}
}

// keepRemoval adds r to the removals that wait, or takes it out.
func (h *accountHub) keepRemoval(r accountRemoval, add bool) error {
	h.removalsMu.Lock()
	defer h.removalsMu.Unlock()
	var list []accountRemoval
	_ = h.srv.store.GetJSON(removalsKey, &list)
	out := list[:0]
	for _, one := range list {
		if one.ID != r.ID {
			out = append(out, one)
		}
	}
	if add {
		out = append(out, r)
	}
	if len(out) == 0 {
		return h.srv.store.DeleteKV(removalsKey)
	}
	return h.srv.store.SetJSON(removalsKey, out)
}

// folderInUse is whether an agent of one of the chats that ran on the
// deleted account still runs on it: its host is alive and has not moved to
// another account.
func (h *accountHub) folderInUse(r accountRemoval) bool {
	for _, id := range r.Chats {
		if alive, _ := h.srv.chats.launcher.Alive(id); !alive {
			continue
		}
		p, err := h.srv.chats.peer(id)
		if err != nil {
			continue
		}
		on := ""
		if p.view(func(proj *agent.Projection) { on = accountOfTurn(proj, nil) }) != nil {
			return true
		}
		if on == "" || on == r.ID {
			return true
		}
	}
	return false
}

// removeFolder removes a deleted account's folder, and the link an old
// profile left in its place.
func removeFolder(dataDir string, r accountRemoval) error {
	if err := os.RemoveAll(accounts.Folder(dataDir, r.Agent, r.ID)); err != nil {
		return err
	}
	if r.Link != "" {
		if fi, err := os.Lstat(r.Link); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			_ = os.Remove(r.Link)
		}
	}
	return nil
}
