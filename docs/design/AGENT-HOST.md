# Agent host and chat event model (WP2, 2026-10-23)

Status: **implemented** in `internal/agent`, `internal/agenthost`, `internal/server/chats.go` and
`chatstream.go`. This is the contract WP3–WP8 build on. REBUILD.md §2 is the plan; this document
is what the code does, field by field. Where the two differ, DEVIATIONS.md → "Rebuild" says why.

## 1. Processes and files

```
browser ── POST /api/chats…, GET /api/chats/{id}/stream (socrates.chat.v1, §7)
   │
socrates serve ── chatHub: one chatPeer per chat (journal copy in memory, projection,
   │               host connection, pump); outbox in SQLite (chat_outbox)
   │  unix socket, line JSON, protocol 5 (§4; the server also reads a version-1 to -4 host)
   ▼
socrates agent-host --data <data> --chat <id>      one per active chat, own scope
   │  owns: the adapter, the CLI child, the journal (only writer), parking
   ▼
CLI child (WP3–5) / the fake adapter's stand-in child (`sleep`)
   │  OpenCode and Antigravity: the MCP server `socrates mcp-ask` (ask_user, §5.3, §5.4), which reaches the host
   ▼  back over the socket
socrates mcp-ask --socket <the host's socket>
```

A chat is a **session row** with `kind = 'chat'` (schema 10). It shares the sessions table with
terminals - a Shell, and a folder's VS Code, the only programs that still run in one (WP10) - so
the list, shelves, unread mark, ordering, push and Done sweep apply unchanged. The CLI's
conversation id is stored in `cli_session_id` (`cli_session_state = known`). Terminal loops
(adoption, lifecycle poll, the detector tick, titles) skip chat rows; the terminal-only routes
(`…/ws`, `…/journal`, `…/resume`, `…/restart`) answer 409.

| Path | Written by | What |
|---|---|---|
| `<data>/chats/<id>/events.jsonl` | host | the journal (§3); the chat history Socrates renders and backs up |
| `<data>/chats/<id>/host.json` | server, before every launch | launch spec: harness, workdir, model, effort, `account` (its id), `env` (the account's environment without any key, §11), `secret_env` (the account's key variables, sealed for this chat, §11), `switch_reason` (why the account differs from the journal's, when a switch was asked for while no host ran), `binary` (the harness's binary setting, `StartSpec.Binary`), `conversation` (the row's `cli_session_id`: resumed, and rebuilt into an empty journal, when the journal names none), `ultracode` (the chat's option; the host puts `SOCRATES_CLAUDE_ULTRACODE=1` into the CLI's environment exactly when it is set, on top of the account's environment, at the start and at every switch, §5.1), `chat_tools` (the server's chat-tools socket and this chat's token, `StartSpec.ChatTools`, with `tests` when the chat has the test tools; HARNESS-POLICY.md, "Chats of one repository"), `park_after_ms` |
| `<data>/chats/<id>/summary.json` | server | the chat's brief (§6): its `Summary`, Home's line and question, the words of its notification, and the seq they are true at; believed only while the journal still ends at that seq; not backed up |
| `<data>/chats/<id>/host.lock` | host | `flock`ed for the host's whole life: **the** evidence a host is alive |
| `<data>/chats/<id>/host.log` | host (and `systemd-run`) | the host's stdout/stderr; a file, never a pipe |
| `<data>/chats/<id>/agent/` | adapter | the adapter's own state (the fake keeps its conversations here) |
| `<data>/secrets.key` | server, once (0600) | the key every API key and every chat's `secret_env` is sealed with (§11) |
| `<data>/accounts/<acct>/` | server (folder), the agent's own sign-in (login) | a Claude Code or Codex account's `CLAUDE_CONFIG_DIR` / `CODEX_HOME`; an OpenCode account's is `<data>/agents/opencode/accounts/<acct>/` (§5.3, §11) |
| `<data>/run/chats/<id>.sock` | host | the socket; if that path is ≥ 104 bytes, `$TMPDIR/socrates-<uid>/<sha256(data)[:6]>/<id>.sock` (both sides compute it) |
| `<data>/run/tools.sock` | server (0600) | where the chat tools (`list_chats`, `read_chat`, `send_to_chat`) and the built-in MCP servers (`socrates mcp-server`) reach the server, with the same fallback as a host's socket |

Chat ids are `[A-Za-z0-9_-]{1,64}` (the server uses 32 hex characters); they become file, socket
and unit names.

## 2. Event model

Every journal line, every `ev` frame on the host socket and every `ev` frame on the browser stream
is one `agent.Event`: a flat JSON object, all fields optional except `seq`, `at` (Unix ms) and
`type`. `seq` and `at` are stamped by the journal; adapters never set them.

| type | fields | meaning |
|---|---|---|
| `turn.started` | `turn_id`, `message_id`?, `account`? | the agent took up a user message (or started on its own). `account` is the account the turn runs on (WP7): the host stamps it on every turn, so a turn's cost belongs to the account that paid for it (the cost ledger, WP9). A journal written before accounts has none |
| `turn.ended` | `turn_id`, `outcome` (`completed`\|`interrupted`\|`failed`\|`limited`), `usage`, `cost_usd`, `text` (why), `window`? and `resets_at`? (Unix s) on a `limited` one | end of the turn. A `limited` turn says which window refused and when it renews where the agent said (Claude's rejected `rate_limit_event`) |
| `message` | `message_id`, `role` (`user`\|`assistant`), `state`, `client_id`?, `text`?, `attachments`?, `answer_to`?, `turn_id`?, `model`?, `note`?, `note_after`?, `sender`? (`chat`, `title`, `harness`, and `task`, `run` for an update of a recurring task, TASKS.md; `subagent`, `model` for a subagent's job or report, SUBAGENTS.md) | creates a message. **User messages carry text and attachments inline**; assistant messages are containers for parts |
| `message.state` | `message_id`, `state`, `via`? | user: `pending` (journaled by the host) → `queued` (the agent holds it behind a running turn; `via: "turn"` when it holds it inside that turn already, Codex's steer, where it can no longer be withdrawn) → `delivered` (taken up), or `cancelled` (the agent dropped it unread; not handed to it again), or `withdrawn` (the person took it back before the agent took it up, `withdraw` §4.3; not handed to it again either). Assistant: `streaming` → `done`\|`interrupted` |
| `part` | `message_id`, `part_id`, `parent_part_id`?, `kind`, `state`, `text`, `content` | creates **or replaces whole** the part with that id (kind, state, text, content); `parent_part_id` nests it (below) |
| `part.delta` | `message_id`, `part_id`, `offset`, `text` | appends `text` to the part's text; `offset` is where it starts, in **UTF-16 code units** |
| `ask` | `ask_id`, `turn_id`, `payload` (an `ask_user` payload, below, or Claude's plan card, §5.1), `via`? | a question to the person. `via: "message"`: the call returned at once by design (every `ask_user` call, REBUILD §5.3) and the answer is to be sent as a user message (§4.4); without it, a call waits for the answer (Claude's plan card, Codex's `request_user_input`, MCP elicitations) |
| `ask.answered` | `ask_id`, `answer`, `by_device`, `client_id` | the first answer; later ones are refused (§4.4) |
| `ask.delivered` | `ask_id`, `via` (`tool`\|`message`) | how the answer reached the agent |
| `ask.closed` | `ask_id`, `code`?, `text`? | the question is no longer open (§4.4). `code`: `message` (the default: the person sent a message after a waiting call was gone), `stopped` (the person stopped the turn whose call waited), `withdrawn` (the agent withdrew it with `withdraw_question`; `text` is its reason). A closed ask can still be answered (as a message), except a withdrawn one, which the page no longer offers |
| `account.switched` | `from`, `to` (account ids), `reason` | the chat runs on another account from here on (WP7, §11): a line between the turns. `from` is empty for the first account a journal names |
| `model.changed` | `model`, `effort` | for the turns that follow |
| `rate_limit` | `window`, `used` (0..1), `resets_at` (Unix s) | one usage window |
| `usage` | `usage.context`, `usage.window` | context in use, outside a turn's end |
| `process` | `state` (`starting`\|`ready`\|`parked`\|`exited`\|`failed`), `detail`, `pid`, `version` | host/CLI life. `starting` carries the host pid, `ready` the CLI pid |
| `conversation` | `conversation_id` | the CLI's own id, needed to resume |
| `tasks` | `count` | background tasks still running |
| `schedules` | `content`: `[{id, kind: wakeup\|cron, at?, cron?, recurring?, prompt?, reason?}]`, the whole list (none: nothing left) | what the agent will start a turn for by itself later (Claude Code's ScheduleWakeup and CronCreate, §5.1). `at` is the next run (Unix ms), absent for a recurring job after its first run. It lives in the CLI process: the projection drops it at any `process` other than `ready`, as it does the tasks. The summary says `schedules` (how many) and `wakes_at` (the first `at`); the chat shows them folded at its foot (`.so-footfold[data-kind="scheduled"]`) |
| `quiet` | `turn_id`, `since`? (Unix ms) | the host's watch (§6, "Quiet turns"): the running turn has said nothing since `since` while it waits on nobody; without `since`, the agent is heard from again. The projection keeps it as the running turn's `quiet_since` (and the summary's) |
| `agent.info` | `content`: an `agent.AgentInfo` `{agent, version?, commands: [{name, args?, description?}]}` plus the adapter's own fields (Claude's in §5.1) | what the CLI says about itself; `commands` is **the** composer palette (`Projection.Palette()`), each name what `Adapter.Command` takes. The newest wins (`Projection.Agent`) |
| `command` | `op` (`interrupt`\|`set_model`\|`command`\|`park`\|`stop`\|`switch_account`\|`stop_task`: `args` is the task\|`withdraw`: `message_id` is the message), `client_id`, `model`/`effort`, `text` (command name), `args` (a slash command's arguments; a switch's `when`), `to`/`reason` (a switch's account and why) | a command the host accepted; recorded so its `client_id` is acted on once. An `interrupt`, a `stop` or a `switch_account` that does not wait for the turn (`args` other than `after_turn`) to another account than the running turn's (`turn.started`'s `account`) marks the running turn as stopped by somebody (`Turn.Stopped`: not pushed, not judged); a switch to the account the turn runs on interrupts nothing |
| `notice` | `code`, `text`, `ask_id`? | a line of its own. Host codes: `resumed`, `answer_as_message`, `conversation_lost`, `unresponsive` (the watch stopped a quiet turn, or ended and started again an agent that ignored a Stop, §6); every adapter's rebuild: `rebuilt`, `history_unavailable`; the server's before a message it sends: `chat_message`, `task_update` (an update of a recurring task, TASKS.md), `task_run` (a run's instructions), `subagent_job` (a subagent's job or follow-up) and `subagent_report` (a subagent's report, or Socrates' word that it failed, SUBAGENTS.md) and the clock's |
| `error` | `code`, `text`, `message_id`? | a failure that is not a turn's end (e.g. `send_failed`, `rate_limit`, `switch_failed`: the other account's agent did not start, and the chat is back on its account) |

**Nesting.** A part with `parent_part_id` belongs inside that part: the parts a subagent or a
workflow produced go inside the tool part that started it (Claude `Task`/`Agent` and
`parent_tool_use_id`, Codex sub-threads, OpenCode `task` child sessions, REBUILD §3.1/§7.1). Nesting
is by part, independent of the message; a nested part without `message_id` takes its parent's. The
projection puts it in the parent's `children` (in creation order, any depth) and **not** in the
message's `parts`. The parent must be emitted first; a part whose parent is unknown stays at the top
of its message, keeping `parent_part_id`. A replacing `part` event keeps the part where it is.
One exception: an `image` part whose parent is a `tool` part (a screenshot an MCP tool returned, an
image Read) goes where that call is - its call's parent's `children`, or the top of the message -
right after the call, keeping `parent_part_id`: a call is folded away in the chat, its image is what
the person looks for (projection.go `part`, chatfold.js `applyPart`).

Part kinds: `text`, `reasoning`, `tool`, `diff`, `plan`, `todo`, `image`, `file`, `notice`. Part
states: `streaming`, `running`, `done`, `error`, `interrupted`. `content` is kind-specific JSON
whose shape the adapters define (WP3–5 must document theirs here); a tool part's **streamed output
goes into `text`** so that every stream is a `part.delta`. So does a call's input while the model
still writes it: a part whose content says `drafting: true` holds the input's JSON so far in its
text, and the part that brings the whole input (with `drafting` gone) replaces it. The chat reads the
draft field by field (`chatparts.js` `draftInput`) and shows a call's input whole, every field under
its name. A `todo` part is the one the recorder
rewrites: each task's estimate comes out of its title into `estimate_s` and it gains `added_at`,
`started_at` and `done_at` (`agent.TimeTodos`, HARNESS-POLICY.md "Task lists").

`usage` object: `input`, `output`, `cache_read`, `cache_write`, `reasoning`, `context`, `window`.
Each token is counted once, the same way for every agent: `input` is the input neither read from
the cache nor written to it, `output` counts the reasoning in, and `reasoning` says how much of it
was reasoning.
Attachment: `name`, `path` (absolute), `mime`, `size`.

**Asks** (WP6, `internal/agent/askuser`). Every agent asks with Socrates' own tool, `ask_user`
(REBUILD §5), one question per call, which never waits: its `ask` has `via: "message"` and an id
`ask_` + 8 hex digits, which the call returns to the model, and its answer arrives as a user
message. One definition (`askuser.Schema()`, what the model sees; `askuser.Parse`, which
checks a call and sends a bad one back to the model with everything that is wrong with it), the
same in all three agents. The `ask` payload is the call normalised (`askuser.Payload`):
`{title?, context?, steps?, sections?, blocks?, questions: [{id, header (≤ 24, filled from the question when missing),
question, context?, kind: single|multi|text|confirm|number, options?: [{id, label, description?,
details?, recommended?}], min?, max?, allow_other, allow_delegate, default?, required, secret?}],
part_id?, source?}`; `blocks` is what the agent says waits for the answer (an `ask_user` call's
own field, REBUILD §5.1). Defaults are applied (`allow_other`, `allow_delegate`, `required`: true), ids
filled in (`q<n>` by place, never an id the model gave another question; an option's from its
label), the kind inferred from the options, a `default` that fits nothing dropped. `part_id` is the
tool part the call belongs to, when the adapter knows it. `source` is set when the questions came
from one of the agent's own mechanisms, converted into the same shape: `request_user_input` (Codex
Plan mode), `async_question` (Codex code mode), `elicitation` (an MCP elicitation form: one
question per field, no delegating; a form without fields is one `confirm`), `question` (OpenCode's
own tool). A converted payload keeps every question and option its mechanism sent: the limits of
§5.1 (one question, 12 options) bind the model's calls only. The `answer` of `ask.answered` is what
the browser sends; the shape is REBUILD §5.2, `{answers: {<id>: {selected, other, note, delegated,
skipped, value?}}, general_note, follow_up}` (`askuser.ReadAnswer` normalises it: every question
gets an entry, selections name only the question's options, a confirm is `selected: ["yes"|"no"]`
with `value: true|false`, a number its `value`; a bare JSON string is taken as the general note).
An `ask_user` call returns at once (`askuser.QueuedText`: the id, and what to do meanwhile), and
the answer reaches the model as a message; a converted question that waits gets that JSON as its
result, followed by a line for a follow-up, delegated or skipped questions or attached files (`askuser.ToolResult`),
or its answer in its mechanism's own shape. An elicitation form has no place for the person's own words: when the
answer has a note, a general note, a question back, a choice in their own words or a delegation
(`askuser.SaysMore`), the form gets the values it takes and `Answer` reports `ErrAskDeferred`, so
that the whole answer also goes as a message (§4.4). An answer that arrives as a message is
`askuser.MessageText`: "The person answered your question <id>", the question and the answer in
words, what waited for it (`blocks`), then the same JSON.

**Waiting calls** (`agent.Waits`). No `ask_user` call waits; the Claude, Codex and fake adapters
keep the calls that still do (elicitations, Codex's `request_user_input`, the fake's `/ask`) in one
`agent.Waits`: `Wait` emits the call's `ask` and blocks until the answer or the
end of its context (the CLI withdrew the call, or exited); `Answer` hands the answer over. The
waiting call alone decides: `Answer` reports success only when the call took the answer while its
context still ran, otherwise `ErrAskGone`, so an answer is never journaled as delivered through
the tool and then dropped. `Withdraw` marks calls gone before their context ends (an interrupt the
CLI acknowledged); a call withdrawn before it waited asks nothing.

## 3. Journal, coalescing, projection

**Format.** `events.jsonl`, one event per line, `seq` from 1 without gaps, append-only, one writer
(the host, guaranteed by `host.lock`).

**Coalescing** (`agent.Recorder`). `Emitter.Delta(message, part, text)` goes out **at once,
uncoalesced** to every connected reader as a `delta` frame (`message_id`, `part_id`, `offset`,
`text`), and into a per-part buffer that becomes one `part.delta` line 250 ms after its first
delta. Before any other event is journaled, all pending deltas are written first (the journal is
always the order things happened in); a `part` event for a part drops that part's pending deltas,
because it replaces the part whole. The adapter always ends a part with a `part` event carrying the
final state and full text.

**Durability.** Lines are written with one `write` per batch. Events that acknowledge a command are
synced (`fsync`) before the ack; everything else is synced at most 250 ms after it was written. A
power loss can therefore take only unacknowledged tail lines, and at worst leaves a torn last line.

**Reading.** `ReadJournal` (anyone, while the host writes) skips any line that is not a whole event
or whose seq does not move forward. `OpenJournal` (the host) additionally cuts a torn tail off and
adds a missing final newline, so the next append starts clean.

**Projection** (`agent.Projection`, `Fold(events)`, `Apply(ev)`): messages in order with their
parts, each user message with the turn that had ended last when it was journaled (`AfterTurn`,
not serialised: its place among the turns, which goes to the adapter with it, §4.3); asks; the
running turn and the last one; model, effort, account, process state,
conversation id, tasks, summed usage and cost, rate limits; the `client_id → first seq` map (the
host's dedupe set). Rules:

- An event whose seq is ≤ the last applied is ignored.
- `part.delta` is idempotent by offset (`agent.ApplyDelta`): text the part already has is not
  appended again; a delta that starts beyond the end is a gap and ignored. Live `delta` frames and
  the coalesced `part.delta` that repeats them can therefore both be applied, in any order, and a
  browser does the same.
- `turn.ended` with an outcome other than `completed` sets every `streaming`/`running` part to
  `interrupted` and every streaming assistant message to `interrupted`.
- `rate_limits` are the windows of the account the chat is on: an `account.switched`, or a
  `turn.started` on another `account`, lets go of the readings taken before it (a week the account
  before used up is no limit of this one). A browser folds them the same way.
- `Undelivered()`: user messages not `delivered`. `UnsentAnswers()`: answered asks with no
  `ask.delivered`. A new host hands both to the agent (§6).

**Asks** in the projection: `OpenAsks()` are the asks neither answered nor closed. `Unwaited()` are
the open asks a call waited on and no longer does: the asks of a turn that has ended (an
interrupt, a host that died). An ask with `via: "message"` is never among them (nothing waited on
it, and it stays open until it is answered or withdrawn), nor one without a `turn_id`, because a
call may still wait on it. `AskedQuestions()` are the `ask_user` asks (no `source`), oldest first:
what `check_questions` reads.

**Summary / activity** (`Projection.Summary()`): `activity` is `waiting` while an open ask a call
waits on belongs to the running turn (or has no turn), or while any ask is open and no turn runs
(an open `via: "message"` ask leaves a running turn `busy`: the agent went on, and the host's watch
still sees a turn that goes quiet); else `busy` while
a turn runs (an open ask of an earlier turn does not hide it), else `tasks` while background tasks
run, else `idle`. `open_asks` counts every open ask. `questions` counts the open `via: "message"` asks;
`PersonWaits()` (activity `waiting`, or a question open) is what the person is shown: the server
reports `PersonActivity()` to the detector, and the asking set (badge, push, Home's Questions card)
counts it, so a question reaches the person the moment it is asked, while the agent works on.
The server reports it to the terminal detector with `termux.ReportActivity` (committed exactly, no
debounce; note `question` for waiting; `asked` = the chat has a user message). The unread mark, row
ordering (`MovesRow`), refiling into in-progress, the `activity` frames and push are the terminals'.
Answering a chat's question and stopping its turn mark it read, as a message does (typing at a
terminal does the same), so the turn an answer lets go on ends unread again. A chat's host is
reattached, and reports, before the detector starts (`StartSessions`), so `ReportActivity` reads
back the unread marks the last run left before its first report: a track made without them would
call a turn nobody saw read across a restart, and the first mark saved would write over the rest
(WP11).

**What the rest of Socrates reads** (WP9, `internal/server/chatfeed.go`, `chatbrief.go`): none of it
asks a model to read a screen; it is the projection.

- **Home's line** (`chatLine`): while the chat waits, the first open question's text; while a turn
  runs, the newest running top-level tool part as a person says it (`toolLine`: "Running go test",
  "Editing main.go", "Subagent: …", "Workflow: …", from Claude's `summary`/`command`/`path`, Codex's
  `command`/`changes`, OpenCode's `title`/`input`), else the first line of the newest text part,
  else the person's message - after `Quiet: ` while the host finds the turn quiet (§6); between turns the first line of the last turn's answer, "Failed: …",
  "Limit reached: …" or "Stopped". Markdown is taken off; a subagent's own words never are the line.
- **The reading**: every chat is a `digest` on the event stream, the hello and `GET /api/home` -
  the only digests there are since the terminals' screen reading went (WP10): `phase: ready`, `state` = the activity, `summary` = the line, `question` =
  the open ask the chat waits on as a digest question (`source: "ask"`, `kind` single→`choice`,
  multi, confirm, text/number→`text`, plan; one item per question with its options), and `news`
  (below). It is published when it changes - before the activity report, so a page told that a
  chat waits has its question - and a line whose words alone changed at most once a second.
- **Badge and push**: the asking set counts a chat whose brief says `waiting` (`askable` rows, the
  rule Home's Questions card uses). A question is pushed the moment the chat starts asking, with the
  first question's words; a finished turn with how it ended and a line of its answer ("Finished ·
  …", "Failed · …", "Limit reached · …", "Stopped · …" for a turn a dead host left), and not at all
  for a turn the person stopped (`Turn.Stopped`, an `interrupt`/`stop` command journaled while it
  ran). That sentence is the brief's `news` and the reading's `news` field, which the page's own
  notification shows too; where it is empty the page neither chimes nor notifies. A turn its
  account's limit stopped, when the journal names the account, is not the turn's news but the
  accounts' (§11 "At a limit"): its `news` is empty, and the server tells the phone by push and every
  page by a `{"t":"news","id","body","kind":"finished"}` frame on the event stream, in the same
  words, once it knows the chat does not go on with another account by itself. A chat filed
  Background is told nothing, as at any turn's end.
- **Titles**: at the first turn somebody asked for, the title runner names the chat from its first
  message and what its first answer has said so far; "name again" uses the first message and the
  latest exchange (never the composer's draft).
- **Spoken Status**: `POST /api/sessions/{id}/status` tells the status model the chat from its
  journal (`chatNow`): the last turn - message, answer, calls and how they went, task list - what
  runs now, the question it waits on with its choices, and its background tasks. Its phases
  (`{"t":"status","id","phase","text"}`: asking, speaking, done, or error) go to the session's
  terminal viewers and on the event stream, which is the only socket a chat's page has (WP11).
- **Outcome judge** (`chatjudge.go`): with outcomes on, a chat's turn end puts the outcome on
  pending exactly as a terminal's does - except a turn the person stopped, which gets no verdict; a
  turn a limit stopped is judged, though the limit's notification is the accounts' and the verdict
  pushes nothing more (`chatHub.judgeable`) - and `judgeChat` asks the home model in a call of its own
  (its system prompt opens with `You judge the turn a coding agent has just ended`) with the turn as
  `chatTurnPrompt` writes it; Read again judges it again.
- **Costs** (`chatcosts.go`): the journal is the one source of a chat's cost - Claude's `cost_usd`,
  Codex's tokens priced by the ledger's Codex rates, OpenCode's own price - in a ledger named by the
  chat and the account: `chat-<id>@<account>`, the account a turn's `turn.started` names (WP7), so
  a chat that never switched is on its account from its first turn; the account's id is the
  ledger's profile, which the costs page names after the account. The page's table of
  conversations puts a chat's ledgers back together, one row whatever accounts it ran on, and its
  table of accounts splits the spend (`costs.js`). A turn of a journal from before
  accounts names none: it is on the account the first `account.switched` came from, and on
  `chat-<id>` until there is one. Each pass that reads a journal
  writes its ledgers and removes the ones of that journal it no longer makes. A journal rebuilt
  after its folder was lost (`notice{rebuilt|history_unavailable}`) does not count the history it
  got back, which was counted when it ran, and leaves the lost journal's ledgers as they are; what it
  adds goes into `chat-<id>~<the notice's at>[@<account>]`. Every conversation id the journal
  names, and the row's, is the chat's for good (kv `costs.chat_conversations`): the transcript
  scanner skips it, and a ledger it made of one before is removed. The agents' shared folders
  (`agents/claude|codex|opencode`) are a root of the scanner like the profiles'.

## 4. Host protocol (version 3)

Unix socket, mode 0600, one JSON object per line in each direction, lines ≤ 16 MiB.

### 4.1 Handshake

Client's first line, within 10 s: `{"op":"hello","proto":5,"since":<last seq it has>}`.
Host: `{"t":"hello","proto":5,"version","chat","harness","host_pid","cli_pid","last_seq","process"}`
(`proto` = min of both), or `{"t":"err","code":"protocol",…}` and close when the client's `proto` is
below the host's minimum. The server accepts hosts speaking `MinProtocol..Protocol` (currently
1..5); when the protocol changes, keep the old version readable for a day (a busy host of the
previous build lives on, REBUILD §2.1). Version 2 (WP6) added the `ask` op of a local tool and its
`answer` frame; the server's own ops are those of version 1, so a server and a host of either
version understand each other. Version 3 added a `send`'s `note` and `sender`; to a host of an
older version the server sends the note in the text instead (`agenthost.FoldNote`). Version 4
added the `withdraw` op; the server refuses one for a connected host of an older version (the
agent cannot take a message back until it has restarted), and one for a chat without a host. Version 5
added the `notice` op; to a host of an older version the server sends none (the line is lost, the
chat goes on). A connection asks for no events with `since` = `NoEvents`
(`1<<62`, beyond any journal), which is what a tool's connection does; it gets no deltas either.
Version 6 added the `ask` op's `via` and the `questions` and `withdraw_ask` ops, which only
`socrates mcp-ask` sends; it says so to a host of an older version instead of asking. Version 7
added the `answer` op's `mcp` (§4.4); a host of an older version is parked before it gets such an
answer, so the next one has the server. Version 8 added the `post` op; to a host of an older version
the server sends the `send` it replaces (`agenthost.ForProto`), so the update wakes its agent as it
did before.

### 4.2 Host → client

- `{"t":"ev", …event}` – every journaled event with seq > `since`, then every new one. Replay and
  live tail are **one pull cursor** over the host's in-memory journal: no gap, no duplicate, and a
  slow client only slows itself (write deadline 30 s, then dropped; reconnect with `since`).
- `{"t":"delta","message_id","part_id","offset","text"}` – live, never journaled, never ahead of
  the event that created its part; dropped for a client more than 4096 behind.
- `{"t":"ack","client_id","op","seq","dup","answered_elsewhere","by_device","ask_id","withdrawn","asks"}` – the
  command's events are journaled **and synced**. `seq` is the first event it produced; a repeat
  gets the same seq with `dup:true`. An ack is written after every event before it. `ask_id` is
  the id an `ask` op's question was journaled under; `withdrawn` says a `withdraw` was in time;
`asks` is a `questions` op's answer (`AskedQuestions()`).
- `{"t":"answer","ask_id","answer"}` (version 2) – the answer to the connection's own `ask`, sent
  on that connection only, possibly before the ask's ack.
- `{"t":"err","client_id","op","code","msg"}` – codes: `bad_request`, `protocol`, `not_running`,
  `unknown_ask`, `unknown_message`, `unsupported`, `failed`, `stopping`. The server keeps `not_running`/`stopping`
  commands in its outbox (they go to the next host) and drops the rest.

### 4.3 Client → host

| op | fields | host does |
|---|---|---|
| `send` | `client_id` (required), `text`, `attachments`, `notice`?, `reason`?, `note`? and `sender`? (version 3) | journals the `notice` (with `reason` as its text) when there is one, then `message{user, pending, note, sender}` and, in the same batch, `ask.closed` for every `Unwaited()` ask (§4.4), hands it to the adapter - the `note`, Socrates' words for the agent alone, before the text (`agent.AgentText`) - with `Outgoing.AfterTurn` (the turn that had ended last when it was journaled; a turn that ends between the journal write and the `Send` does not move it), acks with the message's seq |
| `interrupt` | `client_id`? | journals `command`, `Adapter.Interrupt` |
| `answer` | `client_id`, `ask_id`, `answer` (JSON), `device` | §4.4 |
| `set_model` | `client_id`?, `model`, `effort` | journals `command`, `Adapter.SetModel` (which emits `model.changed`) |
| `command` | `client_id`?, `name`, `args` | journals `command`, `Adapter.Command` (`compact`, or a slash command); unknown → `unsupported` |
| `park` | `client_id`? | parks as soon as idle (§6) |
| `stop` | `client_id`? | stops the CLI now, records an interrupted turn, exits |
| `stop_task` | `client_id`, `task` | journals `command{args: task}`, `agent.TaskStopper.StopTask` (Claude: the control request `stop_task`, §5.1): one background task - a shell, a subagent, a workflow - by the id its part's content names (`task.id`, `agent.id`, `workflow.task_id`); the agent reports its end as any other. An adapter without it: `unsupported` |
| `withdraw` (version 4) | `client_id`, `message` (required) | takes back a user message the agent has not taken up: journals `command{message_id}`; for a message still `pending` or `queued`, `agent.MessageWithdrawer.Withdraw` (Claude: the control request `cancel_async_message`, §5.1; Codex and OpenCode: out of the adapter's own queue, §5.2, §5.3), and when that gave it back `message.state{withdrawn}`, acked `withdrawn: true`. A message the agent has taken up (or holds inside its turn, or dropped) is acked without `withdrawn`; a repeat is answered from the journal. Without an adapter the journal is all that holds it, so it is withdrawn there. An unknown message (or another role's): `unknown_message`; an adapter without it: `unsupported` |
| `notice` (version 5) | `notice` (a code), `text` | a line the server has to say in the chat (`agent.NoticeRepository`: a failed setup, a failed push, a worktree that stays after done; REPOS.md §4): journals `notice{code, text}` and acks with its seq. Needs no agent and no `client_id`; the server holds the notices of a chat without a host and sends them first to the next one |
| `ask` (version 2) | `payload` (an `ask_user` payload), `via`? (version 6) | a local tool's question (`socrates mcp-ask`, §5.3): journals `ask{turn_id: the running turn}` and acks with its `ask_id`. With `via: "message"` (every `ask_user` call) the ask is journaled so and the connection is done; without it the answer comes back on this connection as an `answer` frame (§4.4). Refused (`bad_request`) on a connection that said hello with protocol 1, without a payload, or while no turn runs (the CLI calls tools only inside a turn, so such a question comes from a call already withdrawn), `not_running` without an agent |
| `questions` (version 6) | none | the chat's `ask_user` questions for `check_questions` (`socrates mcp-ask`): acked with `asks`, journals nothing |
| `post` (version 8) | `client_id` (required), `text`, `sender` (the task and its run); `notice`, `reason` and `note` only for a host of an older version | a quiet update of one of the chat's recurring tasks (TASKS.md): journals `notice{code: task_post, text, sender, client_id}` and acks with its seq; nothing goes to the agent. The projection keeps it as owed (`Posts`); the next user message the host journals - a `send`, an answer sent as a message, the continue after a switch - carries the owed ones before its own note (`agent.PostsNote`) and says how far in `posts_seen`, and they are let go once the agent has that message |
| `withdraw_ask` (version 6) | `ask_id`, `reason` | `withdraw_question` (`socrates mcp-ask`): journals `ask.closed{code: withdrawn, text: reason}` for an open `ask_user` question and acks with its seq; `unknown_ask` for a question this chat never asked or that is no longer open |

| `switch_account` | `client_id`, `account`, `env` (required), `secret_env`, `reason`?, `when` (`now`\|`after_turn`), `continue`? | WP7, §11: journals `command{to, reason}`; `after_turn` while a turn runs, background work runs (`tasks` above 0) or a message waits that a limit does not hold keeps it until the turn ends and acks it `pending` at once, then once more without `pending` when it is made or a newer switch replaces it; otherwise interrupts a running turn and waits for its end (30 s), moves the agent to the account, journals `account.switched` and acks. Without `env`: `bad_request` |

**switch_account.** The account's whole environment comes with the command: `env` without any
key, and the key variables in `secret_env`, sealed for this chat (§11), which the host opens with
the data folder's key and joins only in memory. A command without `env` is refused: the
environment the host runs on holds the current account's key. A switch kept for after the turn is
acked `{"pending": true}`; the server answers the request but keeps the command in its outbox, so
a host that dies before the turn ends is followed by one launched on that account (§11, the
newest `switch_account` in the outbox goes into `host.json`), and the repeat the server sends on
every connect is acked `dup` and `pending` while the host still holds it. Messages a limit holds
(§5.2, §5.3) do not count as a turn to wait for. The move is `AccountSwitcher.SwitchAccount` where
the adapter has one (OpenCode, §5.3), else `Park` (`agent.Releaser.Release` where the adapter
has it: Claude Code, which does not wait for its background work but ends the CLI with SIGTERM
after 1 s) and `Start` of a new adapter with the environment and the same `ResumeID`
(`agent.ErrConversationNotFound` → a fresh conversation with `notice{conversation_lost}`).
Background work dies with the old process, so before the park the host reads what the journal
shows running in the background (a workflow and its run, a subagent sent to the background, a
shell left running) or scheduled (`schedules`: a wakeup, a cron job, with its time and prompt), closes it with the leftovers (§6, `notice{background_stopped}`) and asks the
agent on the new account to start it again: one user message under `<the switch's
client_id>:continue` that names each piece, says a workflow resumes from its run (`Workflow` with
its script file and `resumeFromRunId`, which replays what its agents finished), and ends with
"Then continue where you left off." when the switch has `continue`; it replaces the
`ContinueText` below. Verified with the real CLI (research/09 §7): the switch takes about 2 s
instead of the 20 s Park gave the background work, and the resumed workflow does not run its
finished phase again. The divider is journaled before the new agent starts, so the events
of the next turn come after it; a start that fails journals `error{switch_failed}`, a divider back
and restarts the old account. Messages the agent had not taken up are handed to the new one. A new
adapter started on the account the journal's last turn was `limited` on, with nothing run since -
the old account again after a switch that failed, or a new host on it (§6) - gets that turn as
`StartSpec.Held` and holds what it is handed as the adapter before it did (§5.2, §5.3): the
turn's `account` (stamped by the host on `turn.started`) against the account it starts on decides.
On another account nothing is held: that is what the switch, by hand or automatic, was for. The
new account is then sent `agenthost.ContinueText` ("Continue where you left off.") as a user
message with `client_id` `<the switch's client_id>:continue` whenever the agent would have gone on
on the old one, whether or not the switch has `continue`: the switch stops a running turn (one made
now, or a turn the CLI started by itself while a switch after the turn was being made), or the last
turn ended `limited` on another account and the agent has taken nothing up since (`limitOwes`:
messages the limit held go to the new account and carry the chat on themselves). `continue`
(what "Continue with" and the automatic switch at a limit send) adds a last turn the person
stopped. Seen in real chats: a switch by the account menu after a limit, or one that cut a turn
the CLI had just started, left the agent idle until the person wrote "continue". A switch to the
account the chat is on journals nothing (unless the divider is missing), and continues when the
last turn ended `limited` on another account (the server moved the chat while no host ran, and
this host started on the new account), or, with `continue`, `limited` or `interrupted`, and the
agent has taken nothing up since: a second "Continue with", one from another device or an
automatic switch on top of one by hand does not make the agent continue twice. Every message a switch sends (the restart, the
continue) has `notice{switch_message}` right before it and a `client_id` ending in `:continue`: the chat
never shows it as the person's bubble, and once the agent has it not at all - the switch's line says it
(so are the Continue after a limit renewed, `auto-continue-…`, which the limit's alert announces, and the
one after a failed turn, `auto-retry-…`, which the failed turn's alert then says: "Socrates tried again by
itself"). While one waits it is a quiet line with where it is (`chatparts.js` `socratesMessage`). An `after_turn` switch also waits for
the background work, so that it stops nothing and sends nothing: the agent goes on as if nothing
had happened - unless the limit stops the agent first: then the switch is made at once, background
work or not (only the other account can carry the agent on; a shell left running would hold the
chat at the limit), and carries the limited turn on like any switch after a limit. Once that work ends, it waits `switchSettle` (2 s) more since the last `tasks`
event: Claude Code starts a turn of its own about what the work brought a few milliseconds later,
and a switch made in between killed the CLI with that turn unstarted and the work's report lost. Schedules are not waited for (a loop would never let it go); they are named in the
restart. A host that boots with a spec whose `account` differs from the journal's last
(the switch was asked for while no host ran) journals `account.switched{reason: switch_reason}` first.

Commands are processed one at a time per host, in arrival order. **Idempotency:** a `client_id`
the projection has already seen is acked `dup` and not acted on. The set is rebuilt from the
journal on every start, so it holds across reconnects and across host generations.

### 4.4 Answers

Unknown `ask_id` → `unknown_ask`. Already answered with another `client_id` → ack with
`answered_elsewhere:true, by_device`. Otherwise `ask.answered` is journaled and synced, then:

- an ask with `via: "message"` is not passed to `Adapter.Answer`: the answer goes as a user message
  (`message{user, pending, answer_to, text: agent.AnswerText(…), attachments:
  agent.AnswerAttachments(…)}`, `ask.delivered{via:message}`, then `Adapter.Send`) **without** a
  notice — this is the designed path. The files the person attached to the answer go with the
  message as a message's own do (an image inline, any other file by its path), and its text names
  each by its path too;
- an ask a local tool's connection waits on (`ask` op) gets the answer as an `answer` frame on that
  connection, and `ask.delivered{via:tool}` once it was written — but only while that connection
  is open **and** the ask's turn still runs: a turn that ended (an interrupt) withdrew the call
  even if the tool has not let go of the connection yet. Otherwise it takes the next line's path,
  where the adapter does not know it: `ErrAskGone`;
- otherwise `Adapter.Answer`: success → `ask.delivered{via:tool}`; `ErrAskDeferred` → as the line
  above, without a notice (an adapter that only learns at answer time); `ErrAskGone` (or any other
  error) → the same message plus `notice{answer_as_message}`, because the call was lost. An open ask never
expires; it survives parks, host deaths and reboots, and an answer to it after any of those arrives
as a message.

**An answer that switched on an MCP server** (`mcp`, protocol 7: a yes to `request_mcp_server`,
MCP.md) reaches the agent only through a CLI that has the server. When the host's spec does not
switch it on (`mcp_choices`), `ask.answered` is journaled and nothing else: the host parks as soon
as the agent is idle (after the running turn, and after its background work). The answer is then an
unsent one (`Projection.UnsentAnswers`, the summary's `unsent`), which is work for the server
(`needsHost`): it starts the next host at once, with the server switched on in the chat's options,
and that host delivers the answer as a message as it starts. A host whose spec has the server
delivers it as any other.

**Closing.** An `ask_user` question (`via: "message"`) stays open until it is answered or the agent
withdraws it (`withdraw_question`: `ask.closed{withdrawn, text: reason}`); neither a message of the
person's nor a Stop closes it, because the agent never stopped for it. So that the agent withdraws
what a message settles, the host writes its open questions into the `note_after` of the person's
message and of an answer it delivers as a message, which the agent reads after the text
(`askuser.OpenNote`, `agent.AgentText`; REBUILD §5.3). For the asks a call waits
on: interrupts and recovery leave them open. A user message (`send`) closes every such ask no
call waits on any more (`Unwaited()`, journaled as `ask.closed` with the message): the person moved
on, having pressed Stop and written something else, or written instead of answering a question
meant for the next message. A message sent while the call still waits closes nothing (it queues
behind the turn). A closed ask is no longer open — not `waiting`, not on the badge or Home — but it
takes an answer as before (§4.4: as a message, with the notice where the call was lost); nothing
the person typed is refused.

## 5. Adapters (WP3–WP5)

`agent.Adapter` (see `internal/agent/adapter.go`, which also has the per-CLI command table):
`Start(ctx, StartSpec, Emitter)`, `Send(ctx, Outgoing)`, `Interrupt`, `Answer(askID, answer)`,
`SetModel(model, effort)`, `Command(name, args)`, `Park`, `Stop`, `Background() int`, `PID() int`.
Register with `agent.Register(harness, factory)`; the server offers a chat for exactly the
registered harnesses.

Rules every adapter keeps:

1. Start its CLI with `StartSpec.Spawn(cmd)`, never `cmd.Start()`: Spawn forks on the host's
   locked main thread with `Setpgid` and `Pdeathsig=SIGKILL`.
2. Use `StartSpec.Env` as the CLI's whole environment (the server builds it per account, §11; empty
   means the host's scrubbed environment — the host has already removed `INVOCATION_ID`, `NOTIFY_SOCKET`,
   `WATCHDOG_*`, `JOURNAL_STREAM`, `LISTEN_*`).
3. Emit `conversation` as soon as the CLI says its id; resume `StartSpec.ResumeID` when set, and
   when the CLI does not know it fail `Start` with an error that wraps
   `agent.ErrConversationNotFound` (the host then starts fresh).
4. Move each user message through `message.state` `queued`/`delivered` (Claude: `--replay-user-
   messages` echo = delivered; Codex: the `turn/start` answer, or for a steered message its
   `userMessage` item, §5.2; OpenCode: the user message
   event). A message left `pending` or `queued` when a host dies is handed to the next one.
5. For every turn: `turn.started` (with the user `message_id`), an assistant `message`, parts, and
   `turn.ended`. End every part with a full `part` event. Tool output streams as `part.delta`.
6. Offer `ask_user`, `check_questions` and `withdraw_question` (§2, Asks; REBUILD §5) and emit
   `ask{turn_id, via:"message"}` for each `ask_user` call, with the payload the call normalised to
   and an id from `askuser.NewID`, returning at once; refuse a subagent's call
   (`askuser.ErrSubagent`). A native question that waits emits `ask{turn_id}` (or returns
   `ErrAskDeferred` from `Answer` when its answer is to go as a message as well). Set `parent_part_id` on everything a subagent or
   workflow produces. Report `ErrAskGone` from `Answer` when the blocking call is not there — and
   once the CLI has withdrawn it (an interrupt, a timeout, its exit), even if a goroutine of the
   adapter still holds it (`agent.Waits` does this); a carrier of MCP calls ends a call's context
   when `notifications/cancelled` names it, in the order it reads them, so that a cancel right
   behind its call is never missed. Report CLI death through `Emitter.Exited` (not for exits
   Park/Stop caused).
7. `Background()` counts what parking would kill (Claude `task_*`, Codex background terminals).

| | Claude Code (WP3) | Codex (WP4) | OpenCode (WP5) |
|---|---|---|---|
| text / reasoning | `stream_event` `text_delta` / `thinking_delta` → `part.delta`; `assistant` block → `part` done | `item/agentMessage/delta`, `item/reasoning/*Delta` → `part.delta`; `item/completed` → `part` | `message.part.delta` → `part.delta`; `message.part.updated` → `part` |
| tool | `tool_use` → `part{tool, running}`; `tool_result` + `tool_use_result` → `part{done}` | `commandExecution` / `fileChange` / `mcpToolCall` items; `outputDelta` → `part.delta` | `tool` part state pending→running→completed\|error |
| diff / plan / todo | Edit `structuredPatch` → `diff`; `ExitPlanMode` → `plan`; Task* → `todo` | `turn/diff/updated` → `diff`; `plan` item | edit/apply_patch/write metadata → `diff`; `todowrite` → `todo` |
| turn end | `result` (`is_error`, `terminal_reason`) | `turn/completed` status | `session.idle` (outcome from `session.error` / `info.error` / the limit) |
| limits | `rate_limit_event` → `rate_limit` | `account/rateLimits/updated` | `session.status retry` with `action.reason`, or a 429 error |
| usage | `result.usage`, `total_cost_usd` delta; each main-thread `assistant`'s `message.usage` → `usage` (the context; the window as the last result said) | `thread/tokenUsage/updated` | `step-finish` → `usage`; assistant `info.tokens`/`cost` summed per turn (`output` = OpenCode's output + reasoning, which it counts apart) |
| `ask_user` (WP6) | in-process MCP server `socrates` over the control protocol (`mcp__socrates__ask_user`, with `check_questions` and `withdraw_question`), returns at once, `via:"message"`; a subagent's call is refused | dynamic tools `ask_user`, `check_questions`, `withdraw_question`, the same on every model; a subagent thread's call is refused | local MCP server `socrates mcp-ask` (`socrates_ask_user` …), through the host's `ask` op with `via: "message"` and its `questions` and `withdraw_ask` ops (§4.1) |
| guidance | `--append-system-prompt` | the thread's developer instructions | the MCP server's `instructions` (OpenCode puts them into the system prompt) |
| own questions | `AskUserQuestion` disallowed; MCP elicitations asked as forms | `request_user_input`, async questions, MCP elicitation forms asked; tool-call approvals accepted | `question` denied; one that arrives is asked |

**Rebuild** (REBUILD §2.2). `Start` with `StartSpec.Rebuild` resumes `ResumeID` and, before
returning, emits the conversation's history read from the CLI's own transcript — user messages,
turns (every one closed), assistant messages and their final parts — then `notice{rebuilt}`. A
history that cannot be read is `notice{history_unavailable}`, and the start goes on; an unknown
conversation is `ErrConversationNotFound` as for any resume.

**Command palette.** Every adapter emits `agent.info` at start with `commands`: what its CLI reported
(custom commands and skills included) and the commands the adapter itself implements.

**Skills** (SKILLS.md). At every start of a CLI the host also reads the chat folder's skills
(`.claude/skills`, `.agents/skills`, `.opencode/skills`, up to the repository's root), adds Admin's
library (`Spec.Skills`; the folder's win a name) and passes every skill, on or off by
`Spec.SkillChoices` or its default, as `StartSpec.Skills` (`agent.StartSkills`); what was left out is
said as `notice{skills}`. Each adapter makes the chat's skills folder in its state folder and gives
its CLI the skills that are on there, and keeps it from loading a folder's skill that is off.

**MCP servers of a folder** (HARNESS-POLICY.md, "MCP servers of a folder"). At every start of a
CLI (boot and every account switch) the host reads the chat folder's `.mcp.json` and `.socrates/mcp.json`, and those of the
folders above it up to the repository's root (`agent.ReadFolderMCP`: the nearer file wins a name,
a folder in no repository has only its own), adds Admin's servers (`Spec.SharedMCP`, sealed for the
chat, opened with the data directory's key; the folder's win a name), keeps those the chat has on
(`Spec.MCPChoices` by name, else each one's default: Admin's "In every chat", on for a folder's, off for a name its
`.socrates/mcp.json` has in `off`;
`agent.StartMCP`), expands `${VAR}`/`${VAR:-default}` on the CLI's environment and passes the
servers as `StartSpec.MCPServers`. A file that is not valid, a server
that cannot start (no command or URL, a type other than stdio/http/sse, a name other than
`[A-Za-z0-9_-]+` or `socrates`) and one whose variable is not set are left out and said in the
chat as `notice{mcp_servers}`, once for as long as the reasons stay the same. Each adapter gives
the servers to its CLI in its own form and keeps the CLI from starting the folder's MCP servers by
itself (below). `GET /api/sessions/{id}/mcp` lists every server the chat may have (name,
transport, `from` admin or folder, `default`, `on`) for its Info and its *MCP servers* dialog;
`POST /api/chats/{id}/mcp {"name","on":bool|null}` switches one for the chat (null: back to its
default) and parks the idle agent, as an Ultracode change does.

### 5.1 Claude Code (`internal/agent/claude`)

One `claude -p` per chat, protocol facts in research/03 and research/09 (subagents and workflows,
verified against 2.1.309). Fixed argv: `--input-format stream-json --output-format stream-json
--verbose --include-partial-messages --replay-user-messages --forward-subagent-text
--permission-prompt-tool stdio --setting-sources project,local --strict-mcp-config
--dangerously-skip-permissions --disallowedTools AskUserQuestion --settings
{skipDangerousModePermissionPrompt, disableRemoteControl, cleanupPeriodDays: 90, ultracode}`,
`--append-system-prompt <the ask_user guidance, then Options.AppendSystemPrompt>`, `--model`,
`--effort`, `--mcp-config <state>/mcp.json` when the folder has MCP servers (written 0600 in
Claude Code's shape, removed when it has none; `--strict-mcp-config` keeps the CLI's own
`.mcp.json` and the account's claude.ai connectors out, verified against 2.1.311), and
`--session-id <new uuid>` or `--resume <id>`.

**Environment.** `StartSpec.Env` minus every `CLAUDE*`/`ANTHROPIC*`/`IS_SANDBOX` variable except
`CLAUDE_CONFIG_DIR`; plus `IS_SANDBOX=1` as root, `CLAUDE_CODE_ENABLE_TODO_TOOLS=1` and
`CLAUDE_CODE_HARBOR_KITE=0` (the CLI's own messaging between sessions off: no inbox under
`/tmp/cc-socks`, no `SendMessage` to the account's other sessions; a chat reaches others through
the chat tools only, HARNESS-POLICY.md "Chats of one repository"; verified against 2.1.312). Two
variables of the spec are instructions to the adapter, not passed on: `SOCRATES_CLAUDE_API_KEY`
(an API-key account; becomes `ANTHROPIC_API_KEY`) and `SOCRATES_CLAUDE_ULTRACODE=1` (the session
option, which the host sets from `host.json`'s `ultracode` and takes away otherwise,
`agenthost.UltracodeEnv`). `claude.PrepareConfigDir(accountDir, <data>/agents/claude)` links `projects/`, `tasks/`,
`plans/`, `todos/` of an account's config dir into the shared folder (relative symlinks); WP7 calls
it before an account's first run. An account switch is `Interrupt` (when busy), `Park`, `Start`
with the other account's env and the same `ResumeID` (tested against fakeclaude).

**Start.** `--resume` of an id with no transcript under the config dir fails before spawning, with
`agent.ErrConversationNotFound`. `initialize` (with `sdkMcpServers: ["socrates", …]`: ask_user,
below, and whatever `Options.Servers` adds) is the readiness signal; then `set_max_thinking_tokens{thinking_display:
"summarized"}`, without which thinking arrives with no text. The conversation id is emitted on the
first `system/init` (a new chat) or at start (a resume); `/clear` changes it, and the next init
says so.

**Delivery.** A message's CLI uuid is `uuidv5(message_id)`. `command_lifecycle started` or the
replay echo = `delivered`; a send during a turn = `queued`. On resume, a pending message whose
uuid the transcript already has is reported delivered and not sent again: the receipt that closes
the last delivery window (§6).

**Turns.** Every `system/init` without a running turn opens one, bound to the message the CLI
last said it started, or to none (a background task reporting back starts a turn of the CLI's
own: `turn.started` without `message_id`). One assistant message per turn. `result` ends it:
`completed`; `interrupted` for `terminal_reason aborted_*`; `limited` after a rejected
`rate_limit_event`, an assistant `error: rate_limit` or `api_error_status 429`; else `failed`. A
`limited` end carries the rejection's `rateLimitType` and `resetsAt` as `window` and `resets_at`
(the rejection may come before the turn has started, so the adapter keeps it until a turn ends).
`cost_usd` = this result's `total_cost_usd` minus the previous one of the process (it is
cumulative per process). `usage.context` = the last request's prompt + answer, `window` =
`modelUsage[*].contextWindow`.

**Parts and content** (all `content` JSON):

| part | id | kind | content |
|---|---|---|---|
| text / thinking block | `t_<api msg>_<index>` / `r_…` (streamed); `t_<frame uuid>_<i>` (subagent) | `text` / `reasoning` | reasoning: `{duration_ms, redacted?}` |
| tool call | `tool_use` id | `tool`; `diff` for Edit/Write/MultiEdit; `plan` for ExitPlanMode | `{tool, tool_use_id, input, summary, command?, path?, diff?, added?, removed?, is_error?, duration_ms, result?, task?, agent?, workflow?, plan?, drafting?}`; the output is the part's `text`. From its `content_block_start` (not ExitPlanMode's) the call is `drafting` and its `input_json_delta`s are deltas of its text, until the whole block arrives |
| subagent (Task/Agent) | its `tool_use` id | `tool`, stays `running` until `task_notification` | `agent: {id, type, description, prompt, model, status: running\|completed\|failed\|killed, background, tokens, tool_uses, duration_ms, last_tool, activity, summary}`; its blocks are parts with `parent_part_id` = this part |
| workflow (Workflow) | its `tool_use` id | `tool`, `running` until `task_notification` | `workflow: {name, description, task_id, run_id, status, phases: [{index, title}], agents, agents_done, tokens, duration_ms, summary}` |
| workflow agent | `<workflow part>_a<index>` | `tool` (`tool: "WorkflowAgent"`), nested in the workflow | `agent: {…, label, phase}`; its calls (read from `<transcriptDir>/agent-<id>.jsonl`) are nested in it |
| background shell | the Bash call | `tool` | `task: {id, status}` |
| task list | `todo_<assistant message>` | `todo` | `{items: [{id, subject, description, active_form, status}]}`, the whole list; TaskCreate/TaskUpdate make no rows of their own. Every adapter's list gains its times in the recorder (HARNESS-POLICY.md, "Task lists") |
| image from a tool (an MCP screenshot, a Read image) | `<call>_img<n>`, `parent_part_id` = the call (standing beside it, §2) | `image` | `{mime, path, size}`; the file is under `chats/<id>/agent/images/` (`agent.SaveImage`) |
| local command output, API error text | `n_<uuid>` | `notice` | `{code: command_output\|<error>\|claude}` |
| why a turn of the CLI's own started | `n_<transcript line uuid>`, the turn's first part | `notice` | `{code: wakeup\|cron\|task\|monitor\|peer, detail?}`: the text is the line ("Woke up as scheduled: <prompt>", "A scheduled task ran: <prompt>", the task's summary, `Monitor "<description>": <event>`, "A message from the agent “<name>”: …"), `detail` all of the prompt, result, event or message |

**Turns of the CLI's own** (verified with 2.1.312, research/09 for the tasks). The CLI starts a turn
without a message of ours when a background task reports back, when a Monitor sees an event, when
another session (a subagent's hand-back) sends a message, and when something the model scheduled
comes due: ScheduleWakeup (one wakeup; a new one replaces it; `stop: true` takes it back) and
CronCreate (session-only jobs, once or recurring, at most 7 days; CronDelete by id). Their results
say when: `{scheduledFor}` and `{id, humanSchedule, recurring, nextFireAt}`; the adapter keeps the
list and writes `schedules` whenever it changes. A schedule that comes due is a `command_lifecycle`
`started` with `wakeup_source` (`loop_wakeup` for the wakeup, `schedule_wakeup` for a cron job) and
a `command_uuid` that is the uuid of the transcript line with its prompt (`isMeta`, `turnOrigin:
"scheduled"`, `wakeupSource`); the stream has no prompt. A task's report has its
`system/task_notification` before the turn; a Monitor's event has nothing at all before its
`system/init`. So every such turn opens with a `notice` part saying why, read from the transcript:
the lines it gained since the last turn ended (only those after its last assistant line; the last
256 KB before any turn of this process ended), looked at when the turn opens and again at each frame
until found (the CLI writes them about when it starts the turn). A wakeup's line is also written at
once from the call that scheduled it, under the same id, and replaced by the transcript's. A cron
job that ran leaves the list (once) or loses its time (recurring): the one the transcript's prompt
names, a job once that was due first. `Scheduled()` (`agent.Scheduler`) is how many are pending,
which keeps the host from parking for being idle (§6).

**Background work ends.** A group closes with its `task_notification`; the adapter does not rely on
it alone. `background_tasks_changed` lists what runs, and a task that this list held once and then
drops, without a notification, has ended: its group closes with the status it last had. A
notification that still comes completes it (status, summary, and the part's state). A task that ends
before its call's `tool_result` names it (a quick background command) is remembered, and the result
closes the call at once instead of opening it. When a group ends, the calls in it that never got a
result are closed with it (for a workflow, once the tail has read the last of its agents'
transcripts). A result that comes for a call closed early completes the call where it is. At every
turn's end, a part an earlier turn left open that is in no running group any more is closed. When the
CLI goes for any reason (park, stop, account switch, crash), everything still open is closed
(`interrupted`, a running `agent`/`workflow`/`task` status becomes `killed`) and `tasks{count: 0}` is
written: the background work was the process's own, and the next process knows none of it. The
CLI's stdout is an `os.Pipe` of the adapter's own, so its end is seen even when something the CLI
started still holds the pipe (closed `drainWait` = 3 s after the exit). A line to the CLI that is
not taken within `writeWait` = 1 min ends the CLI: it reads its input all the time, so it is stuck,
and the next host resumes.

**Plan card.** In plan mode (`Command("plan")`, `Command("plan", "off")`), `ExitPlanMode` arrives
as `can_use_tool`. The adapter emits the plan part and `ask{ask_id: "plan_<tool_use_id>", payload:
{kind: "plan", title, plan, plan_file, part_id, options: ["approve", "keep_planning"]}}` and holds
the request. The answer `{"decision":"approve"}` allows it; `{"decision":"keep_planning","note":
"…"}` denies it with the note as the model's message (`plan.decision`, `plan.note` on the part). An
interrupt withdraws the request (`control_cancel_request`); a later answer is `ErrAskGone`. Every
other `can_use_tool` is allowed at once.

**ask_user** (`askuser.go`). Every chat has the in-process MCP server `socrates`
(`sdkMcpServerConfigs.socrates = {timeout: 2147483647, disableAutoBackground: true}`: an SDK
server has no idle timeout, and the wall clock is set as high as the CLI takes, almost 25 days);
the model knows the tool as `mcp__socrates__ask_user` (deferred: it loads it with ToolSearch, which
the guidance mentions). The CLI does the MCP handshake over `mcp_message` control requests right
after `initialize`; a `tools/call` is answered by `askuser.MCP` on a goroutine of its own: a call
`askuser.Parse` refuses goes back to the model as a tool error, saying what to fix; a good one is
`ask{ask_id: "ask_<tool_use_id>", turn_id, payload: {…, part_id: <tool_use_id>}}` and blocks until
`Answer`, and the model gets REBUILD §5.2 (`askuser.ToolResult`). Every handler of the CLI's
requests runs under a context that ends when the CLI withdraws the request
(`control_cancel_request`) and when the CLI exits (WP3 review); MCP notifications, among them
`notifications/cancelled` (an interrupt, a timeout), are handled in order with the stream: the
adapter ends the context of the call they name (by server and JSON-RPC id, registered before the
next frame is read), so a call the CLI withdrew is gone before the turn's end that follows is read,
even one withdrawn right behind its `tools/call`: an answer after it is `ErrAskGone` and goes as a
message. Once the CLI has acknowledged an `interrupt`, the main agent's ask_user calls of that turn
are withdrawn (`agent.Waits.Withdraw`) without waiting for their cancels; a subagent's call is left
to its own cancel, because a background subagent outlives the turn. An MCP elicitation
(`control_request{subtype: elicitation}`) is asked as a form (`source: elicitation`) and answered
`{action, content}`; one that is not a form, or cannot be read, is declined with
`notice{elicitation_declined}`.

**Watched** (§6, "Quiet turns"): `QuietLimit` is 30 min - nothing Claude Code runs in the
foreground takes that long (a command goes to the background after 2 min and is stopped after
10, subagents and workflows report as they go, an API retry is a notice) - so a turn that quiet is
stuck, and the host stops it. `StopTask` is the control request `{subtype: "stop_task", task_id}`
(2.1.311); the CLI ends the task and sends its `task_notification` (`killed`), which closes its part.
`Withdraw` is `{subtype: "cancel_async_message", message_uuid}` (verified live, 2.1.319): a message
still in the CLI's queue leaves it, with `command_lifecycle cancelled` just before the answer
`{cancelled: true}`, which the state takes for the withdrawal rather than a drop (no `cancelled`
state, no `message_dropped` error); a message taken up already, and one the CLI does not know,
are answered `{cancelled: false}` (never an error). The CLI takes a queued message up at the
running turn's next tool boundary (replay, `command_lifecycle started`, answered in the same
turn), or at its end: that is how long it can be withdrawn.

**Events of its own.** `notice` codes `compacted` (`compact_boundary`, a divider with the token
counts), `api_retry`, `informational` (warnings such as "can't use thinking from another
organization"); `error` codes `rate_limit`, `message_dropped` (the CLI cancelled a message it never
started), `claude` (a result error outside a turn). `Command(name, args)` sends `/name args` as user
text, except the terminal-only commands (`doctor`, `color`, `focus`, `heapdump` and the init's
`terminal_slash_commands`): `ErrUnknownCommand`. `SetModel` is `set_model` plus
`apply_flag_settings{effortLevel}`.

**agent.info content:** `{agent: "claude", version, account: {email, organization, plan,
api_provider, token_source}, commands: [{name, args, description}], models: [{id, label,
description, efforts}], tools, permission_mode}` (from `initialize`, kept current from every init).

**Rebuild** (`Start` with `Rebuild`, via `Adapter.Rebuild` / `claude.RebuildTranscript`): the main transcript in file order (a
compaction restarts the parentUuid chain); each user text opens a turn; `<command-name>` wrappers
become the command as the user's text; a task's report (`<task-notification>`), a schedule's prompt
and a message from another session open a turn of the CLI's own with its notice part;
`<local-command-stdout>` becomes a notice part; the compaction summary is dropped and its boundary
becomes `notice{compacted}`; the synthetic "No response requested." and "[Request interrupted…"
mark the turn interrupted, and "[Tool call interrupted…" results mark the call interrupted; a
subagent's calls come from `subagents/agent-<id>.jsonl`, a workflow's agents from its run journal.

**fakeclaude** (`e2e/fakebin/fakeclaude`): the stand-in for tests and e2e; its script is in its
package comment.

### 5.2 Codex (`internal/agent/codex`)

**Process.** `codex app-server --listen stdio:// -c check_for_update_on_startup=false
-c projects={"<resolved workdir>"={trust_level="trusted"}}`, started through Spawn with
`StartSpec.Env` as its whole environment. The binary is `StartSpec.Binary` (the dashboard's
setting: a path, or a name looked up on `Env`'s `PATH`), else `SOCRATES_CODEX_BIN` from `Env`,
else `codex` on `Env`'s `PATH` (`agent.ResolveBinary`). An empty `Env` is refused (exec would
otherwise pass the host's own); the server fills it per account (§11). What is in it: `PATH`, `HOME`, `LANG`/`LC_*` and `TZ` as the host has them,
`CODEX_HOME` = the account's home prepared with `codex.PrepareHome` (its `auth.json` is the
login; an API-key account is logged in there with `account/login/start {type: apiKey}`, so no
`OPENAI_API_KEY` is needed), and nothing of the service's (`INVOCATION_ID`, `NOTIFY_SOCKET`,
other accounts' keys). `initialize` with
`capabilities.experimentalApi`, then `thread/resume {excludeTurns: true}` or `thread/start`, both with
`approvalPolicy: {granular: {sandbox_approval: false, rules: false, skill_approval: false,
request_permissions: false, mcp_elicitations: true}}` (every permission category rejected, as
`"never"` does, but MCP elicitations let through to be asked: `"never"` declines them inside codex,
verified), `sandbox: "danger-full-access"`, `cwd`; `thread/start` also carries `model`,
`config.model_reasoning_effort`, the registered dynamic tools (ask_user) and
`developerInstructions` (the ask_user guidance, then a handoff's transcript). Both carry
`config.mcp_servers` when there is something in it: the folder's MCP servers (stdio `{command,
args, env}`, http `{url, http_headers}`; SSE, which codex cannot reach, is left out with
`notice{mcp_servers}`) and `{enabled: false}` for every server a project layer defines, as
`config/read {cwd, includeLayers: true}` right after `initialize` names them (the trusted folder's
`.codex/config.toml`). Codex merges a thread's config into its layers table by table, so a project
server is only gone when it is turned off by name (verified against 0.164.0); the account's own
`config.toml` servers stay. Park closes
stdin (the app-server exits at once; the thread is on disk); Stop kills the process group.

**Messages.** No turn running: `turn/start` with `clientUserMessageId = message_id`, `model` and
`effort` on every turn (and `collaborationMode: plan` while `/plan` is on) → `delivered` and
`turn.started{message_id}` when codex answers. A turn running: `turn/steer` with the same id →
`queued`; codex takes it up at its next step (0.164 cuts a streaming answer short for it) and the
`userMessage` item carrying that id → `delivered`. A turn that cannot be steered (compaction,
review: `activeTurnNotSteerable`) or a `!` line during a turn → held (`queued`) and sent when the turn
ends, and so is any message while codex starts a command's turn (a `!` line, a compaction, a review:
codex answers the call before that turn's `turn/started`, and a `turn/start` in between is refused,
"a turn is already running"; a call codex refuses lets them go, and so does a turn that has not
started 30 s after its call); so is a steered message a turn ended without taking up — except after a `limited` turn, when
the adapter **holds** its queue (as OpenCode's, §5.3) until a `Send` of a message written after
that turn's end (`AfterTurn` names it) lets it go (the person asked for it); a message written
before the end is held with the rest, even when the host hands it over only after it, and so is one
whose steer finds the turn gone (codex lets a turn go before it sends its `turn/completed`, so a
steer answered "no active turn" waits for that end, at most 5 s, before it decides; a turn started
at once would run into the same limit, and its `turn.started` would come before the old turn's
end); a switch starts another adapter, which the host hands what was never taken up. An adapter
started with `StartSpec.Held` (the limited turn, on the account it ran on: a new host, or the
account the chat was on again after a switch that failed, §4.3) holds from the start, so what the
host hands it waits there too, `First` included. What is held runs in the journal's order, the
order the host hands messages over (one at a time under its command lock, each right after its
journal write; a new adapter gets what is owed in the journal's order): the adapter numbers each
message at its first `Send` and keeps the queue in that order, so a steered message a turn ended
without taking up takes its place among the queued ones rather than going ahead of them. A message
whose text is one line starting with `!` runs `thread/shellCommand` as a turn of its own.

**Turns.** A journal turn is a root turn of the chat's thread (ids are the adapter's own, `t_…`, so
that a recovery can continue the same journal turn under another codex turn). Turns codex starts
for a command (compact, review, shell) have no `message_id`. `turn/completed` status → outcome:
`completed`, `interrupted`, `failed` (`usageLimitExceeded` → `limited`, plus `error{rate_limit}`); an
`error` notification with `willRetry` → `notice{retrying}`, without it the turn ends failed if
`turn/completed` does not follow within 30 s. A subagent's turn that fails or is interrupted ends
its group `error` (status `failed`) or `interrupted`, with the turn's error (or the subagent's own
`error` notification) as `content.error` and the group's text; what it left open ends
`interrupted`, and the `subAgentActivity` "completed" codex sends after a failure does not make it
done. `turn.ended.usage` sums the turn's model calls
(`tokenUsage.last`; codex counts the cached and the cache-written input inside the input, the
journal apart: `input` = input − cached − cache-written, `cache_read` = cached, `cache_write` =
cache-written; its output counts the reasoning in, as the journal's does), `context`/`window` from
the last call;
`usage{context, window}` follows each call. `account/rateLimits/updated` → one `rate_limit` per
window that changed: `five_hour` (300 min), `weekly` (10080 min), else `<n>m`; `used` = percent/100.
Cost is not reported by codex (0).

**What codex does by itself** (`goal.go`; shapes verified against the schema of codex-cli
0.165.0). A turn nobody asked for - no message is starting, no command's turn is expected, no
recovery retries one - is one codex started by itself: its assistant message opens with a notice
part `{code, detail}` (chatparts.js `noticePart`) saying why. With an active goal (the `goals`
feature, on by default: the model's `create_goal`/`update_goal`; codex goes on toward it turn
after turn with the prompt "Continue working toward the active thread goal", which the stream does
not carry) that is `{code: "goal"}` "Continuing toward the goal: <objective>" (at the token budget
"Wrapping up the goal at its token budget: …"), else `{code: "self_started"}` "Codex started this
turn by itself." (an inter-agent message that triggers a turn, inferred from the binary, not
seen). The goal itself is `thread/goal/updated {threadId, turnId?, goal: {objective, status,
tokenBudget, tokensUsed, timeUsedSeconds}}` and `thread/goal/cleared {threadId}`: a new objective
or status is a notice - a part in the running turn, else a line - "Goal set: …", "Goal changed",
"Goal paused / blocked / resumed", "Goal complete (12,345 of 50,000 tokens, 4 min): …", "Goal
stopped at the usage limit / at its token budget", "Goal cleared: …" (statuses `active`,
`paused`, `blocked`, `usageLimited`, `budgetLimited`, `complete`); codex says the goal again each
time it counts its tokens, which is no notice, and the snapshot a resumed thread hears first is
kept without one. A rebuild opens a stored turn without a message (and not a compaction, review
or `!` turn) with the `self_started` notice, and turns a stored goal prompt (should codex keep it
as a `userMessage`, inferred) into the goal's opener. Also said: `hook/completed` with status
`blocked`, `failed` or `stopped`, or with a warning, error or stop entry → a notice `{code: "hook"}`
"The <event> hook blocked: <statusMessage>" with the entries and the hook file as detail (in its
turn, under its subagent; a hook of no turn is a line); `mcpServer/startupStatus/updated` `failed`
→ `notice{mcp_servers}` "The MCP server “x” could not start: <error>" or, for `failureReason:
reauthenticationRequired`, "… needs its sign-in again", once per server and wording;
`deprecationNotice {summary, details}` → `notice{deprecation}`; `guardianWarning {message}` and
`configWarning {summary, details}` → `notice{warning}` (as `warning {message}`);
`item/commandExecution/terminalInteraction {itemId, processId, stdin}` → a `tool` part of its own,
done, `{tool: "terminal", summary: "waited for <command>" | "wrote to <command>", process_id,
stdin, terminal_command}`, text = what was written, the command found by its process id among the
turns' `commandExecution` items.

**Parts** (part ids `<message>_p<n>`; text is the streamed text):

| item | kind | state | content |
|---|---|---|---|
| `agentMessage` | `text` | streaming → done | `{phase, delivery, questions}` when any is set (`delivery: "async"` = a code-mode question, WP6) |
| `reasoning` | `reasoning` | streaming → done | – (text = summary, then raw content) |
| `plan` | `plan` | streaming → done | – (text = the plan's markdown) |
| `commandExecution` | `tool` | running → done \| error \| interrupted | `{tool: "command", command, cwd, source, actions, status, exit_code, duration_ms, process_id}`; text = output |
| `fileChange` | `diff` | running → done \| error | `{tool: "file_change", status, changes: [{path, kind: add\|delete\|update, move_path, diff}]}` |
| `turn/diff/updated` | `diff` | running → done (at most 1/s while it changes) | `{tool: "turn_diff", diff}`: the turn's whole unified diff |
| `turn/plan/updated` | `todo` | running | `{explanation, steps: [{step, status}]}` |
| `mcpToolCall` | `tool` | running → … | `{tool: "mcp", server, name, arguments, result, error, status, duration_ms}`; `result` without the base64 of its blocks; each `image` block of a completed call is an `image` part `<call>_img<n>` after it (`{mime, path, size}`, the file under the state dir's `images/`), live and rebuilt alike |
| `dynamicToolCall` | `tool` | running → … | `{tool: "dynamic", namespace, name, arguments, content_items, success, status, duration_ms}` |
| `collabAgentToolCall` | `tool` | running → … | `{tool: "collab", name, prompt, sender, receivers, model, effort, agents, status}` |
| `subAgentActivity` started | `tool` (group) | running while the subagent works, done when idle/completed, interrupted | `{tool: "subagent", thread_id, path, name, model, effort, status}`; every item of that thread (and of its own subagents) is a part with `parent_part_id` = the group |
| `imageView` | `image` | done | `{path}` |
| `imageGeneration` | `image` | running → done \| error (a `failure`, the account's limit) | `{tool: "image_generation", status, path: savedPath, prompt: revisedPrompt, failure}`; the chat draws the file (GET `/api/chats/{id}/parts/{part}/image`, §7) with the prompt under it |
| `sleep` | `tool` | running → done | `{tool: "sleep", summary: "for 2 min", item}` (`durationMs`) |
| `hookPrompt` | `notice` | done | `{code: "hook", detail}`: "A hook added to the conversation: …" (its fragments) |
| `enteredReviewMode` / `exitedReviewMode` | `notice` / `text` | done | `{notice: "review_started"}` / `{review: true}` (text = the review) |
| `contextCompaction` | `notice` | streaming → done | `{notice: "compacted"}` |
| `webSearch`, anything else (`functionCallOutput`) | `tool` | … | `{tool: <item type>, item: <the raw item>}` |

A subagent's parts outlive the turn that spawned it; `tasks{count}` counts subagents at work and
the background terminals a turn left running, which codex announces neither starting nor ending:
after every turn the adapter counts them (`thread/backgroundTerminals/list`) every 2 s while there
are any, and journals the count each time it changes (WP11; the row's hourglass and the unread mark
wait for them, as for Claude Code's background tasks). `Background()` counts both too.
`tasks{agents}` says how many of the count are subagents (Claude Code: the `local_agent`,
`remote_agent` and `local_workflow` entries of `background_tasks_changed`): while there are any the
chat is `busy` - the agent still at work, its ring turning - and only a shell or a monitor left
alone makes it `tasks`, the hourglass.

**Server requests** are answered on goroutines of their own, so a question never holds up the
stream: command, file-change and legacy approvals → accept; `item/permissions/requestApproval` →
the requested permissions, for the session; an MCP elicitation that is a tool-call approval
(`_meta.codex_approval_kind`) → accept; `item/tool/call` for a tool nobody registered →
`success: false`; `currentTime/read` → now; anything else → error + `notice{codex_request}`.
**Hooks:** `codex.RegisterTool(Tool{Name, Spec, Handle})` offers a dynamic tool on every new
thread (codex keeps it with the thread) and routes its `item/tool/call` to `Handle`;
`codex.HandleRequest(method, handler)` replaces a built-in answer. A handler gets a `*codex.Call`
with `Model` (the thread's model, a subagent's own), `PartID` (the part of the item it is about),
`Ask(ctx, payload)` (emits `ask`, blocks until `Answer`, through `agent.Waits`; `ErrAskGone` when
the turn ends, codex withdraws the request (`serverRequest/resolved`) or the app-server goes —
`Answer` reports it gone as soon as the turn's end cancelled it, and as soon as codex has taken a
`turn/interrupt`, which cancels the turn's requests at once), `Defer(payload)` (emits
`ask{via:"message"}`) and `Notice`. An elicitation answer with words the form has no place for is
answered in the form's shape and reported `ErrAskDeferred` (§2, Asks).

**Questions** (`askuser.go`, registered by the package's `init`, so before any `Start`):

| what | asked as | the answer goes back as |
|---|---|---|
| dynamic tool `ask_user` (`item/tool/call`), on every model | `ask{payload, part_id, via: "message"}` of the turn; the tool returns at once `askuser.QueuedText`, and the same question again in the turn `AskedText` without asking twice; a call `askuser.Parse` refuses → `success: false` with what to fix; a subagent thread's → `askuser.SubagentText` | a user message (§4.4) |
| dynamic tools `check_questions`, `withdraw_question` | `StartSpec.Questions` (the host's journal) | their text at once |
| `item/tool/requestUserInput` (Plan mode) | `source: request_user_input`, labels as option ids, `isSecret` → `secret` | `{answers: {<id>: {answers: [labels, own words, "Note: …"]}}}` |
| an agent message with `delivery: "async"` and `questions` (`request_user_input_async`) | `ask{via: "message", source: async_question}` once the item completes; the turn goes on | the next user message |
| `mcpServer/elicitation/request`, mode `form` | `source: elicitation`, one question per field | `{action: accept, content}`, or `decline` when nothing was answered; a URL or device verification → `decline` + `notice{elicitation_declined}` |

**Commands** (`codex.Commands`): `compact` → `thread/compact/start`; `review [base <branch> | commit
<sha> | instructions]` → `review/start`; `plan [off]` → Plan collaboration mode for the turns that
follow (`notice{plan_mode}`); `shell <command>` → `thread/shellCommand`.

**Lost journal** (`Start` with `Rebuild`, §5): the history is written back first from `thread/turns/list` + `thread/items/list` (paginated): per
turn the user messages (`delivered`, the codex `clientId` as `message_id`), `turn.started`, the
assistant message with its items as parts, `turn.ended` (a turn codex died in is `interrupted`),
then `notice{rebuilt}` (also for a thread with no turn yet). Subagent threads are not replayed. `agent.info` carries `codex.Commands`.

**Accounts** (mechanics; WP7 drives them). `codex.PrepareHome(home, <data>/agents/codex)` makes an
account's `CODEX_HOME` with `sessions/` and `archived_sessions/` as relative symlinks into the
shared folder (an account's own sessions are moved in first); a switch is a relaunch with the
other account's environment on the same thread. When a turn fails with `invalid_encrypted_content`
(another account's encrypted reasoning, REBUILD §4.3) the same journal turn goes on: (1)
`codex.StripRollout` copies the rollout under a new thread id (UUIDv7) without `reasoning` and
`compaction` items (also inside a compaction's replacement history) and ending before the refused
turn (codex records a turn's user message before it calls the model), the copy is resumed,
`conversation{new id}` + `notice{codex_reasoning_dropped}`, and the turn's messages are sent again;
(2) if that is refused too, a new thread whose developer instructions carry the visible transcript
(≤ 24 000 bytes, newest kept, cut on a whole character), `conversation` + `notice{codex_handoff}`, messages again; (3) a
third refusal in the same process fails the turn. The original rollout is never rewritten.

**Pin.** `testdata/schema` is the generated schema of codex-cli 0.164.0; `TestPinnedSchema` checks
every method, field, item type and error code the adapter uses against it, and
`TestInstalledCodexSchema` (`SOCRATES_REAL_CODEX=1`) against the installed codex
(`SOCRATES_UPDATE_CODEX_SCHEMA=1` rewrites the pin).

### 5.3 OpenCode (`internal/agent/opencode`)

Registered as `opencode` (imported by `main.go`). Research: research/05
(API), research/06 (layout, spike S3).

**Process.** One `opencode serve --hostname 127.0.0.1 --port 0` per host, started through Spawn in
the workdir; the URL is read from its `listening on` line (`--port 0` tries 4096 first). The binary
is `StartSpec.Binary` (a path, or a name looked up on `StartSpec.Env`'s `PATH`), else
`SOCRATES_OPENCODE_BIN` from `StartSpec.Env`, else `opencode` on that environment's `PATH`. Its
environment is `StartSpec.Env` without `OPENCODE_*`/`XDG_*` (except `OPENCODE_AUTH_CONTENT`), plus
the layout, `OPENCODE_SERVER_USERNAME/PASSWORD` (32 random bytes per process),
`OPENCODE_CONFIG_CONTENT` (share disabled, autoupdate off, `permission`: `external_directory`,
`doom_loop`, `read` allow and `question` deny over OpenCode's own `"*": allow` — no `"*"` of ours,
which would also lift plan mode's edit deny — `agent.title.disable`, so OpenCode never names a
session with a model call of its own on the chat's provider (a chat's name comes from Socrates' title
model on OpenRouter only; verified against 1.19.5: without the agent the naming request is not made
and the session keeps OpenCode's placeholder title), plus `mcp`: ask_user's server, below, the folder's
MCP servers (`local` with the command and its arguments, `remote` for http and SSE) and
`{enabled: false}` for every server an `opencode.json[c]` or `.opencode/opencode.json[c]` of the
workdir or a folder above it defines, since OpenCode merges this config into those key by key
(verified against 1.19.4)),
`OPENCODE_DISABLE_AUTOUPDATE`, `OPENCODE_DISABLE_MODELS_FETCH`, `OPENCODE_DISABLE_EXTERNAL_SKILLS`.
Park and Stop: abort if a turn runs, SIGTERM to the process group, SIGKILL after 5 s.

**Layout** (`opencode.Layout`, `NewLayout(dataDir)`): `<data>/agents/opencode/opencode.db`
(`OPENCODE_DB` of every process), shared `snapshot/ storage/ tool-output/ plans/ worktree/ repos/
config/ cache/`, and per account `accounts/<acct>/` as `XDG_DATA_HOME` (its `opencode/auth.json`,
the shared folders linked in by relative symlinks) with `state/` as `XDG_STATE_HOME`. The tools a
chat runs inherit these; the backup leaves out `cache/`, and of an account's folder takes only
`opencode/` and `state/opencode/` (`paths.BackedUpOnly`).
`PrepareAccount(acct)` makes it (idempotent; every start calls it, WP7 calls it on creating an
account). `Migrate` runs `opencode db "select 1"` through Spawn once per binary build (stamp
`migrated`, under `migrate.lock`) before any serve. `StartSpec.Account` empty is `default`.

**Session.** New: `POST /session`. Resume: `GET /session/{id}`; 404 (or a malformed id) wraps
`ErrConversationNotFound`. On resume, an assistant message that never completed (a dead process)
has its running tool parts and itself written as `interrupted`, once (`agent/opencode.json` keeps
which); its text and reasoning stay as the journal streamed them (OpenCode stores a part's text only
when the part ends), and the host's recovery interrupts them. `Rebuild` reads the whole history
from `GET /session/{id}/message` (and the task children's: each task part gets what its subagent
did while it ran), and writes the `conversation` after it,
so that a host that dies while it reads leaves a journal the next host rebuilds again. A rebuilt
turn's outcome is only what OpenCode stored: a turn that failed (an invalid credential) or hit a
limit ("Free limit reached") is said by OpenCode as a session event and kept nowhere on its
message, so a rebuild reads the one that never completed as interrupted and the one that completed
with nothing as completed (measured on 1.19.4 against a real session).

**Turns.** A message is posted with `prompt_async` and a message id of OpenCode's own form chosen by
the adapter (`msg_` + 48-bit ms×4096+counter + 14 base-62), kept in `agent/opencode.json` (journal
id → OpenCode id) so that revert/fork can name it and a message the previous host already handed
over is recognised (`delivered` without a second turn). `delivered` + `turn.started` when the post
is accepted; one turn per user message. OpenCode answers a step at a time, an assistant message
per model call; the steps in a row that answer the same user message are **one** assistant
`message`, the first step's id (`answers`, live, on resume and in a rebuild alike), which streams
until `turn.ended` closes it, as a turn of the other agents does: the chat folds the turn's work
behind one line. A step that answers another user message (after a compaction) starts an answer of
its own. A journal written before this has a message per step, and keeps it. `turn.ended`'s usage
and cost add up the turn's steps and its subagents' (OpenCode keeps those with the child session),
live and in a rebuild. **While a turn runs,
messages wait in the adapter (`queued`) and go one by one after `session.idle`** (DEVIATIONS).
A `!line` is `POST /shell`. Turn outcome: `limited` (a `retry` status with `action.reason`, which is
then aborted, or a 429), else `interrupted` (`MessageAbortedError`), else `failed` (any other error;
`error{code: auth}` for 401/ProviderAuthError with "sign in again"), else `completed`. The
`session.error` OpenCode 1.19.4 repeats after a failed turn's `session.idle` (the rejected prompt,
with a stack trace) is dropped: the turn's error and end said it. It comes after the idle posted
the next queued message, and may come once that message's turn began, so it is known by what it
says (`UnknownError` "`<name>: <the turn's error>\n    at …`"), not by whether a turn runs. Other
retries: `notice{retry}` per attempt. `permission.asked` → replied `always` + `notice{permission_allowed}`.
`question.asked` (OpenCode's own tool, denied, should one still arrive) → `ask{ask_id:
"ask_<que id>", source: question}`, answered by `POST /question/{id}/reply` with one list of labels
per question (`askuser.OpenCodeAnswers`); `question.replied`/`question.rejected`, a reply OpenCode
refuses and a process started since make it `ErrAskGone`; one it cannot read is rejected +
`notice{question_rejected}`. After `/event` drops, it is reopened and caught up from
`GET …/message` (the session's, and its subagents' since this process started or resumed them),
`GET /permission` (each still pending is answered `always`), `GET /question` (a question asked
meanwhile is asked then; each question is asked once, however often the event and the list bring
it) and `/session/status`. A catch-up never takes a part back from its end, and never replaces
streamed text with the shorter text OpenCode stored; a part always ends with the part whole,
never a delta.

**ask_user.** The config's `mcp.socrates = {type: "local", command: StartSpec.AskCommand, timeout:
86400000}`: the host's `<socrates> mcp-ask --socket <its socket>` (`agenthost.MCPAskMain`, the same
binary; empty outside a host, and then there is no such server). OpenCode starts it with the serve
and does the handshake (protocol 2025-11-25, verified against 1.19.4); the model knows the tool as
`socrates_ask_user`, and the server's `instructions` (the guidance) go into the system prompt.
`mcp-ask` serves `askuser.MCP` on stdio (`serverInfo.version` is the Socrates version): a bad call
goes back to the model; a good one opens a connection to the host (`hello{proto: 2, since:
NoEvents}`, then the `ask` op, §4.3) and waits for its `answer` frame, sending
`notifications/progress` every 30 s for a call with a progress token (each resets OpenCode's
timeout; none after the call's response); `notifications/cancelled` (an abort; each request's
context is registered by JSON-RPC id before the next line is read, so a cancel right behind its
call finds it) or the end of its stdin closes the connection, and the ask is answered as a message
from then on. The adapter itself never
sees an ask_user answer: the host routes it (§4.4).

**Parts and content** (exported types in `convert.go`):

| OpenCode part | kind | text | content |
|---|---|---|---|
| `text`, `reasoning` (not synthetic) | `text`, `reasoning` | the text (deltas) | – |
| `tool` | `tool` | output (bash streams `metadata.output`), or the error | `ToolContent{tool, call_id, title, input, error, started_at, ended_at, duration_ms, exit, session_id, agent}` |
| a completed `tool`'s image `state.attachments` (an MCP tool's image, a `data:` URL) | `image`, `<tool part>_img<n>`, `parent_part_id` = the call | – | `{mime, path, size}`: the file under the state dir's `images/`, live and rebuilt alike |
| `tool` todowrite | `todo` | – | `TodoContent{todos:[{content, status, priority}]}` |
| completed edit / apply_patch / write of a new file | `diff`: the tool part itself becomes it, one row as Claude's Edit (journals from before have a `tool` part and a `diff` `<tool part>-diff` beside it) | the output | `EditContent{` the `ToolContent` `, title (the files), path (the file, when one), files:[{path, patch, additions, deletions, status}]}` |
| `patch` of the chat's own step (below) | `diff`, id the patch part's | – | `DiffContent{tool: "changes", title, files}`: the step's files no edit call of the turn showed |
| `file` | `image` / `file` | – | `FileContent{mime, filename, url (file:// only)}` |
| a task child session's parts | as above | | with `parent_part_id` = the task part running it (the newest to name the child: a task with `task_id` resumes an earlier task's) |
| a child session's `session.error` / `retry` status | `notice`, id `<task part>-error` (state `error`) / `<task part>-retry` | "The subagent failed: …" / "The subagent's call is retried (attempt n): …" | `{code: "error"}` / `{code: "retry"}`; inside the task part, the newest word replacing the one before (an abort is the turn's) |

**What a shell command changed.** OpenCode snapshots the worktree around every step and ends a step
that changed files with a `patch` part `{hash, files}`: the absolute path of every file the step
changed, by an edit call or a shell command alike. Right after it, it stores the turn's diff so far
(first snapshot to the step's last) in the user message's `summary.diffs` (`{file (worktree-relative),
patch, additions, deletions, status}`, what `GET /session/{id}/diff?messageID=` lists) and sends
that message as `message.updated` (read from 1.19.5's source, `SessionProcessor` at step-finish and
`SessionSummary.summarize`; `session.diff` always carries `[]`). The adapter holds a patch part of
the running turn's own steps until a summary comes (or the turn ends) and writes the step's files
that no edit call of the turn (or of its subagents) showed, each with its newest diff from the
summaries of the turn's user messages: its own, or the one its steps answer (a compaction's, the
one an adopted turn took up). No file is dropped: one no summary has a diff for is named without
lines, and its part is written again when a later summary brings them, one that comes after
`session.idle` included (the turn that ended last still takes it). Files are compared by their
whole path: a summary's names are joined with the worktree, an edit call's relative ones with the
folder OpenCode works in (the assistant message's `path.root` and `path.cwd`, verified against
1.19.5; the workdir until one names them), and only the edit calls of the turn's own messages
count, not those a catch-up reads back from earlier turns. A file is shown as the workdir sees it.
A subagent's patch parts are left out: the step of the task that ran it has the same files. A
rebuild does the same with the stored summaries and the workdir. `POST /shell` (a `!line`) takes no
snapshot, so what it changes is not shown as a diff.

**What OpenCode says only to its TUI.** `GET /mcp` (`{name: {status: connected | disabled | failed
{error} | needs_auth | needs_client_registration {error}}}`, verified against 1.19.5; it answers once
OpenCode has tried every server, as `GET /command` does, up to its 30 s timeout for one that never
answers) is read after every process start and catch-up and on `mcp.tools.changed` (what a server
whose connection closed publishes), one read at a time, a burst of asks while one runs making one
more after it: every server failed or waiting for a sign-in is a line of a
`notice{mcp_servers}`, written when the lines change (`disabled` is not one: the config turns off a
folder's own `opencode.json` servers). `tui.toast.show` (`{title, message, variant, duration}`,
verified) of variant `warning` or `error` is a `notice{toast}` "title: message", once per text for
the adapter's life; one whose title names MCP ("MCP Authentication Required") reads `GET /mcp`
instead, whose notice says it.

**Commands** (`Command(name, args)`): `compact` (`/summarize`, a turn), `shell <cmd>`, `agent
<name>` - build, plan or any other primary agent `GET /agent` lists (not a subagent, not a hidden
one; the palette's `args` name them) - (for every following prompt, kept across hosts;
`notice{agent}`), `revert <message>`
(`notice{reverted, message_id}`), `unrevert` (`notice{unreverted}`), `fork [<message>]`
(`notice{forked, conversation_id}` — a new chat made with it as its `cli_session_id` resumes it,
its history rebuilt), and any name from `GET /command` (a turn whose user message is `/name args`). `agent.info`
(`{agent, version, commands}`) lists `compact`, `shell`, `agent` and OpenCode's commands (`hints`
as `args`, `$ARGUMENTS` shown as `<arguments>` and `$1` as `<arg1>`; one named like a command the
adapter handles itself is left out) at start. `SetModel`: `provider/model`
and the effort as `variant`, both sent with every prompt.

**Account switch** (mechanics for WP7): `(*opencode.Adapter).SwitchAccount(ctx, account, env)`
interrupts a running turn and waits for it (30 s, then the stop ends it as `interrupted`), stops the
process, and starts one for the other account's data home and `env` on the same session; the queue
holds meanwhile, so queued messages and those sent during the switch run on the new account. When the
new process does not come up, the adapter reports `Exited` and refuses further sends (the host records
the failure; the next host resumes and re-sends what is undelivered). The caller journals
`account.switched`. API-key
accounts may pass `OPENCODE_AUTH_CONTENT` in `env`; OAuth accounts keep `auth.json` in their data
home (research/06 §3.2). After a `limited` turn the adapter **holds** its queue: the messages
queued behind it are not posted into the account at its limit, until `SwitchAccount` (they run on
the new account) or a `Send` of a message the person wrote after that turn's end (the person asked
for it; `Outgoing.AfterTurn` names the limited turn) lets it go, and the held messages run first.
The journal's order decides, not when `Send` comes: the host journals a message before it hands it
over, and the limit can end the turn in between, so a message whose `AfterTurn` is any other turn
was written while the limited turn ran (or before) and is held with the rest. A new adapter on the
limited account - a host that died while holding is followed by one on the same account, which any
command brings up - gets the limited turn as `StartSpec.Held` (§4.3) and holds from the start, so
what boot hands it waits again. A switch that fails ends this adapter (above), and the host after
it starts on the account switched to, where nothing is held.

### 5.4 Antigravity (`internal/agent/antigravity`)

Registered as `antigravity` (imported by `main.go`). Research: research/10 (agy 1.5.22, the
protocol and the terms of service); launch policy: HARNESS-POLICY.md "Antigravity".

**Process.** One `agy acp --gemini-dir <home>/.gemini --dangerously-skip-permissions` per host,
started through Spawn in the workdir, speaking ACP (JSON-RPC 2.0, a line per message) on its
stdio (`rpc.go`; stderr's last 16 KB are kept for an exit's words). `<home>` is the account's
folder, `SOCRATES_ANTIGRAVITY_HOME` in `StartSpec.Env` (`antigravity.HomeEnv`). The binary is
`StartSpec.Binary`, else `SOCRATES_ANTIGRAVITY_BIN`, else `agy` on the environment's `PATH`. Its
environment is `processEnv` (HARNESS-POLICY). `initialize` names the client `socrates`, with no
fs or terminal capability (agy works on the disk itself) and with form elicitation; an API-key
account then sends `authenticate` with the key from `SOCRATES_GEMINI_API_KEY`.

**Sessions.** A new chat: `session/new` with the chat's MCP servers and the appended system prompt
(`session.go` `systemPrompt`), then the model and effort through `session/set_config_option`
(`model`, `thought_level`; a model agy does not offer is a notice, not a failure). A resume:
`session/resume` (no replay), else `session/load` with the replay dropped. agy's resume does not
say whether a session exists, its load does (-32002), and that is `ErrConversationNotFound`. A
rebuild (`StartSpec.Rebuild`) loads and turns the replay into history (`replay.go`): whole parts,
every turn closed, then `notice{rebuilt}`. What the adapter keeps between hosts is
`<state>/antigravity.json` (session, model, effort, mode).

**Turns.** One `session/prompt` at a time. A message sent meanwhile waits in the adapter's queue
(`message.state{queued}`, withdrawable) and is prompted when the turn ends. After a limited turn
the queue is held until the person sends again or `StartSpec.Held` says (as Codex and OpenCode).
Updates become parts:

- `agent_message_chunk` and `agent_thought_chunk` become text and reasoning with deltas;
- `tool_call` / `_update` become a tool part, with agy's `name` and `args`, the command line of
  `run_command`, its output and exit code. The output is what the command printed: agy's header
  (`Created At`, `Completed At`, `Command exited with code N.`, `Command output:`) and
  "No output from the command." are dropped (`commandOutput`). A raw result that is only that
  output is not kept a second time. A call agy reports `failed` after an interrupt was cut short:
  it ends `interrupted`. A `diff` becomes a diff part with a unified patch (`diff.go`, Myers;
  checked against patch(1));
- `update_steps` and ACP's `plan` become the turn's task list (`<answer>_plan`), a `done` part as
  Claude Code's is (its items say what is open);
- `usage_update` becomes the context and its window, and `current_mode_update` a notice.

The prompt's `usage` is the turn's: input without the cache, output with the thinking, the
thinking as reasoning, and the cache read and write. `stopReason` gives the outcome (`cancelled`
interrupted; `refusal`, `max_tokens`, `max_turn_requests` failed). An error agy writes into the
answer (`⚠ agent executor error: …`, research/10 §6) is taken out of the text and fails the turn.
An RPC error does the same. A limit (`RESOURCE_EXHAUSTED`, quota, 429) is `limited` with
`resets_at` read from "reset after …". A refused sign-in or key (401, "API key not valid") also
emits `error{auth}`. Interrupt sends `session/cancel` and ends the turn itself after 15 s
if agy does not. agy's own open questions of the turn are answered "cancel" at once, since they
hold the prompt. A prompt still unanswered `cancelWait` after that means agy is stuck: it is
killed, and the host starts it again.

**Questions.** `ask_user` and the chat tools come through Socrates' MCP server `socrates mcp-ask`
(stdio, `spec.AskCommand` plus the chat tools' environment). agy names them
`mcp_socrates_<tool>`, which is what the system prompt calls them, since agy ignores an MCP
server's instructions. agy's own `ask_question` arrives as `elicitation/create`. It becomes an
ask (`askuser.FromElicitation`, `qN_other` folded into `qN` as the answer in one's own words),
waited for like any blocking question. The answer goes back as the form's values, and words of
one's own go into `qN_other`. A `session/request_permission` is allowed at once
(`allow_always`) with a notice.

**Commands.** A command is a turn without a user message: the host journals its command line. Its
answer message is made only when the command says something, so a silent one leaves no empty
answer. `compact` sends `/compact`, which agy does without a word: a completed one emits
`notice{compacted}`. `mode <id>` switches agy's mode (default, accept-edits,
plan). agy's own commands from `available_commands_update` are in the palette and are sent as
`/<name> <args>`. `agent.info` carries the CLI's version, the palette, the mode and the plan
(`_meta.antigravity.tier`, e.g. "Google AI Pro"). The plan also goes as `account.plan`, which the
server keeps with the account.

**Park and stop.** Park closes stdin, then SIGTERM, then SIGKILL after a grace period. Stop and
Release kill the process group. agy's exit is seen even when something it started still holds
its output: stdout is a pipe of the adapter's own, closed `drainWait` after the exit. A crash
leaves the messages queued in the adapter queued, not delivered, and the adapter the host starts
next sends them. An exit before Start succeeded is only Start's error, not an `Exited`.

**Tests.** `adapter_test.go` against `e2e/fakebin/fakeagy` (an ACP server with scripts per
message: /tool, /sleepcmd, /edit, /ask, /question, /permission, /plan, /limit, /quota, /badkey,
/auth, /crash …, conversations kept as agy keeps them). The server's `antigravity_test.go` and the
rebuild test run it through a real host. `TestLiveAntigravity` and `TestLiveAntigravitySwitch`
(`SOCRATES_REAL_AGY=1`) run the real agy on real accounts. The agent host's live question and
task tests take `SOCRATES_LIVE_HARNESS=antigravity`.

## 6. Lifecycle

**Launch** (server, `agenthost.Launcher.Launch`): writes `host.json`, then starts
`<socrates> agent-host --data <data> --chat <id>` with stdout/stderr on `host.log`, `Setsid`, and
the environment minus `NOTIFY_SOCKET`/`INVOCATION_ID`/`WATCHDOG_*`. Under systemd
(`ServiceScope()`: `INVOCATION_ID` set and parent PID 1, as termux decides for tmux) it is
`systemd-run --scope --quiet --collect --unit=socrates-agents-<id> --description=… -p
OOMPolicy=continue`, with termux's fallbacks (no OOMPolicy if refused; `-<unix>` suffix if the name
is refused). `Reap`/`Stop` stop exactly `<unit>.scope` and `<unit>-<digits>.scope`, never a
prefix match that could be another chat's. The launcher returns once the socket accepts, or fails with the tail of `host.log`.

**Host start:** take `host.lock` (wait ≤ 1 s, else exit 0: another host runs) → read the spec →
open the journal → **recover**: every part
still `running`/`streaming` (a turn's, or a subagent or workflow group that outlived its turn) gets
a `part{interrupted}`, a turn still open in the journal is closed with `turn.ended{interrupted}`,
and `notice{resumed}` says so; open asks are left open (a question survives everything, REBUILD
§5.3: its answer, whenever it comes, reaches the agent as a message, §4.4) → listen → boot (holding the command lock, taken
before the socket accepts anything, so nothing new reaches the agent first and a command sent the moment the socket accepts
waits for the agent instead of finding none — a `not_running` the server would keep for the next host): `process{starting}`, `Adapter.Start` with `ResumeID =` the
journal's conversation id — or, when the journal names none, the spec's `conversation` (the journal
was lost, or the chat was made from an existing conversation such as a fork), with
`StartSpec.Rebuild` set when the journal has no message at all (§5) — (`First` = the first
undelivered message when there is no conversation yet), `StartSpec.DataDir` = the data folder,
`StartSpec.AskCommand` = `<this binary> mcp-ask --socket <the host's socket>` (§5.3), `process{ready}`, re-send undelivered messages, deliver unsent answers as messages (`StartSpec.Held`
= the journal's last turn when it was `limited` on the spec's `account` and nothing ran since, §4.3:
what the host before held stays held; a command other than a message that brings the host up
does not let it go). A start
that fails journals `process{failed, detail}` and the host exits 2 s later. A start that fails
with an error wrapping `agent.ErrConversationNotFound` (the CLI does not know the conversation to
resume) is retried once as a new conversation (no rebuild) with `notice{conversation_lost}`: the history stays in
the journal, the model's context starts over.

**Idle and parking:** idle = adapter up, no turn, `Background() == 0`, and no user message the
agent has not taken up (one acknowledged a moment ago is still on its way in). A call that waits on
the person is always inside a running turn (or a background task, which `Background()` counts) —
a local tool's (`ask` op) too, whose call does not outlive its turn — so that is what keeps a host
while a question is being waited on. An open ask **outside** a running turn does not: its call is gone (the turn was
interrupted, or the host before this one died) or never waited (`via: "message"`), so its answer
goes to the agent as a message whenever it comes, through whichever host is up then (WP6; the WP2
review found that such an ask kept its host alive for ever). After
`park_after_ms` (setting `chats.park_after_minutes`, default 20) of idle with no event or command
while nothing is scheduled (an `agent.Scheduler` adapter's `Scheduled() > 0`: a wakeup or a cron job
lives in the CLI process and would be lost), or as soon as idle after a `park` command, scheduled or
not (a chat filed as done): `Adapter.Park` (graceful), the leftovers closed (below),
`process{parked}`, then the
host closes its socket, lets connected clients read to the end (≤ 2 s) and exits. The next command
launches a new host, which resumes the conversation: resume after idle, after an update and after a
reboot are one code path.

**CLI exits on its own** (`Emitter.Exited`): `turn.ended{failed}` if a turn ran, the leftovers
closed, `process{failed}`, host exits. The next command resumes.

**Quiet turns** (`watch.go`). Every event and delta the adapter emits is a sign of life. Every
5 s (shorter on a test's clock) the host looks at the running turn; a turn that waits on the
person (its open ask) is rightly silent, and its clock starts again when it is answered.

- Quiet for 5 min (`quietAfter`): `quiet{turn_id, since: <last sign>}`; the agent's next sign
  journals `quiet{turn_id}` before it. The chat's dock says "Nothing from the agent since 14:03 (7
  min). It may be stuck." with Stop, and Home's line starts "Quiet:".
- Quiet beyond the adapter's `agent.QuietLimiter.QuietLimit()` (Claude Code: 30 min; Codex and
  OpenCode have none and are only watched): `notice{unresponsive}` and `Adapter.Interrupt`, as a
  command of the host's own - not journaled as one, so the turn's end is news as any other.
- A Stop - an `interrupt` command, or the watch's - after which the turn still runs 30 s later
  (`stopWait`): the CLI is killed (before the command lock is taken: a command stuck on the CLI
  holds it and lets go once the CLI is gone), the turn closed `interrupted` with why, the leftovers
  closed, `notice{unresponsive}` and `process{exited, detail: unresponsive}` journaled, and a new
  adapter started on the same account and conversation (`process{ready}`), handed what the old one
  had not taken up. A start that fails ends the host with `process{failed}`.

So no turn stays busy for ever: a Stop always ends it within 30 s. The browser says a Stop that has
not acted after 5 s ("Stopping… If it has not by 14:03:42, it is ended and started again") from the
`command{interrupt}`'s time. `host.json`'s `watch` (`quiet_after_ms`, `stop_wait_ms`,
`quiet_limit_ms`) overrides the clock for tests; the server fills it from
`SOCRATES_CHAT_WATCH_MS` = `quiet,stop,limit` (the browser suite's), and leaves it out otherwise.

**Leftovers.** Background work is the CLI process's own. Whenever the host sees that process go
(park, `stop`, an exit of its own, the old process of an account switch) and at recover, it closes
what the journal still shows open: every part still `running`/`streaming` gets `part{interrupted}`
(a running status in its content becomes `killed`), and `tasks{count: 0}` when the journal still
counts tasks. A switch that ended background work this way says so (`notice{background_stopped}`).
The adapters close what they know of themselves first; this is for what they could not close (a dead
host, an adapter that missed an end). The projection, and the browser's fold, count no task after
`process{starting|parked|exited|failed}` either, so no task count outlives its process.

**Dead host** (server): dial fails **and** `host.lock` is free (the kernel releases it however the
host died — no PID guessing) → `Launcher.Reap`: stop the chat's scope(s), which ends tool processes
that escaped the parent-death signal, and remove the stale socket → if the projection had a turn
running, `NoteResume` on the row → launch. `Reap` refuses (`ErrAlive`) while the lock is held:
the scope of a live host is never stopped. A host that holds the lock but does not answer is
retried with backoff (200 ms → 5 s), never replaced.

**Server side** (`chatHub`, one `chatPeer` per chat):

- At start, every chat is known by its **brief** (`summary.json`) when the journal still ends at
  the brief's seq (`agent.LastSeq`, read from the file's end), and its journal is read and folded
  only otherwise (and the brief written); its activity is reported, and a pump started for every
  chat whose host is alive or that needs one (turn running, or outbox non-empty). The resume point
  is the brief's seq. The history - feed and projection - is read when something needs it (a
  stream, a command, the pump, `GET /api/chats/{id}`, the namer, Status, the judge) and let go
  (brief kept) once nothing has used it for ten minutes; a closing server keeps the brief of every
  chat it holds. Measured on 300 chats of 200 turns: folding every journal took 4.2 s and 535 MB
  of heap; starting from the briefs 137 ms and 0.7 MB.
- A chat whose journal is empty while its row knows a conversation (its folder was lost, or a backup
  restored without it) gets a host when its stream is opened, which rebuilds the history from the
  CLI's transcript (`host.json` carries the conversation); not at start, so a restore of many such
  chats starts no agent for each. The turns it writes back are not news: the server tells the
  detector the chat's activity once the history is in (its `notice{rebuilt|history_unavailable}`,
  or the agent up without one), so they ring no chime and get no push, unread mark or verdict.
- The pump connects (launching/recovering), resends the whole outbox in order, applies frames
  (events only forward: seq ≤ last is ignored, a gap is logged), and reconnects whenever the host
  is still alive, because a host can start a turn or report a task on its own. It stops when the
  host is gone and nothing is pending — or after a host whose agent failed to start, so a broken CLI
  is retried once per user action, not in a loop. A host is launched only for work (a turn the
  journal says runs, or the outbox) or for a new chat's warm start, never just because the pump
  runs.
- **Outbox** (`chat_outbox`, keyed by chat and `client_id`): written before a command is sent,
  deleted on ack or on an `err`, except a `send` or `answer` refused with `not_running`/`stopping`,
  which waits for the next host (an interrupt or a model change refused that way is dropped). Exactly-once = durable outbox + resend on every connect +
  host dedupe from the journal. The remaining window (host dies between journaling a message and
  writing it to the CLI) is closed by re-delivering every message still `pending` to the next
  host; for Claude, the replay echo is the receipt (WP3).
- Filing a chat as done sends `park`; deleting it sends `stop`, stops its scope, clears its outbox
  and removes `chats/<id>/`.

## 7. Browser API

All behind the login, same-origin checks as every route. `client_id` is the browser's idempotency
key (the existing `Outbox` in `net.js`).

| Route | Body | Answers |
|---|---|---|
| `POST /api/chats` | `client_id`, `harness`, `model`, `effort`, `workdir_mode`, `workdir`, `title`, `ultracode` (Claude Code only; dropped for any other agent), `account`?, `auto_switch`?, `message`?{`client_id`,`text`,`attachments`} | 201 `{session, chat: <summary>, message?}`; 200 the same for a repeated `client_id`; 400 for a harness without an adapter, or an account of another agent. No `account`: the recommended one when the host launches (§11). No `model`: the agent's default model and effort from Admin (`harnesses.<id>.default_model`/`default_effort`), which a prepared chat started without one gets too, and which the catalogue's agents carry as `default_model`/`default_effort` for the sheet (WP11). The host is launched at once |
| `GET /api/chats/{id}` | – | `{session, chat: <summary>, asks: [open asks], host_error?}`; `?history=1` adds `messages` (the whole projection) |
| `POST /api/chats/{id}/messages` | `client_id`, `text`, `attachments` | 200 `{client_id, seq, dup}`; 202 `{client_id, queued: true}` when the host has not acked within 10 s (a host still starting holds commands until its agent is up; it will receive it once) |
| `POST /api/chats/{id}/interrupt` | `client_id` | as messages; 200 `{idle: true}` when nothing runs and no host is up |
| `POST /api/chats/{id}/tasks/{task}/stop` | `client_id` | `stop_task` (§4.3), as messages; 200 `{idle: true}` when no host is up (its tasks went with it) |
| `POST /api/chats/{id}/messages/{message}/withdraw` | `client_id` | `withdraw` (§4.3), as messages, with `withdrawn` in the 200: false is a message the agent has taken up already. A message no longer `pending` or `queued` is answered from the journal without a host; 404 for a message that is not the person's in this chat; 409 `{code: unsupported}` for a host of a protocol before 4, and 409 `{code: not_running}` when no host is connected (the host that starts hands every undelivered message to the agent before it reads a command, so a withdraw sent to it would come too late). The page offers no Withdraw for an answer sent as a message (its question counts as answered) nor for a message Codex was steered with |
| `POST /api/chats/{id}/asks/{ask}/answer` | `client_id`, `answer` (any JSON), `device` | the files an answer names (`attachments`, its own and each question's) must be paths the attachments route handed out for this chat, else 400, and are written back as the files say (`checkAnswerFiles`); 200 / 202 as messages; **409 `{answered_elsewhere: true, by_device}`** when another device answered; 404 for an unknown ask |
| `POST /api/chats/{id}/model` | `client_id`, `model`, `effort` | as messages (a `set_model` command) |
| `POST /api/chats/{id}/command` | `client_id`, `name`, `args` | as messages; 409 `{code: "unsupported"}` for a command the agent does not have |
| `POST /api/chats/{id}/account` | `client_id`, `account`, `when`? (`now`\|`after_turn`), `continue`? | as messages (a `switch_account` command, §4.3); 409 for an account of another agent or one not signed in, 404 for none |
| `PUT /api/chats/{id}/auto-switch` | `on` | `{session}`: the chat's switch at a limit (§11), kept in the row's options |
| `/api/accounts…` | §11 | the accounts |
| `POST /api/chats/{id}/attachments` | multipart, one or more `file` parts | `{files: [attachment]}`: stored under `chats/<id>/attachments/` (a copy in the working directory's uploads); a message may only name paths this route handed out, else 400 |
| `POST /api/chats/{id}/options` | `ultracode` | the row's options changed (400 for Ultracode on another agent), and the agent parked as soon as it is idle so the next message resumes with them; `{session}` |
| `POST /api/sessions/{id}/status`, `…/title` | – | the spoken Status and naming again; for a chat read from its journal (§3) |
| `GET`/`PUT /api/sessions/{id}/draft` | `text`, `base_rev` | the composer's draft, with PreStart's revision rule (409 `{conflict, text, rev}` when another device saved first); a prepared chat's draft is its first message |
| `GET /api/chats/{id}/stream` | WebSocket | below |
| `GET /api/chats/{id}/events` | `since`, `limit`?, `lite`? (query) | the stream's slower path, below: `{chat, last_seq, base, now, events, seq, more}`; 400 for a `since` or `limit` that is not a whole number (`since` ≥ 0, `limit` ≥ 1), 404 for a chat that is not there |
| `PUT /api/sessions/{id}/workdir` | `workdir` (a folder that exists) | 200 `{session}`; 400 for a folder that is not there or not allowed; 409 while a turn runs. A host that is up is sent `park`, not `stop`: a turn that started a moment ago, which the server has not heard of yet, finishes in the old folder, and the next message starts the agent in the new one (REBUILD §6.2: a restored chat whose folder is missing) |

Sending a message clears the chat's unread mark (as typing at a terminal does), and picks a chat
filed Done up again (filed in progress, as "Pick it up again" does a terminal): left done, the
sweep would put its agent to rest while it works and delete the chat once its day was up (WP11).
Chats appear in
`GET /api/sessions` and the event stream like every session, with `kind: "chat"` and their
`activity`, and `workdir_missing` when their folder is not on this machine.

**Stream** (`socrates.chat.v1`): the same per-login handshake ceiling as `/api/stream`, origin
check, compression. Client's first frame within 10 s: `{"t":"hello","since":<seq>}` (else closed
1008). Server: `{"t":"hello","chat":<summary>,"last_seq","base","now"}`, then `ev` frames for every event
after `since`, then `{"t":"synced","seq"}` once the replay is through, then live `ev` and `delta`
frames (same shapes as §4.2). `{"t":"ping","id"}` → `{"t":"pong","id"}` after every event published
before it; `{"t":"tick","now"}` every 15 s; server pings, two misses close. Close **4401** when the
login is gone (checked every tick and on sign-out/password change), 1001 when the server stops.
Opening the stream of a chat whose host died with a turn running starts the recovery.

Every batch is sent **compacted** (`agent.Compact`): of each part one `part` event where it first
appears, carrying its last state and, in `updated_at`, when it was last replaced (split at turns
that end other than completed), and without the values a later event sets again (`rate_limit` per
window, `tasks`, `usage`, `agent.info`). Seqs keep their order with gaps; folded on top of anything,
a compacted run gives what the whole run gives, so `synced.seq` is what the browser holds. A hello
with `"lite":true` also gets its replay **light** (`agent.Lighten`): a tool part of 2 KiB or more
without its output and with only what its row shows (`lite`), and finished parts nested in another,
made after `since`, held back - the parent says how many (`held`); never a running part, one a
question names, or anything above them. What is live after `synced` goes whole. `GET
/api/chats/{id}/parts/{part}` → `{seq, part, children}` is a part whole and its own light (each with
`held`), as of `seq`, which the browser folds in (`chatfold.js fill`) when the part is opened,
hovered or, for the groups of the last answers, idle. `GET /api/chats/{id}/parts/{part}/image` is
the file an `image` part names (`content.path`, absolute, the adapter's), when its bytes are an
image (sniffed; never an SVG), up to 32 MiB, `nosniff`: the chat draws image parts with it
(chatparts.js `imageHtml`); anything else is 404, or 415 for a file that is not an image. Two more
routes serve images the same way (`serveImage`): `GET /api/chats/{id}/attachments/{name}`, a file a
message carries, by the name the upload route gave it in `chats/<id>/attachments/` (the bubble and
the outbox draw an attached image small with it), and `GET /api/chats/{id}/image?path=<path>`, an
image the agent showed in its text as a Markdown image of a file on this machine (absolute, or
relative to the chat's folder), served only when a text part of the chat, or any text of a question
it asked (an ask's payload: context, steps, sections, an option's details, a plan), has that path in
it as asked for (`Projection.AgentNames`) - never any file a browser names (md.js `chatImages` draws
a finished text's local images with it, and the question dialog and the plan card theirs; the agent
is told how in `agent.DocsGuidance`). Every image of a chat is drawn small (`.so-thumb`) and opens in
the lightbox (lightbox.js, on Z-Dash's `DS.lightbox`), which goes through all of them - the chat's, a
question's, a test run's - with thumbnails, the arrow keys and swipe, and zooms and pans on every
device: a click or a double tap (to the image's own pixels, and back), a pinch, Ctrl with the wheel,
the buttons and `+` `-` `0`; zoomed, a drag, the wheel or two fingers on a trackpad move the image. A
tall image (a full-page screenshot, Z-Dash 3.2) fits the width, opens at its top and moves up and down
the same way without a zoom. Its bar links to the image on its own (Z-Dash 3.1 `original`). A hello with `"batch":true` gets a replay
of more than one event as `{"t":"evs","evs":[…]}` frames of about 256 KiB: a browser handles a
frame per task, and a thousand of them cost it more than the events did.

**Polling** (`GET /api/chats/{id}/events?since=<seq>`) is the stream's slower path, for a browser
whose WebSocket does not get through - a proxy that refuses the upgrade, a device whose sockets
stay down while its plain requests work. The answer is the stream's hello (`chat`,
`last_seq`, `base`, `now`) with the events after `since`, compacted as a replay is (and light with
`lite=1`), at most 1000 of them (`limit` asks for fewer) and about 4 MiB; `seq` is what the
browser holds once it has taken them - the last event read, which compaction may have left out -
and `more` says there are more after it, which the browser reads at once. There are no deltas: the
journal carries the same text a moment later. Polling does what opening the stream does (the
recovery of a chat whose host died, the rebuild of a lost one). The chat view (`chatstream.js`)
polls after three tries of the stream in a row did not get through (no hello in time, or a socket
closed before `synced`) - every 5 s, as Home's fallback does - and hands on what it reads as the
stream's frames (`hello`, `ev`, `synced`), while it tries the stream on with its backoff; the
first `synced` of the stream stops the polling. Meanwhile the chat says "No live connection. The
chat is updated every 5 s." and is not dimmed, and the connection bar does not count it as lost; a
poll that fails makes it "Reconnecting…" again.

The server reads a chat's history from a **snapshot** when it has one that is still the
journal's (`cache/chats/<id>.jsonl`, `chatsnapshot.go`): the journal compacted up to an event,
with where that event ends in the journal, then the journal from there. It writes one beside a
read of 8 MiB of journal or more; the journal itself is never changed. A history so read is
compacted up to the snapshot's seq, which the hello says (`base`): a browser holding less than
that may hold what was moved back to where a part first appeared, and reads the chat again from
nothing (as after a restore).

**The chat view** (WP8, `internal/web/static/js/chat*.js`, `composer.js`, `askdialog.js`) folds
the stream with the projection's rules (`chatfold.js`) and sends everything through one `Outbox`
(`chatoutbox.js`, localStorage `socrates.outbox.chats.<id>`, one key per item) with a fresh
`client_id` per message, command, model change and answer, strictly in order (a model chosen
offline is the model of the message written after it). Every tab of a browser shares that queue:
a tab writes only the item it adds or changes and removes only the one it sent - never the queue
as a whole, which a tab whose view of storage lagged another's write would write back without
that tab's item - and other tabs take it in on `storage`, so two tabs may both send an item,
which its `client_id` makes one. Stop is the one action sent directly
(DEVIATIONS, WP8). What the Outbox holds is on screen until the journal has it: a message as "Not
sent yet" / "Sending", an answer on its question's card (and in the dialog) instead of a new
"Answer", a plan answer on the plan card with its buttons held; an item the server refused for
good says so with Try again (a command the journal has but the agent refused shows as "Not run"
on its line, to the browser that sent it, until dismissed). An answer to `ask_user` is REBUILD §5.2's object, every question
present: `selected` holds option ids (`"yes"`/`"no"` for a confirm question), `other` the person's
own words (a text question's answer, a number question's number as typed, or the words written to a
question of options while none is chosen), `note` (a number question's note; to a question of
options, the words written beside a choice or "You decide": the dialog's one field is either, `askdialog.js` `wordsOf`),
`delegated` ("You decide") and `skipped` (neither answered nor delegated); `general_note` and
`follow_up` (a counter-question instead of answers) are `null` when empty. Files the person attached
are `attachments` (`{name, path, size, mime}` as the upload route answered them) on a question's
answer or on the whole answer, left out when there are none; the dialog keeps the uploaded ones in its
draft (`files`) and sends only once every upload is done. A plan
(`payload.kind: "plan"`) is answered from its card, `{decision: "approve"}` or `{decision:
"keep_planning", note}`, never from the question dialog. The account picker (WP7,
`accountpicker.js`) is drawn by the chat view at the start of the line over the chat
(`drawAccount(slot, ctx)`): the account the chat runs on (the journal's, else the row's), a switch on its way ("A → B"), and
a menu of the agent's accounts with their usage; during a turn it asks "Switch now" (interrupt and
continue) or "After this turn". The fold keeps `account` from `turn.started` and
`account.switched`, and the switch asked for (`command{switch_account}`) until it happens. A
question's card stands where the agent asked it: an ask whose `part_id` names a tool part the chat
has is drawn at that call, inside the answer (`chatparts.js`), and one that names none (the
scripted agent's, OpenCode's ask_user) cuts its turn's answers where they were when it came, so
what they say afterwards is drawn under the card as their continuation (`chatfold.js`
`cutAtAsk`). A message the person sent that the agent has not taken up yet (`pending`,
`queued`) stays the timeline's newest word: what the agent says and does meanwhile goes above
it. Taken up (`delivered`), it goes under everything said before, and one taken up into a
running turn that is not its prompt (Claude reads it at its next step, Codex a steered one, an
answer sent as a message) cuts the turn's answers there in the same way, so what the agent says
after reading it is drawn under it (`chatfold.js` `takenUp`).

**The question dialog** (`askdialog.js`, from Home's Questions card, a card's Answer, `#q=` and a
tapped notification) walks the open questions of every asking chat, oldest first, and is live:
an answer from another device settles the one it shows ("Answered on another device"), and at the
end of the walk it takes up what was asked while it went, so a follow-up asked right after an
answer is the next step rather than a dialog that closed. Its top bar names the chat whose
questions it shows, with how many other chats wait after it ("+1 more chat"); the body counts
the questions of the batch ("Question 1 of 5"). A question it is asked for that the page
cannot read yet - no connection, or a chat the page has not heard of - waits for the connection
(at most three tries in two minutes) and opens that question, never another chat's; a chat that
asks nothing any more says "Nothing is waiting for an answer any more". For 600 ms after a
question is drawn its buttons take no tap, so the second tap of a double tap (on Home's card, on
Next, on Send) chooses nothing; a key is never a stray tap. On a phone on its side (under 500 px)
the question is scrolled up to the top of the dialog. A question left asking the agent back (the
draft keeps it) opens on that question's field instead, scrolled into sight with the line under
it, and at a desk with the focus in it; a field a button brings (a number question's Add a note,
Anything else?, Ask back) comes into sight with its focus. A question of options (single, multi,
confirm) has one field under them, always there: its label says what the words are taken as - "Or
answer in your own words" while nothing is chosen (and the question takes them, `allow_other`), "A
note to the agent (optional)" once an option or "You decide" is - so choosing never throws away
what was written; a second tap on the chosen option of a single or confirm question (a preselected
default too) lets it go. The words count towards a multi-select's least, never towards its most. While the page's connection is not live (its
first connect aside: the dialog read its questions as it opened) the dialog says Home's connection
line under its top bar ("Offline · updated 40 s ago"), that a
question still to answer may already have been answered, and dims it, said again every 2 s; an
answer sent offline says "Saved. Your answer goes out when the connection is back." (WP11).

A new session of an agent is a chat, from the sheet and from PreStart; the server lists the
agents as the catalogue's `chats`. An agent's terminal does not exist any more (WP10):
`POST /api/sessions` refuses one with 400 ("… runs as a chat, not in a terminal …"), a prepared
session is always a chat, and the sheet offers the agents as chats and the Shell as a terminal
with a folder and nothing else.

## 8. The fake adapter

`harness: "fake"`, registered only when `SOCRATES_FAKE_AGENT=1` is in the environment of the
server (and therefore its hosts). Its "CLI" is a real `sleep` child started through Spawn. It keeps
its conversations in `agent/fake/<id>.json` (with each turn's text, its "transcript") and resumes
them; an unknown id fails like a real CLI, and `Rebuild` writes the turns back. Its `agent.info`
is `{agent: "fake", version, commands: [compact, context], models: [fake-small, fake-large, each
with low/medium/high]}`, and the catalogue offers it in the new-session sheet with the same two
models. Its parts use Claude's content shapes (§5.1) and, for a change to several files, Codex's
(§5.2), so the chat view and its browser scenarios are measured on the real shapes. Script, by
message text:

| text | turn |
|---|---|
| `/stream N [ms]` | N deltas `wI ` every ms (default 20 × 10 ms) |
| `/tool` | a `tool` part, three streamed output lines, then text |
| `/ask` | an `ask`; blocks until answered (`you answered: <json>`) or interrupted |
| `/asknext` | an `ask{via:"message"}`, and the turn ends; the answer starts the next turn |
| `/askmany` | an `ask` with the full `ask_user` payload: a title, a context, and one question of every kind (single with details and a recommended option, multi 1–3, text, confirm, number 1–10 with defaults) |
| `/plan` | a `plan` part and an `ask{payload.kind: "plan"}`; `{"decision":"approve"}` approves it, `keep_planning` with a `note` sends it back (`plan.decision`, `plan.note` on the part) |
| `/md [ms]` | a streamed `reasoning` part, then a long Markdown answer (a heading, a list, Go code, a table, a quote, a link, a very long line) |
| `/tools` | Read, a Bash call with streamed output, an Edit `diff` part, a two-file `diff` in Codex's `changes` shape, and a Grep that fails |
| `/draft [ms]` | a Write `diff` part drafting (`content.drafting`), its input's JSON streamed into its text over ms (default 1500), then whole and done |
| `/todo [ms]` | a `todo` part replaced as each of three tasks is done |
| `/workflow [ms]` | a `Workflow` part with three phases and four `WorkflowAgent` parts nested in it, each with a text part of its own |
| `/dividers` | `notice{compacted}`, `account.switched`, `model.changed`, `error{send_failed}` |
| `/subagent` | a `Task` tool part with a text and a tool part nested inside it |
| `/sleep S` | works for S seconds |
| `/bg S` | ends at once, leaving a background task for S seconds (`tasks`) |
| `/limit` | `rate_limit`, `error`, `turn.ended{limited}` |
| `/crash` | the CLI child is killed mid-turn |
| `/orphan` | starts a `setsid sleep 600` outside the process group (pid in `agent/fake/orphan.pid`) |
| `/mcp` | `mcp on: [<names>]; may ask for: [<names>]`, the MCP servers the agent was started with and those its chat tools offer (`chattools.Endpoint.MCP`) |
| `/requestmcp <name> <reason>` | `request_mcp_server: <what the server said>`, a `request_mcp_server` call through the chat's endpoint |
| `/calltool NAME JSON` | `NAME: <what the server said>` for every line of the message that starts with it, wherever it stands: a call of any chat tool through the chat's endpoint (a recurring task's run gets its instructions inside a longer message, TASKS.md) |
| `/do COMMAND` | on a line of its own anywhere in a longer message: the message is COMMAND (a subagent's job wrapped in its brief, SUBAGENTS.md) |
| `/note` | `note: <note>`, the `<socrates-note>` the message before this one came with (`agent.AgentText`: who sent it, which chats are active beside it), or `no note` |
| anything else | `you said: <text> (turn N of <conversation>)` |

The script reads the person's text without Socrates' note before it (`agent.StripModelNote`): a
command works with a note, the echo is the text alone - the note is the agent's, never the chat's
- and so is the turn's user text in its transcript, as a real CLI's read back is.

`Command("compact")` emits `notice{compacted}`, `Command("context")` a `usage` and
`notice{context}`; other commands are `unsupported`. Attachments are named in the reply (`with N
attachment(s): …`).

## 9. Tests

- `internal/agent`: journal reopen, torn/zero-filled/damaged tail, missing newline; coalescing per
  part (110 deltas → 2 lines, all 110 live); final state; projection folding incl. part
  replacement, overlapping/gapped deltas, first answer wins, interrupted turn; UTF-16 offsets; feed
  ordering.
- `internal/agenthost` (real host processes; Linux): dedupe; reconnect with `since` gets exactly the
  missing events (byte-identical to the journal); SIGKILL mid-turn → CLI child dead (Pdeathsig),
  recovery, resume, dedupe across hosts; park on idle → resume; no park while a question is
  waited on (in its turn) or with a background task; in process, a message handed to the adapter
  with its place among the turns when a limited turn ends between its journal write and its `Send`, and a
  command sent as the host starts that waits for the agent (the command lock is boot's before the socket
  accepts), and `StartSpec.Held` at boot and at a switch - the limited turn on its own account only (a
  boot there, a switch that failed), nothing on another (a boot there, a switch made, the automatic one
  with its continue); **systemd scope** (root + systemd only): host in `socrates-test-agents-<id>.scope`
  with `OOMPolicy=continue`, `Reap` refuses a live host, an orphan keeps the scope after SIGKILL and
  `Reap` ends it.
- `internal/server` (real hosts; Linux): create idempotency, terminal routes refused, conversation
  id recorded, activity + unread; server restart mid-turn; server down 30 s while the turn ends;
  host SIGKILLed mid-turn; exactly-once across a server crash after sending; two devices on one
  stream; two devices answering; answer after the call is gone; park and resume; queued messages;
  hello and 4401. WP9: the line, the question and the reading on Home (and its order before the
  activity), the briefs (300-chat start measured, a stale brief read again, the history let go and
  read back), the badge and every push wording (a Stop pushed to nobody, a killed host's turn pushed
  as "Stopped" and unread), the title from the first
  message and again from the journal (never over a name the person chose), Status from the journal,
  the outcome judge (verdict, held push, Read again, a judge that fails, a stopped turn not judged),
  the cost ledger (each agent's pricing with every token once, the account split with no ledger
  left behind, a rebuilt journal's own ledgers, the transcript of a chat's conversation never
  counted, also after the chat is deleted, the shared folders scanned), Ultracode reaching a Claude
  chat's CLI and its change from the ⋮, a prepared chat started by the clock, and a lost chat folder
  rebuilt when opened with no push for the history it gets back (each message delivered once, whether the
  host still starting acked it or it was queued for it) - the last three through real hosts with fakeclaude, fakecodex and fakeopencode, whose
  adapters the server's test binary registers.
- e2e (`run.mjs`, the scripted agent): `chat-home`, `chat-push`, `chat-title`, `chat-status`,
  `chat-outcome`, `chat-prestart`, `chat-ultracode`.
- WP11: every scenario of the agents' terminals moved onto the chats, against the protocol fakes
  or the scripted agent (`e2e/README.md` says what each proves, and what did not come over), and
  `chat-restart`, a server restart mid-turn as a desk and a phone on the chat see it.
  `internal/server`: a finished turn still unread after a restart, a done chat picked up by a
  message, a chat made without a model on Admin's defaults, Status's phases on the event stream;
  `internal/agent/codex`: a background terminal reported as a task until it ends;
  `internal/config`: each agent's own defaults.
- `e2e/chats.mjs`: the real binary, SIGKILL of the server mid-turn, replay, duplicates, two-device
  answers, the session list.
- ask_user (WP6): `internal/agent/askuser` (schema limits, the checks and their messages, the
  shorthands, answers read back, the message text, every converter both ways, the MCP server:
  handshake, a blocking call, cancellation, progress never after the response, converted forms
  beyond the limits, `SaysMore`); `internal/agent`: `agent.Waits` (an answer racing the call's
  end decided once, withdrawn calls, an elicitation answer deferred), `Unwaited` and the activity
  of an ask of another turn; each adapter against its fake (`fakeclaude` `/askuser` `/askdrop`
  `/elicit [url]` `/mcp`; `fakecodex` `/tool ask_user`, `/input`, `/async`, `/elicit`;
  `fakeopencode` starts the config's local MCP servers, `/askuser` `/mcp` `/question unseen`): the
  ask, the answer back as §5.2, a bad call sent back, an interrupt (at once, before the call's own
  cancel) or a CLI exit making it `ErrAskGone`, a call withdrawn right behind its `tools/call`,
  Codex code mode deferred, an elicitation answer with a note or a question back deferred, an
  OpenCode question asked while `/event` was down; `internal/agenthost` through real hosts: two
  devices, an ask left by an interrupted turn lets the host park and is answered as a message by
  the next one, an ask survives a SIGKILL of its host, a message after the call is gone closes the
  ask (one sent while it waits does not), the `ask` op of a local tool (its turn, its answer
  frame, an interrupted call that does not keep the host, refused outside a turn and on protocol
  1, no events or deltas on its connection), and `ServeMCPAsk` end to end; OpenCode in a real
  host: `mcp-ask` answered through the host, and an aborted call answered as a message.
  `e2e/asks.mjs`: the real binary with the three fakes as the CLIs, the answer route with the
  dialog's §5.2 body for each agent, a second device, the answer after an interrupt, Codex code
  mode. Real binaries: `SOCRATES_REAL_CODEX=1` (ask_user returning at once on a classic and a code-mode model, Plan mode
  `request_user_input`, `request_user_input_async`, an MCP server's elicitation through the
  granular policy, the guidance in the developer instructions, kept once by a thread resumed
  twice), `SOCRATES_OPENCODE_REAL=1` (serve
  starts `mcp-ask` and lists ask_user with its instructions; a free model of the `opencode`
  provider asks in a real host and goes on from the answer; skipped when its quota is used up).
- `internal/agent/codex` against `e2e/fakebin/fakecodex` (built by the tests; a scripted app-server
  that keeps real-format rollouts, see its package comment): every mapping, steering and holding
  (a message whose steer finds a limited turn gone before its `turn/completed` held; what a turn
  leaves - steered and not taken up, a `!` line, the message after it - each run after the one
  before, `FAKECODEX_COMMAND_START_LAG_MS` widening the gap before a command's turn starts, and
  queued at a turn's end in the journal's order), shell lines,
  interrupt, limit, crash, answered requests, the dynamic-tool ask hook, park, resume, rebuild,
  the account-switch chain, and the adapter inside a real host process (SIGKILL takes codex along,
  the next host resumes; what a limit holds - a message steered into the limited turn, `/limit
  steered` - stays held after a switch to an account that cannot start codex, and on the host that
  a model change brings up after a SIGKILL, until the next message lets it go on the same account). With `SOCRATES_REAL_CODEX=1` the same scenarios run against the installed
  codex with `internal/agent/codex/fakemodel` as its model provider (a scripted
  Responses API whose encrypted reasoning is bound to an account; `e2e/fakebin/fakemodel` serves
  it on a port).
- Accounts (WP7): `internal/store` (the table, the order, origin once, the upgrade of a schema-9
  database through 10, 11 and 12); `internal/vault` (the key file made once); `internal/accounts`
  (the environment of each kind: the allow-list, no service variable, no key; the sealed key
  variables; Codex's device code and key against `fakecodex`; the migration rehearsed on a
  synthetic HOME and a schema-9 store: folders renamed with their inodes, links back, writes
  through a link landing in the one file, no second copy of any login, the tar, run twice, and
  cut short after each of its steps - between a move and its link, and inside a swap - and run again
  to the same result; a new data folder and a temporary one leave HOME alone; the multi-account
  folders stay; one folder that cannot move holds up nothing; the old path is never missing while
  it moves); `internal/agenthost`
  through real hosts with the fake (A → B → A with the keys in no file, a switch during a turn
  interrupting it and continuing in order, after the turn acked pending then final, the divider at
  boot, a key sealed for another chat refused, a switch without an environment refused, a second
  Continue to the same account saying nothing); each adapter's switch A → B → A in a real host
  (`fakeclaude`, `fakecodex`, `fakeopencode`) keeping its conversation; Codex's and OpenCode's held
  queue after a limit, a message written during the limited turn and handed over after its end held
  with it, an "after this turn" switch made while OpenCode holds it, and the hold kept by a new
  adapter on the limited account (Codex after a switch that failed and after a host's death,
  OpenCode after a host's death, each brought up by a command that is not a message); Claude's
  foreign-thinking notice; `internal/server` (the routes and that no answer, `host.json`, journal,
  log or outbox holds a key, a switch while running and while parked, an "after this turn" switch
  surviving a killed host, a limit stopping the chat or switching it and pushed once, Codex's device
  code, Claude's sign-in with the pasted code, OpenCode's sign-in in a Shell, a refused sign-in until the next
  one); `internal/web` (the foreign-thinking hint folded into the divider); `e2e/run.mjs`
  `accounts` (touch mode on a phone) and `chat-account` ("Switch now" on a phone) in the browser.
- Accounts and the rest together (WP7 + WP9): Ultracode kept across a switch through a real host;
  a chat that never switched on its account's ledger from its first turn, and the costs page naming
  the account; a chat's limit pushed once, in the accounts' words, to the page as well, judged, and
  told to nobody for a chat filed Background or one the automatic switch moved on; a turn a switch
  made now stopped neither pushed nor judged, one a switch after the turn waited for, or a switch to
  the account it already runs on, still news; a lost folder's rebuilt history leaving its account's
  limit as it was; the options' writers (Ultracode, the account, the automatic switch) each
  changing only their own key in the row as it is written; a chat whose history is not in memory
  pointed to another folder.

## 10. Known limits, for the packages that follow

- A chat folder lost while the server runs and holds the chat's history is not noticed: the next
  host's journal starts again at seq 1, which the server's copy (further along) ignores. A lost
  folder is found at the next start (the brief is in the folder too) and rebuilt when opened.
- ask_user (WP6) for the views (WP8): an `ask` payload is `askuser.Payload` (§2, Asks) or Claude's
  plan card (`kind: "plan"`); `source` says when the questions came from one of the agent's own
  mechanisms (an elicitation offers no "You decide", `allow_delegate: false`); `part_id` names the
  tool part the call belongs to (the view draws no card for it: the top bar's Questions counts the
  open asks and opens the dialog at them, REBUILD §7.1); an ask with `closed` (`ask.closed`) is
  not open any more, and can still be answered. For the feeds (WP9): read
  `OpenAsks()` and `Summary()` — an open ask outside a running turn keeps the chat `waiting` while
  no turn runs, until it is answered or the person sends a message, which closes it (§4.4).
  Claude's ask_user is unverified against a real CLI here (no Claude login for tests): the
  in-process MCP path is research/03 §4.1, and the cancel on an interrupt is taken from
  `notifications/cancelled` and `control_cancel_request`, both handled. `TestLiveAskUser`
  (`SOCRATES_CLAUDE_LIVE=1`) checks the handshake, `_meta claudecode/toolUseId`, the blocking call
  and the cancel on an interrupt against the real binary; it has not run yet.
- The Claude adapter's replay receipt is in (§5.1). An API-key account reaches it through
  `SOCRATES_CLAUDE_API_KEY` in the sealed `secret_env` (§11); Ultracode (`SOCRATES_CLAUDE_ULTRACODE`)
  is the chat's option (`host.json` `ultracode`), which the host adds on top of the account's
  environment when it starts the CLI and again with every `switch_account`.
- For the feeds and the cost ledger (WP9): every `turn.started` names its `account` (an id of
  `GET /api/accounts`), and `account.switched{from, to}` marks each move. The ledger puts each turn
  on the account its `turn.started` names (§3, Costs), and the costs page names the accounts. A
  journal from before WP7 names none: its turns are on the account its first switch's `from` says,
  and until there is one on `chat-<id>`, with no account. The server keeps a chat's account in its
  row's options (`account`, `auto_switch`).
- The profiles are gone (WP10): `/api/profiles`, `harnesses/profiles.go` and the sheet's profile
  field went with the agents' terminals, and the migration took every profile's logins into
  accounts (§11). What is left of them is the old `profiles` record the migration reads, and the
  profile folders the cost ledger still scans.

## 11. Accounts (WP7)

A chat runs on an **account**: one agent's subscription or API key (REBUILD.md §4). The code is
`internal/accounts` (model rules, environment, folders, sealing, sign-in flows, migration),
`internal/store/accounts.go` (schema 12), `internal/server/accounts.go` and `chataccount.go`, and
`internal/agenthost/switch.go` / `secretenv.go`.

**Model.** Table `accounts`: `id` (`a-` and 12 hex digits, also the folder's name), `agent`
(`claude`, `codex`, `opencode`, `antigravity`; `fake` when the scripted agent is registered), `label` (≤ 40),
`kind` (`subscription` | `api_key`), `sort_order` (one order across all agents, the person's),
`state` (`signed_in` | `needs_sign_in` | `error`) and `state_detail`, `email`/`plan` (what the
agent last said about the login), `provider` (an OpenCode key's provider), `origin` (the folder
the migration moved the login out of; unique), `limits`/`limits_at` (the last usage reading),
`limited_until` (when a limit the account ran into renews), `secret` (the sealed key). The state is
read again from the folder whenever the list is read (`accounts.Detect`: Claude's
`.credentials.json` or `primaryApiKey`, Codex's `auth.json`, OpenCode's `auth.json` providers,
whether agy's login file is there (never its content), a key for an API-key account), so a login that appears or goes is seen without Socrates touching it.

**Folders.** Claude Code: `<data>/accounts/<acct>/` is `CLAUDE_CONFIG_DIR`, prepared with
`claude.PrepareConfigDir` (its conversations shared through `<data>/agents/claude`). Codex: the same
path is `CODEX_HOME`, prepared with `codex.PrepareHome` (`<data>/agents/codex`). OpenCode:
`<data>/agents/opencode/accounts/<acct>/` is `XDG_DATA_HOME` (§5.3, `Layout.PrepareAccount`).
Antigravity: `<data>/accounts/<acct>/` is `SOCRATES_ANTIGRAVITY_HOME`, its `.gemini` agy's
`--gemini-dir`, prepared with `antigravity.PrepareHome` (`conversations` and `brain` shared through
`<data>/agents/antigravity`; §5.4). The
login in a folder is written by the agent's own sign-in, and read, never written, refreshed or
deleted, by Socrates — except that deleting an account removes its folder, once no agent runs on it
any more (REBUILD.md §4.5), and never for an account the migration moved in (a link in HOME points at
it).

**Environment** (`accounts.Env`, what `host.json`'s `env` holds). From the server's own
environment only an allow-list passes: `PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`,
`LANGUAGE`, `LC_*`, `TZ`, `TMPDIR`, the CA bundle and proxy variables, `SOCRATES_CODEX_BIN`,
`SOCRATES_OPENCODE_BIN` and `SOCRATES_ANTIGRAVITY_BIN` (the binary overrides). Never a service's variables (`INVOCATION_ID`,
`NOTIFY_SOCKET`, `JOURNAL_STREAM`, …) and never any key (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY` of
the server's environment do not pass). Then the account's folder variable (`CLAUDE_CONFIG_DIR`,
`CODEX_HOME`, OpenCode's `XDG_DATA_HOME` and its tool configuration, `SOCRATES_ANTIGRAVITY_HOME`).

**Secrets.** An API key is sealed (`internal/vault`, AES-256-GCM, additional data
`account:<acct>`) with `<data>/secrets.key` (32 random bytes, 0600, made once by a link so two
starts cannot make two) and kept in `accounts.secret`; no answer, page, log or journal carries it
(the store's `Account.Secret` is never encoded). For a chat the server opens it and seals the
variables that carry it — `SOCRATES_CLAUDE_API_KEY` (the Claude adapter passes it as
`ANTHROPIC_API_KEY`), `OPENCODE_AUTH_CONTENT` (`{"<provider>":{"type":"api","key":…}}`),
`SOCRATES_GEMINI_API_KEY` (the Antigravity adapter's `authenticate`), `SOCRATES_FAKE_API_KEY` —
again, for that chat only (`agenthost.SealEnv`, additional data
`chat-env:<chat>`, base64): `host.json`'s `secret_env`, and a `switch_account` command's (so the
outbox in SQLite holds only ciphertext). **How the host gets the environment:** it reads `env` and
`secret_env` from `host.json` (or the command), opens `secret_env` with `secrets.key` of its
`--data` folder, refuses one sealed for another chat, and joins the two in memory for
`StartSpec.Env`. A Codex key is also logged in by codex itself (`account/login/start {type:
apiKey}` into the account's `CODEX_HOME`), so no Codex chat needs a key variable. The backup leaves
out `host.json`'s `env` and `secret_env` (`paths.Redacted`), takes `secrets.key` with the store
(both are needed to read the keys back), and leaves out the accounts' logs.

**Sign-in** (`POST /api/accounts/{id}/signin`; a flow lives 15 minutes, one per account):

- Claude Code: `claude auth login --claudeai` with the account's `CLAUDE_CONFIG_DIR` on a pseudo
  terminal of the server's (`internal/accounts/claude.go`). The page is read off its output (an
  OSC 8 hyperlink's target, or the address in the text without its control sequences, joined
  across wrapped lines) and the flow waits for a code (`code`); `POST …/signin/code` types the code
  and Enter. "Invalid code…" leaves it waiting for another (400); exit status 0 is a login, any
  other end fails with Claude Code's last line. Cancel and the flow's time kill the process. (Detection reads
  `.credentials.json`; on macOS Claude Code keeps the login in the Keychain, which is not read, so
  such an account shows as not signed in there.)
- Codex: a short-lived `codex app-server` with the account's environment:
  `account/login/start {type: chatgptDeviceCode}` → `{verificationUrl, userCode}` shown with a Copy,
  `account/login/completed` ends it; Cancel sends `account/login/cancel`. The identity is
  `account/read`.
- OpenCode: a Shell terminal session (dynamic folder) that runs OpenCode's own TUI on the account's
  data home (`opencode.SignInTerminal`: the layout's `XDG_*` and `OPENCODE_DB`, the database
  migrated first), then stays a shell in that environment; the answer is `{session}` and the page
  goes there. Every provider OpenCode offers is signed in to there (`/connect`), and the account is
  signed in once its `auth.json` names a provider. (A key is an account of its own.)
- Antigravity: `agy acp --login --gemini-dir <acct>/.gemini` on a pseudo terminal, as Claude
  Code's (`accounts.StartAntigravity`): Google's page is read off its output and the code it
  shows typed in; "Invalid authorization code" asks again; "Logged in as <email>." is the
  account's address. agy writes the login file itself.
- An API key: the form; `PATCH /api/accounts/{id} {key}` replaces it.

**Routes.**

| Route | Body | Answers |
|---|---|---|
| `GET /api/accounts` | – | `{accounts: [<account>], recommended: {<agent>: <id>}, agents}`; each with `limits` (5h/7d windows), `chats` (how many run on it), `recommended`, `rank` (its place among its agent's accounts in the order to take them, from 1: room left, the most first; no reading; at a limit, the soonest renewal first; not signed in - `rankAccounts`, whose first that can be taken is the recommendation), `signin` (a flow under way) |
| `POST /api/accounts` | `agent`, `kind`, `label`, `key`?, `provider`? | 201 `{account}` |
| `PATCH /api/accounts/{id}` | `label`?, `key`?, `provider`?, `automatic`? (Socrates may use it by itself: taken when none is named, preselected, switched to at a limit, offered in Continue with), `enabled`? (off: in no choice at all, only in Admin's list with its limits; HARNESS-POLICY.md "Accounts") | `{account}` |
| `DELETE /api/accounts/{id}` | – | `{ok, chats}`: the chats that ran on it are left without an account (`account_removed`, REBUILD.md §4.5) and parked once idle; its folder goes once none runs on it (a removal that waits is kept in the kv table as `accounts.removals`). 409 for one that holds an agent's own sign-in from HOME (`origin` `~/.claude`, `~/.codex`, `~/.local/share/opencode`); one made of a profile goes, with the link left in the profile's place |
| `PUT /api/accounts/order` | `order`: every id | `{ok}`; 409 when the list changed |
| `POST`/`GET`/`DELETE /api/accounts/{id}/signin`, `POST …/signin/code` | above | `{signin: <flow>}` or `{session}` |

**A chat's account.** Kept in its row's options (`account`, `auto_switch`). A chat that names none
(or one gone otherwise) gets the recommended account of its agent at launch, else its first, else a
new "Default" subscription; the choice is written back. A chat whose account was deleted has
`account_removed` (its name) instead: it has no account, its launch fails with `errNoAccount`
(the pump stops rather than retries), and `send` and `command` are refused with 409 `code:
no_account` until a `switch_account` gives it one (REBUILD.md §4.5). The launch puts the newest
`switch_account` still in the outbox into `host.json` (§4.3: a switch asked for while parked),
before it looks at the row.

**Limits and the recommendation.** Claude Code's windows are read for the account's folder as the
dashboard reads usage; Codex's with `account/rateLimits/read` (a short-lived app-server, every 5
minutes at most); Antigravity's with `agy usage --json` (as the account, every 5 minutes at most:
Gemini's windows are `5h` and `7d`, the Claude and GPT group's are named after it; an account Google
wants verified first is its `verify_url` instead, HARNESS-POLICY.md "Antigravity"); every other
account's are the last `rate_limit` events its chats reported. The
recommended account of an agent is, of its signed-in accounts that have not run into a limit,
one still unused (every window of its reading at 0%, `unused`; of several, the most headroom),
else the one with the most headroom: what is left of the week per hour until it renews, times what is
left of the five hours (`headroom`); one with no reading is recommended only when every account
with one is at its limit. With the agent's `pick` setting at `first` (Antigravity's default) it is
the person's first signed-in account in their order, whatever its usage (HARNESS-POLICY.md
"Accounts").

**At a limit** (`turn.ended{limited}`): the limit renews when the turn's end says (`resets_at`),
else when the latest of the account's windows read as used up renews (`limitRenews`, the same time
the chat's brief keeps for the automatic continue and the limit card says); that is the account's
`limited_until` (an hour when nothing says). A chat with `auto_switch` (on unless
the sheet or the chat's ⋮ set it off) is switched by the server to the recommended other account
among those Socrates may use by itself (each account's `automatic`: on for Claude Code's,
Codex's and OpenCode's, off for Antigravity's unless the person ticks it, HARNESS-POLICY.md
"Accounts"; `recommendAccount`), `when:
now`, `continue: true`, `client_id` `auto-<turn>`, reason "The limit of <label> was reached.". A
chat the
person already moves to another account (a switch to it in the outbox, as an "After this turn"
stays until the host makes it at the limit, or the journal on it already: `chatPeer.movingFrom`)
is left to that switch: neither the automatic switch nor the push. Without
it, or with no account to go to, the person is told by push and on the page ("Limit reached — renews
in … (<label>)", §3 "Badge and push"; not for a chat filed Background) and the limit card offers
"Continue with…", a menu of the agent's accounts Socrates may use automatically (each account's
`automatic`) in `rank` order with all its windows and when its limit renews, the chat's own listed
and not to be chosen (the same switch, sent by the browser; an account not signed in is signed in
first). The server refuses a continue to an account not allowed (409); the card offers no
"Continue with…" when there is none. Codex
and OpenCode hold their queue meanwhile (§5.2, §5.3), so the messages queued behind the limit do not
each run into it - also on a new adapter on that account (`StartSpec.Held`, §4.3: a host that died
while holding, or the automatic switch failing to start the other account), while one the switch
starts on the other account runs them, then the continue. A chat is pushed once per account it is
stopped on, until a turn gets through again.

**A refused sign-in** (`error{code: auth}`, `agent.ErrorAuth`: OpenCode's `ProviderAuthError` or a
401, among them a refresh token two chats of one OAuth account renewed at the same moment,
research/06): the account's state becomes `error` with "Sign in again" (an API key: "Replace it"),
although its login is still on disk; a switch to it is refused until a sign-in, a new key or a
turn on it that completes brings it back.

**The divider's "i"** carries the reason, who the new account is (`email`, `plan`, as last
reported), what Claude set aside (`notice{foreign_thinking}`: resumed on another organization's
account, Claude Code goes on without the earlier thinking and keeps it for the way back,
research/08; the chat folds it into the newest divider) and that the next reply may be slower (the
new account has none of the conversation's cache).

**Migration** (`accounts.Migrate`, at server start while the store marks it due): it runs only on
a data folder of the build before accounts. The store writes `kv accounts.migration = pending` in
the same upgrade that brings schema 12 to an older database (before the new version is written),
and the migration clears it when every source is done; a data folder this build makes has no mark
and never takes anything from HOME — a new installation, `socrates -data /tmp/x`, an e2e run in
live mode. Nor is a folder outside the temporary directory moved into a data folder inside it (a
rehearsal on a copy). The logins of the machine's HOME (`~/.claude` with `~/.claude.json`,
`~/.codex`, `~/.local/share/opencode` with `~/.config/opencode`) and of every profile become
accounts by **renaming** their folders into the account folders (the same inodes: never a copy,
never two copies of a login), and the old path becomes a link to the new one, so a terminal or a
CLI started by hand still finds the same login and writes go to the one file. The rename and the
link are **one step** on Linux: a link is made at the new place and exchanged with the folder
(`renameat2(RENAME_EXCHANGE)`), so the old path is never missing and an agent writing by path
meanwhile never makes a second folder there; a file system that cannot exchange gets a rename and
then the link. The shared folders inside (`projects/`, `sessions/`, …) are swapped for their links
the same way before their content is merged into `<data>/agents/<agent>/` (what both have stays
aside as `<name>.pre-rebuild`). OpenCode's `opencode.db` (with `-wal`, `-shm`) is renamed to the
shared `agents/opencode/opencode.db` and a relative link to it is left in its place, so an
`opencode` started by hand (no `OPENCODE_DB`) opens the same database; SQLite keeps the
write-ahead log beside the file the link names. First a tar of the data folder and the moved folders,
`<data>.pre-rebuild.tar` (0600), the way back to the build before: its `data/socrates.db` is the
copy the upgrade left (`store.PreUpgradeCopy`, `socrates.db.pre-v12.bak`), which that build opens
where it refuses the upgraded file, and it keeps the mirror's `s3.json` and the agent terminals'
`sessions/<id>/` folders with their journals (which the clean cut deletes), leaving out only what
neither build needs back (sockets, caches, downloaded binaries) and the working directories in the
data folder (`workspaces/`, the workspace root and presets there, every session's folder), which
the migration does not touch and which are what makes a data folder big. It holds the logins
**unencrypted**, and the agents' live SQLite files as they were read (a running agent may leave a
torn copy; the moved originals are whole) — delete it once the accounts work. Idempotent and safe to interrupt: each account is made once per
`origin`, a source is planned from its account row as well as from the disk (a run cut short
between a rename and its link is finished), and every step looks at the disk before acting. A
source that fails is logged and tried again at the next start while the others go on. A
database rolled back to the build before's after a migration (the updater's rollback of a new
build that fails its health check: binary and database, nothing else) is migrated again onto
the moves already made: an old path that links to an account folder no account has any more
gets its account back under that folder's id, with the login the link kept current
(`movedBefore`), never a new, empty folder beside it. A folder on
another file system (EXDEV), or one that is a link of the person's own to elsewhere, is left where
it is, and its account says why. A lost profile's account has the origin `lost:<profile>:<agent>`.
`~/.codex-multi` and `~/.config/opencode-multi-auth` are left alone, also when `CODEX_HOME` points
into one.

**The clean cut** (REBUILD.md §8.3, WP10; `internal/accounts/cleancut.go`), in the same migration,
under the same mark and the same backup: after the backup and the lost profiles' accounts (whose
agents are read off the sessions) and before anything moves, every agent terminal (harness
`claude`, `codex` or `opencode`, `kind = 'terminal'`) is stopped as a delete stops it - `main`
hands `MigrateOptions.StopTerminal` the terminal substrate's `Manager.Delete`, so its tmux session
is killed on the data folder's own socket and its row and session folder go - and the list of
what was removed is logged once. What the agents wrote stays in their folders, which the moves
then share. A prepared agent terminal becomes a prepared chat (`Store.MakePreparedChat`) with its
draft, schedule and Ultracode, carrying its profile in the migration's own option
`pre_rebuild_profile`; once every account exists (`bindPrepared`, the last step) that becomes
`account`: the agent's Default account for the default profile (none yet: the chat makes one when
it starts), the profile's `profile:`/`lost:` account otherwise. A profile with no account of that
agent removes the prepared session, logged; one that left its profile to the start leaves its
account to the start. A Shell is not touched. Every step is idempotent (a row already gone or
already a chat is skipped; `cut:<id>`, `bind:<id>` are steps a test can stop after), and a rerun
keeps the agents an earlier run made a lost profile's accounts for. `rehearsal_test.go` runs the
whole migration on a synthetic copy of today's installation, live tmux included, and kills a start
in the middle of its cut.

## 12. Test sessions (2026-10-29, gone 2026-10-31)

Test mode's sessions (a chat whose options carried `test`) went with test mode (CHAT-TESTS.md): the
`test_instructions` of the launch spec and the role of `chat_tools` are gone, and the server deletes
such a chat once when it starts. A chat's tests are now its own, through a built-in MCP server.
