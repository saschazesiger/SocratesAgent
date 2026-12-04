package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The ACP server: JSON-RPC 2.0 on stdio, one message per line.

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type server struct {
	geminiDir string
	out       *bufio.Writer
	wmu       sync.Mutex

	mu       sync.Mutex
	next     int
	waiting  map[string]chan rpcMsg
	sessions map[string]*session
	apiKey   bool
	// badKey is a key agy took and Google will refuse: agy 1.5.22 takes
	// any key at authenticate, and the first turn fails.
	badKey bool
}

// session is one conversation, kept on disk as agy keeps its own.
type session struct {
	ID      string  `json:"id"`
	CWD     string  `json:"cwd"`
	Model   string  `json:"model"`
	Thought string  `json:"thought"`
	Mode    string  `json:"mode"`
	System  string  `json:"system,omitempty"`
	History []entry `json:"history"`

	mcp     map[string]*mcpClient
	cancel  chan struct{}
	running bool
}

type entry struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func serve(geminiDir string) {
	s := &server{geminiDir: geminiDir, out: bufio.NewWriter(os.Stdout), waiting: map[string]chan rpcMsg{},
		sessions: map[string]*session{}}
	_ = os.MkdirAll(filepath.Join(geminiDir, "antigravity-cli", "conversations"), 0o700)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 64<<20)
	for in.Scan() {
		var m rpcMsg
		if json.Unmarshal(in.Bytes(), &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			go s.request(m)
		case m.Method != "":
			s.notification(m)
		case len(m.ID) > 0:
			s.mu.Lock()
			ch := s.waiting[string(m.ID)]
			delete(s.waiting, string(m.ID))
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	// stdin closed: agy saves and exits.
	s.mu.Lock()
	for _, sess := range s.sessions {
		for _, c := range sess.mcp {
			c.close()
		}
	}
	s.mu.Unlock()
}

func (s *server) write(m rpcMsg) {
	m.JSONRPC = "2.0"
	raw, _ := json.Marshal(m)
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, _ = s.out.Write(append(raw, '\n'))
	_ = s.out.Flush()
}

func (s *server) reply(id json.RawMessage, v any) {
	raw, _ := json.Marshal(v)
	s.write(rpcMsg{ID: id, Result: raw})
}

func (s *server) fail(id json.RawMessage, code int, msg string) {
	s.write(rpcMsg{ID: id, Error: &rpcErr{Code: code, Message: msg}})
}

func (s *server) notify(method string, v any) {
	raw, _ := json.Marshal(v)
	s.write(rpcMsg{Method: method, Params: raw})
}

// ask sends a request to the client and waits for its answer.
func (s *server) ask(method string, v any) rpcMsg {
	s.mu.Lock()
	s.next++
	id := json.RawMessage(strconv.Quote("srv-" + strconv.Itoa(s.next)))
	ch := make(chan rpcMsg, 1)
	s.waiting[string(id)] = ch
	s.mu.Unlock()
	raw, _ := json.Marshal(v)
	s.write(rpcMsg{ID: id, Method: method, Params: raw})
	return <-ch
}

func (s *server) update(sid string, u map[string]any) {
	s.notify("session/update", map[string]any{"sessionId": sid, "update": u})
}

func (s *server) path(id string) string {
	return filepath.Join(s.geminiDir, "antigravity-cli", "conversations", id+".json")
}

func (s *server) save(sess *session) { _ = writeJSON(s.path(sess.ID), sess) }

func (s *server) notification(m rpcMsg) {
	if m.Method != "session/cancel" {
		return
	}
	var p struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(m.Params, &p)
	s.mu.Lock()
	sess := s.sessions[p.SessionID]
	if sess != nil && sess.cancel != nil {
		select {
		case <-sess.cancel:
		default:
			close(sess.cancel)
		}
	}
	s.mu.Unlock()
}

var modelValues = []map[string]any{
	{"value": "gemini-4-neon", "name": "Gemini 4 Neon"},
	{"value": "gemini-4-hydrogen", "name": "Gemini 4 Hydrogen"},
}

var thoughtValues = []map[string]any{
	{"value": "low", "name": "Low"}, {"value": "medium", "name": "Medium"}, {"value": "high", "name": "High"},
}

func options(sess *session) []map[string]any {
	return []map[string]any{
		{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": sess.Model, "options": modelValues},
		{"id": "thought_level", "name": "Thinking", "category": "thought_level", "type": "select", "currentValue": sess.Thought, "options": thoughtValues},
		{"id": "mode", "name": "Mode", "category": "mode", "type": "select", "currentValue": sess.Mode,
			"options": []map[string]any{{"value": "default", "name": "Default"}, {"value": "plan", "name": "Plan"}}},
	}
}

func sessionResult(sess *session) map[string]any {
	return map[string]any{"sessionId": sess.ID, "configOptions": options(sess),
		"_meta": map[string]any{"antigravity": map[string]any{"tier": map[string]any{"name": "Google AI Pro", "id": "g1-pro-tier"}}},
		"modes": map[string]any{"currentModeId": sess.Mode, "availableModes": []map[string]any{
			{"id": "default", "name": "Default"}, {"id": "plan", "name": "Plan"}}}}
}

type sessionParams struct {
	SessionID  string    `json:"sessionId"`
	CWD        string    `json:"cwd"`
	MCPServers []mcpSpec `json:"mcpServers"`
	Meta       struct {
		Antigravity struct {
			SystemPrompt struct {
				Append string `json:"append"`
			} `json:"systemPrompt"`
		} `json:"antigravity"`
	} `json:"_meta"`
}

func (s *server) request(m rpcMsg) {
	switch m.Method {
	case "initialize":
		if os.Getenv("FAKEAGY_INIT_FAIL") == "1" {
			s.fail(m.ID, -32603, "the fake was told to fail")
			return
		}
		s.reply(m.ID, map[string]any{
			"protocolVersion": 1,
			"agentCapabilities": map[string]any{"loadSession": true,
				"promptCapabilities":  map[string]any{"image": true, "audio": false, "embeddedContext": true},
				"sessionCapabilities": map[string]any{"resume": map[string]any{}, "close": map[string]any{}, "load": map[string]any{}, "list": map[string]any{}},
				"_meta":               map[string]any{"antigravity": map[string]any{"tier": true, "systemPrompt": map[string]any{"append": true}}}},
			"agentInfo":   map[string]any{"name": "Antigravity ACP Server", "version": version},
			"authMethods": []map[string]any{{"id": "oauth-personal", "name": "Log in with Google"}, {"id": "gemini-api-key", "name": "Gemini API key"}},
		})
	case "authenticate":
		var p struct {
			MethodID string         `json:"methodId"`
			Meta     map[string]any `json:"_meta"`
		}
		_ = json.Unmarshal(m.Params, &p)
		key, _ := p.Meta["api-key"].(string)
		if p.MethodID != "gemini-api-key" || key == "" {
			s.fail(m.ID, -32602, "Invalid params")
			return
		}
		s.mu.Lock()
		s.apiKey, s.badKey = true, key == "bad-key"
		s.mu.Unlock()
		s.reply(m.ID, map[string]any{})
	case "session/new", "session/load", "session/resume":
		s.mu.Lock()
		authed := s.apiKey
		s.mu.Unlock()
		if !authed && !signedIn(s.geminiDir) {
			s.fail(m.ID, -32000, "Authentication required")
			return
		}
		var p sessionParams
		_ = json.Unmarshal(m.Params, &p)
		var sess *session
		if m.Method == "session/new" {
			sess = &session{ID: newID(), CWD: p.CWD, Model: "gemini-4-neon", Thought: "high", Mode: "default"}
		} else {
			raw, err := os.ReadFile(s.path(p.SessionID))
			if err != nil && m.Method == "session/resume" {
				// What agy 1.5.22 answers a resume of a session it lacks.
				s.fail(m.ID, -32603, "Failed to read session "+p.SessionID+"; retry, or load it with session/load")
				return
			}
			if err != nil {
				s.fail(m.ID, -32002, "Session not found: "+p.SessionID)
				return
			}
			sess = &session{}
			if json.Unmarshal(raw, sess) != nil {
				s.fail(m.ID, -32603, "the conversation is damaged")
				return
			}
		}
		sess.System = p.Meta.Antigravity.SystemPrompt.Append
		sess.mcp = map[string]*mcpClient{}
		for _, spec := range p.MCPServers {
			if spec.Type != "" && spec.Type != "stdio" {
				continue
			}
			c, err := startMCP(spec)
			if err != nil {
				fmt.Fprintf(os.Stderr, "mcp %s: %v\n", spec.Name, err)
				continue
			}
			sess.mcp[spec.Name] = c
		}
		s.mu.Lock()
		s.sessions[sess.ID] = sess
		s.mu.Unlock()
		s.save(sess)
		if m.Method == "session/load" {
			for _, e := range sess.History {
				kind := "agent_message_chunk"
				if e.Role == "user" {
					kind = "user_message_chunk"
				}
				s.update(sess.ID, map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": e.Text}})
			}
		}
		s.reply(m.ID, sessionResult(sess))
		s.update(sess.ID, map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": []map[string]any{
			{"name": "compact", "description": "Compact the conversation"},
			{"name": "review", "description": "Review the changes", "input": map[string]any{"hint": "what to review"}},
		}})
	case "session/set_config_option":
		var p struct {
			SessionID string `json:"sessionId"`
			ConfigID  string `json:"configId"`
			Value     string `json:"value"`
		}
		_ = json.Unmarshal(m.Params, &p)
		s.mu.Lock()
		sess := s.sessions[p.SessionID]
		s.mu.Unlock()
		if sess == nil {
			s.fail(m.ID, -32002, "Session not found")
			return
		}
		switch p.ConfigID {
		case "model":
			if p.Value != "gemini-4-neon" && p.Value != "gemini-4-hydrogen" {
				s.fail(m.ID, -32602, "unknown model "+p.Value)
				return
			}
			sess.Model = p.Value
		case "thought_level":
			sess.Thought = p.Value
		case "mode":
			sess.Mode = p.Value
			s.update(sess.ID, map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": p.Value})
		}
		s.save(sess)
		s.reply(m.ID, map[string]any{"configOptions": options(sess)})
	case "session/prompt":
		s.prompt(m)
	default:
		s.fail(m.ID, -32601, "Method not found: "+m.Method)
	}
}

type promptParams struct {
	SessionID string `json:"sessionId"`
	Prompt    []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		MimeType string `json:"mimeType"`
		Data     string `json:"data"`
		URI      string `json:"uri"`
	} `json:"prompt"`
}

func (s *server) prompt(m rpcMsg) {
	var p promptParams
	_ = json.Unmarshal(m.Params, &p)
	s.mu.Lock()
	sess := s.sessions[p.SessionID]
	if sess != nil && sess.running {
		s.mu.Unlock()
		s.fail(m.ID, -32000, "a prompt is already running")
		return
	}
	if sess != nil {
		sess.running = true
		sess.cancel = make(chan struct{})
	}
	s.mu.Unlock()
	if sess == nil {
		s.fail(m.ID, -32002, "Session not found")
		return
	}
	// The prompt is over before its answer goes: the next one may come the
	// moment the answer is read, as agy takes it.
	done := func() {
		s.mu.Lock()
		sess.running = false
		s.mu.Unlock()
	}
	var text strings.Builder
	var extras []string
	for _, b := range p.Prompt {
		switch b.Type {
		case "text":
			text.WriteString(b.Text)
		case "image":
			extras = append(extras, "image "+b.MimeType)
		case "resource_link":
			extras = append(extras, "file "+b.URI)
		}
	}
	t := &turn{s: s, sess: sess, user: text.String()}
	sess.History = append(sess.History, entry{Role: "user", Text: t.user})
	s.mu.Lock()
	bad := s.badKey
	s.mu.Unlock()
	script := lastLine(t.user)
	if bad {
		script = "/badkey"
	}
	stop, errMsg := t.play(script, extras)
	sess.History = append(sess.History, entry{Role: "assistant", Text: t.said.String()})
	s.save(sess)
	if errMsg != "" {
		done()
		s.fail(m.ID, -32603, errMsg)
		return
	}
	s.update(sess.ID, map[string]any{"sessionUpdate": "usage_update", "used": 12000 + len(t.user), "size": 1000000})
	done()
	s.reply(m.ID, map[string]any{"stopReason": stop, "usage": map[string]any{"totalTokens": 1500, "inputTokens": 1200,
		"outputTokens": 250, "thoughtTokens": 50, "cachedReadTokens": 200}})
}

// lastLine is the prompt's last line: Socrates may put notes before the
// person's words.
func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

type turn struct {
	s    *server
	sess *session
	user string
	said strings.Builder
	n    int
}

func (t *turn) cancelled() bool {
	select {
	case <-t.sess.cancel:
		return true
	default:
		return false
	}
}

func (t *turn) sleep(d time.Duration) bool {
	select {
	case <-t.sess.cancel:
		return false
	case <-time.After(d):
		return true
	}
}

func (t *turn) say(text string) {
	t.said.WriteString(text)
	t.s.update(t.sess.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}})
}

func (t *turn) think(text string) {
	t.s.update(t.sess.ID, map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": text}})
}

func (t *turn) tool(u map[string]any) {
	u["sessionUpdate"] = "tool_call"
	t.s.update(t.sess.ID, u)
}

func (t *turn) toolUpdate(u map[string]any) {
	u["sessionUpdate"] = "tool_call_update"
	t.s.update(t.sess.ID, u)
}

func (t *turn) callID() string {
	t.n++
	return fmt.Sprintf("call_%d_%s", t.n, newID()[:8])
}

// play runs the script the prompt's first word picks, and answers the stop
// reason, or the error the prompt fails with.
func (t *turn) play(text string, extras []string) (string, string) {
	word, rest, _ := strings.Cut(text, " ")
	switch word {
	case "/slow":
		n, _ := strconv.Atoi(strings.TrimSpace(rest))
		if n == 0 {
			n = 50
		}
		for i := 1; i <= n; i++ {
			if !t.sleep(100 * time.Millisecond) {
				return "cancelled", ""
			}
			t.say(fmt.Sprintf("w%d ", i))
		}
	case "/tool":
		id := t.callID()
		args := map[string]any{"CommandLine": "echo hello", "toolSummary": "Print hello"}
		t.tool(map[string]any{"toolCallId": id, "name": "run_command", "args": args, "title": "echo hello", "kind": "execute",
			"status": "in_progress", "rawInput": args})
		t.toolUpdate(map[string]any{"toolCallId": id, "name": "run_command", "args": args, "status": "completed", "kind": "execute",
			"rawInput": args, "rawOutput": map[string]any{"output": commandReport(0, "hello\r\n"), "exit_code": 0},
			"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": commandReport(0, "hello\r\n")}}}})
		t.say("The command printed hello.")
	case "/sleepcmd":
		// A command the turn's Stop cuts short: agy ends it failed, with
		// exit code -1, before it answers the prompt cancelled.
		id := t.callID()
		args := map[string]any{"CommandLine": "sleep 60", "toolSummary": "Wait a minute"}
		t.tool(map[string]any{"toolCallId": id, "name": "run_command", "args": args, "title": "sleep 60", "kind": "execute",
			"status": "in_progress", "rawInput": args})
		if !t.sleep(60 * time.Second) {
			out := "Command was terminated by signal or canceled.\n\nNo output from the command."
			t.toolUpdate(map[string]any{"toolCallId": id, "name": "run_command", "args": args, "status": "failed", "kind": "execute",
				"rawInput": args, "rawOutput": map[string]any{"output": out, "exit_code": -1},
				"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": out}}}})
			return "cancelled", ""
		}
	case "/edit":
		file := filepath.Join(t.sess.CWD, "notes.txt")
		old, err := os.ReadFile(file)
		oldText := any(nil)
		if err == nil {
			oldText = string(old)
		}
		newText := "line one\nline two\n"
		if err == nil {
			newText = string(old) + "another line\n"
		}
		_ = os.WriteFile(file, []byte(newText), 0o644)
		id := t.callID()
		t.tool(map[string]any{"toolCallId": id, "name": "write_file", "title": "File notes.txt", "kind": "edit", "status": "in_progress",
			"args": map[string]any{"Path": file, "Content": newText}, "locations": []map[string]any{{"path": file}}})
		t.toolUpdate(map[string]any{"toolCallId": id, "status": "completed",
			"content": []map[string]any{{"type": "diff", "path": file, "oldText": oldText, "newText": newText}}})
		t.say("Edited notes.txt.")
	case "/read":
		// read_file as agy 1.5.22 sends it: the file's text twice, as the
		// raw output and as the content.
		file := filepath.Join(t.sess.CWD, "notes.txt")
		body, err := os.ReadFile(file)
		text := string(body)
		if err != nil {
			text = "File not found"
		}
		id := t.callID()
		t.tool(map[string]any{"toolCallId": id, "name": "read_file", "title": "File notes.txt", "kind": "read", "status": "in_progress",
			"args": map[string]any{"Path": file}, "locations": []map[string]any{{"path": file}}})
		t.toolUpdate(map[string]any{"toolCallId": id, "name": "read_file", "status": "completed", "rawOutput": text,
			"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": text}}}})
		t.say("Read notes.txt.")
	case "/replace":
		// edit_file: a target replaced, with the old and the new text.
		file := filepath.Join(t.sess.CWD, "notes.txt")
		old, _ := os.ReadFile(file)
		newText := strings.Replace(string(old), "one", "ONE", 1)
		_ = os.WriteFile(file, []byte(newText), 0o644)
		id := t.callID()
		t.tool(map[string]any{"toolCallId": id, "name": "edit_file", "title": "File notes.txt", "kind": "edit", "status": "in_progress",
			"args": map[string]any{"Path": file, "Target": "one", "Replacement": "ONE"}, "locations": []map[string]any{{"path": file}}})
		t.toolUpdate(map[string]any{"toolCallId": id, "name": "edit_file", "status": "completed", "rawOutput": map[string]any{},
			"content": []map[string]any{{"type": "diff", "path": file, "oldText": string(old), "newText": newText}}})
		t.say("Replaced it.")
	case "/subagent":
		id := t.callID()
		args := map[string]any{"Role": "Line Counter", "TypeName": "research", "Prompt": "Count the lines of notes.txt.\nReport the number."}
		t.tool(map[string]any{"toolCallId": id, "name": "invoke_subagent", "title": "Run invoke_subagent", "kind": "other", "status": "in_progress", "args": args})
		t.toolUpdate(map[string]any{"toolCallId": id, "name": "invoke_subagent", "status": "completed", "args": args})
		t.say("The subagent counted 2 lines.")
	case "/planfile":
		// Plan mode: the implementation plan written into agy's own folder
		// for the person to review.
		dir := filepath.Join(t.s.geminiDir, "antigravity-cli", "brain", t.sess.ID)
		_ = os.MkdirAll(dir, 0o700)
		file := filepath.Join(dir, "implementation_plan.md")
		plan := "# Add a README\n\n1. Write README.md.\n2. Link it from the docs.\n"
		_ = os.WriteFile(file, []byte(plan), 0o600)
		id := t.callID()
		args := map[string]any{"Path": file, "Content": plan, "Overwrite": true,
			"ArtifactMetadata": map[string]any{"RequestFeedback": true, "Summary": "A plan to add a README"}}
		t.tool(map[string]any{"toolCallId": id, "name": "write_file", "title": "File implementation_plan.md", "kind": "edit", "status": "in_progress",
			"args": args, "locations": []map[string]any{{"path": file}}})
		t.toolUpdate(map[string]any{"toolCallId": id, "name": "write_file", "status": "completed", "args": args,
			"content": []map[string]any{{"type": "diff", "path": file, "newText": plan}}})
		t.say("I've written a plan. Reply to approve it.")
	case "/ask", "/chats", "/questions":
		c := t.sess.mcp["socrates"]
		if c == nil {
			t.say("No socrates MCP server.")
			break
		}
		tool, args := "ask_user", any(map[string]any{"question": "Which colour?", "blocks": "the colour",
			"options": []map[string]any{{"id": "red", "label": "Red"}, {"id": "blue", "label": "Blue", "recommended": true}}})
		switch word {
		case "/chats":
			tool, args = "list_chats", map[string]any{}
		case "/questions":
			tool, args = "check_questions", map[string]any{}
		}
		id := t.callID()
		t.tool(map[string]any{"toolCallId": id, "name": "mcp_socrates_" + tool, "args": args, "title": "Run mcp_socrates_" + tool,
			"kind": "other", "status": "in_progress", "rawInput": args})
		res, err := c.call(tool, args)
		if err != nil {
			t.toolUpdate(map[string]any{"toolCallId": id, "status": "failed",
				"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": err.Error()}}}})
			t.say("The tool failed: " + err.Error())
			break
		}
		t.toolUpdate(map[string]any{"toolCallId": id, "status": "completed",
			"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": res}}}})
		t.say(tool + ": " + res)
	case "/question":
		// The shape agy 1.5.22 asks its ask_question tool's questions in.
		res := t.s.ask("elicitation/create", map[string]any{"sessionId": t.sess.ID, "mode": "form", "toolCallId": "call_q",
			"message": "The agent has a question.",
			"requestedSchema": map[string]any{"type": "object", "properties": map[string]any{
				"q1": map[string]any{"type": "string", "title": "Which database should I use?",
					"oneOf": []map[string]any{{"const": "1", "title": "postgres"}, {"const": "2", "title": "sqlite"}}},
				"q1_other": map[string]any{"type": "string", "title": "Other",
					"description": "Optional free-form answer to: Which database should I use?"}}}})
		if res.Error != nil {
			t.say("The question failed: " + res.Error.Message)
			break
		}
		var ans struct {
			Action  string         `json:"action"`
			Content map[string]any `json:"content"`
		}
		_ = json.Unmarshal(res.Result, &ans)
		raw, _ := json.Marshal(ans.Content)
		t.say("answer: " + ans.Action + " " + string(raw))
	case "/permission":
		res := t.s.ask("session/request_permission", map[string]any{"sessionId": t.sess.ID,
			"toolCall": map[string]any{"toolCallId": "perm1", "title": "rm -rf build"},
			"options": []map[string]any{{"optionId": "no", "name": "Reject", "kind": "reject_once"},
				{"optionId": "once", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "always", "name": "Always allow", "kind": "allow_always"}}})
		t.say("permission: " + string(res.Result))
	case "/plan":
		for i, steps := range [][]map[string]any{
			{{"title": "Read the code (~1m)", "status": "in_progress"}, {"title": "Write the fix (~5m)", "status": "pending"}},
			{{"title": "Read the code (~1m)", "status": "done"}, {"title": "Write the fix (~5m)", "status": "in_progress"}},
		} {
			id := fmt.Sprintf("steps_%d_%s", i, newID()[:6])
			args := map[string]any{"steps": steps}
			t.tool(map[string]any{"toolCallId": id, "name": "update_steps", "args": args, "kind": "other", "status": "in_progress", "rawInput": args})
			t.toolUpdate(map[string]any{"toolCallId": id, "name": "update_steps", "args": args, "kind": "other", "status": "completed", "rawInput": args})
		}
		t.say("Planned.")
	case "/think":
		t.think("Let me think about this. ")
		t.think("Done thinking.")
		t.say("Thought it through.")
	case "/limit":
		t.say("Starting… ")
		return "", "RESOURCE_EXHAUSTED: You have exhausted your capacity on this model. Your quota will reset after 2h0m0s."
	case "/badkey":
		// agy 1.5.22 writes a backend error into the answer and ends the
		// turn as if it were one.
		t.say("\n⚠ agent executor error: generating and executing: Error 400, Message: API key not valid. Please pass a valid API key., Status: INVALID_ARGUMENT, Details: [map[@type:type.googleapis.com/google.rpc.ErrorInfo reason:API_KEY_INVALID]]")
		return "end_turn", ""
	case "/quota":
		t.say("Working on it.")
		t.say("\n⚠ agent executor error: generating and executing: Error 429, Message: Resource has been exhausted (e.g. check quota). Your quota will reset after 1h30m0s., ")
		t.say("Status: RESOURCE_EXHAUSTED, Details: []")
		return "end_turn", ""
	case "/verify":
		// agy 1.5.x for an account Google wants verified first.
		t.say("\n⚠ agent executor error: generating and executing: transport error (PermissionDenied, HTTP 403): Verify your account to continue.: PERMISSION_DENIED (code 403): Verify your account to continue.")
		return "end_turn", ""
	case "/fail":
		return "", "Internal error: the model backend failed"
	case "/auth":
		return "", "Authentication required"
	case "/crash":
		t.say("about to crash")
		os.Exit(3)
	case "/refuse":
		return "refusal", ""
	case "/model":
		t.say("model " + t.sess.Model + " thought " + t.sess.Thought + " mode " + t.sess.Mode)
	case "/system":
		t.say("system: " + t.sess.System)
	case "/note":
		t.say("prompt: " + t.user)
	case "/compact":
		// agy 1.5.22 compacts without a word.
	case "/image":
		t.s.update(t.sess.ID, map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "image",
			"mimeType": "image/png", "data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="}})
		t.say("Here is an image.")
	default:
		t.think("The person wrote something. ")
		reply := "echo: " + text
		if len(extras) > 0 {
			reply += " [" + strings.Join(extras, ", ") + "]"
		}
		for _, chunk := range chunks(reply, 6) {
			if t.cancelled() {
				return "cancelled", ""
			}
			t.say(chunk)
		}
	}
	if t.cancelled() {
		return "cancelled", ""
	}
	return "end_turn", ""
}

func chunks(s string, n int) []string {
	var out []string
	r := []rune(s)
	for len(r) > n {
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	if len(r) > 0 {
		out = append(out, string(r))
	}
	return out
}

// commandReport is a command's output as agy 1.5.22 reports it: when it ran,
// how it ended, then what it printed on its terminal.
func commandReport(exit int, output string) string {
	now := time.Now().UTC().Format(time.RFC3339)
	head := fmt.Sprintf("Created At: %s\nCompleted At: %s\nCommand exited with code %d.\n\n", now, now, exit)
	if output == "" {
		return head + "No output from the command."
	}
	return head + "Command output:\n" + output
}
