package chattools

import (
	"fmt"
	"strings"
	"time"
)

// Subagents on any agent (docs/design/SUBAGENTS.md): the agent of a chat
// starts a fresh agent for one job, on any harness and model Socrates has -
// Claude Code may start Codex on gpt-6.2-sol - in a chat of its own that
// works in the same folder. Its final answer is its report, which reaches
// the agent that started it exactly once: as the answer of a call that
// waits for it, or as a message.
//
//	list_agent_models   the agents a subagent may run on, and their models
//	start_subagent      a new subagent; returns at once with its id
//	wait_for_subagents  waits a few minutes for subagents to finish, and
//	                    returns the reports of those done
//	message_subagent    a follow-up to a subagent, in its conversation
//	stop_subagent       stops one
//	list_subagents      the chat's subagents and how they stand
const (
	ListModels    = "list_agent_models"
	StartSubagent = "start_subagent"
	WaitSubagents = "wait_for_subagents"
	MessageSub    = "message_subagent"
	StopSubagent  = "stop_subagent"
	ListSubagents = "list_subagents"
)

// The bounds of the subagent tools.
const (
	// WaitMax is the longest one wait_for_subagents call waits: below the
	// five minutes after which a chat's host calls a turn that says
	// nothing quiet (AGENT-HOST.md §6).
	WaitMax = 4 * time.Minute
	// MaxPrompt is how long a subagent's prompt or a follow-up may be.
	MaxPrompt = 40000
	// MaxReport is how much of a report reaches the agent that started
	// the subagent.
	MaxReport = 20000
)

// SubagentHarness is an agent a subagent may run on, as the agent of a chat
// is told about it: its id ("codex"), its name, its default model, and
// whether it is the chat's own.
type SubagentHarness struct {
	ID           string `json:"id"`
	Label        string `json:"label,omitempty"`
	DefaultModel string `json:"default_model,omitempty"`
	Own          bool   `json:"own,omitempty"`
}

// Sub is the subagent a chat is (Endpoint.Sub), as its agent is told about
// it: its id and title, and the chat whose agent started it.
type Sub struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Parent string `json:"parent"`
}

// harnessWords is the agents as the tools' descriptions name them.
func harnessWords(harnesses []SubagentHarness) string {
	var parts []string
	for _, h := range harnesses {
		part := "`" + h.ID + "`"
		if h.Label != "" && !strings.EqualFold(h.Label, h.ID) {
			part += " (" + h.Label + ")"
		}
		if h.Own {
			part += " - yours"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

// subagentTools is the subagent tools of a chat that may start them, with
// the agents they may run on.
func subagentTools(harnesses []SubagentHarness) []Def {
	ids := make([]any, 0, len(harnesses))
	for _, h := range harnesses {
		ids = append(ids, h.ID)
	}
	agentProp := map[string]any{"type": "string", "description": "The agent (harness) to run it on: " + harnessWords(harnesses) +
		". Your own agent when left out."}
	if len(ids) > 0 {
		agentProp["enum"] = ids
	}
	sub := map[string]any{"type": "string", "description": "The subagent's id, as start_subagent or list_subagents gives it (sub_…)."}
	return []Def{
		{
			Name:  ListModels,
			Title: "List the agents and models for subagents",
			Description: "Lists the agents (harnesses) Socrates can start a subagent on and their models: each model's id, " +
				"name, what it is for, its reasoning efforts, the default and the person's favourites. Call it before " +
				"start_subagent whenever the person names a model loosely (\"the best Codex model\", \"a cheap fast one\", " +
				"\"Sonnet\") or you do not know an agent's model ids: then pick the model yourself from the list, rather " +
				"than asking. With agent, all models of that agent; with query, only the models whose id, name or " +
				"description contain those words.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"agent": map[string]any{"type": "string", "description": "Only this agent's models: " + harnessWords(harnesses) + "."},
				"query": map[string]any{"type": "string", "description": "Words to look for in the models' ids, names and descriptions (\"opus\", \"deepseek\", \"mini\")."},
			}},
		},
		{
			Name:  StartSubagent,
			Title: "Start a subagent",
			Description: "Starts a subagent: a fresh agent that does one job for you, on any agent and model Socrates has - " +
				"also on another agent than yours (Codex while you are Claude Code, or the other way round). It works in " +
				"your folder, in a chat of its own the person can open, and knows nothing of this conversation: put " +
				"everything it needs into prompt. It cannot ask the person, and it starts no subagents of its own. The call " +
				"returns at once with the subagent's id; start several to let them work in parallel. Its final answer " +
				"is its report, which reaches you exactly once: call " + WaitSubagents + " when you need it before you can " +
				"go on; otherwise go on with other work or end your turn, and it arrives as a message once it is done.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"prompt": map[string]any{"type": "string", "description": "The job, complete and on its own: what to do, " +
					"where (files, URLs), what you already know, and what its report should contain."},
				"agent": agentProp,
				"model": map[string]any{"type": "string", "description": "The model, by its id or name as " + ListModels +
					" lists it (\"gpt-6.2-sol\", \"opus\"). The one the person named; when they named none, the one that " +
					"suits the job; the agent's default model when left out."},
				"effort": map[string]any{"type": "string", "description": "The reasoning effort, one the model offers " +
					"(low, medium, high …); the model's default when left out."},
				"title": map[string]any{"type": "string", "description": "A short name for the job, as the person sees it (\"Review the parser\")."},
			}, "required": []string{"prompt"}},
		},
		{
			Name:  WaitSubagents,
			Title: "Wait for subagents",
			Description: fmt.Sprintf("Waits until your subagents that are running (or the ones you name) are done, at most %d "+
				"minutes, and returns the reports of those that are done. A report it returns does not come again as a "+
				"message. When some are still running after that, call it again if you need them now, or end your turn: "+
				"their reports then arrive as messages. Never wait with sleep commands.", int(WaitMax/time.Minute)),
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"subagents": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "The ids of the subagents to wait for; every one of yours that is running when left out."},
			}},
		},
		{
			Name:  MessageSub,
			Title: "Send a subagent a follow-up",
			Description: "Sends one of your subagents a follow-up - a question about its report, a correction, the next " +
				"step. It goes on in its own conversation, with everything it knew, and its new report reaches you as " +
				"the first one did (" + WaitSubagents + ", or as a message).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"subagent": sub,
				"text":     map[string]any{"type": "string", "description": "The follow-up, complete."},
			}, "required": []string{"subagent", "text"}},
		},
		{
			Name:        StopSubagent,
			Title:       "Stop a subagent",
			Description: "Stops one of your subagents that is running. No report follows; what it did so far stays in its folder.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"subagent": sub,
				"reason":   map[string]any{"type": "string", "description": "Why, in a sentence the person reads beside it."},
			}, "required": []string{"subagent"}},
		},
		{
			Name:        ListSubagents,
			Title:       "List your subagents",
			Description: "Lists the subagents this chat started: id, title, agent and model, whether each is running or done, and whether its report reached you yet.",
			Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

// isSubagentTool is whether name is one of the subagent tools.
func isSubagentTool(name string) bool {
	switch name {
	case ListModels, StartSubagent, WaitSubagents, MessageSub, StopSubagent, ListSubagents:
		return true
	}
	return false
}

// SubagentGuidance is what the instructions of a chat that may start
// subagents say about them (prefix as Guidance's).
func SubagentGuidance(prefix string, harnesses []SubagentHarness) string {
	return "Subagents on any agent: " + prefix + StartSubagent + " starts a fresh agent for one job, on any agent and " +
		"model Socrates has (" + harnessWords(harnesses) + "), also on another agent than yours. When the person asks " +
		"for a subagent on another agent or model (\"a Codex subagent with gpt-6.2-sol\", \"use the best Claude model " +
		"for this\"), use it, never pretend with your own. Your own subagent tool, if you have one, is for quick " +
		"work on your own agent; " + prefix + StartSubagent + " for another agent or model, and for long work that " +
		"must outlive a restart. The person sees both alike. Look a model the person names loosely up with " + prefix +
		ListModels + " and choose it yourself. A subagent works in your folder and knows only its prompt. Its report " +
		"reaches you once: call " + prefix + WaitSubagents + " when you need it now; else go on or end your turn, and it " +
		"arrives as a message - never poll with sleeps. " + prefix + MessageSub + " sends it a follow-up, " + prefix +
		StopSubagent + " stops it, " + prefix + ListSubagents + " lists them."
}

// SubGuidance is what the instructions of a subagent say: who started it,
// that nobody reads its chat, and that its final answer is its report.
func SubGuidance(s Sub) string {
	return fmt.Sprintf("You are a subagent (id %s, “%s”): the agent of the chat “%s” started you to do one job, which "+
		"its messages give you. Nobody else reads this chat: the final answer of your turn is your report, and it goes "+
		"back to that agent as it is. Do the job now and on your own: do not ask the person anything (no ask_user), "+
		"do not wait for anyone, and do not schedule anything for later; when something is unclear, make a sensible "+
		"choice and say so in the report. End your turn with the report, complete - the agent knows only what you "+
		"write there: what you found or did, the files you changed (their paths), commands and results that matter, "+
		"and what failed or is left.", s.ID, s.Title, s.Parent)
}

// SubBrief is what a subagent is told when it starts (SubNote).
type SubBrief struct {
	ID, Title string
	// Parent names the chat whose agent started it (“…”), Agent that agent
	// ("Claude Code, sonnet") and Self the subagent's own ("Codex, gpt-6.2-sol").
	Parent, Agent, Self string
	Workdir             string
	Prompt              string
}

// SubNote is Socrates' note before a subagent's first message, which is the
// job in the words of the agent that started it: who sent the job, and how
// the report goes back. The chat shows the job alone; the agent reads both.
func SubNote(b SubBrief) string {
	return fmt.Sprintf("This message is a job for you from the agent of the chat “%s” (%s), not from a person. You are "+
		"its subagent %s, “%s”, on %s, working in %s. Do the job now, on your own: nobody answers questions here. "+
		"When you are done, end your turn with your report as your final answer: it goes back to that agent as it "+
		"is, and it knows only what you write there - what you found or did, the files you changed (their paths), "+
		"the results that matter, and what failed or is left.\nThe job, in that agent's words:",
		b.Parent, b.Agent, b.ID, b.Title, b.Self, b.Workdir)
}

// FollowUpNote is the note before a follow-up a subagent is sent
// (message_subagent).
const FollowUpNote = "This message is from the agent that started you, not from a person: a follow-up to your job. " +
	"Answer it with a new report as the final answer of this turn, complete on its own."
