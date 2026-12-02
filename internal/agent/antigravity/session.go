package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/saschazesiger/SocratesAgent/internal/agent"
	"github.com/saschazesiger/SocratesAgent/internal/agent/askuser"
)

// askTool is how the guidance names ask_user: agy gives the model an MCP
// server's tools under the server's name.
const askTool = askuser.ServerName + "'s " + askuser.Name

// toolPrefix is what the guidance puts before the names of the socrates
// server's other tools.
const toolPrefix = askuser.ServerName + "'s "

// askGuidance is what every chat's agent is told about asking the person.
var askGuidance = askuser.Guidance(askTool, toolPrefix) +
	" They are tools of the MCP server " + askuser.ServerName + "; never use your own question tool (ask_question) instead."

// todoGuidance is how a chat keeps its task list: agy's own plan, which the
// chat shows as the turn's task list.
var todoGuidance = agent.TodoGuidance("your task list (the plan you keep while you work)")

// systemPrompt is what is appended to agy's system prompt for the session:
// ask_user, the chat tools, the task list, pages and documents, as Claude
// Code's chats get them, then model (the instructions of the model the chat
// runs on, and short replies).
func (a *Adapter) systemPrompt(model string) string {
	spec := a.spec
	var prompt string
	switch {
	case agent.RunOfTask(spec):
		prompt = spec.ChatTools.Guidance(toolPrefix, false) + "\n\n" + todoGuidance
	case spec.ChatTools.Usable():
		prompt = askGuidance + "\n\n" + spec.ChatTools.Guidance(toolPrefix, false) + "\n\n" + todoGuidance
	case len(spec.AskCommand) > 0:
		prompt = askGuidance + "\n\n" + todoGuidance
	default:
		prompt = todoGuidance
	}
	if !agent.RunOfTask(spec) {
		prompt = agent.WithPagesGuidance(prompt+"\n\n"+agent.DocsGuidance, spec.PagesDir())
	}
	if model != "" {
		prompt += "\n\n" + model
	}
	return prompt
}

// ----------------------------------------------------------------- models

// The categories of a session's options agy uses.
const (
	categoryModel   = "model"
	categoryThought = "thought_level"
	categoryMode    = "mode"
)

// option is the session option of a category, nil when agy has none.
func (a *Adapter) optionLocked(category string) *configOption {
	for i := range a.options {
		if a.options[i].Category == category || a.options[i].ID == category {
			return &a.options[i]
		}
	}
	return nil
}

// applyModel sets the session to the chat's model and effort, where they
// differ from what agy has.
func (a *Adapter) applyModel(ctx context.Context) error {
	a.mu.Lock()
	model, effort := a.model, a.effort
	a.mu.Unlock()
	if err := a.setModel(ctx, model, effort); err != nil {
		a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: "model_not_set",
			Text: "The Antigravity CLI did not take the model " + model + ": " + err.Error()})
	}
	return nil
}

// setModel sets model and effort on the session: a model option (or
// session/set_model), then the thought level. An empty model or effort
// leaves agy's own.
func (a *Adapter) setModel(ctx context.Context, model, effort string) error {
	a.mu.Lock()
	p, session := a.proc, a.session
	modelOpt, thoughtOpt := a.optionLocked(categoryModel), a.optionLocked(categoryThought)
	hasModels := a.models != nil
	a.mu.Unlock()
	if p == nil || session == "" {
		return errClosed
	}
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	if model = strings.TrimSpace(model); model != "" {
		switch {
		case modelOpt != nil:
			if value := matchChoice(*modelOpt, model); value != "" && value != modelOpt.current() {
				if err := a.setOption(ctx, p, session, modelOpt.ID, value); err != nil {
					return err
				}
			} else if value == "" {
				return fmt.Errorf("it offers no model %q", model)
			}
		case hasModels:
			if err := p.conn.call(ctx, "session/set_model", setModelParams{SessionID: session, ModelID: model}, nil); err != nil {
				return err
			}
		}
	}
	if effort = strings.TrimSpace(effort); effort != "" {
		a.mu.Lock()
		thoughtOpt = a.optionLocked(categoryThought)
		a.mu.Unlock()
		if thoughtOpt != nil {
			if value := matchChoice(*thoughtOpt, effort); value != "" && value != thoughtOpt.current() {
				if err := a.setOption(ctx, p, session, thoughtOpt.ID, value); err != nil {
					return err
				}
			}
		}
	}
	a.mu.Lock()
	a.state.Model, a.state.Effort = model, effort
	a.saveState()
	a.mu.Unlock()
	return nil
}

// setOption sets one session option and takes the options agy answers with.
func (a *Adapter) setOption(ctx context.Context, p *process, session, id, value string) error {
	var res struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	if err := p.conn.call(ctx, "session/set_config_option", setConfigParams{SessionID: session, ConfigID: id, Value: value}, &res); err != nil {
		return err
	}
	if len(res.ConfigOptions) > 0 {
		a.mu.Lock()
		a.options = res.ConfigOptions
		a.mu.Unlock()
	}
	return nil
}

// matchChoice is the value of the option's choice that want names: by its
// value, else by its name, case-insensitively; "" for none.
func matchChoice(o configOption, want string) string {
	choices := o.choices()
	for _, c := range choices {
		if c.Value == want {
			return c.Value
		}
	}
	for _, c := range choices {
		if strings.EqualFold(c.Value, want) || strings.EqualFold(c.Name, want) {
			return c.Value
		}
	}
	return ""
}

// SetModel switches model and effort for the turns that follow.
func (a *Adapter) SetModel(ctx context.Context, model, effort string) error {
	if err := a.setModel(ctx, model, effort); err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	a.mu.Lock()
	a.model, a.effort = model, effort
	a.mu.Unlock()
	a.out.Emit(agent.Event{Type: agent.TypeModelChanged, Model: model, Effort: effort})
	return nil
}

// setMode switches agy's mode (plan, accept edits, ...); "" is its default.
func (a *Adapter) setMode(ctx context.Context, mode string) error {
	a.mu.Lock()
	p, session, modes := a.proc, a.session, a.modes
	opt := a.optionLocked(categoryMode)
	a.mu.Unlock()
	if p == nil {
		return errClosed
	}
	if mode == "" {
		switch {
		case modes != nil && len(modes.AvailableModes) > 0:
			mode = modes.AvailableModes[0].ID
		default:
			return errors.New("antigravity: no mode to go back to")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	var err error
	if opt != nil {
		value := matchChoice(*opt, mode)
		if value == "" {
			return fmt.Errorf("antigravity: there is no mode %q", mode)
		}
		err = a.setOption(ctx, p, session, opt.ID, value)
		mode = value
	} else {
		err = p.conn.call(ctx, "session/set_mode", setModeParams{SessionID: session, ModeID: mode}, nil)
	}
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	a.mu.Lock()
	changed := a.mode != mode
	a.mode = mode
	a.state.Mode = mode
	a.saveState()
	name := a.modeName(mode)
	a.mu.Unlock()
	if changed {
		a.out.Emit(agent.Event{Type: agent.TypeNotice, Code: NoticeMode, Text: "Mode: " + name + "."})
	}
	return nil
}

// modeName is a mode's name as agy gives it.
func (a *Adapter) modeName(id string) string {
	if a.modes != nil {
		for _, m := range a.modes.AvailableModes {
			if m.ID == id && m.Name != "" {
				return m.Name
			}
		}
	}
	return id
}

// ------------------------------------------------------------------- info

// emitInfo writes agent.info: the CLI, its version and the palette.
func (a *Adapter) emitInfo() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.emitInfoLocked()
}

func (a *Adapter) emitInfoLocked() {
	commands := []agent.CommandInfo{
		{Name: "compact", Description: "Summarize the conversation so far to free up its context."},
	}
	if a.modes != nil && len(a.modes.AvailableModes) > 1 {
		var names []string
		for _, m := range a.modes.AvailableModes {
			names = append(names, m.ID)
		}
		commands = append(commands, agent.CommandInfo{Name: "mode", Args: strings.Join(names, " | "),
			Description: "Switch the agent's mode for the turns that follow."})
	}
	seen := map[string]bool{"compact": true, "mode": true}
	for _, c := range a.commands {
		if seen[c.Name] || c.Name == "" {
			continue
		}
		seen[c.Name] = true
		ci := agent.CommandInfo{Name: c.Name, Description: c.Description}
		if c.Input != nil {
			ci.Args = c.Input.Hint
		}
		commands = append(commands, ci)
	}
	info := map[string]any{"agent": Harness, "version": a.version, "commands": commands}
	if a.mode != "" {
		info["mode"] = a.mode
	}
	raw, _ := json.Marshal(info)
	a.out.Emit(agent.Event{Type: agent.TypeAgentInfo, Content: raw})
}
