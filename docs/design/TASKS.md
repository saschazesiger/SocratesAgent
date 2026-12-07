# Recurring tasks (2026-11-30)

Asked for by the owner on 2026-11-30: "Checke periodisch, ob das neue Qwen-Modell schon verfügbar ist" -
a job an agent hands to Socrates, which a fresh agent does again and again in the background, at an
interval, until one of those runs finds it done. A run with news posts it; a run that finds the job done
ends the task; otherwise the next run follows. "Just a normal chat, and the runs as background jobs",
reusing as much as there is, and reliable for a long time.

| Topic | Decision |
|---|---|
| Who makes a task | The agent of any chat, with its tool `create_recurring_task` (title, instructions, interval, first run, model). The chat is the task's **parent**: its updates go there, it lists and manages its tasks, and a task goes when its chat is deleted |
| What a run is | An **ordinary chat** of its own (a session row of kind chat): the same agent host, harness, account choice, MCP servers (the parent's choices), journal, automatic retry, automatic switch at a limit and Stop as any other chat. Its options say `{"task": {"id", "run"}}`; it is filed **background** (no push, the other chats do not see it) and no list shows it |
| How a run learns its job | Its first message (`chattools.RunPrompt`), sent by Socrates: the instructions, the updates posted so far, the last five runs (how they ended, what they said last), its folder, and how a run goes about it |
| Memory between runs | A folder per task (`<workspace>/task-<date>-<id>`), every run's working directory, kept from run to run: a run reads and writes `NOTES.md` there. The parent chat's repository is not a run's (a run has no worktree) |
| What a run may do | Two tools of its own, and no other chat tool: `post_task_update` (a message into the parent chat) and `finish_recurring_task` (the task is done, with a last update). It is told not to ask the person: nobody answers there. Its instructions are its run (`RunGuidance`) and its task list only, without how to ask, the pages folder or how to link a file, which only a person reading a chat needs (`agent.RunOfTask`; ~1,900 tokens less in every run, all of them written to a fresh cache). Claude Code and OpenCode only: Codex keeps its full instructions, because without them gpt-5.4-nano ended or posted to a task with nothing new in 3 of 3 live runs (2026-12-01) |
| How an update arrives | As a message into the parent chat from the task (`agent.Sender` with `task` and `run`), with a note to its agent: not from your person; tell them what they need to know, do what they asked for once this happened. It wakes the parent's agent, which may act on it (the person's "when it is out, do X"); the parent's turn end is the push |
| Where it is stored | A JSON document per task in the kv table (`task:<id>`, `store.Task`), like a board: no schema version raised, so a rollback to an older build loses nothing it knew; in every backup |
| Interval | 5 minutes to 30 days, written as "30m", "6h", "1d", "1h30m", "2 days" or minutes |
| End date (third round) | No task runs for ever: every task ends by itself, **30 days** after it was made unless the agent gave it another end (`ends`: a span from now such as "2w", or a day, "2026-12-31", at most a year). The agent sets it when the person says how long ("for the next two weeks"). On that day the clock ends the task (`expired`, after a run going on) and tells its chat; a new end runs it again - the person's **Extend**, or the agent's `ends` when the person wants it to go on. A task of the first builds is given 30 days from when it was made, a day at least |
| The chat's mark (third round; 2026-12-07) | A chat whose task runs on (active, or a run going) always wears the task's mark (`repeat`, blue) in the sidebar and on Home, whatever else it is: at work (the ring turns beside it), at rest, filed done, or with a verdict - asked for by the owner on 2026-12-07 ("whenever a recurring job runs, the chat should always wear the recurring icon, not another one such as done"). Only the limit a chat stopped at goes before it, which the chat itself waits on. Its line says the task and when it runs next ("Recurring task “Qwen watch” · next in 5 h", "running now") while the chat runs and neither works nor asks, and Home counts it under **Background tasks** while it is at rest. A paused task is no work going on |
| Model (2026-11-30, second round) | The agent chooses it: the tool lists the models of the chat's agent (the person's favourites first, then what the CLI reported: id, name, what it is for, its efforts) and says to take the one the person names ("Sonnet"), else the one that suits the job best. The server takes a model by its id or its name (or a word only one model has, or a full id whose words contain exactly one listed id: `claude-haiku-5-5` is `haiku`), with an effort it offers, and refuses another with the list. A harness that lists no models (Codex) takes any id |
| Description and the rest | The task's description is its instructions: what every run does. The agent writes it; the person edits it, the title, how often, the model and the effort in the task's dialog (**Edit**), checked as the tool's are. A run going on keeps what it started with |

## The task clock (`internal/server/tasks.go`)

A loop like the chats' clock (DESIGN.md §L.4): a pass at start, then one at least every 10 s, and at once
when a task is made or changed. Every pass reads the tasks again; nothing it acts on lives only in memory.

- **A run is claimed** in the same write that moves the next run one interval on (`NextRunAt`) and names
  the run's chat (`Run`): never two runs of a task at once, and a time that fell due while the server was
  down runs once at the first pass, not once per interval missed. The next run is an interval after the
  last one **started**; one that ran longer than the interval is followed at once.
- **A run ends** when its chat's turn has ended and nothing is on its way to its agent (outbox empty, no
  message queued):
  - `completed`: the turn ended normally (`finished` when it ended the task).
  - `failed`: a turn that failed for good - the automatic retry (retry.go) gave up, or the error is not one
    worth retrying. A turn a limit stopped is given 2 minutes for the automatic switch to another account to
    carry it on; with no account left, it ends as failed, and the next run tries again on whichever account
    has room then.
  - `stopped`: its turn was interrupted, the task was stopped, or its chat was deleted.
  - `timed_out`: still going after **3 hours** (retries and switches included): its turn is interrupted.
  - `not_started`: its chat could not be made, or its agent did not take up the instructions within 15
    minutes.
- **A run that says nothing** - its turn completed, it posted nothing, did not end the task and has no line
  starting "Nothing new:" - is asked once whether it had news (`askForNews`, `chattools.AskNews`): a small
  model writes its news into its answer, which nobody reads. A quiet run that says "Nothing new: …" costs no
  second turn.
- **After a run** its chat is filed done (so nothing continues it, and the Done sweep deletes it once its day
  is up), its host is parked, the run goes into the task's history (the last 30), and the chats of runs
  older than the last 5 are deleted.
- **Failures**: `failed` (a limit with no account left included), `timed_out` and `not_started` count; a
  completed run sets the count back. After **5 in a row** the task pauses and the parent chat is told (a
  message from Socrates about the task), so its agent can say why. The person resumes it (the task's
  **Resume**), or the agent does with new instructions; the agent cannot resume it as it was. The third
  such pause stops the task for good: a task that keeps failing never keeps costing.
- **A run's chat that the clock ends** (stopped, timed out) has its outbox cleared and its agent stopped
  at once; one whose agent never took the instructions up is deleted. An agent whose process failed after
  it took them up ends the run as failed 15 minutes later rather than at the 3-hour limit. A run whose
  turn completed while background work of its agent (a shell, a subagent) goes on waits for that work.
- **The parent chat** stays while its tasks run: the Done sweep does not delete a chat filed done whose
  tasks are active or paused. A message sent to a run's chat files it back in the background, never in
  progress; a run's turn gets no verdict (outcome.go); and the server answers a run only its own two tools.
- **Bounds**: 10 live tasks per chat, 50 in all, 5 updates per run.
- A run's chat whose task is gone (deleted in the moment it started) is deleted at the next pass.

## The tools (`internal/agent/chattools/tasks.go`)

Beside the chat tools, on the same MCP server and socket, for every harness (Claude Code's in-process MCP
server, Codex's dynamic tools, `socrates mcp-ask` for OpenCode). The endpoint says which a chat has:
`Tasks` for a chat, `Run` for a run (`chattools.Endpoint`), and the agent's instructions say when to use
them (`chattools.TaskGuidance`, `RunGuidance`): something to be done later or again and again goes to
Socrates, never into a turn kept going with sleeps or a scheduler of the agent's own (CronCreate,
ScheduleWakeup, /loop), which die with the CLI.

| Tool | Who | What |
|---|---|---|
| `create_recurring_task` | a chat | `title`, `instructions` (the description), `every`, `model` (from the list the tool gives), `ends` (the person's span, else "30d"; the server takes it left out as 30 days), `effort`?, `first_run_in`? (the harness is the chat's) |
| `list_recurring_tasks` | a chat | its tasks: state, interval, next run, last run and update, instructions |
| `change_recurring_task` | a chat | `task` and any of `title`, `instructions`, `every`, `model`, `effort`, `ends`, `paused` |
| `stop_recurring_task` | a chat | `task`, `reason`?: for good; a run going on is stopped |
| `post_task_update` | a run | `text`: into the parent chat |
| `finish_recurring_task` | a run | `reason`, `update`?: the task is done, the parent is told. A run's first call ends nothing and asks whether the whole job is really done; its second ends the task. The news that ends the task goes in `update`, not first through `post_task_update`: finishing always tells the parent, and a post before it would wake the parent's agent twice |

## The page

- **The parent chat** shows its tasks in the fold of what is scheduled, over the composer (`chatparts.js`
  `scheduledFold`, kind `scheduled`), in one list with what the agent scheduled itself (its wakeups and cron
  jobs, `schedules`, AGENT-HOST.md): the person sees one kind of thing, whichever keeps it. Shut, the one and
  how it stands ("Qwen watch · Next in 5 h", "Running now", "Paused", "Done", "Ended"), or how many and which
  comes next; opened, a row each alike - what it is about, how often and when, how it stands - soonest first.
  A task's row opens the task, with how often, its runs and updates and the day it ends. A task that ended
  stays there for three days.
- **The task, opened** (`js/tasks.js`): its facts (how it stands, how often, model and effort, runs and
  updates, the day it ends, the reason it ended or paused, its folder), its description, its last updates and
  its runs - a run whose chat is still there opens it - with **Edit**, **Run now**, **Pause** / **Resume**,
  **Stop** and **Delete** (the task, the chats of its runs and its folder), and **Extend** for a task that
  reached its end date. **Edit** turns it into fields: the title, the description, how often, the day it ends,
  the model (the new-chat sheet's picker, the agent's models) and its effort.
- **An update** is a quiet line from the task (`chatparts.js` `taskCard`), not a card: "Update from" the
  task by its title (it opens the task) and the run with a link to its chat, and under it the text as
  Markdown, shut to its first three lines with Show more.
- **A run** opened says what it is, above its composer ("Run 2 of a recurring task, started by Socrates"),
  with **Open the task**; its instructions are a line of Socrates' ("Run 2 of “…” started") with them
  shut under it, and the question to a run that said nothing a line "Socrates asked the run for its news"
  with the question behind its "i". The sidebar and Home leave runs out
  (`session.js` `listed`).

The session list carries each chat's tasks in their list view (`sessionView.recurring`); a change to a task
moves the store's revision, so every page gets it with the next list.

```
GET    /api/tasks?chat=<id>        {"tasks": [taskView…]}
GET    /api/tasks/{id}             {"task": taskView}   with its instructions, posts and runs
PATCH  /api/tasks/{id}             {"task"}   any of title, instructions, every, model, effort, ends
                                                        (ends runs a task that expired again);
                                                        400 for one it does not take, 409 for a task that ended
POST   /api/tasks/{id}/run|pause|resume|stop            {"task"}; 409 for a task that ended,
                                                        or Run now while a run goes on
DELETE /api/tasks/{id}             204
```

## Tests

- `internal/server/tasks_linux_test.go`: a task made through the tool, its run's chat, the update in the
  parent, the next run told the first one's update; a run that finishes its task; five failures pause it;
  a run that takes too long; changing, pausing, stopping, and a deleted parent taking its tasks along.
- `e2e/tasks.mjs` (`node e2e/run.mjs chat-tasks`): the same in the browser, with the fold, the dialog and its
  buttons, a run opened from its task, and Delete. The scripted agent calls any chat tool with
  `/calltool NAME JSON` on a line of its message.
- `internal/agenthost/live_tasks_test.go` (`SOCRATES_LIVE_TASKS=1`, any of the three agents): a real agent asked
  in German to watch for a release makes a task with instructions that stand on their own and a model from the
  list; asked to use a model by its name, it takes that one; told "for the next two weeks", it gives the task
  that end; a run that finds nothing new posts nothing and does not end the task; a run that finds the news
  gets it to the person. A run that tells nobody anything is asked once, as the server asks it. Results of
  2026-11-30, on the smallest models:

  | Agent, model | Last round | What the rounds before taught |
  |---|---|---|
  | Claude Code, haiku | 10 of 10 (31 of 31 in all rounds) | nothing failed |
  | Codex, openai/gpt-5.4-nano (OpenRouter) | 14 of 15 | posted "nothing new", ended the task after a quiet run, and filled in any `confirm` a schema offered |
  | Codex, openai/gpt-5.4-mini | 8 of 8 | wrote its news only into its answer |
  | OpenCode, deepseek/deepseek-v4-flash | 5 of 6 (the sixth: the CLI died mid-turn) | left out "two weeks" while `ends` was optional |

  What answers it: a run's first `finish_recurring_task` only asks it to make sure (`chattools.FinishCheck`,
  `TaskRun.FinishAsked`) and the second ends the task - no field a model could fill in beforehand; a quiet run
  ends with a line "Nothing new: …", and a run that posted nothing and does not say so is asked once whether it
  had news (`chattools.AskNews`, the clock's `askForNews`); the run's prompt says its answer reaches nobody; the
  post tool says never to post that nothing changed (an empty post is refused); `ends` is required, the
  person's span or "30d". The test gives every OpenCode case a HOME of its own: a server just ended may
  still hold the last one's database.
- On the live server, in a chat of its own: a task on haiku, every 5 minutes, that counts its runs in NOTES.md,
  posted after run 1 and ended itself after run 2 with the right count.

## Known limits

- A run works in its task's folder, not in the parent chat's repository: a task that needs the code clones
  what it needs itself, without the chat's GitHub credentials.
- An agent that lists no models (Codex) takes any id: a wrong one fails its runs, and after five the task
  pauses and its chat is told.
- A run that calls ask_user anyway asks nobody: the call is answered at once that nobody reads the run, to decide
  itself and to put what the person must know into an update (`askuser.UnattendedText`, since 2026-12-02; a
  subagent is told the same, with its report instead).
