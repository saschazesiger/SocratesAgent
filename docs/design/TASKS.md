# Recurring tasks (2026-11-30)

Asked for by the owner on 2026-11-30: "Checke periodisch, ob das neue Qwen-Modell schon verfügbar ist" -
a job an agent hands to Socrates, which a fresh agent does again and again in the background, at an
interval, until one of those runs finds it done. A run with news posts it; a run that finds the job done
ends the task; otherwise the next run follows. "Just a normal chat, and the runs as background jobs",
reusing as much as there is, and reliable for a long time.

| Topic | Decision |
|---|---|
| Who makes a task | The agent of any chat, with its tool `create_recurring_task` (title, instructions, interval, first run, model). The chat is the task's **parent**: its updates go there, it lists and manages its tasks, and a task goes when its chat is deleted |
| What a run is | An **ordinary chat** of its own (a session row of kind chat): the same agent host, harness, account choice (only an account Socrates may use automatically, HARNESS-POLICY.md "Accounts"; with none the run does not start), MCP servers (the parent's choices), journal, automatic retry, automatic switch at a limit and Stop as any other chat. Its options say `{"task": {"id", "run"}}`; it is filed **background** (no push, the other chats do not see it) and no list shows it |
| How a run learns its job | Its first message (`chattools.RunPrompt`), sent by Socrates: the instructions, the updates posted so far, the last five runs (how they ended, what they said last), its folder, and how a run goes about it |
| Memory between runs | A folder per task (`<workspace>/task-<date>-<id>`), every run's working directory, kept from run to run, and in it the task's **notes**, `NOTES.md` (2026-12-11, "Notes" below): in every run's first message, kept in four sections, bounded, versioned, and read and corrected by the person and the chat's agent. The parent chat's repository is not a run's (a run has no worktree) |
| What a run may do | Two tools of its own, and no other chat tool: `post_task_update` (a message into the parent chat) and `finish_recurring_task` (the task is done, with a last update). It is told not to ask the person: nobody answers there. Its instructions are its run (`RunGuidance`) and its task list only, without how to ask, the pages folder or how to link a file, which only a person reading a chat needs (`agent.RunOfTask`; ~1,900 tokens less in every run, all of them written to a fresh cache). Claude Code and OpenCode only: Codex keeps its full instructions, because without them gpt-5.4-nano ended or posted to a task with nothing new in 3 of 3 live runs (2026-12-01) |
| How an update arrives | By what the task's `on_update` says (2026-12-11, next section). **wake**: as a message into the parent chat from the task (`agent.Sender` with `task` and `run`), with a note to its agent: not from your person; tell them what they need to know, do what they asked for once this happened. It wakes the parent's agent, which may act on it (the person's "when it is out, do X"); the parent's turn end is the push. **notify** (a quiet task): straight to the person, as the task's line in the chat and a push, without a turn of the parent's agent |
| Where it is stored | A JSON document per task in the kv table (`task:<id>`, `store.Task`), like a board: no schema version raised, so a rollback to an older build loses nothing it knew; in every backup |
| Interval | 5 minutes to 30 days, written as "30m", "6h", "1d", "1h30m", "2 days" or minutes |
| End date (third round) | No task runs for ever: every task ends by itself, **30 days** after it was made unless the agent gave it another end (`ends`: a span from now such as "2w", or a day, "2026-12-31", at most a year). The agent sets it when the person says how long ("for the next two weeks"). On that day the clock ends the task (`expired`, after a run going on) and tells its chat; a new end runs it again - the person's **Extend**, or the agent's `ends` when the person wants it to go on. A task of the first builds is given 30 days from when it was made, a day at least |
| The chat's mark (third round; 2026-12-07) | A chat whose task runs on (active, or a run going) always wears the task's mark (`repeat`, blue) in the sidebar and on Home, whatever else it is: at work (the ring turns beside it), at rest, filed done, or with a verdict - asked for by the owner on 2026-12-07 ("whenever a recurring job runs, the chat should always wear the recurring icon, not another one such as done"). Only the limit a chat stopped at goes before it, which the chat itself waits on. Its line says the task and when it runs next ("Recurring task “Qwen watch” · next in 5 h", "running now") while the chat runs and neither works nor asks, and it is under **Recurring** in the sidebar whenever it wears the mark and is not filed Background or Done, on Home while it is at rest (2026-12-11 and 2026-12-12, "Recurring" below). A paused task is no work going on |
| Model (2026-11-30, second round) | The agent chooses it: the tool lists the models of the chat's agent (the person's favourites first, then what the CLI reported: id, name, what it is for, its efforts) and says to take the one the person names ("Sonnet"), else the one that suits the job best. The server takes a model by its id or its name (or a word only one model has, or a full id whose words contain exactly one listed id: `claude-haiku-5-5` is `haiku`), with an effort it offers, and refuses another with the list. A harness that lists no models (Codex) takes any id |
| Description and the rest | The task's description is its instructions: what every run does. The agent writes it; the person edits it, the title, how often, the model and the effort in the task's dialog (**Edit**), checked as the tool's are. A run going on keeps what it started with |

## Recurring: where a chat with a task is (2026-12-11)

Asked for by the owner on 2026-12-11: a category of its own beside Background, which a chat goes to by itself
while its recurring task runs on. Widened on 2026-12-12, when most chats with a running task were still among
the rows because their verdict said "Partly done" - for the very follow-up the task was to do: "whenever the
icon shows, it belongs under Recurring, Partly done or anything else".

- **Not a status.** In progress, Review pending, Pending, Background and Done are what the person files a
  chat as. Recurring is worked out from the facts, so it can never be stale and there is nothing to file.
- **The sidebar goes by the mark** (`session.js` `placeOf`, `recurringMarkOf`): a chat whose row wears the
  task's mark - a task that runs on (active, or a run going), and no usage limit the chat stopped at - is on
  the Recurring shelf, whatever else it is: at work (its ring turns there), asking, judged anything, or filed
  Review pending or Pending. **Filed Background or Done goes first** (owner, 2026-12-12: a chat filed there is
  finished or meant to run unseen, so it is on that shelf, still wearing the mark); a chat filed Done is not
  deleted while its task runs (`done.go`). Once the task ends (done, stopped, expired) or is paused, the chat
  is among the rows again. The place is worked out at every drawing, so nothing is moved: a chat is always
  where these rules put it.
- **Home** counts a chat under Recurring more narrowly (`home.js` `recurringRest`): its agent runs, its turn
  is over and nothing about it waits on the person - no question, no verdict being read, no limit, a verdict
  that asks nothing (none, or complete). A chat that asks is under Questions there, where the person answers.
- **The sidebar** (`folders.js` `SHELVES`, `session.js` `placeOf`): a shelf "Recurring" in the chat's folder,
  under its rows and over Background and Done. It is open by default, unlike those two: a task that reports
  is there to be seen. Shut, its head counts its chats and says, as every shut folder does, that one is
  unread or asks. A row there says when its task runs next on a line under its name (`nextRunLine`,
  2026-12-11): the day and the time - "Next run today, 14:30", "tomorrow", else the weekday and the date
  ("Fri 12 Dec"), the year when it is not this one - or "Running now"; the line may take two lines, so the
  date is read whole in a narrow drawer, and its tip says it in words ("next in 5 h"). It is the same line a
  chat in Background has for its state ([SUBTITLES.md](SUBTITLES.md)). An update nobody has read leaves
  the chat on the shelf, in the label weight: the row moves only when the task starts or ends, never because
  something was read or the agent works. A folder with a chat on this shelf is not finished.
- **Home** (`home.js`): a tile **Recurring** of its own, which a chat at rest with a task no longer shares
  with Background tasks. The tile counts the live tasks (active, paused, or with a run going) of every
  chat and says the one that runs next ("Qwen watch · next in 6 h", "1 running now", "2 paused"). With its
  filter chosen the list under the tiles is those tasks, not sessions - asked for by the owner on
  2026-12-11 ("an overview of all monitors"): a row each (`.so-home__task`), running first, then the
  soonest next run, paused last. A row says the task (it opens the task's dialog), the chat it belongs to
  (it opens the chat) and how often, the first line of its last update and how long ago, a tag "Quiet" for
  a task that notifies, how it stands as a status chip, and **Run now** (not while a run goes on or the
  task is paused) and **Pause** or **Resume**. The row shows what the server answered at once; the page
  reads the list again a moment later. With no live task the list says that an agent makes one when it is
  asked to check something periodically. Ten tiles: at a desk the tenth (Done) spans the last row, on a
  phone they are two a row.

## Updates: notify the person, or wake the agent (2026-12-11)

Until 2026-12-11 every update was a message to the parent chat's agent: it started a turn there, and that
turn's end was what the person was told - as "Finished" or "Complete", though the task went on, and not at
all when the chat was still unread from the update before (the push's rule that the unread mark must be new).
A turn of a chat with a long history is the dearest thing a task does, and most tasks only watch for something
the person wants to hear of.

| Topic | Decision |
|---|---|
| The choice | A task's `on_update`, which its agent gives when it makes it (required in the tool's schema): **notify** - the update goes straight to the person - or **wake** - it starts a turn of the chat's agent, for an update that needs it: work that builds on the conversation or on the chat's repository and its credentials ("when the build is green, go on with step 2 and push"), a question to the person, or the agent's own word on each update. What a run can do by itself goes into its instructions, and the task notifies. Stored as `store.Task.Quiet`. Left out (a call that ignores the schema), and in every task made before, it is wake: an update is never lost on an agent that was meant to act. The agent changes it with `change_recurring_task`, the person in the task's **Edit** ("Updates": Notify me, Wake the agent; `PATCH /api/tasks/{id}` `quiet`) |
| A quiet update | `tellChat(…, quiet)` sends the chat's host `OpPost` (host protocol 8) instead of a send: the host journals a notice `task_post` with the update as its text and the task and run as its `sender`, and starts no turn. The chat shows it as the task's line, as an update that came as a message, with a chip "Not sent to the agent". The person is told when the server takes the journaled notice from the host (`chatPeer.apply`), so once per update whichever host took it, however often it was sent and whether it waited in the outbox for the next host (a post a host refused because it was going is kept, as a send is): the chat is marked unread (`termux.Manager.MarkUnread`; not a chat at work, whose turn's end marks it), "Update · " and the update's first line is pushed and told to the pages (`updateNews`, a `news` frame). Home's line is the update while it is the last thing that happened in the chat (`chatfeed.go` `lastPost`, by the journal's order), and the chat's state there says "Update" (the reading's `post`). The news of a turn's end stays the turn's: the end of background work after an update does not tell it again. A chat filed Background is pushed nothing, here as anywhere; a chat filed Done stays Done - nobody was woken |
| The agent reads it later | The projection keeps the quiet updates the agent has not been handed (`agent.Projection.Posts`, the last 10). The next message the host journals for the agent - the person's, another chat's, an answer, the continue after a switch; not a shell line (`!…`) or a slash command, which a word before would turn into prose - carries them in its note (`agent.PostsNote`: whose they are, that the person has them and the agent was not woken, each cut to 2,000 characters) and says how far (`posts_seen`). They are let go once the agent has that message (delivered, held in the running turn, or its turn begun), so a message taken back before that loses none |
| What a run is told | Its first message says who reads its update (`chattools.RunBrief.Quiet`): the person themselves, on their phone - the news in the first line, which is the notification, in the language the instructions ask for, complete on its own. The agent that writes the instructions is told to say the language |
| What the task's own words do | Socrates' words about a quiet task (it paused, it reached its end) go the same way: to the person, and to the agent with its next message. A run that ends a quiet task with an update has a last line added to it, "The task is done (…): no run follows": a post carries no note, so its words have to say it |
| A host of an older build | does not know `OpPost`. The server sends it the send a post replaces (`agenthost.ForProto`), so the update wakes its agent as before; the ack says which it was, and only a post is told to the person by the server - the other is told by its turn's end |
| "Update", not "Finished" | A turn of the parent's agent that an update started (a wake task) ends as **Update · ** and the first line of its answer, in the push, on the page and on Home (`chatfeed.go` `turnNews`, `updateTurn`, `chatBrief.Update`, the digest's `update`). Every one is news: the push and the page's notifier tell it also in a chat that was unread already (`push.go` `observe`, `notify.js` `completed`), which no other turn's end is. A verdict that says no more than complete leaves those words; one that asks something of the person (work left, a question, stuck) replaces them |

## Notes (2026-12-11)

The owner asked on 2026-12-11 for notes per task that its runs write, update and delete, so that a later run
starts from the latest context. Runs had a `NOTES.md` already, which they were told to read and write; nothing
else knew of it. What other products do (researched 2026-12-11): ChatGPT Tasks and `/loop` go on in one
conversation, which grows until it is cut (ChatGPT moves to a new chat at its length limit); Perplexity starts
every run from nothing; Cursor's automations (`MEMORIES.md`, shown and edited in its UI), Devin's notes (which
keep what was already reported, so that only changes are told) and Claude Projects' `MEMORY.md` keep a file the
agent writes and the person sees; Letta keeps labelled memory blocks with a size limit each; GitHub Copilot's
memory keeps facts with their source and lets go of unused ones. Socrates keeps the file, and adds what those do
around it (`internal/server/tasknotes.go`, `chattools.NotesGuide`):

| Topic | Decision |
|---|---|
| Where | `NOTES.md` in the task's folder: a run edits it with the tools it edits any file with, on every agent, so no tool of its own is needed |
| In the run's first message | The notes as they are, between `<notes>` tags, with who changed them last ("run 3", "the person") and that the person's corrections go first; at most 8,000 characters, with a word that they were cut and are to be shortened. A run no longer has to think of reading them |
| What goes in | Four sections, the state now and not a log: **Watching** (what is checked, where, how), **Last seen** (the values, versions, IDs and dates the next run compares against, each with where and when it was seen), **Reported** (what the person was told, so that nothing is posted twice) and **Open**. What is no longer true is deleted; under 4,000 characters; no secrets |
| Versions | After every run the server keeps a copy of the notes in `.notes/` when they differ from the last copy, named by who left them, the last 10. A change by the person or the agent is kept the same way, the run's version before it first |
| The person | The task's dialog shows them under the description, with who changed them last and the earlier versions folded under them; **Edit** has a field for them (`PATCH /api/tasks/{id}` `notes`, at most 20,000 characters, empty clears them). For a correction: "it already told me about 3.13.1" |
| The chat's agent | `list_recurring_tasks` says what they say (the first 800 characters); `change_recurring_task` `notes` replaces them, for a correction the person asks for |
| Not done | No size cut when a run writes them (it is told the bound, and the next run's message is cut); no diff between versions in the dialog - each is shown whole |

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
| `create_recurring_task` | a chat | `title`, `instructions` (the description), `every`, `model` (from the list the tool gives), `ends` (the person's span, else "30d"; the server takes it left out as 30 days), `on_update` ("notify" or "wake"; left out it is wake, and the answer says so), `effort`?, `first_run_in`? (the harness is the chat's) |
| `list_recurring_tasks` | a chat | its tasks: state, interval, next run, last run and update, instructions |
| `change_recurring_task` | a chat | `task` and any of `title`, `instructions`, `every`, `model`, `effort`, `ends`, `on_update`, `notes`, `paused` |
| `stop_recurring_task` | a chat | `task`, `reason`?: for good; a run going on is stopped |
| `post_task_update` | a run | `text`: into the parent chat, to its agent or straight to the person (`on_update`) |
| `finish_recurring_task` | a run | `reason`, `update`?: the task is done, the parent is told. A run's first call ends nothing and asks whether the whole job is really done; its second ends the task. The news that ends the task goes in `update`, not first through `post_task_update`: finishing always tells the parent, and a post before it would wake the parent's agent twice |

## The page

- **The parent chat** shows its tasks in the fold of what is scheduled, over the composer (`chatparts.js`
  `scheduledFold`, kind `scheduled`), in one list with what the agent scheduled itself (its wakeups and cron
  jobs, `schedules`, AGENT-HOST.md): the person sees one kind of thing, whichever keeps it. Shut, the one and
  how it stands ("Qwen watch · Next in 5 h", "Running now", "Paused", "Done", "Ended"), or how many and which
  comes next; opened, a row each alike - what it is about, how often and when, how it stands - soonest first.
  A task's row opens the task, with how often, its runs and updates and the day it ends. A task that ended
  stays there for three days.
- **The task, opened** (`js/tasks.js`): its facts (how it stands, how often, model and effort, what its updates
  do, runs and updates, the day it ends, the reason it ended or paused, its folder), its description, its notes
  with their earlier versions, its last updates and
  its runs - a run whose chat is still there opens it - with **Edit**, **Run now**, **Pause** / **Resume**,
  **Stop** and **Delete** (the task, the chats of its runs and its folder), and **Extend** for a task that
  reached its end date. **Edit** turns it into fields: the title, the description, the notes, how often, the day it ends, what its
  updates do,
  the model (the new-chat sheet's picker, the agent's models) and its effort.
- **An update** is a quiet line from the task (`chatparts.js` `taskCard`), not a card: "Update from" the
  task by its title (it opens the task) and the run with a link to its chat, and under it the text as
  Markdown, shut to its first three lines with Show more. One that went to the person alone (a quiet task;
  the journal's `task_post` notice, `chatfold.js`) is the same line with a chip "Not sent to the agent".
- **A run** opened says what it is, above its composer ("Run 2 of a recurring task, started by Socrates"),
  with **Open the task**; its instructions are a line of Socrates' ("Run 2 of “…” started") with them
  shut under it, and the question to a run that said nothing a line "Socrates asked the run for its news"
  with the question behind its "i". The sidebar and Home leave runs out
  (`session.js` `listed`).

The session list carries each chat's tasks in their list view (`sessionView.recurring`); a change to a task
moves the store's revision, so every page gets it with the next list.

```
GET    /api/tasks?chat=<id>        {"tasks": [taskView…]}
GET    /api/tasks/{id}             {"task": taskView}   with its instructions, posts, runs, notes and their versions
PATCH  /api/tasks/{id}             {"task"}   any of title, instructions, every, model, effort, ends, quiet, notes
                                                        (ends runs a task that expired again);
                                                        400 for one it does not take, 409 for a task that ended
POST   /api/tasks/{id}/run|pause|resume|stop            {"task"}; 409 for a task that ended,
                                                        or Run now while a run goes on
DELETE /api/tasks/{id}             204
```

## Tests

- `internal/server/tasks_linux_test.go`: a task made through the tool, its run's chat, the update in the
  parent, the next run told the first one's update; a run that finishes its task; five failures pause it;
  a run that takes too long; changing, pausing, stopping, and a deleted parent taking its tasks along. A
  quiet task: its update is the task's line in the parent with no turn there, the chat unread, the push and
  the page's news "Update · …", Home's reading; the agent handed it with the person's next message, once;
  changed to wake, the next update starts a turn. A task without `on_update` wakes, and the person's form
  makes it quiet.
- `internal/agent/posts_test.go`, `internal/agenthost/post_test.go`: the posts owed to the agent (a message
  taken back loses none), the note, the host's post op and what a host of an older build is sent.
  `internal/server/push_test.go` `TestEveryUpdateOfARecurringTaskIsPushed`, `chatfeed_test.go`
  `TestTheNewsOfARecurringTasksUpdate`: every update is news, in which words.
- `e2e/tasks.mjs` (`node e2e/run.mjs chat-tasks`): the same in the browser, with the fold, the dialog and its
  buttons, a run opened from its task, and Delete; the chat on its Recurring shelf at rest and at work, and on Done
  once filed done; Home's Recurring tile and its task rows with Pause and Resume; a quiet update
  (the chat unread on the shelf, Home's "Update · …", no turn of the agent, the task's line in the chat). The scripted agent calls any chat tool with
  `/calltool NAME JSON` on a line of its message.
- `internal/agenthost/live_tasks_test.go` (`SOCRATES_LIVE_TASKS=1`, any of the three agents): a real agent asked
  in German to watch for a release makes a task with instructions that stand on their own and a model from the
  list; asked to use a model by its name, it takes that one; told "for the next two weeks", it gives the task
  that end; a run that finds nothing new posts nothing and does not end the task; a run that finds the news
  gets it to the person. A run that tells nobody anything is asked once, as the server asks it. The cases of 2026-12-11 for
  what an update does: a person who only wants to be told gets a task that notifies (`make`, `notify`), one
  who wants the agent's own word on each change one that wakes (`act`); a run of a task that notifies writes
  its update for the person, in the language asked for, the news in its first line (`direct`); a chat handed a
  quiet update with the person's next message answers a question about it from that (`handed`) and does not
  repeat it when asked something else (`aside`). On Claude Code with haiku, after the tool's words on when to
  wake were made exact (an action a run can do itself goes into its instructions): all of them, `notify` and
  `act` 3 of 3 each. Before that, haiku chose notify for "write the new title into a file once it changes"
  in 2 of 3 runs, putting the writing into the run's instructions - which is right. Codex on gpt-5.4-nano chose
  wake for that case in 3 of 9 runs even with the words that a promise to act or answer later is wake (all
  other cases 2 of 2, `quiet` 1 of 2 as before); OpenCode on deepseek-v4-flash passed every case, 2 of 2. A wrong
  notify costs the agent's word on the update, never the update. The notes (`notes`: a run whose notes say the
  news was reported posts nothing and keeps the four sections; `quiet` now also checks that a first run starts
  them) passed 2 of 2 on haiku. Results of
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
