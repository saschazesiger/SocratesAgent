package antigravity

import (
	"encoding/json"
	"strings"
)

// The Agent Client Protocol as `agy acp` speaks it (protocol version 1; the
// shapes are ACP's, https://agentclientprotocol.com, with what agy adds under
// _meta.antigravity). Only the fields the adapter reads or writes are here;
// everything else agy sends is ignored by the decoder.

// protocolVersion is the ACP version the adapter speaks.
const protocolVersion = 1

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         clientInfo         `json:"clientInfo"`
}

// clientCapabilities says what Socrates does for agy: nothing on the file
// system or in a terminal of its own (agy reads, writes and runs commands
// itself, in the chat's folder), and form elicitations, which are agy's own
// questions (its ask_question tool) asked of the person in the chat.
type clientCapabilities struct {
	FS          fsCapabilities `json:"fs"`
	Terminal    bool           `json:"terminal"`
	Elicitation *elicitCaps    `json:"elicitation,omitempty"`
}

type fsCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type elicitCaps struct {
	Form *struct{} `json:"form,omitempty"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
	AgentInfo         struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"agentInfo"`
	AuthMethods []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"authMethods"`
}

type agentCapabilities struct {
	LoadSession         bool `json:"loadSession"`
	SessionCapabilities struct {
		Resume *json.RawMessage `json:"resume"`
		Close  *json.RawMessage `json:"close"`
		Load   *json.RawMessage `json:"load"`
	} `json:"sessionCapabilities"`
	PromptCapabilities struct {
		Image           bool `json:"image"`
		EmbeddedContext bool `json:"embeddedContext"`
	} `json:"promptCapabilities"`
}

// mcpServer is one MCP server a session gets: a command on stdio (no type),
// or a streamable-HTTP endpoint ("http").
type mcpServer struct {
	Type    string    `json:"type,omitempty"`
	Name    string    `json:"name"`
	Command string    `json:"command,omitempty"`
	Args    []string  `json:"args,omitempty"`
	Env     []nameVal `json:"env,omitempty"`
	URL     string    `json:"url,omitempty"`
	Headers []nameVal `json:"headers,omitempty"`
}

// MarshalJSON writes a stdio server with its env and args always present,
// as ACP's schema requires them.
func (m mcpServer) MarshalJSON() ([]byte, error) {
	if m.Type == "" {
		env, args := m.Env, m.Args
		if env == nil {
			env = []nameVal{}
		}
		if args == nil {
			args = []string{}
		}
		return json.Marshal(struct {
			Name    string    `json:"name"`
			Command string    `json:"command"`
			Args    []string  `json:"args"`
			Env     []nameVal `json:"env"`
		}{m.Name, m.Command, args, env})
	}
	headers := m.Headers
	if headers == nil {
		headers = []nameVal{}
	}
	return json.Marshal(struct {
		Type    string    `json:"type"`
		Name    string    `json:"name"`
		URL     string    `json:"url"`
		Headers []nameVal `json:"headers"`
	}{m.Type, m.Name, m.URL, headers})
}

type nameVal struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// sessionMeta is agy's own part of session/new, load and resume: what is
// appended to its system prompt (initialize's
// _meta.antigravity.systemPrompt.append says it takes it).
type sessionMeta struct {
	Antigravity struct {
		SystemPrompt *struct {
			Append string `json:"append"`
		} `json:"systemPrompt,omitempty"`
	} `json:"antigravity"`
}

func metaAppend(prompt string) *sessionMeta {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	m := &sessionMeta{}
	m.Antigravity.SystemPrompt = &struct {
		Append string `json:"append"`
	}{prompt}
	return m
}

type newSessionParams struct {
	CWD        string       `json:"cwd"`
	MCPServers []mcpServer  `json:"mcpServers"`
	Meta       *sessionMeta `json:"_meta,omitempty"`
}

type loadSessionParams struct {
	SessionID  string       `json:"sessionId"`
	CWD        string       `json:"cwd"`
	MCPServers []mcpServer  `json:"mcpServers"`
	Meta       *sessionMeta `json:"_meta,omitempty"`
}

// sessionResult is what session/new, load and resume answer: the session
// (new only), its modes, models and options, and the account's plan
// (_meta.antigravity.tier).
type sessionResult struct {
	SessionID     string         `json:"sessionId"`
	Modes         *modeState     `json:"modes,omitempty"`
	Models        *modelState    `json:"models,omitempty"`
	ConfigOptions []configOption `json:"configOptions,omitempty"`
	Meta          struct {
		Antigravity struct {
			Tier struct {
				Name string `json:"name"`
				ID   string `json:"id"`
			} `json:"tier"`
		} `json:"antigravity"`
	} `json:"_meta"`
}

type modeState struct {
	CurrentModeID  string `json:"currentModeId"`
	AvailableModes []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
	} `json:"availableModes"`
}

type modelState struct {
	CurrentModelID  string `json:"currentModelId"`
	AvailableModels []struct {
		ModelID     string `json:"modelId"`
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
	} `json:"availableModels"`
}

// configOption is one of a session's settings (ACP session config options):
// the model, its thought level, the mode.
type configOption struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Category     string          `json:"category,omitempty"`
	Type         string          `json:"type,omitempty"`
	CurrentValue json.RawMessage `json:"currentValue,omitempty"`
	Options      json.RawMessage `json:"options,omitempty"`
}

// current is the option's value as a string.
func (o configOption) current() string {
	var s string
	if json.Unmarshal(o.CurrentValue, &s) == nil {
		return s
	}
	return strings.Trim(string(o.CurrentValue), `"`)
}

// choice is one value an option can take.
type choice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// choices is every value of the option, its groups flattened.
func (o configOption) choices() []choice {
	var flat []choice
	if json.Unmarshal(o.Options, &flat) == nil && (len(flat) == 0 || flat[0].Value != "") {
		return flat
	}
	var groups []struct {
		Group   string   `json:"group"`
		Name    string   `json:"name"`
		Options []choice `json:"options"`
	}
	if json.Unmarshal(o.Options, &groups) != nil {
		return nil
	}
	var out []choice
	for _, g := range groups {
		out = append(out, g.Options...)
	}
	return out
}

type setConfigParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

type setModelParams struct {
	SessionID string `json:"sessionId"`
	ModelID   string `json:"modelId"`
}

type setModeParams struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type sessionOnly struct {
	SessionID string `json:"sessionId"`
}

// contentBlock is one piece of a prompt or of an update: text, an image, a
// link to a resource or the resource itself.
type contentBlock struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	Data     string          `json:"data,omitempty"`
	MimeType string          `json:"mimeType,omitempty"`
	URI      string          `json:"uri,omitempty"`
	Name     string          `json:"name,omitempty"`
	Resource json.RawMessage `json:"resource,omitempty"`
}

type promptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

// promptResult is a turn's end.
type promptResult struct {
	StopReason string     `json:"stopReason"`
	Usage      *acpUsage  `json:"usage,omitempty"`
	Meta       promptMeta `json:"_meta,omitempty"`
}

type promptMeta struct {
	Antigravity json.RawMessage `json:"antigravity,omitempty"`
}

// acpUsage is the tokens of a turn as ACP counts them.
type acpUsage struct {
	TotalTokens       int64 `json:"totalTokens"`
	InputTokens       int64 `json:"inputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	ThoughtTokens     int64 `json:"thoughtTokens"`
	CachedReadTokens  int64 `json:"cachedReadTokens"`
	CachedWriteTokens int64 `json:"cachedWriteTokens"`
}

// notification is session/update's params.
type notification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// update is one session/update, every kind's fields in one struct: which
// ones it carries depends on SessionUpdate.
type update struct {
	SessionUpdate string `json:"sessionUpdate"`

	// agent_message_chunk, agent_thought_chunk, user_message_chunk.
	Content   json.RawMessage `json:"content,omitempty"`
	MessageID string          `json:"messageId,omitempty"`

	// tool_call, tool_call_update. Name and Args are agy's own: the tool's
	// name (run_command, write_file, mcp_<server>_<tool>, update_steps) and
	// what it was called with.
	ToolCallID string          `json:"toolCallId,omitempty"`
	Name       string          `json:"name,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Title      *string         `json:"title,omitempty"`
	Kind       string          `json:"kind,omitempty"`
	Status     string          `json:"status,omitempty"`
	Locations  json.RawMessage `json:"locations,omitempty"`
	RawInput   json.RawMessage `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage `json:"rawOutput,omitempty"`

	// plan.
	Entries json.RawMessage `json:"entries,omitempty"`

	// available_commands_update.
	AvailableCommands []command `json:"availableCommands,omitempty"`

	// current_mode_update.
	CurrentModeID string `json:"currentModeId,omitempty"`

	// config_option_update.
	ConfigOptions []configOption `json:"configOptions,omitempty"`

	// usage_update: the context in use and its size.
	Used int64 `json:"used,omitempty"`
	Size int64 `json:"size,omitempty"`
	Cost *struct {
		Amount   float64 `json:"amount"`
		Currency string  `json:"currency"`
	} `json:"cost,omitempty"`

	// session_info_update: the title agy gave the session.
	UpdatedAt string `json:"updatedAt,omitempty"`

	Meta json.RawMessage `json:"_meta,omitempty"`
}

type command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input,omitempty"`
}

// toolContent is one entry of a tool call's content: content (a block),
// a diff, or a terminal.
type toolContent struct {
	Type       string          `json:"type"`
	Content    json.RawMessage `json:"content,omitempty"`
	Path       string          `json:"path,omitempty"`
	OldText    *string         `json:"oldText,omitempty"`
	NewText    string          `json:"newText,omitempty"`
	TerminalID string          `json:"terminalId,omitempty"`
}

// planEntry is one step of agy's plan (its task list).
type planEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status"`
}

// permissionParams is session/request_permission's.
type permissionParams struct {
	SessionID string          `json:"sessionId"`
	ToolCall  json.RawMessage `json:"toolCall"`
	Options   []struct {
		OptionID string `json:"optionId"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

// elicitParams is elicitation/create's: a form of fields (MCP's requested
// schema), or a page to open (url mode).
type elicitParams struct {
	SessionID       string          `json:"sessionId,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
	URL             string          `json:"url,omitempty"`
	ToolCallID      string          `json:"toolCallId,omitempty"`
	Meta            json.RawMessage `json:"_meta,omitempty"`
}
