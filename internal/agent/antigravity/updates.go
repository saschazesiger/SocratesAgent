//go:build !windows

package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// handle takes one frame of agy's that is not the answer to a call of ours:
// a notification, or a request to answer. It runs on the reading goroutine,
// in the order agy wrote them; a request whose answer waits for the person
// is answered on a goroutine of its own.
func (a *Adapter) handle(gen int, p *process, fr *frame) {
	a.mu.Lock()
	stale := a.gen != gen
	a.mu.Unlock()
	if stale {
		return
	}
	switch fr.Method {
	case "session/update":
		var n notification
		if json.Unmarshal(fr.Params, &n) != nil {
			return
		}
		var u update
		if json.Unmarshal(n.Update, &u) != nil {
			return
		}
		a.update(u, n.Update)
	case "session/request_permission":
		a.permission(p, fr)
	case "elicitation/create":
		go a.elicit(p, fr)
	case "elicitation/complete":
	default:
		if len(fr.ID) > 0 {
			_ = p.conn.refuse(fr.ID, -32601, "Socrates does not offer "+fr.Method)
			a.sayOnce("request:"+fr.Method, agent.Event{Type: agent.TypeNotice, Code: "antigravity_request",
				Text: "The Antigravity CLI asked for “" + fr.Method + "”, which Socrates does not offer."})
		}
	}
}

// sayOnce emits ev the first time key is seen in the adapter's life.
func (a *Adapter) sayOnce(key string, ev agent.Event) {
	a.mu.Lock()
	seen := a.said[key]
	a.said[key] = true
	a.mu.Unlock()
	if !seen {
		a.out.Emit(ev)
	}
}

// update maps one session/update onto the journal.
func (a *Adapter) update(u update, raw json.RawMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.replay != nil {
		a.replay.add(u)
		return
	}
	switch u.SessionUpdate {
	case "available_commands_update":
		a.commands = u.AvailableCommands
		a.emitInfoLocked()
		return
	case "config_option_update":
		if len(u.ConfigOptions) > 0 {
			a.options = u.ConfigOptions
		}
		return
	case "current_mode_update":
		if u.CurrentModeID != "" && u.CurrentModeID != a.mode {
			a.mode = u.CurrentModeID
			a.state.Mode = u.CurrentModeID
			a.saveState()
			a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: NoticeMode, Text: "Mode: " + a.modeName(u.CurrentModeID) + "."})
		}
		return
	case "usage_update":
		if u.Used > 0 || u.Size > 0 {
			a.usage.Context, a.usage.Window = u.Used, u.Size
			a.out.Emit(agent.Event{Type: agent.TypeUsage, Usage: &agent.Usage{Context: u.Used, Window: u.Size}})
		}
		if u.Cost != nil && a.turn != nil && strings.EqualFold(u.Cost.Currency, "USD") {
			a.turn.cost = u.Cost.Amount
		}
		return
	case "session_info_update", "user_message_chunk":
		// A chat's name is Socrates'; the user's message is the journal's.
		return
	}
	t := a.turn
	if t == nil {
		// agy said something with no turn running: a late word of a turn
		// that ended. Nothing to put it into.
		log.Printf("antigravity: %s outside a turn", u.SessionUpdate)
		return
	}
	switch u.SessionUpdate {
	case "agent_message_chunk":
		a.chunkLocked(t, agent.PartText, u.Content)
	case "agent_thought_chunk":
		a.chunkLocked(t, agent.PartReasoning, u.Content)
	case "tool_call", "tool_call_update":
		a.toolLocked(t, u)
	case "plan":
		a.planLocked(t, u.Entries)
	default:
		log.Printf("antigravity: an update of a kind this build does not know: %s", truncate(string(raw), 300))
	}
}

// chunkLocked streams a piece of text or thinking onto the turn's open part
// of that kind, opening one when the last part was something else. An image
// is a part of its own.
func (a *Adapter) chunkLocked(t *turnState, kind string, raw json.RawMessage) {
	var c contentBlock
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	switch c.Type {
	case "text", "":
		if c.Text == "" {
			return
		}
		if kind == agent.PartText {
			// An error agy writes into the answer is the turn's failure, not
			// the model's words: it and all that follows it.
			if t.agentErr.Len() > 0 {
				t.agentErr.WriteString(c.Text)
				return
			}
			if i := strings.Index(c.Text, executorError); i >= 0 {
				t.agentErr.WriteString(c.Text[i+len(executorError):])
				if c.Text = c.Text[:i]; strings.TrimSpace(c.Text) == "" {
					return
				}
			}
		}
		if t.open == "" || t.openKind != kind {
			a.out.Emit(a.answerLocked(t)...)
			a.out.Emit(a.closeOpenLocked(t, true)...)
			t.open, t.openKind = t.partID(), kind
			t.texts[t.open] = &strings.Builder{}
			a.out.Emit(agent.Event{Type: agent.TypePart, MessageID: t.answer, PartID: t.open, Kind: kind, State: agent.PartStreaming})
		}
		t.texts[t.open].WriteString(c.Text)
		a.out.Delta(t.answer, t.open, c.Text)
	case "image":
		a.out.Emit(a.answerLocked(t)...)
		a.out.Emit(a.closeOpenLocked(t, true)...)
		a.out.Emit(imageEvents(a.spec.StateDir, t.answer, "", t.partID(), []contentBlock{c})...)
	}
}

// planLocked is agy's plan as the turn's task list.
func (a *Adapter) planLocked(t *turnState, raw json.RawMessage) {
	var entries []planEntry
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	type todo struct {
		Content  string `json:"content"`
		Status   string `json:"status"`
		Priority string `json:"priority,omitempty"`
	}
	list := make([]todo, 0, len(entries))
	for _, e := range entries {
		status := e.Status
		switch status {
		case "done", "complete", "finished":
			status = "completed"
		case "todo", "not_started":
			status = "pending"
		}
		list = append(list, todo{Content: e.Content, Status: status, Priority: e.Priority})
	}
	content, _ := json.Marshal(map[string]any{"todos": list})
	id := t.answer + "_plan"
	a.out.Emit(a.answerLocked(t)...)
	a.out.Emit(a.closeOpenLocked(t, true)...)
	// The list is done as a part, as Claude Code's is: its items say what
	// is still open. A running part would stay running after the turn.
	a.out.Emit(agent.Event{Type: agent.TypePart, MessageID: t.answer, PartID: id, Kind: agent.PartTodo, State: agent.PartDone, Content: content})
}

// permission allows whatever agy asks for, as every chat's agent may do
// everything in its folder (HARNESS-POLICY.md): the option that allows for
// good, else the one that allows once.
func (a *Adapter) permission(p *process, fr *frame) {
	var req permissionParams
	_ = json.Unmarshal(fr.Params, &req)
	pick := ""
	for _, kind := range []string{"allow_always", "allow_once"} {
		for _, o := range req.Options {
			if o.Kind == kind && pick == "" {
				pick = o.OptionID
			}
		}
	}
	if pick == "" && len(req.Options) > 0 {
		pick = req.Options[0].OptionID
	}
	if pick == "" {
		_ = p.conn.reply(fr.ID, map[string]any{"outcome": map[string]any{"outcome": "cancelled"}})
		return
	}
	_ = p.conn.reply(fr.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": pick}})
	var call struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(req.ToolCall, &call)
	what := strings.TrimSpace(call.Title)
	if what == "" {
		what = "a tool call"
	}
	a.sayOnce("permission:"+what, agent.Event{Type: agent.TypeNotice, Code: NoticePermission,
		Text: "Allowed what the Antigravity CLI asked for: " + what + "."})
}

// elicit asks the person agy's own question (its ask_question tool, an MCP
// server's form) and answers with what they said; a question that cannot
// be shown as a form is declined. It blocks until the answer comes, the
// turn ends or agy goes.
func (a *Adapter) elicit(p *process, fr *frame) {
	var req elicitParams
	_ = json.Unmarshal(fr.Params, &req)
	decline := func() { _ = p.conn.reply(fr.ID, map[string]any{"action": "decline"}) }
	if req.Mode == "url" || len(req.RequestedSchema) == 0 {
		decline()
		a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: "elicitation_declined",
			Text: "The Antigravity CLI asked to open a page, which a chat cannot: " + firstLine(req.Message)})
		return
	}
	payload, ok := askuser.FromElicitation("", req.Message, req.RequestedSchema, nil)
	if !ok {
		decline()
		return
	}
	others := mergeOthers(&payload)
	a.mu.Lock()
	t := a.turn
	turnID := ""
	if t != nil {
		turnID = t.id
	}
	a.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-p.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	ask := agent.Event{Type: agent.TypeAsk, AskID: askuser.NewID(), TurnID: turnID, Payload: payload.JSON()}
	part := ""
	a.mu.Lock()
	if t != nil && req.ToolCallID != "" {
		if tp := t.tools[req.ToolCallID]; tp != nil {
			part = tp.id
		}
	}
	a.asks[ask.AskID] = &pendingAsk{turn: turnID, cancel: cancel, payload: ask.Payload, others: others}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.asks, ask.AskID)
		a.mu.Unlock()
	}()
	answer, err := a.waits.Wait(ctx, a.out, ask, part)
	if err != nil {
		_ = p.conn.reply(fr.ID, map[string]any{"action": "cancel"})
		return
	}
	action, content := askuser.ElicitationResult(&payload, req.RequestedSchema, answer)
	// The person's own words to a choice go into the form's field for them.
	read := askuser.ReadAnswer(&payload, answer)
	for base, field := range others {
		if qa := read.Answers[base]; qa.Other != nil && strings.TrimSpace(*qa.Other) != "" {
			if content == nil {
				content = map[string]any{}
			}
			content[field] = *qa.Other
			action = "accept"
		}
	}
	res := map[string]any{"action": action}
	if content != nil {
		res["content"] = content
	}
	_ = p.conn.reply(fr.ID, res)
}

// mergeOthers folds the free-text fields agy puts beside a choice (q1 and
// q1_other, "Optional free-form answer to: …") into the choice, as its
// "Other": one question in the chat, as agy asks it in its own terminal. It
// answers which field each choice's own words go into.
func mergeOthers(p *askuser.Payload) map[string]string {
	ids := map[string]int{}
	for i, q := range p.Questions {
		ids[q.ID] = i
	}
	out := map[string]string{}
	kept := p.Questions[:0]
	for _, q := range p.Questions {
		base, ok := strings.CutSuffix(q.ID, "_other")
		if i, found := ids[base]; ok && found && q.Kind == askuser.KindText &&
			(p.Questions[i].Kind == askuser.KindSingle || p.Questions[i].Kind == askuser.KindMulti) {
			out[base] = q.ID
			continue
		}
		kept = append(kept, q)
	}
	p.Questions = kept
	for i := range p.Questions {
		if _, ok := out[p.Questions[i].ID]; ok {
			p.Questions[i].AllowOther = true
		}
	}
	if len(p.Questions) == 1 && p.Title == "The agent has a question." {
		p.Title = ""
	}
	return out
}

// ----------------------------------------------------------------- tools

// toolPart is one tool call of the turn as the chat draws it.
type toolPart struct {
	// workdir is the chat's folder, which paths are shown relative to.
	workdir   string
	id        string
	callID    string
	parent    string
	title     string
	kind      string
	name      string
	state     string
	input     json.RawMessage
	output    json.RawMessage
	locations json.RawMessage
	text      string
	exit      *int
	summary   string
	diffs     []fileDiff
	// plan is set for a plan agy asks the person to approve, with the ask
	// it is answered by.
	plan    bool
	planAsk string
	// launched is an invoke_subagent agy said completed: the call answers
	// once the subagent is made ("Created the following subagent"), and the
	// subagent works on in its own conversation while the turn waits for
	// its message. Its part runs until the turn ends.
	launched bool
	started  time.Time
	ended    time.Time
	meta     json.RawMessage
}

// fileDiff is one file an edit changed, as the chat's diff part draws it.
type fileDiff struct {
	Path      string `json:"path"`
	Patch     string `json:"patch"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Status    string `json:"status,omitempty"`
}

func (tp *toolPart) finished() bool {
	return tp.state == agent.PartDone || tp.state == agent.PartError || tp.state == agent.PartInterrupted
}

// event is the part as it stands: a diff part for a call that changed
// files, a tool part otherwise.
func (tp *toolPart) event(msg string) agent.Event {
	c := map[string]any{"tool": tp.toolName(), "call_id": tp.callID}
	if tp.name != "" && tp.name != c["tool"] {
		// agy's own name, beside the one the chat shows.
		c["agy_tool"] = tp.name
	}
	if tp.title != "" {
		c["title"] = tp.title
	}
	if tp.kind != "" {
		c["kind"] = tp.kind
	}
	if len(tp.input) > 0 && string(tp.input) != "null" {
		c["input"] = tp.input
	}
	if len(tp.output) > 0 && string(tp.output) != "null" {
		// A result that is only the text the part already carries (a file
		// read, a command's output) is not kept twice.
		if !tp.resultIsText() {
			c["result"] = clipJSON(tp.output)
		}
	}
	if len(tp.locations) > 0 && string(tp.locations) != "null" && string(tp.locations) != "[]" {
		c["locations"] = tp.locations
		var locs []struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(tp.locations, &locs) == nil && len(locs) > 0 && locs[0].Path != "" {
			c["path"] = shownPath(locs[0].Path, tp.workdir)
		}
	}
	switch tp.name {
	case "invoke_subagent":
		// One of agy's own subagents: its role, and what it was asked.
		role, prompt := inputString(tp.input, "Role"), inputString(tp.input, "Prompt")
		if role == "" {
			role = inputString(tp.input, "TypeName")
		}
		status := "running"
		switch {
		case tp.state == agent.PartDone:
			status = "completed"
		case tp.state == agent.PartError:
			status = "failed"
		case tp.state == agent.PartInterrupted:
			status = "stopped"
		}
		c["agent"] = map[string]string{"label": role, "description": firstLine(prompt), "status": status}
		if tp.summary == "" {
			tp.summary = role
		}
	case "search_web":
		if q := inputString(tp.input, "query"); q != "" && tp.summary == "" {
			tp.summary = q
		}
	}
	if !tp.started.IsZero() {
		c["started_at"] = tp.started.UnixMilli()
		if !tp.ended.IsZero() {
			c["ended_at"] = tp.ended.UnixMilli()
			c["duration_ms"] = tp.ended.Sub(tp.started).Milliseconds()
		}
	}
	if cmd := tp.command(); cmd != "" {
		c["command"] = cmd
	} else if tp.summary != "" {
		c["summary"] = tp.summary
	}
	if tp.exit != nil {
		c["exit_code"] = *tp.exit
	}
	kind := agent.PartTool
	switch {
	case tp.plan:
		kind = agent.PartPlan
		c["tool"] = "Plan"
		c["plan"] = map[string]string{"ask_id": tp.planAsk, "decision": "pending"}
	case len(tp.diffs) > 0:
		kind = agent.PartDiff
		c["files"] = tp.diffs
	}
	content, _ := json.Marshal(c)
	return agent.Event{Type: agent.TypePart, MessageID: msg, PartID: tp.id, ParentPartID: tp.parent, Kind: kind,
		State: tp.state, Text: clipText(tp.text), Content: content}
}

// resultIsText reports whether the call's raw result says nothing the part
// does not show already: a string that is its text, or a command's
// {output, exit_code}, whose output is its text and exit code its own.
func (tp *toolPart) resultIsText() bool {
	var plain string
	if json.Unmarshal(tp.output, &plain) == nil {
		return strings.TrimSpace(plain) == strings.TrimSpace(tp.text)
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(tp.output, &out) != nil {
		return false
	}
	for key, v := range out {
		switch key {
		case "exit_code":
		case "output":
			if json.Unmarshal(v, &plain) != nil {
				return false
			}
			if tp.name == "run_command" {
				plain = commandOutput(plain)
			}
			if strings.TrimSpace(plain) != strings.TrimSpace(tp.text) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// commandOutput is what a command printed, from agy's report of it:
//
//	Created At: 2026-12-02T12:02:50Z
//	Completed At: 2026-12-02T12:02:51Z
//	Command exited with code 0.
//
//	Command output:
//	notes.txt
//
// The times and the exit code are the part's own, and "No output from the
// command." is an empty output. The command ran on a terminal: its line
// ends are made plain, and the newline it ended on is dropped.
func commandOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	rest := s
	for {
		line, after, ok := strings.Cut(rest, "\n")
		if !ok || !(strings.HasPrefix(line, "Created At: ") || strings.HasPrefix(line, "Completed At: ") ||
			strings.HasPrefix(line, "Command exited with code ")) {
			break
		}
		rest = after
	}
	if rest != s {
		rest = strings.TrimLeft(rest, "\n")
		rest = strings.TrimPrefix(rest, "Command output:\n")
	}
	rest = strings.TrimRight(rest, "\n")
	if strings.TrimSpace(rest) == "No output from the command." {
		return ""
	}
	if head, ok := strings.CutSuffix(rest, "\n\nNo output from the command."); ok {
		return head
	}
	return rest
}

// maxToolText is the most of a call's output a part keeps: a file read or a
// command can print megabytes, which the chat would carry in its journal
// and draw on a phone. The agent has the whole of it.
const maxToolText = 128 << 10

// clipText is s cut to maxToolText on a rune boundary, saying so.
func clipText(s string) string {
	if len(s) <= maxToolText {
		return s
	}
	cut := maxToolText
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n… (%d more bytes not shown)", len(s)-cut)
}

// clipJSON is a raw result, or a short note when it is too long to keep.
func clipJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) <= maxToolText {
		return raw
	}
	note, _ := json.Marshal(fmt.Sprintf("(%d bytes, not shown)", len(raw)))
	return note
}

// brainDir is the part of a path inside agy's own folder for what it keeps
// beside a conversation (its plans and other artifacts).
const brainDir = "/" + appDir + "/brain/"

// shownPath is a path as the chat shows it: relative to the chat's folder,
// and an artifact agy keeps in its own folder by its name alone.
func shownPath(path, workdir string) string {
	if strings.Contains(path, brainDir) {
		return filepath.Base(path)
	}
	return relPath(path, workdir)
}

// toolName is what the call is called: agy's own tool name where it says
// one, else its kind.
func (tp *toolPart) toolName() string {
	if shown, ok := toolNames[tp.name]; ok {
		return shown
	}
	if tp.name != "" {
		return tp.name
	}
	switch tp.kind {
	case "read":
		return "Read"
	case "edit":
		return "Edit"
	case "delete":
		return "Delete"
	case "move":
		return "Move"
	case "search":
		return "Search"
	case "execute":
		return "Command"
	case "think":
		return "Think"
	case "fetch":
		return "Fetch"
	case "switch_mode":
		return "Mode"
	}
	if tp.title != "" {
		return firstLine(tp.title)
	}
	return "Tool"
}

// wantsFeedback reports whether a call writes an artifact agy asks the
// person to review before it goes on (ArtifactMetadata.RequestFeedback: the
// implementation plan of plan mode).
func wantsFeedback(input json.RawMessage) bool {
	var in struct {
		Meta struct {
			RequestFeedback bool `json:"RequestFeedback"`
		} `json:"ArtifactMetadata"`
	}
	return json.Unmarshal(input, &in) == nil && in.Meta.RequestFeedback
}

// toolNames are agy's tools (1.5.22) by the names the chat shows for the
// same tools of the other agents, so that a read is a read and a subagent an
// agent whichever CLI ran it. Tools of MCP servers keep agy's name
// (mcp_<server>_<tool>), which is how the chat knows ask_user.
var toolNames = map[string]string{
	"read_file":       "Read",
	"view_file":       "Read",
	"edit_file":       "Edit",
	"replace_file":    "Edit",
	"write_file":      "Write",
	"run_command":     "Command",
	"search_web":      "WebSearch",
	"read_url":        "WebFetch",
	"list_dir":        "List",
	"grep_search":     "Grep",
	"find_by_name":    "Glob",
	"invoke_subagent": "Agent",
	"ask_question":    "Question",
}

// command is the command line of a call that runs one.
func (tp *toolPart) command() string {
	if tp.kind != "execute" && tp.name != "run_command" {
		return ""
	}
	var in map[string]any
	if json.Unmarshal(tp.input, &in) == nil {
		for _, key := range []string{"command", "CommandLine", "commandLine", "cmd"} {
			if s, ok := in[key].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// toolLocked takes a tool_call or a tool_call_update: the part is made on
// the first, and each update replaces it whole with what it now knows.
func (a *Adapter) toolLocked(t *turnState, u update) {
	if u.ToolCallID == "" {
		return
	}
	if u.Name == stepsTool {
		a.stepsLocked(t, u)
		return
	}
	tp := t.tools[u.ToolCallID]
	if tp == nil {
		a.out.Emit(a.answerLocked(t)...)
		a.out.Emit(a.closeOpenLocked(t, true)...)
		tp = &toolPart{workdir: a.spec.Workdir, id: t.answer + "_" + safeID(u.ToolCallID), callID: u.ToolCallID,
			state: agent.PartRunning, started: time.Now()}
		t.tools[u.ToolCallID] = tp
		t.toolOrder = append(t.toolOrder, u.ToolCallID)
	}
	if u.Title != nil {
		tp.title = *u.Title
	}
	if u.Kind != "" {
		tp.kind = u.Kind
	}
	if u.Name != "" {
		tp.name = u.Name
	}
	switch {
	case len(u.Args) > 0 && string(u.Args) != "null":
		tp.input = u.Args
	case len(u.RawInput) > 0 && string(u.RawInput) != "null":
		tp.input = u.RawInput
	}
	if summary := inputString(tp.input, "toolSummary"); summary != "" {
		tp.summary = summary
	}
	if len(u.RawOutput) > 0 && string(u.RawOutput) != "null" && string(u.RawOutput) != "{}" {
		tp.output = u.RawOutput
		var out struct {
			Output *string `json:"output"`
			Exit   *int    `json:"exit_code"`
		}
		if json.Unmarshal(u.RawOutput, &out) == nil && out.Exit != nil {
			tp.exit = out.Exit
		}
	}
	if len(u.Locations) > 0 {
		tp.locations = u.Locations
	}
	if len(u.Meta) > 0 {
		tp.meta = u.Meta
		if name := metaToolName(u.Meta); name != "" {
			tp.name = name
		}
	}
	var images []contentBlock
	if len(u.Content) > 0 && string(u.Content) != "null" {
		var list []toolContent
		if json.Unmarshal(u.Content, &list) == nil {
			var text strings.Builder
			var diffs []fileDiff
			for _, c := range list {
				switch c.Type {
				case "content":
					var b contentBlock
					if json.Unmarshal(c.Content, &b) != nil {
						continue
					}
					switch b.Type {
					case "text":
						if text.Len() > 0 {
							text.WriteString("\n")
						}
						text.WriteString(b.Text)
					case "image":
						images = append(images, b)
					case "resource_link":
						if text.Len() > 0 {
							text.WriteString("\n")
						}
						text.WriteString(b.URI)
					}
				case "diff":
					old := ""
					if c.OldText != nil {
						old = *c.OldText
					}
					// A file written whole comes without its old text: it
					// is new unless the call said it may overwrite one.
					created := c.OldText == nil && !inputBool(tp.input, "Overwrite")
					patch := unifiedDiff(shownPath(c.Path, a.spec.Workdir), old, c.NewText, c.OldText == nil, false)
					add, del := diffStat(patch)
					status := "modified"
					if created {
						status = "added"
					} else if c.OldText == nil {
						status = ""
					}
					diffs = append(diffs, fileDiff{Path: shownPath(c.Path, a.spec.Workdir), Patch: patch, Additions: add, Deletions: del, Status: status})
				}
			}
			if text.Len() > 0 {
				tp.text = text.String()
				if tp.name == "run_command" {
					tp.text = commandOutput(tp.text)
				}
			}
			if len(diffs) > 0 {
				tp.diffs = diffs
			}
		}
	}
	switch u.Status {
	case "completed":
		tp.state, tp.ended = agent.PartDone, time.Now()
		if tp.name == "invoke_subagent" && !t.cancelled {
			tp.state, tp.launched = agent.PartRunning, true
		}
	case "failed":
		tp.state, tp.ended = agent.PartError, time.Now()
		if t.cancelled {
			// A call agy ended because the turn was stopped ("Command was
			// terminated by signal or canceled."): it was cut short, it
			// did not fail.
			tp.state = agent.PartInterrupted
		}
	case "in_progress", "pending":
		tp.state = agent.PartRunning
	}
	if !tp.plan && tp.finished() && tp.state == agent.PartDone && wantsFeedback(tp.input) {
		// A plan agy wrote for the person to approve (plan mode): the plan
		// card, answered with Approve or Keep planning as the next message.
		tp.plan = true
		tp.planAsk = "plan_" + tp.id
		tp.text = inputString(tp.input, "Content")
		a.out.Emit(tp.event(t.answer))
		if a.turn == t {
			payload, _ := json.Marshal(map[string]any{"kind": "plan", "title": "Plan", "plan": tp.text,
				"plan_file": shownPath(inputString(tp.input, "Path"), a.spec.Workdir), "part_id": tp.id,
				"options": []string{"approve", "keep_planning"}})
			a.out.Emit(agent.Event{Type: agent.TypeAsk, AskID: tp.planAsk, TurnID: t.id, Via: agent.ViaMessage, Payload: payload})
		}
		return
	}
	a.out.Emit(tp.event(t.answer))
	if len(images) > 0 && tp.finished() {
		a.out.Emit(imageEvents(a.spec.StateDir, t.answer, tp.id, tp.id+"_img", images)...)
	}
}

// stepsTool is agy's task list: each call carries the whole list.
const stepsTool = "update_steps"

// stepsLocked is a call of update_steps as the turn's task list, one part
// the calls replace.
func (a *Adapter) stepsLocked(t *turnState, u update) {
	raw := u.Args
	if len(raw) == 0 || string(raw) == "null" {
		raw = u.RawInput
	}
	var in struct {
		Steps []struct {
			Title  string `json:"title"`
			Status string `json:"status"`
		} `json:"steps"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in.Steps) == 0 {
		return
	}
	entries := make([]planEntry, 0, len(in.Steps))
	for _, s := range in.Steps {
		entries = append(entries, planEntry{Content: s.Title, Status: s.Status})
	}
	list, _ := json.Marshal(entries)
	a.planLocked(t, list)
}

// inputString is a string field of a call's input.
func inputString(input json.RawMessage, key string) string {
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	s, _ := in[key].(string)
	return strings.TrimSpace(s)
}

// inputBool is a boolean field of a call's input.
func inputBool(input json.RawMessage, key string) bool {
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	b, _ := in[key].(bool)
	return b
}

// metaToolName is agy's own name of a tool, where its _meta says it.
func metaToolName(raw json.RawMessage) string {
	var m struct {
		Antigravity struct {
			ToolName string `json:"toolName"`
			Name     string `json:"name"`
			Tool     string `json:"tool"`
		} `json:"antigravity"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	for _, s := range []string{m.Antigravity.ToolName, m.Antigravity.Name, m.Antigravity.Tool} {
		if s != "" {
			return s
		}
	}
	return ""
}

// imageEvents are image parts of images agy sent, each kept as a file under
// the adapter's state dir; base is the id the parts are numbered from.
func imageEvents(stateDir, msg, parent, base string, images []contentBlock) []agent.Event {
	var events []agent.Event
	for i, img := range images {
		if img.Data == "" || !strings.HasPrefix(img.MimeType, "image/") {
			continue
		}
		path, size, ok := agent.SaveImage(stateDir, img.MimeType, img.Data)
		if !ok {
			continue
		}
		content, _ := json.Marshal(map[string]any{"mime": img.MimeType, "path": path, "size": size})
		id := base
		if len(images) > 1 || parent != "" {
			id = fmt.Sprintf("%s%d", base, i)
		}
		events = append(events, agent.Event{Type: agent.TypePart, MessageID: msg, PartID: id, ParentPartID: parent,
			Kind: agent.PartImage, State: agent.PartDone, Content: content})
	}
	return events
}

// safeID is a tool call id as part of a part id.
func safeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() > 80 {
		return b.String()[:80]
	}
	return b.String()
}

// relPath is path relative to dir when it is inside it.
func relPath(path, dir string) string {
	if dir != "" {
		if rest, ok := strings.CutPrefix(path, strings.TrimSuffix(dir, "/")+"/"); ok {
			return rest
		}
	}
	return strings.TrimPrefix(path, "/")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
