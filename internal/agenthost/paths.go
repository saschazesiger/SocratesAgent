package agenthost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/chattools"
	"github.com/saschazesiger/SocratesAgent/internal/paths"
)

// The files of one chat, named in internal/paths. The chat's directory is
// part of the data folder and is backed up with it - all but the lock and the
// log, and the spec without its environment (paths.Redacted); the socket is
// under run/, which is not.
//
//	<data>/chats/<id>/events.jsonl   the journal (agent.JournalFile)
//	<data>/chats/<id>/host.json      the launch spec the server writes
//	<data>/chats/<id>/host.lock      held by the live host, and only by it
//	<data>/chats/<id>/host.log       the host's own output
//	<data>/chats/<id>/agent/         the adapter's own state
//	<data>/chats/<id>/pages/         the pages the agent writes (paths.ChatPages)
//	<data>/run/chats/<id>.sock       the host's socket
const (
	chatsDir  = paths.Chats
	specName  = paths.ChatSpec
	lockName  = paths.ChatLock
	logName   = paths.ChatLog
	stateDir  = "agent"
	socketDir = paths.ChatSockets
)

// sockPathLimit is how long a Unix socket path may be, the terminating NUL
// included: Linux allows 108 bytes in sun_path, the BSDs and macOS 104, and
// the smaller is used everywhere (termux.CheckSocketPaths does the same).
const sockPathLimit = 104

// chatIDPattern is what a chat id may look like. It becomes a file name, a
// socket name and a systemd unit name, so nothing that could be read as a
// path or an option is let through.
var chatIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidChatID reports whether id is usable as a chat id.
func ValidChatID(id string) bool { return chatIDPattern.MatchString(id) }

// ChatDir is the directory of one chat.
func ChatDir(dataDir, chatID string) string { return filepath.Join(dataDir, chatsDir, chatID) }

// MakePages makes the chat's pages folder (agent.PagesDir), with its
// directory, if they are not there yet, and answers where it is. It is
// there whenever the chat's agent runs: the agent is told to write into it.
func MakePages(dataDir, chatID string) (string, error) {
	dir := agent.PagesDir(dataDir, chatID)
	if dir == "" {
		return "", fmt.Errorf("chat %q has no pages folder", chatID)
	}
	return dir, os.MkdirAll(dir, 0o700)
}

// JournalPath is the chat's journal.
func JournalPath(dataDir, chatID string) string {
	return filepath.Join(ChatDir(dataDir, chatID), agent.JournalFile)
}

// SocketPath is where the chat's host listens. It is <data>/run/chats/<id>.sock
// when that fits in a socket address, and otherwise a short path in the
// temporary directory that is the same for the same data folder and chat, so
// the server and the host always agree on it without being told.
func SocketPath(dataDir, chatID string) string {
	path := filepath.Join(dataDir, socketDir, chatID+".sock")
	if len(path) < sockPathLimit {
		return path
	}
	sum := sha256.Sum256([]byte(dataDir))
	return filepath.Join(os.TempDir(), fmt.Sprintf("socrates-%d", os.Getuid()), hex.EncodeToString(sum[:6]), chatID+".sock")
}

// ToolsSocketPath is where the server serves the chat tools (chattools):
// <data>/run/tools.sock, or a short path in the temporary directory when that
// does not fit in a socket address, as SocketPath does.
func ToolsSocketPath(dataDir string) string {
	path := filepath.Join(dataDir, paths.Run, "tools.sock")
	if len(path) < sockPathLimit {
		return path
	}
	sum := sha256.Sum256([]byte(dataDir))
	return filepath.Join(os.TempDir(), fmt.Sprintf("socrates-%d", os.Getuid()), hex.EncodeToString(sum[:6]), "tools.sock")
}

// Spec is what the server tells a host about the chat it is to run. It is
// written to host.json before every launch, so a host started after a park
// reads the chat's settings as they are now.
type Spec struct {
	ChatID  string `json:"chat_id"`
	Harness string `json:"harness"`
	Workdir string `json:"workdir"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
	// Instructions is the person's instructions per model of the harness
	// (agent.StartSpec.Instructions), as they were when the server launched
	// the host: a change in the dashboard counts from the next launch.
	Instructions map[string]string `json:"instructions,omitempty"`
	// Concise asks the agent for short replies (agent.StartSpec.Concise),
	// as the dashboard had it when the server launched the host.
	Concise bool `json:"concise,omitempty"`
	// CompactAt and IdleCompactAt are the compaction thresholds
	// (agent.StartSpec.CompactAt, agent.IdleCompact.At).
	CompactAt     int64 `json:"compact_at,omitempty"`
	IdleCompactAt int64 `json:"idle_compact_at,omitempty"`
	// Account and Env are the chat's account and the CLI environment built
	// for it (internal/accounts). Env empty is the host's own environment,
	// scrubbed. An API-key account's key is never in Env: SecretEnv carries
	// the variables that hold it, sealed for this chat (SealEnv), and the
	// host opens them when it starts the CLI.
	Account   string   `json:"account,omitempty"`
	Env       []string `json:"env,omitempty"`
	SecretEnv string   `json:"secret_env,omitempty"`
	// SwitchReason is why Account differs from the account the journal last
	// ran on, when the server moved a parked chat to another account: the
	// host journals the account.switched divider with it as it starts.
	SwitchReason string `json:"switch_reason,omitempty"`
	// Binary is the harness's configured program (the dashboard's binary
	// setting), empty for the one on the PATH.
	Binary string `json:"binary,omitempty"`
	// Conversation is the CLI conversation the server knows for the chat. A
	// host whose journal names none resumes it, and an empty journal gets
	// the history back from it (StartSpec.Rebuild, REBUILD.md §2.2).
	Conversation string `json:"conversation,omitempty"`
	// Ultracode is the session option of a Claude Code chat: dynamic
	// workflows on every task. The host says it to the adapter in the CLI's
	// environment (UltracodeEnv), and nowhere else.
	Ultracode bool `json:"ultracode,omitempty"`
	// SharedMCP is the MCP servers set up in the dashboard for every chat
	// ([]agent.SharedMCP), sealed for this chat (SealMCP) since their
	// environment and headers may hold a token. MCPChoices is the servers
	// the chat switched on or off by name, the dashboard's and its folder's
	// alike; one not in it is on as its default says (agent.ChatMCP).
	SharedMCP  string          `json:"shared_mcp,omitempty"`
	MCPChoices map[string]bool `json:"mcp_choices,omitempty"`
	// Skills is Admin's skill library (agent.SharedSkill), SkillChoices the
	// skills the chat switched on or off by name, the library's and its
	// folder's alike (agent.ChatSkills). The folder's the host reads at
	// every start.
	Skills       []agent.SharedSkill `json:"skills,omitempty"`
	SkillChoices map[string]bool     `json:"skill_choices,omitempty"`
	// ChatTools is where the chat's tools reach the server, with the token
	// that names the chat to it (agent.StartSpec.ChatTools). Not backed up:
	// the socket is this machine's.
	ChatTools chattools.Endpoint `json:"chat_tools,omitempty"`
	// ParkAfterMS is how long the host may be idle before it parks.
	ParkAfterMS int64 `json:"park_after_ms"`
	// Watch overrides the watch on a running turn (watch.go), for tests;
	// nil is the host's own clock.
	Watch *WatchSpec `json:"watch,omitempty"`
}

// WatchSpec is the watch's clock, in ms; 0 keeps the host's own value.
type WatchSpec struct {
	// QuietAfterMS is how long a turn may go without a sign of life before
	// the chat says it is quiet.
	QuietAfterMS int64 `json:"quiet_after_ms,omitempty"`
	// StopWaitMS is how long a Stop may take before the CLI is started
	// again.
	StopWaitMS int64 `json:"stop_wait_ms,omitempty"`
	// QuietLimitMS stands for the adapter's QuietLimit.
	QuietLimitMS int64 `json:"quiet_limit_ms,omitempty"`
}

// WriteSpec writes a chat's launch spec, atomically.
func WriteSpec(dataDir string, spec Spec) error {
	dir := ChatDir(dataDir, spec.ChatID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, specName+".tmp")
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, specName))
}

// ReadSpec reads a chat's launch spec.
func ReadSpec(dataDir, chatID string) (Spec, error) {
	var spec Spec
	raw, err := os.ReadFile(filepath.Join(ChatDir(dataDir, chatID), specName))
	if err != nil {
		return spec, err
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		return spec, fmt.Errorf("the launch spec of chat %s is damaged: %w", chatID, err)
	}
	return spec, nil
}
