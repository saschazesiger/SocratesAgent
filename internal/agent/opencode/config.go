//go:build !windows

package opencode

import (
	"encoding/json"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// MCPServer is one entry of OpenCode's `mcp` config: a local command on
// stdio, or a remote streamable-HTTP endpoint. Timeout is per call in
// milliseconds; a progress notification resets it (research/05 §4.3).
type MCPServer struct {
	Type        string            `json:"type,omitempty"`
	Command     []string          `json:"command,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	URL         string            `json:"url,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	Timeout     int64             `json:"timeout,omitempty"`
}

// askTimeout is the per-call timeout of the ask_user server, in
// milliseconds: a day. Its tools return at once (ask_user never waits,
// REBUILD.md §5.3), so the timeout only bounds a server that stopped
// talking.
const askTimeout = 24 * 60 * 60 * 1000

// mcpServers is the chat's `mcp` config: the folder's servers (folderMCP),
// and ask_user as the local server "socrates" (`socrates mcp-ask --socket
// <host socket>`, StartSpec.AskCommand), whose tool the model knows as
// socrates_ask_user and whose instructions OpenCode puts into the system
// prompt. The same server has the chat tools when the chat has them: it
// reads their endpoint from its environment (chattools.FromEnv).
func mcpServers(spec agent.StartSpec) map[string]MCPServer {
	servers := folderMCP(spec)
	if len(spec.AskCommand) > 0 {
		servers[askuser.ServerName] = MCPServer{Type: "local", Command: spec.AskCommand, Timeout: askTimeout,
			Environment: spec.ChatTools.Env()}
	}
	return servers
}

// permission is the answer to everything OpenCode asks about (HARNESS-POLICY:
// always allow), on top of OpenCode's own defaults, which already allow
// "*". Only the defaults that ask are overridden: a "*" here would come last
// and also lift the plan agent's edit deny, which is what plan mode is.
// question is denied because questions go through ask_user (REBUILD §5.3).
func permission() map[string]any {
	return map[string]any{
		"external_directory": "allow",
		"doom_loop":          "allow",
		"read":               "allow",
		"question":           "deny",
	}
}

// noTitles turns off OpenCode's hidden "title" agent. Left on, OpenCode
// names every new session itself, with a model call of its own on the chat's
// provider (its small model, else the chat's model) that Socrates never shows:
// a chat's name comes from Socrates' title model on OpenRouter only. Without
// the agent OpenCode skips the naming (1.19.5: `ensureTitle` returns when
// `get("title")` finds nothing). OpenCode merges `agent` key by key, so a
// folder's own agents and their models still apply.
func noTitles() map[string]any {
	return map[string]any{"title": map[string]any{"disable": true}}
}

// configContent is OPENCODE_CONFIG_CONTENT: merged last of every source, so
// it is the one that reliably wins.
func configContent(spec agent.StartSpec) ([]byte, error) { return configContentWith(spec, "") }

// configContentWith is configContent with the chat's skills folder
// (agent.LinkSkills), "" for none: a skills path of its own, and a folder's
// skill of .opencode/skills that the chat has off denied by name (both
// verified against 1.19.6: the path's skills join the list, a denied one
// gets a deny rule of the skill permission).
func configContentWith(spec agent.StartSpec, skillsDir string) ([]byte, error) {
	perm := permission()
	if off := skillsOff(spec.Skills); len(off) > 0 {
		perm["skill"] = off
	}
	doc := map[string]any{
		"$schema":    "https://opencode.ai/config.json",
		"share":      "disabled",
		"autoupdate": false,
		"permission": perm,
		"agent":      noTitles(),
	}
	if skillsDir != "" {
		doc["skills"] = map[string]any{"paths": []string{skillsDir}}
	}
	if spec.Model != "" {
		doc["model"] = spec.Model
	}
	if servers := mcpServers(spec); len(servers) > 0 {
		doc["mcp"] = servers
	}
	if tools := disabledTools(spec); tools != nil {
		doc["tools"] = tools
	}
	return json.Marshal(doc)
}

// skillsOff is the skill permission for the chat's folder skills of
// .opencode/skills that it has off.
func skillsOff(list []agent.SkillChoice) map[string]any {
	off := map[string]any{}
	for _, c := range list {
		if !c.On && c.In(agent.SkillsOpenCode) {
			off[c.Name] = "deny"
		}
	}
	return off
}

// BinaryEnv names the opencode binary in a chat's environment, for a binary
// that is not the first opencode on its PATH when the dashboard configured
// none. It is not passed on.
const BinaryEnv = "SOCRATES_OPENCODE_BIN"

// serverUser is the Basic-auth user OpenCode defaults to.
const serverUser = "opencode"

// processEnv is the serve process's whole environment: the chat's (built for
// its account), without what would point OpenCode elsewhere than this chat's
// layout, plus the layout, the server password, the config and the switches
// that keep a server headless and offline-safe.
func processEnv(base []string, layout Layout, account, password string, config []byte) []string {
	keep := func(key string) bool {
		switch {
		case key == BinaryEnv:
			return false
		case key == "OPENCODE_AUTH_CONTENT":
			// An API-key account keeps its key off disk this way (research/06
			// §3.2); never an OAuth account, whose refreshes it would lose.
			return true
		case strings.HasPrefix(key, "OPENCODE_"), strings.HasPrefix(key, "XDG_"):
			return false
		}
		return true
	}
	env := make([]string, 0, len(base)+16)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if keep(key) {
			env = append(env, kv)
		}
	}
	env = append(env, layout.Env(account)...)
	return append(env,
		"OPENCODE_SERVER_USERNAME="+serverUser,
		"OPENCODE_SERVER_PASSWORD="+password,
		"OPENCODE_CONFIG_CONTENT="+string(config),
		// Updates are socrates-update.timer's, never a running chat's.
		"OPENCODE_DISABLE_AUTOUPDATE=1",
		// What lets a server start with no network, as in a car.
		"OPENCODE_DISABLE_MODELS_FETCH=1",
		// Skills from ~/.claude and ~/.agents would turn up as commands.
		"OPENCODE_DISABLE_EXTERNAL_SKILLS=1",
	)
}

func envValue(env []string, key string) string {
	v, _ := lookupEnv(env, key)
	return v
}

func lookupEnv(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v, true
		}
	}
	return "", false
}

// splitModel is "provider/model" as OpenCode's prompt body wants it. The
// model part may itself contain slashes (openrouter/nvidia/…).
func splitModel(model string) (provider, id string, ok bool) {
	provider, id, ok = strings.Cut(strings.TrimSpace(model), "/")
	if !ok || provider == "" || id == "" {
		return "", "", false
	}
	return provider, id, true
}
