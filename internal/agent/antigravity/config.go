package antigravity

import (
	"path/filepath"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// The variables of a chat's environment the adapter reads and never passes
// on (accounts.Env, accounts.SecretEnv).
const (
	// HomeEnv is the account's folder: agy's own commands (usage, models)
	// run with it as HOME, and its .gemini is a chat's --gemini-dir, so
	// that the login, the settings and the quota are the account's while
	// the tools a chat runs keep the person's real HOME.
	HomeEnv = "SOCRATES_ANTIGRAVITY_HOME"
	// BinaryEnv names the agy binary, for one that is not the first agy on
	// the chat's PATH when the dashboard configured none.
	BinaryEnv = "SOCRATES_ANTIGRAVITY_BIN"
	// KeyEnv is an API-key account's Gemini API key. agy reads its key from
	// GEMINI_API_KEY only when its settings choose the Gemini provider, so
	// the adapter hands it over in the ACP authenticate call instead, and no
	// tool a chat runs sees it.
	KeyEnv = "SOCRATES_GEMINI_API_KEY"
)

// GeminiDir is the --gemini-dir of an account's folder: agy's whole state
// for that account (the login in antigravity-cli/, the settings, the
// conversations, which Prepare shares between accounts).
func GeminiDir(home string) string { return filepath.Join(home, ".gemini") }

// The fixed switches of every agy a chat runs (HARNESS-POLICY.md,
// "Antigravity").
var policyEnv = []string{
	// Updates are socrates-update.timer's, never a running chat's: a binary
	// replaced under a running chat is not the one it was started as.
	"AGY_CLI_DISABLE_AUTO_UPDATE=true",
	// The login stays in the account's own folder, in agy's own file,
	// rather than in a keyring item every account would share.
	"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
}

// processEnv is agy's whole environment: the chat's (built for its account)
// without what is Socrates' own (the account's folder, the binary, the key)
// or would point agy elsewhere, plus the fixed policy.
func processEnv(base []string) []string {
	env := make([]string, 0, len(base)+len(policyEnv))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case key == HomeEnv, key == BinaryEnv, key == KeyEnv:
		case key == "GEMINI_API_KEY", key == "GOOGLE_API_KEY", key == "GOOGLE_GEMINI_BASE_URL":
			// A key of the service's own never reaches a chat; an API-key
			// account's goes through authenticate.
		case key == "DBUS_SESSION_BUS_ADDRESS":
			// The keyring every account would share.
		case strings.HasPrefix(key, "AGY_"):
		default:
			env = append(env, kv)
		}
	}
	return append(env, policyEnv...)
}

// cliArgs is the fixed launch policy: ACP on stdio, the account's folder, and
// every tool allowed without asking, as Claude Code's chats run
// (HARNESS-POLICY.md). agy still asks through session/request_permission
// should it want to, and the adapter allows that too.
func cliArgs(geminiDir string) []string {
	return []string{"acp", "--gemini-dir", geminiDir, "--dangerously-skip-permissions"}
}

// askServer is ask_user's MCP server for the session: the host's `socrates
// mcp-ask` on stdio, with the chat tools when the chat has them. Nil outside
// a host.
func askServer(spec agent.StartSpec) *mcpServer {
	if len(spec.AskCommand) == 0 {
		return nil
	}
	s := &mcpServer{Name: askuser.ServerName, Command: spec.AskCommand[0], Args: append([]string{}, spec.AskCommand[1:]...)}
	for k, v := range spec.ChatTools.Env() {
		s.Env = append(s.Env, nameVal{Name: k, Value: v})
	}
	sortNameVals(s.Env)
	return s
}

// sessionServers is every MCP server the session gets: ask_user's, then
// the chat's folder servers. A server agy cannot reach is left out with the
// reason (SSE: agy speaks streamable HTTP only).
func sessionServers(spec agent.StartSpec) (list []mcpServer, problems []string) {
	if s := askServer(spec); s != nil {
		list = append(list, *s)
	}
	for _, m := range spec.MCPServers {
		switch m.Transport {
		case agent.MCPStdio:
			s := mcpServer{Name: m.Name, Command: m.Command, Args: m.Args}
			for k, v := range m.Env {
				s.Env = append(s.Env, nameVal{Name: k, Value: v})
			}
			sortNameVals(s.Env)
			list = append(list, s)
		case agent.MCPHTTP:
			s := mcpServer{Type: "http", Name: m.Name, URL: m.URL}
			for k, v := range m.Headers {
				s.Headers = append(s.Headers, nameVal{Name: k, Value: v})
			}
			sortNameVals(s.Headers)
			list = append(list, s)
		default:
			problems = append(problems, "The MCP server “"+m.Name+"” uses SSE, which the Antigravity CLI cannot reach (it speaks streamable HTTP only).")
		}
	}
	return list, problems
}

func sortNameVals(list []nameVal) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].Name < list[j-1].Name; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
}

func lookupEnv(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

func envValue(env []string, key string) string {
	v, _ := lookupEnv(env, key)
	return v
}

// ProcessEnv is the environment of an agy the server runs for an account
// (its sign-in), as a chat's agy gets it.
func ProcessEnv(base []string) []string { return processEnv(base) }

// CommandEnv is the environment of one of agy's own commands for an account
// (`agy usage`, `agy models`), which know no --gemini-dir: the account's
// folder is their HOME, so that they read the account's login.
func CommandEnv(base []string) []string {
	home := envValue(base, HomeEnv)
	var out []string
	for _, kv := range processEnv(base) {
		if k, _, _ := strings.Cut(kv, "="); k == "HOME" && home != "" {
			continue
		}
		out = append(out, kv)
	}
	if home != "" {
		out = append(out, "HOME="+home)
	}
	return out
}

// LoginArgs is the argv after the binary of agy's own sign-in into an
// account's folder: the Google login on a terminal, the page printed and the
// code it shows read back.
func LoginArgs(home string) []string {
	return []string{"acp", "--login", "--gemini-dir", GeminiDir(home)}
}
