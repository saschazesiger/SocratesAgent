//go:build !windows

package claude

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
)

// toolContent is the content of a tool, diff or plan part (AGENT-HOST.md §5,
// "Claude content shapes"). A tool's output is the part's text.
type toolContent struct {
	Tool       string          `json:"tool"`
	ToolUseID  string          `json:"tool_use_id"`
	Input      json.RawMessage `json:"input,omitempty"`
	Summary    string          `json:"summary,omitempty"`
	Command    string          `json:"command,omitempty"`
	Path       string          `json:"path,omitempty"`
	Diff       string          `json:"diff,omitempty"`
	Added      int             `json:"added,omitempty"`
	Removed    int             `json:"removed,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
	DurationMS int64           `json:"duration_ms,omitempty"`
	// Result is the tool's structured result where it is small and says
	// more than the text.
	Result json.RawMessage `json:"result,omitempty"`
	// Task is a background shell the call left running.
	Task     *taskInfo     `json:"task,omitempty"`
	Agent    *subagentInfo `json:"agent,omitempty"`
	Workflow *workflowInfo `json:"workflow,omitempty"`
	Plan     *planInfo     `json:"plan,omitempty"`
	// Drafting is a call the model is still writing: until its input is
	// whole, the part's text is the input as JSON so far, streamed as
	// deltas (state.go stream).
	Drafting bool `json:"drafting,omitempty"`
}

type taskInfo struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// subagentInfo is a subagent: a Task/Agent call, or one agent of a workflow.
type subagentInfo struct {
	ID          string `json:"id,omitempty"`
	Type        string `json:"type,omitempty"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	Prompt      string `json:"prompt,omitempty"`
	Model       string `json:"model,omitempty"`
	Phase       string `json:"phase,omitempty"`
	// Status is running, completed, failed or killed.
	Status     string `json:"status"`
	Background bool   `json:"background,omitempty"`
	Tokens     int64  `json:"tokens,omitempty"`
	ToolUses   int    `json:"tool_uses,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	LastTool   string `json:"last_tool,omitempty"`
	Activity   string `json:"activity,omitempty"`
	Summary    string `json:"summary,omitempty"`
}

// workflowInfo is a dynamic workflow (the Workflow tool): its phases, and how
// far its agents are. The agents themselves are parts nested in it.
type workflowInfo struct {
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	TaskID      string          `json:"task_id,omitempty"`
	RunID       string          `json:"run_id,omitempty"`
	Status      string          `json:"status"`
	Phases      []workflowPhase `json:"phases,omitempty"`
	Agents      int             `json:"agents,omitempty"`
	AgentsDone  int             `json:"agents_done,omitempty"`
	Tokens      int64           `json:"tokens,omitempty"`
	DurationMS  int64           `json:"duration_ms,omitempty"`
	Summary     string          `json:"summary,omitempty"`
}

type workflowPhase struct {
	Index int    `json:"index"`
	Title string `json:"title"`
}

type planInfo struct {
	File  string `json:"file,omitempty"`
	AskID string `json:"ask_id,omitempty"`
	// Decision is pending, approved or keep_planning.
	Decision string `json:"decision,omitempty"`
	Note     string `json:"note,omitempty"`
}

// The tools whose calls are not rows of their own.
func hiddenTool(name string) bool { return name == "TaskCreate" || name == "TaskUpdate" }

func diffTool(name string) bool { return name == "Edit" || name == "Write" || name == "MultiEdit" }

func agentTool(name string) bool { return name == "Task" || name == "Agent" }

// scheduleTool is a tool that schedules a turn of the CLI's own for later,
// or takes one back (schedule.go).
func scheduleTool(name string) bool {
	return name == "ScheduleWakeup" || name == "CronCreate" || name == "CronDelete"
}

// toolUse creates or completes the part of a tool call. A task-list call
// becomes the turn's todo part instead.
func (s *state) toolUse(b block, parent string) *part {
	if hiddenTool(b.Name) {
		if len(b.Input) > 0 {
			s.taskInputs[b.ID] = b.Input
		} else if _, ok := s.taskInputs[b.ID]; !ok {
			s.taskInputs[b.ID] = nil
		}
		return nil
	}
	p := s.parts[b.ID]
	if p == nil {
		kind := agent.PartTool
		switch {
		case diffTool(b.Name):
			kind = agent.PartDiff
		case b.Name == "ExitPlanMode":
			kind = agent.PartPlan
		}
		p = &part{id: b.ID, kind: kind, parent: parent, state: agent.PartRunning, started: time.Now(),
			tool: &toolContent{Tool: b.Name, ToolUseID: b.ID}, group: agentTool(b.Name) || b.Name == "Workflow"}
		// The model writes a call's input for a while (a file, a prompt, a
		// workflow's script): the part shows it as it comes (state.go
		// stream), until the whole block arrives. A plan's text is its plan.
		p.tool.Drafting = b.streamed && kind != agent.PartPlan && (len(b.Input) == 0 || string(b.Input) == "{}")
		p.msgID, p.turnID = s.messageFor(parent)
		s.parts[b.ID] = p
	}
	if b.Name == "Workflow" && p.tool.Workflow == nil {
		// A workflow is one from its first event on, not only once the CLI
		// has launched it: the model can write its script for a minute and
		// more, and all that time the call must be the workflow it is (a card
		// beside the chat), not a plain call in the turn.
		p.tool.Workflow = &workflowInfo{Status: "running"}
	}
	if len(b.Input) > 0 && string(b.Input) != "{}" {
		if p.tool.Drafting {
			// The input is whole: the draft that stood for it goes.
			p.tool.Drafting, p.text = false, ""
		}
		p.tool.Input = b.Input
		p.tool.Summary, p.tool.Command, p.tool.Path = summarize(b.Name, b.Input)
		if b.Name == "ExitPlanMode" {
			var in struct {
				Plan string `json:"plan"`
			}
			if json.Unmarshal(b.Input, &in) == nil && in.Plan != "" {
				p.text = in.Plan
			}
		}
		if agentTool(b.Name) {
			var in struct {
				Description  string `json:"description"`
				SubagentType string `json:"subagent_type"`
				Prompt       string `json:"prompt"`
				Model        string `json:"model"`
			}
			_ = json.Unmarshal(b.Input, &in)
			if p.tool.Agent == nil {
				p.tool.Agent = &subagentInfo{Status: "running"}
			}
			p.tool.Agent.Description, p.tool.Agent.Type = in.Description, in.SubagentType
			p.tool.Agent.Prompt, p.tool.Agent.Model = in.Prompt, in.Model
		}
		if b.Name == "Workflow" {
			name, desc := workflowMeta(b.Input)
			w := p.tool.Workflow
			w.Name, w.Description = pick(w.Name, name), pick(w.Description, desc)
		}
	}
	s.emitPart(p)
	return p
}

// summarize is a call's one line: the command, the path, the pattern.
func summarize(tool string, input json.RawMessage) (summary, command, path string) {
	var in map[string]any
	if json.Unmarshal(input, &in) != nil {
		return "", "", ""
	}
	str := func(k string) string { v, _ := in[k].(string); return v }
	switch tool {
	case "Bash":
		command = str("command")
		summary = firstLine(command)
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit":
		path = str("file_path")
		if path == "" {
			path = str("notebook_path")
		}
		summary = path
	case "Grep", "Glob":
		summary = str("pattern")
		if p := str("path"); p != "" {
			summary += " in " + p
		}
	case "WebFetch":
		summary = str("url")
	case "WebSearch", "ToolSearch":
		summary = str("query")
	case "Task", "Agent", "Workflow":
		summary = str("description")
		if summary == "" {
			summary = str("name")
		}
	case "ScheduleWakeup":
		summary = pick(str("reason"), str("prompt"))
		if in["stop"] == true {
			summary = "stop the wakeups"
		}
	case "CronCreate":
		summary = strings.TrimSpace(str("cron") + " · " + firstLine(str("prompt")))
	case "CronDelete", "TaskStop", "TaskOutput":
		summary = pick(str("id"), pick(str("task_id"), str("shell_id")))
	case "SendMessage":
		summary = pick(str("summary"), str("message"))
		if to := str("to"); to != "" {
			summary = "to " + to + ": " + summary
		}
	case "RemoteTrigger":
		summary = strings.TrimSpace(str("action") + " " + str("trigger_id"))
	case "Skill":
		summary = strings.TrimSpace(str("skill") + " " + str("args"))
	default:
		for _, k := range []string{"description", "subject", "query", "path", "url", "name", "message", "title", "prompt"} {
			if v := str(k); v != "" {
				summary = v
				break
			}
		}
	}
	return firstLine(summary), command, path
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if len([]rune(s)) > 200 {
		s = string([]rune(s)[:200]) + "…"
	}
	return s
}

// interruptedResult starts the result Claude Code writes for a call a dead
// process left without one, on resume.
const interruptedResult = "[Tool call interrupted"

// toolResult completes a call with its result.
func (s *state) toolResult(b block, structured json.RawMessage, parent string) {
	if _, ok := s.taskInputs[b.ToolUseID]; ok {
		s.taskResult(b.ToolUseID, structured, b.IsError)
		return
	}
	p := s.parts[b.ToolUseID]
	if p == nil {
		// A call closed before its result came (its group or its turn
		// ended first) is completed in place.
		if g := s.gone[b.ToolUseID]; g != nil {
			delete(s.gone, b.ToolUseID)
			p = g
			s.parts[p.id] = p
		} else {
			p = s.toolUse(block{Type: "tool_use", ID: b.ToolUseID, Name: "tool"}, parent)
		}
	}
	c := p.tool
	p.resulted = true
	started := ""
	text, images := resultText(b.Content)
	p.text = text
	c.Drafting = false
	c.IsError = b.IsError
	c.DurationMS = time.Since(p.started).Milliseconds()
	p.state = agent.PartDone
	switch {
	case strings.HasPrefix(text, interruptedResult):
		p.state = agent.PartInterrupted
	case b.IsError && c.Tool != "ExitPlanMode":
		p.state = agent.PartError
	}
	switch {
	case diffTool(c.Tool):
		c.Diff, c.Added, c.Removed = patchDiff(c.Path, structured)
	case c.Tool == "Bash":
		var r struct {
			Stdout     string `json:"stdout"`
			Stderr     string `json:"stderr"`
			Background string `json:"backgroundTaskId"`
		}
		if json.Unmarshal(structured, &r) == nil {
			if r.Background != "" {
				c.Task = &taskInfo{ID: r.Background, Status: "running"}
				s.tasks[r.Background] = p.id
				p.group, started = true, r.Background
			}
			if r.Stderr != "" && !strings.Contains(text, r.Stderr) {
				p.text = strings.TrimRight(text+"\n"+r.Stderr, "\n")
			}
		}
	case agentTool(c.Tool):
		var r struct {
			Status  string `json:"status"`
			AgentID string `json:"agentId"`
			Model   string `json:"resolvedModel"`
		}
		_ = json.Unmarshal(structured, &r)
		if c.Agent == nil {
			c.Agent = &subagentInfo{}
		}
		if r.AgentID != "" {
			c.Agent.ID = r.AgentID
		}
		if r.Model != "" {
			c.Agent.Model = r.Model
		}
		if r.Status == "async_launched" && p.state == agent.PartDone && !finalStatus(c.Agent.Status) {
			// The call returned at once; the agent works on in the
			// background, and its group stays open until it reports back
			// (unless it already has: a quick agent's notification may come
			// before its launch's result).
			c.Agent.Background, c.Agent.Status, p.state = true, "running", agent.PartRunning
		} else {
			// A foreground agent reports its end before its call returns;
			// the hand-back keeps what the task said.
			switch c.Agent.Status {
			case "failed":
				p.state = agent.PartError
			case "killed", "stopped":
				p.state = agent.PartInterrupted
			default:
				if p.state == agent.PartDone {
					c.Agent.Status = "completed"
				}
			}
		}
	case c.Tool == "Workflow":
		var r struct {
			Status        string `json:"status"`
			TaskID        string `json:"taskId"`
			RunID         string `json:"runId"`
			Name          string `json:"workflowName"`
			Summary       string `json:"summary"`
			TranscriptDir string `json:"transcriptDir"`
		}
		_ = json.Unmarshal(structured, &r)
		if r.Status == "" && p.state == agent.PartDone {
			// A result without its structured part still says, in words,
			// that the workflow runs on in the background.
			r.Status, r.TaskID, r.RunID, r.TranscriptDir = launchedText(text)
		}
		if c.Workflow == nil {
			c.Workflow = &workflowInfo{}
		}
		w := c.Workflow
		w.RunID, w.TaskID = pick(r.RunID, w.RunID), pick(r.TaskID, w.TaskID)
		w.Name, w.Description = pick(r.Name, w.Name), pick(r.Summary, w.Description)
		switch {
		case r.Status == "async_launched" && p.state == agent.PartDone && !finalStatus(w.Status):
			w.Status, p.state = "running", agent.PartRunning
			if r.TaskID != "" {
				s.tasks[r.TaskID] = p.id
				started = r.TaskID
			}
			if r.TranscriptDir != "" {
				s.startTail(p.id, r.TranscriptDir)
			}
		case w.Status == "failed":
			p.state = agent.PartError
		case w.Status == "killed" || w.Status == "stopped":
			p.state = agent.PartInterrupted
		case p.state == agent.PartError:
			// The CLI refused the call (a script that does not parse, a
			// path it cannot read): nothing was launched.
			w.Status = "failed"
		case p.state == agent.PartInterrupted:
			w.Status = "stopped"
		case !finalStatus(w.Status) && r.Status != "async_launched" && w.TaskID == "":
			// A call that answered without launching anything in the
			// background ran to its end.
			w.Status = "completed"
		}
	case c.Tool == "SendMessage":
		// A message to a subagent that had ended resumes it: the call
		// answers at once ("Resuming agent …") while the agent works on in
		// the background as a task of this call (task_started names it), so
		// the call is that agent's group until its task reports back, as a
		// background Agent call is. A message queued for an agent still at
		// work resumes nothing: its own call still runs.
		var r struct {
			Resumed string `json:"resumedAgentId"`
		}
		if json.Unmarshal(structured, &r) != nil || r.Resumed == "" {
			_ = json.Unmarshal([]byte(strings.TrimSpace(text)), &r)
		}
		if r.Resumed != "" && p.state == agent.PartDone {
			if c.Agent == nil {
				c.Agent = &subagentInfo{}
			}
			c.Agent.ID = pick(c.Agent.ID, r.Resumed)
			if !finalStatus(c.Agent.Status) {
				c.Agent.Background, c.Agent.Status, p.state, p.group = true, "running", agent.PartRunning, true
				if _, ok := s.tasks[r.Resumed]; !ok {
					s.tasks[r.Resumed] = p.id
					started = r.Resumed
				}
			}
		}
	case c.Tool == "ExitPlanMode":
		if c.Plan == nil {
			c.Plan = &planInfo{}
		}
		if c.Plan.Decision == "" || c.Plan.Decision == "pending" {
			c.Plan.Decision = "approved"
			if b.IsError {
				c.Plan.Decision, c.Plan.Note = "keep_planning", text
			}
		}
		p.text = planText(p.text, structured)
	default:
		if len(structured) > 0 && len(structured) <= 4096 && structured[0] == '{' {
			c.Result = structured
		}
		if scheduleTool(c.Tool) && parent == "" {
			s.scheduleResult(c, b.IsError, structured)
		}
	}
	s.emitPart(p)
	for i, img := range images {
		s.imagePart(fmt.Sprintf("%s_img%d", p.id, i), p.id, img)
	}
	if !p.live() {
		delete(s.parts, p.id)
	}
	if e, ok := s.ended[started]; ok && started != "" {
		// The task ended before its call said it started it.
		delete(s.ended, started)
		s.taskStatus(started, e.status, e.summary, nil)
	}
}

// workflowMeta is the name and description a Workflow call's script gives
// itself in its meta literal, before the CLI says them.
func workflowMeta(input json.RawMessage) (name, description string) {
	var in struct {
		Script string `json:"script"`
		Name   string `json:"name"`
	}
	if json.Unmarshal(input, &in) != nil {
		return "", ""
	}
	if m := metaField.FindAllStringSubmatch(in.Script, -1); m != nil {
		for _, f := range m {
			v := pick(f[2], pick(f[3], f[4]))
			switch {
			case f[1] == "name" && name == "":
				name = v
			case f[1] == "description" && description == "":
				description = v
			}
		}
	}
	return pick(name, in.Name), description
}

// metaField is a name or description in a workflow script's meta literal.
var metaField = regexp.MustCompile(`(?m)^\s*(name|description)\s*:\s*(?:'([^'\n]*)'|"([^"\n]*)"|` + "`([^`\\n]*)`" + `)`)

// launchedText reads the result Claude Code gives a Workflow call that
// launched its workflow ("Workflow launched in background. Task ID: …"):
// "async_launched" and the ids it names, or nothing.
func launchedText(text string) (status, taskID, runID, dir string) {
	if !strings.HasPrefix(strings.TrimSpace(text), "Workflow launched in background") {
		return "", "", "", ""
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		for _, f := range []struct {
			prefix string
			to     *string
		}{{"Task ID:", &taskID}, {"Run ID:", &runID}, {"Transcript dir:", &dir}} {
			if strings.HasPrefix(line, f.prefix) && *f.to == "" {
				*f.to = strings.TrimSpace(strings.TrimPrefix(line, f.prefix))
			}
		}
		if i := strings.Index(line, "Task ID:"); i > 0 && taskID == "" {
			if f := strings.Fields(line[i+len("Task ID:"):]); len(f) > 0 {
				taskID = f[0]
			}
		}
	}
	return "async_launched", taskID, runID, dir
}

func pick(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func planText(current string, structured json.RawMessage) string {
	var r struct {
		Plan string `json:"plan"`
	}
	if json.Unmarshal(structured, &r) == nil && r.Plan != "" {
		return r.Plan
	}
	return current
}

// patchDiff is an Edit/Write/MultiEdit result as a unified diff: the hunks of
// its structuredPatch, or a new file's lines.
func patchDiff(path string, structured json.RawMessage) (string, int, int) {
	var r struct {
		Type     string  `json:"type"`
		FilePath string  `json:"filePath"`
		Content  string  `json:"content"`
		Original *string `json:"originalFile"`
		Patch    []struct {
			OldStart int      `json:"oldStart"`
			OldLines int      `json:"oldLines"`
			NewStart int      `json:"newStart"`
			NewLines int      `json:"newLines"`
			Lines    []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if json.Unmarshal(structured, &r) != nil {
		return "", 0, 0
	}
	if r.FilePath != "" {
		path = r.FilePath
	}
	var b strings.Builder
	added, removed := 0, 0
	if len(r.Patch) == 0 && r.Type == "create" {
		lines := strings.Split(strings.TrimSuffix(r.Content, "\n"), "\n")
		if r.Content == "" {
			lines = nil
		}
		fmt.Fprintf(&b, "--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", strings.TrimPrefix(path, "/"), len(lines))
		for _, l := range lines {
			b.WriteString("+" + l + "\n")
		}
		return b.String(), len(lines), 0
	}
	if len(r.Patch) == 0 {
		return "", 0, 0
	}
	name := strings.TrimPrefix(path, "/")
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", name, name)
	for _, h := range r.Patch {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "+"):
				added++
			case strings.HasPrefix(l, "-"):
				removed++
			}
			b.WriteString(l + "\n")
		}
	}
	return b.String(), added, removed
}

// imagePart is an image a tool returned, kept as a file beside the journal
// rather than inside it.
func (s *state) imagePart(id, parent string, img block) {
	if img.Source == nil || img.Source.Data == "" {
		return
	}
	path, size, ok := agent.SaveImage(s.spec.StateDir, img.Source.MediaType, img.Source.Data)
	if !ok {
		return
	}
	p := s.newPart(id, agent.PartImage, parent, agent.PartDone)
	p.extra = map[string]any{"mime": img.Source.MediaType, "path": path, "size": size}
	s.emitPart(p)
	delete(s.parts, id)
}

func encodeBase64(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

// ---------------------------------------------------------------- the task list

// todoItem is one entry of the model's task list (TaskCreate/TaskUpdate,
// with CLAUDE_CODE_ENABLE_TODO_TOOLS=1).
type todoItem struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Description string `json:"description,omitempty"`
	ActiveForm  string `json:"active_form,omitempty"`
	// Status is pending, in_progress or completed.
	Status string `json:"status"`
}

func (s *state) taskResult(toolUseID string, structured json.RawMessage, isError bool) {
	input := s.taskInputs[toolUseID]
	delete(s.taskInputs, toolUseID)
	if isError {
		return
	}
	var in struct {
		Subject     string `json:"subject"`
		Description string `json:"description"`
		ActiveForm  string `json:"activeForm"`
		TaskID      string `json:"taskId"`
		Status      string `json:"status"`
	}
	_ = json.Unmarshal(input, &in)
	var r struct {
		Task *struct {
			ID      string `json:"id"`
			Subject string `json:"subject"`
		} `json:"task"`
		Success *bool  `json:"success"`
		TaskID  string `json:"taskId"`
	}
	_ = json.Unmarshal(structured, &r)
	switch {
	case r.Task != nil:
		s.todos = append(s.todos, todoItem{ID: r.Task.ID, Subject: pick(r.Task.Subject, in.Subject),
			Description: in.Description, ActiveForm: in.ActiveForm, Status: "pending"})
	case r.Success != nil && *r.Success:
		id := pick(r.TaskID, in.TaskID)
		for i := range s.todos {
			if s.todos[i].ID != id {
				continue
			}
			if in.Status == "deleted" {
				s.todos = append(s.todos[:i], s.todos[i+1:]...)
				break
			}
			t := &s.todos[i]
			t.Status, t.Subject = pick(in.Status, t.Status), pick(in.Subject, t.Subject)
			t.Description, t.ActiveForm = pick(in.Description, t.Description), pick(in.ActiveForm, t.ActiveForm)
			break
		}
	default:
		return
	}
	s.emitTodos()
}

// emitTodos writes the whole list as the running turn's todo part: the part
// of the newest turn is the list as it stands.
func (s *state) emitTodos() {
	msgID, turnID := s.messageFor("")
	id := "todo_" + msgID
	items := s.todos
	if items == nil {
		items = []todoItem{}
	}
	p := &part{id: id, msgID: msgID, turnID: turnID, kind: agent.PartTodo, state: agent.PartDone,
		extra: map[string]any{"items": items}}
	s.emitPart(p)
}

// ---------------------------------------------------------------- background tasks

func (s *state) taskStarted(f *frame) {
	p := s.parts[f.ToolUseID]
	if p == nil || p.tool == nil {
		return
	}
	s.tasks[f.TaskID] = p.id
	switch f.TaskType {
	case "local_agent":
		if p.tool.Agent == nil {
			p.tool.Agent = &subagentInfo{}
		}
		a := p.tool.Agent
		a.ID, a.Status = pick(a.ID, f.TaskID), "running"
		a.Type, a.Description = pick(f.SubagentType, a.Type), pick(f.Description, a.Description)
		a.Prompt, a.Background = pick(f.Prompt, a.Prompt), f.Backgrounded
	case "local_workflow":
		if p.tool.Workflow == nil {
			p.tool.Workflow = &workflowInfo{}
		}
		w := p.tool.Workflow
		w.TaskID, w.Status = f.TaskID, "running"
		w.Name, w.Description = pick(f.WorkflowName, w.Name), pick(f.Description, w.Description)
	default:
		return
	}
	p.group = true
	s.emitPart(p)
}

func (s *state) taskProgress(f *frame) {
	p := s.parts[f.ToolUseID]
	if p == nil || p.tool == nil {
		return
	}
	if a := p.tool.Agent; a != nil {
		if u := f.TaskUsage; u != nil {
			a.Tokens, a.ToolUses, a.DurationMS = u.TotalTokens, u.ToolUses, u.DurationMS
		}
		a.LastTool, a.Activity = pick(f.LastToolName, a.LastTool), pick(f.Description, a.Activity)
	}
	if w := p.tool.Workflow; w != nil {
		if u := f.TaskUsage; u != nil {
			w.Tokens, w.DurationMS = u.TotalTokens, u.DurationMS
		}
		if len(f.WorkflowProgress) > 0 {
			s.workflowProgress(p, f.WorkflowProgress)
		}
	}
	s.emitPart(p)
}

// taskUpdated is a task's new status. The group stays open until the
// task's notification, which carries its summary and always follows.
func (s *state) taskUpdated(taskID, status string) {
	p := s.parts[s.tasks[taskID]]
	if p == nil || p.tool == nil {
		return
	}
	switch c := p.tool; {
	case c.Agent != nil:
		c.Agent.Status = status
	case c.Workflow != nil:
		c.Workflow.Status = status
	case c.Task != nil:
		c.Task.Status = status
	}
	s.emitPart(p)
}

// taskEnd is how a task ended, kept for a call that names it later.
type taskEnd struct{ status, summary string }

// taskStatus is a background task reporting a new status; a final one closes
// its group, and the calls in it that never got their result.
func (s *state) taskStatus(taskID, status, summary string, usage *taskUsage) {
	final := finalStatus(status)
	p := s.parts[s.tasks[taskID]]
	late := false
	if p == nil && final {
		// A group closed without its notification (reconcile) gets what
		// the notification says after all.
		if lp := s.late[taskID]; lp != nil {
			delete(s.late, taskID)
			p, late = lp, true
		}
	}
	if final && (p == nil || p.tool == nil || (!p.resulted && p.tool.Task == nil && p.tool.Workflow == nil && p.tool.Agent == nil)) {
		// Not (yet) the task of a call that holds it: a background command
		// that ended before its call's result names it.
		remember(s.ended, taskID, taskEnd{status, summary})
	}
	if p == nil || p.tool == nil {
		return
	}
	state := agent.PartDone
	switch status {
	case "failed":
		state = agent.PartError
	case "killed", "stopped":
		state = agent.PartInterrupted
	}
	c := p.tool
	waitTail := false
	switch {
	case c.Agent != nil:
		c.Agent.Status, c.Agent.Summary = status, pick(summary, c.Agent.Summary)
		if usage != nil {
			c.Agent.Tokens, c.Agent.ToolUses, c.Agent.DurationMS = usage.TotalTokens, usage.ToolUses, usage.DurationMS
		}
	case c.Workflow != nil:
		c.Workflow.Status, c.Workflow.Summary = status, pick(summary, c.Workflow.Summary)
		if usage != nil {
			c.Workflow.Tokens, c.Workflow.DurationMS = usage.TotalTokens, usage.DurationMS
		}
		if final {
			// An agent the last progress still showed running ends with its
			// workflow; the calls in it once the tail has read the last of
			// its transcript.
			waitTail = s.stopTail(p.id)
			for id, ap := range s.parts {
				if ap.parent == p.id && ap.state == agent.PartRunning {
					ap.state = state
					if ap.tool != nil && ap.tool.Agent != nil {
						ap.tool.Agent.Status = status
					}
					s.emitPart(ap)
					delete(s.parts, id)
					s.wfDone[id] = true
				}
			}
		}
	case c.Task != nil:
		c.Task.Status = status
	}
	if !final {
		s.emitPart(p)
		return
	}
	if p.state == agent.PartRunning || late {
		p.state = state
	}
	s.emitPart(p)
	if p.resulted || c.Task != nil {
		delete(s.parts, p.id)
	}
	delete(s.tasks, taskID)
	if !waitTail {
		s.closeOrphans()
	}
}

// reconcile holds the tasks against the CLI's list of what runs: a group
// whose task left the list without a notification (one the CLI never wrote,
// or lost) would otherwise run for ever. The notification comes before the
// list that drops its task, so a task missing from the list has ended; its
// group closes with the status it last had, and a notification that comes
// after all still completes it (late). A call whose result has not come yet
// is the result's to close (a foreground agent), or learns of the end when
// it does (ended).
//
// Only a task the list once held is held to it: one that has not been
// listed yet may simply not be there yet.
func (s *state) reconcile(listed map[string]bool) {
	ids := make([]string, 0, len(s.tasks))
	for id := range listed {
		if !s.wasListed[id] {
			remember(s.wasListed, id, true)
		}
	}
	for id := range s.tasks {
		if !listed[id] && s.wasListed[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		delete(s.wasListed, id)
		p := s.parts[s.tasks[id]]
		if p == nil || p.tool == nil {
			delete(s.tasks, id)
			continue
		}
		if !p.resulted {
			if _, ok := s.ended[id]; !ok && p.tool.Task == nil {
				remember(s.ended, id, taskEnd{status: "completed"})
			}
			continue
		}
		status := "completed"
		switch c := p.tool; {
		case c.Agent != nil && finalStatus(c.Agent.Status):
			status = c.Agent.Status
		case c.Workflow != nil && finalStatus(c.Workflow.Status):
			status = c.Workflow.Status
		case c.Task != nil && finalStatus(c.Task.Status):
			status = c.Task.Status
		}
		s.taskStatus(id, status, "", nil)
		remember(s.late, id, p)
	}
}

// wfEntry is one entry of a task_progress's workflow_progress.
type wfEntry struct {
	Type            string `json:"type"`
	Index           int    `json:"index"`
	Title           string `json:"title"`
	Label           string `json:"label"`
	PhaseTitle      string `json:"phaseTitle"`
	AgentID         string `json:"agentId"`
	Model           string `json:"model"`
	State           string `json:"state"`
	LastToolName    string `json:"lastToolName"`
	LastToolSummary string `json:"lastToolSummary"`
	Tokens          int64  `json:"tokens"`
	ToolCalls       int    `json:"toolCalls"`
	DurationMS      int64  `json:"durationMs"`
	ResultPreview   string `json:"resultPreview"`
	PromptPreview   string `json:"promptPreview"`
}

// workflowProgress maps a workflow's progress list: its phases onto the
// workflow part, every agent onto a part of its own nested in it.
func (s *state) workflowProgress(p *part, entries []json.RawMessage) {
	w := p.tool.Workflow
	w.Phases, w.Agents, w.AgentsDone = nil, 0, 0
	for _, raw := range entries {
		var e wfEntry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		switch e.Type {
		case "workflow_phase":
			w.Phases = append(w.Phases, workflowPhase{Index: e.Index, Title: e.Title})
		case "workflow_agent":
			w.Agents++
			if s.workflowAgent(p, e) {
				w.AgentsDone++
			}
		}
	}
}

// workflowAgent updates one workflow agent's part and reports whether it is
// finished.
func (s *state) workflowAgent(wf *part, e wfEntry) bool {
	id := fmt.Sprintf("%s_a%d", wf.id, e.Index)
	if e.AgentID != "" {
		s.wfAgents[e.AgentID] = id
	}
	st, status := agent.PartRunning, "running"
	switch e.State {
	case "done":
		st, status = agent.PartDone, "completed"
	case "error", "failed":
		st, status = agent.PartError, "failed"
	case "skipped", "cancelled", "killed":
		st, status = agent.PartInterrupted, "killed"
	}
	if s.wfDone[id] {
		// Every progress repeats the whole list; a finished agent's part
		// was written for the last time and is no longer kept.
		return true
	}
	p := s.parts[id]
	if p == nil {
		p = &part{id: id, msgID: wf.msgID, turnID: wf.turnID, kind: agent.PartTool, parent: wf.id,
			started: time.Now(), group: true, tool: &toolContent{Tool: "WorkflowAgent", ToolUseID: id}}
		s.parts[id] = p
		s.homes[id] = home{wf.msgID, wf.turnID}
	}
	defer func() {
		if st != agent.PartRunning {
			delete(s.parts, id)
			s.wfDone[id] = true
		}
	}()
	before, _ := json.Marshal(p.tool)
	beforeState := p.state
	p.state = st
	p.tool.Summary = e.Label
	p.tool.Agent = &subagentInfo{ID: e.AgentID, Label: e.Label, Phase: e.PhaseTitle, Model: e.Model, Status: status,
		Prompt: e.PromptPreview, Tokens: e.Tokens, ToolUses: e.ToolCalls, DurationMS: e.DurationMS,
		LastTool: e.LastToolName, Activity: e.LastToolSummary, Summary: e.ResultPreview}
	after, _ := json.Marshal(p.tool)
	if beforeState != p.state || string(before) != string(after) {
		s.emitPart(p)
	}
	return st != agent.PartRunning
}
