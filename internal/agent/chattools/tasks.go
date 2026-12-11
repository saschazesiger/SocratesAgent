package chattools

import (
	"fmt"
	"strings"
)

// Recurring tasks (docs/design/TASKS.md): a chat's agent hands Socrates a job
// that a fresh agent does again and again, at an interval, in a chat of its
// own that nobody watches - a run. What a run has to tell goes back to the
// chat that made the task as a message, and a run that finds the job done
// ends the task.
//
//	create_recurring_task   a chat's (Endpoint.Tasks): a new task
//	list_recurring_tasks    the chat's tasks, how they stand and what their
//	                        last runs did
//	change_recurring_task   its instructions, interval, model; pause, resume
//	stop_recurring_task     ends a task for good
//	post_task_update        a run's (Endpoint.Run): a message to the chat
//	                        that made the task
//	finish_recurring_task   a run's: the job is done, no run follows
const (
	CreateTask = "create_recurring_task"
	ListTasks  = "list_recurring_tasks"
	ChangeTask = "change_recurring_task"
	StopTask   = "stop_recurring_task"
	PostUpdate = "post_task_update"
	FinishTask = "finish_recurring_task"
)

// What an update of a task's run does (a task tool's on_update): it goes
// straight to the person, shown in the chat and pushed, without waking the
// chat's agent, which reads it with its next message (notify, a quiet task);
// or it arrives as a message that starts a turn of that agent (wake).
const (
	OnUpdateNotify = "notify"
	OnUpdateWake   = "wake"
)

// The bounds of a task, which the server holds a call to.
const (
	// MinEvery and MaxEvery bound the interval, in minutes.
	MinEveryMinutes = 5
	MaxEveryMinutes = 30 * 24 * 60
	// DefaultEndsDays is how long a task runs when nobody said, and
	// MaxEndsDays the longest it may: no task runs for ever.
	DefaultEndsDays = 30
	MaxEndsDays     = 365
	// MaxInstructions is how long a task's instructions may be.
	MaxInstructions = 20000
	// MaxUpdate is how long an update may be.
	MaxUpdate = 8000
)

// Run is the run of a recurring task a chat is (Endpoint.Run), as its agent
// is told about it.
type Run struct {
	Task  string `json:"task"`
	Title string `json:"title"`
	N     int    `json:"n"`
	// Every is the interval in words ("every 6 hours").
	Every string `json:"every"`
}

// TaskModel is a model a task's runs may use, as the agent is told about it:
// the models of the chat's own agent, the person's favourites first.
type TaskModel struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

// MaxTaskModels is how many models the tool's description lists.
const MaxTaskModels = 40

// ModelChoice is the words about the models in the task tools: the list,
// and how to choose from it.
func ModelChoice(models []TaskModel) string {
	if len(models) == 0 {
		return "The model every run's agent uses, an id this chat's agent takes."
	}
	var b strings.Builder
	b.WriteString("The model every run's agent uses. Choose it yourself, from these models of this chat's agent: the one " +
		"the person names (by its name or id, such as \"Sonnet\"), else the one that suits the job best - a small, cheap " +
		"model for a simple check, a stronger one for work that needs judgement. The models:")
	for i, m := range models {
		if i == MaxTaskModels {
			fmt.Fprintf(&b, " and %d more.", len(models)-i)
			break
		}
		b.WriteString("\n- " + m.ID)
		if m.Label != "" && !strings.EqualFold(m.Label, m.ID) {
			b.WriteString(" (" + m.Label + ")")
		}
		if m.Hint != "" {
			b.WriteString(": " + m.Hint)
		}
		if len(m.Efforts) > 0 {
			b.WriteString("; efforts " + strings.Join(m.Efforts, ", "))
		}
	}
	return b.String()
}

// taskTools is the tools of a chat that may make recurring tasks, with the
// models its runs may use.
func taskTools(models []TaskModel) []Def {
	task := map[string]any{"type": "string", "description": "The task's id, as create_recurring_task or list_recurring_tasks gives it."}
	every := map[string]any{"type": "string", "description": fmt.Sprintf("How often it runs: a number and a unit, "+
		"such as \"30m\", \"6h\", \"1d\" or \"1h30m\" (minutes m, hours h, days d), at least %dm and at most 30d.", MinEveryMinutes)}
	model := map[string]any{"type": "string", "description": ModelChoice(models)}
	effort := map[string]any{"type": "string", "description": "The reasoning effort for the model, one of the efforts the list " +
		"gives it; the model's own default when left out."}
	ends := map[string]any{"type": "string", "description": fmt.Sprintf("When the task ends by itself, even if its job is "+
		"not done (this chat is told then): a span from now (\"2w\", \"10d\", \"48h\") or a date (\"2026-12-31\"), at "+
		"most %d days. When the person said how long (\"for the next two weeks\" is \"2w\", \"until Friday\" that "+
		"Friday's date), exactly that; else \"%dd\".", MaxEndsDays, DefaultEndsDays)}
	onUpdate := map[string]any{"type": "string", "enum": []string{OnUpdateNotify, OnUpdateWake}, "description": "What an " +
		"update of a run does. \"" + OnUpdateNotify + "\": it goes straight to the person - shown in this chat and sent as a " +
		"notification - without waking you; you read it with the next message you get. Take it when the person only " +
		"wants to be told (\"tell me when X is out\", \"watch this page\"): most tasks. \"" + OnUpdateWake + "\": every " +
		"update arrives as a message that starts a turn of yours - take it when the update needs you: work that " +
		"builds on this conversation or on this chat's repository and its credentials (\"when the build is green, go " +
		"on with step 2 and push\"), a question to the person, or the person wants your own word on each update. If you tell the person you will " +
		"do or say something once it happens, that is \"" + OnUpdateWake + "\": with \"" + OnUpdateNotify + "\" you are never woken to do it. What " +
		"a run can do by itself (fetch, check, write files in its folder), put into its instructions instead. A turn " +
		"of yours costs far more than a notification: wake only when there is something for you to do."}
	return []Def{
		{
			Name:  CreateTask,
			Title: "Create a recurring task",
			Description: "Hands Socrates a job to do again and again in the background, at an interval, for as long as " +
				"it takes: \"check every few hours whether X is out\", \"watch this page for changes\", \"look every morning " +
				"whether the nightly build passed\". Socrates starts a fresh agent for every run, in a chat of its own that " +
				"nobody watches, with your instructions, the updates earlier runs posted and a folder that persists from " +
				"run to run. A run that has news for the person posts it into this chat - straight to the person, or as " +
				"a message to you (on_update); a run that " +
				"finds the job done ends the task. It keeps running across restarts until it is done or stopped, so use " +
				"it, not a loop, a sleep or a schedule of your own, for anything that should be checked later or " +
				"repeatedly. The first run starts at once unless first_run_in says otherwise.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"title": map[string]any{"type": "string", "description": "A short name for the task, as the person sees it in the chat."},
				"instructions": map[string]any{"type": "string", "description": "The task's description: what every run does, " +
					"complete and on its own - a run knows nothing of this chat. Say what to check and where (URLs, names, " +
					"versions; when the person named no source, pick good ones yourself rather than ask), what counts as news worth posting and what the update should say - and in which language: the person's, who may read it as it is -, and when the job is done " +
					"(then the run ends the task). Updates are for news only: never have a run report that nothing " +
					"changed or that something is not there yet - a run with nothing new posts nothing - unless the " +
					"person asked for a report every time. The person reads and may edit it."},
				"every":        every,
				"first_run_in": map[string]any{"type": "string", "description": "How long to wait before the first run, as every; at once when left out."},
				"model":        model,
				"effort":       effort,
				"ends":         ends,
				"on_update":    onUpdate,
			}, "required": []string{"title", "instructions", "every", "model", "ends", "on_update"}},
		},
		{
			Name:  ListTasks,
			Title: "List this chat's recurring tasks",
			Description: "Lists the recurring tasks this chat made: their id, state, interval, when the next run is due, " +
				"what their last runs did and posted, and their notes (what the runs keep for the next one).",
			Schema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:  ChangeTask,
			Title: "Change a recurring task",
			Description: "Changes one of this chat's recurring tasks: its title, description (instructions), interval, model, " +
				"effort or end, what its updates do (on_update), its notes, or pauses or resumes it. Only what you pass " +
				"changes. A run going on keeps what it started with.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"task":         task,
				"title":        map[string]any{"type": "string", "description": "The new title."},
				"instructions": map[string]any{"type": "string", "description": "The new description, complete: it replaces the old one."},
				"every":        every,
				"model": map[string]any{"type": "string", "description": "A new model, one of those " + CreateTask +
					"'s model lists (the one the person names, else the one that suits the job best)."},
				"effort":    effort,
				"ends":      map[string]any{"type": "string", "description": "A new end, as create_recurring_task takes it (a span from now or a date). A task that ended on its end date runs again with a new one: only when the person wants it to go on."},
				"on_update": onUpdate,
				"notes": map[string]any{"type": "string", "description": "The task's notes (" + NotesFile + "), complete: they " +
					"replace what its runs wrote down, and the next run starts from them. For a correction the person asks for " +
					"(\"it already told me about 3.13.1\", \"forget the beta\"); \"\" clears them."},
				"paused": map[string]any{"type": "boolean", "description": "true pauses the task, false resumes it (its next run starts at once)."},
			}, "required": []string{"task"}},
		},
		{
			Name:  StopTask,
			Title: "Stop a recurring task",
			Description: "Stops one of this chat's recurring tasks for good: no run follows, and a run going on is stopped. " +
				"Use it when the person no longer wants it, or when what it watches for has been dealt with here.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"task":   task,
				"reason": map[string]any{"type": "string", "description": "Why, in a sentence the person reads beside the task."},
			}, "required": []string{"task"}},
		},
	}
}

// runTools is the tools of a run of a recurring task.
func runTools() []Def {
	return []Def{
		{
			Name:  PostUpdate,
			Title: "Post an update",
			Description: "Posts an update of this recurring task into the chat that made it: the person is told it, " +
				"directly or by that chat's agent. Post only news: what the task's instructions ask to be told, and new since the " +
				"updates earlier runs posted. When the check finds nothing new, do not call this tool at all - never post " +
				"\"nothing changed\", \"still the same\" or a status, and never the same news again. Write it complete " +
				"and short, in Markdown, with the facts and links that show it.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"text": map[string]any{"type": "string", "description": "The update, in Markdown."},
			}, "required": []string{"text"}},
		},
		{
			Name:  FinishTask,
			Title: "Finish the recurring task",
			Description: "Ends the whole recurring task for good: no run follows, ever. Call it only when its job is done - " +
				"what the task watches for has happened, or the instructions say it ends now - or when it can no longer " +
				"be done at all. Never call it to end this run: a run ends by ending your turn, and the next run follows " +
				"by itself. Pass the news that ends it as update rather than posting it with post_task_update first: the " +
				"chat gets one message, not two. The first call only asks you to " +
				"make sure; calling it again ends the task.",
			Schema: map[string]any{"type": "object", "properties": map[string]any{
				"reason": map[string]any{"type": "string", "description": "Why the task is done, in a sentence."},
				"update": map[string]any{"type": "string", "description": "A last update to post into the chat that made the task, in Markdown, when it has not been posted yet."},
			}, "required": []string{"reason"}},
		},
	}
}

// NothingNew starts the last line of a run that found nothing to tell. A run
// that posted nothing and does not say it is asked once whether it had news
// (the server's tasks.go): a small model may write its news into its answer,
// which nobody reads.
const NothingNew = "Nothing new:"

// SaysNothingNew is whether a run's last words say it found nothing to tell:
// a line of them starts with NothingNew, Markdown marks aside.
func SaysNothingNew(answer string) bool {
	want := strings.ToLower(strings.TrimSuffix(NothingNew, ":"))
	for _, line := range strings.Split(answer, "\n") {
		line = strings.ToLower(strings.TrimLeft(strings.TrimSpace(line), "*_->`#… "))
		if strings.HasPrefix(line, want) {
			return true
		}
	}
	return false
}

// AskNews is what Socrates asks such a run.
const AskNews = "Socrates: this run ended without telling the person anything, and without saying that nothing was new. " +
	"Your answer reaches nobody. If your check found what the task's instructions ask to be told, post it now with the " +
	"tool " + PostUpdate + " (and call " + FinishTask + " if the task's job is done for good). If nothing is new, call " +
	"no tool and reply with one line that starts with \"" + NothingNew + "\"."

// FinishCheck is what a first finish_recurring_task call is answered: it
// ends nothing yet, and asks whether the whole job is done - a small model
// takes "this run is over" for "the task is done" (live_tasks_test.go).
const FinishCheck = "Not finished yet: " + FinishTask + " ends the whole task for good, and no run follows ever. " +
	"Only if what the task watches for has really happened (or its instructions say it ends now), call it once more, " +
	"with the same reason and update: that ends it. If this run only found nothing new, do not: call no tool, end your " +
	"turn, and the next run follows by itself."

// TaskGuidance is what the instructions of a chat that may make recurring
// tasks say about them (prefix as Guidance's).
func TaskGuidance(prefix string) string {
	return "When the person wants something done later or again and again - checked periodically, watched until it " +
		"happens, looked at every morning - hand it to Socrates with " + prefix + CreateTask + ": it runs in the " +
		"background, survives restarts and posts what it finds into this chat. Say with on_update what an update " +
		"does: \"" + OnUpdateNotify + "\" tells the person directly, without waking you (they only want to be told: most " +
		"tasks), \"" + OnUpdateWake + "\" starts a turn of yours (the update needs you: work here once it happens, or your " +
		"own word on it). Pick its model from the " +
		"list the tool gives: the one the person names, else the one that suits the job best. When the person says how " +
		"long (\"for two weeks\", \"until Friday\"), pass that as its end (ends); else it ends after " + fmt.Sprint(DefaultEndsDays) + " days. Do not keep a turn " +
		"going with sleeps or loops, and do not use a scheduler of your own (CronCreate, ScheduleWakeup, /loop) for it. " +
		"An update that wakes you arrives as a message that names the task: pass on to the person what they need to " +
		"know, briefly, and do what they asked you to do once it happens. An update that only notified the person " +
		"comes with your next message, as what they already know. " + prefix + ListTasks + ", " + prefix +
		ChangeTask + " and " + prefix + StopTask + " manage the tasks of this chat."
}

// RunGuidance is what the instructions of a run of a recurring task say
// (prefix as Guidance's).
func RunGuidance(prefix string, r Run) string {
	return fmt.Sprintf("This chat is run %d of the recurring task “%s” (id %s), which runs %s. Socrates started it by "+
		"itself and nobody reads it - not even your answer: the person hears only what you post with the tool %s, in "+
		"the chat that made the task. "+
		"Do not ask the person anything (no ask_user) and do not wait for anyone: do the task's instructions now, post "+
		"only news they ask to be told (nothing when nothing is new), call %s only when the whole job is done for "+
		"good, and end your turn - that ends this run, and the next one follows by itself.",
		r.N, r.Title, r.Task, r.Every, prefix+PostUpdate, prefix+FinishTask)
}

// RunBrief is what a run is told about its task when it starts (RunPrompt).
type RunBrief struct {
	Task, Title string
	N           int
	// Every is how often the task runs ("every 6 hours"), Next when the
	// next run starts ("in 6 hours").
	Every, Next string
	// Parent names the chat that made the task ("the chat “…”").
	Parent        string
	Made, Started string
	// Ends is the day the task ends by itself.
	Ends         string
	Instructions string
	Workdir      string
	// Quiet says the task's updates go straight to the person
	// (OnUpdateNotify), not through the agent of the chat that made it.
	Quiet bool
	// Notes is the task's NOTES.md as the run starts (NotesFile), cut to
	// MaxNotesInPrompt; NotesCut says it was longer, NotesBy who changed it
	// last ("run 3", "the person"), "" for notes nobody wrote yet.
	Notes    string
	NotesCut bool
	NotesBy  string
	// Ran says a run went before; Posts are the updates posted so far and
	// Runs the last runs, each a line, oldest first.
	Ran   bool
	Posts []string
	Runs  []string
}

// RunPrompt is the first message of a run: what the task is, its
// instructions, what the runs before did, and how a run goes about it.
func RunPrompt(r RunBrief) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Run %d of the recurring task “%s” (id %s).\n\n", r.N, r.Title, r.Task)
	fmt.Fprintf(&b, "Socrates runs this task %s. It was made on %s by the agent of %s, and this run started at %s. ",
		r.Every, r.Made, r.Parent, r.Started)
	if r.Ends != "" {
		fmt.Fprintf(&b, "It ends by itself on %s. ", r.Ends)
	}
	fmt.Fprintf(&b, "Nobody watches this chat: nothing you write here reaches anyone. The person hears only what you "+
		"post with the tool %s, in that chat - news you only write in your answer is lost.\n\n", PostUpdate)
	b.WriteString("## The task's instructions\n\n")
	b.WriteString(strings.TrimSpace(r.Instructions))
	b.WriteString("\n\n## What the runs before did\n\n")
	if !r.Ran {
		b.WriteString("Nothing yet: this is the first run.\n")
	} else {
		if len(r.Posts) > 0 {
			b.WriteString("The updates posted so far, oldest first. The person knows them: never post them again.\n\n")
			for _, post := range r.Posts {
				b.WriteString("- " + post + "\n")
			}
			b.WriteString("\n")
		} else {
			b.WriteString("No run has posted an update yet.\n\n")
		}
		b.WriteString("The last runs, oldest first:\n\n")
		for _, line := range r.Runs {
			b.WriteString("- " + line + "\n")
		}
	}
	b.WriteString("\n## The task's notes (" + NotesFile + ")\n\n")
	if strings.TrimSpace(r.Notes) == "" {
		b.WriteString("None yet: you start them (below).\n")
	} else {
		b.WriteString("What the runs before you wrote down for you")
		if r.NotesBy != "" {
			b.WriteString(", last changed by " + r.NotesBy)
		}
		b.WriteString(". The person may have corrected them: what they say goes before your own guess.\n\n")
		b.WriteString("<notes>\n" + strings.TrimSpace(r.Notes) + "\n</notes>\n")
		if r.NotesCut {
			fmt.Fprintf(&b, "\nThey are longer than %d characters and were cut here: shorten them this run.\n", MaxNotesInPrompt)
		}
	}
	fmt.Fprintf(&b, "\n## How to do it\n\n"+
		"- This folder (%s) stays from run to run, and nothing else does. "+NotesGuide+"\n"+
		"- News goes out only through the tool %s: call it with the news itself. Post only what the instructions ask "+
		"to be told and what is new since the updates above. When "+
		"nothing is, call no tool of the task at all: no \"nothing changed\" update.\n%[6]s"+
		"- Only when the whole job is done for good - what the task watches for has happened, or the instructions say "+
		"it ends - call %[3]s with the reason, and the news that ends it as its update rather than posting it with %[2]s "+
		"first: the chat gets one message, not two. No run follows, ever. "+
		"Never call it just because this run is over.\n"+
		"- Then end your turn: that ends this run, and the next one starts %[5]s by itself. If you posted, end with a "+
		"line on what you posted. If you posted nothing, end with one line that starts with \"%[4]s\" and says what "+
		"you checked and found.\n"+
		"- Nobody answers here: do not ask the person anything and do not wait for anyone.\n",
		r.Workdir, PostUpdate, FinishTask, NothingNew, r.Next, postStyle(r.Quiet))
	return b.String()
}

// NotesFile is a task's notes, in its folder: what one run leaves for the
// next, which the person reads and edits in the task's dialog. MaxNotes is
// how long they should be, MaxNotesInPrompt how much of them a run's first
// message carries.
const (
	NotesFile        = "NOTES.md"
	MaxNotes         = 4000
	MaxNotesInPrompt = 8000
)

// NotesGuide is how a run keeps the task's notes: the state now, not a log,
// in four sections, each fact with its date and source, and bounded - what
// Cursor's MEMORIES.md, Devin's notes and Letta's memory blocks have in
// common (TASKS.md, "Notes").
var NotesGuide = "Its " + NotesFile + " are the task's notes, shown above: the next run starts from them, and the " +
	"person reads and may edit them. Before you end, rewrite them (edit the file) so that they say how things stand " +
	"now - not a log of runs - in these sections: \"## Watching\" (what is checked, where, how), \"## Last seen\" " +
	"(the values, versions, IDs and dates the next run compares against, each with where and when you saw it), " +
	"\"## Reported\" (what the person was already told, so that it is never posted twice) and \"## Open\" (what is " +
	"unclear or to try next time). Delete what is no longer true. Keep them under " + fmt.Sprint(MaxNotes) +
	" characters. Do not write secrets into them."

// postStyle is how a run writes an update, by who reads it: the person
// themselves (a quiet task), or the agent of the chat that made the task.
func postStyle(quiet bool) string {
	if !quiet {
		return ""
	}
	return "- Your update goes straight to the person, as a notification on their phone and into that chat: no agent " +
		"rewords it. Write it for them, in the language the instructions ask for (else the one they are written in): " +
		"the news itself in the first line - that line is the notification -, then what shows it (facts, links), " +
		"complete on its own and short.\n"
}
