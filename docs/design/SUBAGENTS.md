# Subagents on any agent (2026-12-02)

Asked for by the owner on 2026-12-02: "an agent should be able to start subagents of other harnesses, and it
should feel the same as starting one in its own harness" - Claude Code told to start a subagent with Codex on
GPT-6.1-Sol does it, and told "with the best model of Codex" looks the models up and picks one itself. Durable,
and simple enough for weak models.

```mermaid
sequenceDiagram
  participant P as Agent of a chat (any harness)
  participant S as Socrates
  participant C as Subagent (a chat of its own)
  P->>S: list_agent_models {agent: "codex"}
  S-->>P: the agents and their models
  P->>S: start_subagent {agent: "codex", model: "gpt-6.1-sol", prompt}
  S->>C: a background chat in P's folder, its job as the first message
  S-->>P: id sub_…, "its report reaches you once"
  alt P needs it now
    P->>S: wait_for_subagents (≤ 4 min a call)
    C-->>S: its turn ends: the final answer is the report
    S-->>P: the report, as the call's answer
  else P goes on or ends its turn
    C-->>S: its turn ends
    S->>P: the report, as a message that wakes P
  end
```

| Topic | Decision |
|---|---|
| What a subagent is | An **ordinary chat** of its own (a session row of kind chat) on the agent, model and effort the call asked for: the same agent host, account choice (the automatic one, with the automatic switch at a limit), retry, journal and Stop as any other chat. Its options say `{"subagent": {"id", "parent"}}`; it is filed **background** (no push, no verdict, the other chats do not see it) and the sidebar and Home leave it out. Its document is `subagent:<id>` in the kv table (`store.Subagent`), like a task's |
| Where it works | In the **folder of the chat that started it** - its worktree in a GitHub repository, whose git credentials it uses (its launch gets the parent's `Repo`, and `credential` answers with the parent's token); the parent's worktree stays while its subagents work, even when the parent is filed done (`repoDone`) - as Claude Code's own subagents share their parent's folder |
| What it knows | Its first message only: the job in the calling agent's words, which the chat shows, with Socrates' note before it for the agent alone (`chattools.SubNote`: who started it, on which agent and model, its folder, and that its final answer is its report). A follow-up is a message of its own (`Sender.job` > 1). Its instructions are `SubGuidance`: nobody reads this chat, do not ask (no ask_user), do not wait, do not schedule, end with a complete report. An ask_user call anyway is answered at once that nobody reads the chat: decide, or end with a report that says what it needs to know (`askuser.UnattendedText`). Like a run of a recurring task it is told nothing about asking, the pages folder or links (`agent.RunOfTask`, `Endpoint.Unattended`); Codex keeps them, as for runs |
| Its tools | **None** of the chat tools: a subagent reaches no other chat, makes no task and starts no subagent (no recursion). The server refuses any call of its but `git_credential` |
| The report | The **final answer of its turn** (`turnAnswer` of the last turn, up to 20 000 characters). A turn that failed for good, a limit with no account left, more than 3 hours, or an agent that never took the job up end the job as `failed`; a stop as `stopped`. Either way the parent hears it |
| Exactly once | The report reaches the agent that started it once: as the answer of `wait_for_subagents` when a call waits for it, else as a message into its chat (`agent.Sender` with `subagent`, notice `subagent_report`) that wakes its agent or waits for its turn to end. Who delivers is decided in one store write (`Delivered`: `tool`, `message`, or `nobody` when the agent stopped it itself or its chat is gone), in which the clock also checks that no call waits for it (`subClock.hold`). A message is claimed before it is sent (`DeliveredAt` 0 until it went), so a send a restart cut short goes again at the next pass, one message by its client id. A report named again in a wait comes again, marked "you had this report before"; a follow-up sent while a report has reached nobody yet carries it in its answer. A job is ended only by the turn of its own number: a follow-up that comes while the clock looks is the next job |
| Waiting | `wait_for_subagents` waits until all it waits for are done, at most **4 minutes** a call (below the 5 minutes after which the host calls a turn quiet, AGENT-HOST.md §6), and says which still run. The chat tools' client gives this call 4.5 minutes instead of 30 s |
| Follow-ups | `message_subagent` sends a done (or running) subagent a follow-up into its own conversation, with `FollowUpNote` before it; the job count goes up and the new report comes back as the first did. A subagent whose chat is gone takes none |
| Choosing the agent and model | The tool lists the agents (`start_subagent`'s `agent` is an enum of them); `list_agent_models {agent?, query?}` lists their models with what each is for (the CLI's own words: Codex's "Our most capable model …", Claude's "the hardest work"), efforts, default and the person's favourites. The server takes an agent by its id or name in any spelling ("Claude Code", "claude-code", "other") and a model as the tasks do (`findModel`: id, name, the same words written another way - "GPT 6.1 Sol" -, a word only one has, a full id that contains one), refusing anything else with what there is. A model without an agent is looked for in the chat's own agent first, then in the others: the one agent that has it exactly (Codex's `gpt-6.1-sol` before OpenCode's `openai/gpt-6.1-sol`) or at all. No model: the agent's default |
| Which agents | Those with a chat adapter, switched on in Admin, installed, and with an account signed in that Socrates may use automatically (the account's own setting, HARNESS-POLICY.md "Accounts"; the chat's own agent always). One installed but signed out is named in `list_agent_models` as not available, and asking for it says so |
| Bounds | 8 subagents running per chat, 30 in all; a prompt or follow-up at most 40 000 characters; a chat keeps its last 30 subagents, older ones that ended go with their chats |
| When chats go | A chat deleted takes its subagents along (stopped first). A subagent's chat deleted (the Done sweep, after its day) leaves its document, listed with `child_gone`; a running one ends as stopped, and its parent is told. The Done sweep keeps a parent chat whose subagents still run or whose report is on its way |
| The person | Sees the subagents in the subagents' fold over the parent's composer, together with the agent's own (next section): running ones, and those that ended in the last hour, a card each; one started here opens its chat and says what that chat does now (its digest's line), a running one has **Stop** (`POST /api/subagents/{id}/stop`, the parent's agent is told by a message). A report is a quiet line in the parent ("Report from subagent …", folded to three lines), a subagent's chat says what it is above its composer with a way back to its parent. A parent at rest whose subagent still runs, or whose report is still to come, is not done - filed done or with its agent ended too (2026-12-08): in the sidebar and on Home it wears the subagent mark (`bot`, blue) instead of the done check, Home's chip saying "Done · Subagent … running" for one filed done, its line says it ("Subagent “Plan the API” running · 3 min", "2 subagents running"), and Home counts it under **Background tasks** (a recurring task's chat is under **Recurring**, TASKS.md; a running subagent goes before the task, a verdict that asks something of the person before both) |

## One kind for the person (2026-12-07)

Asked for by the owner on 2026-12-07: there are two kinds of subagents - the harness's own (Claude Code's
Agent tool and its workflows, Codex's sub-threads, OpenCode's task, Antigravity's `invoke_subagent`), which
run inside the agent's process, and the ones started here, which are chats of their own on any agent - and
"for you they should be one", both mechanisms kept: the harness's own are quick and can inherit their
parent's context, these reach any agent and model and outlive a restart. So the page shows them as one
kind:

| Where | What |
|---|---|
| The fold over the composer | One fold, `subagents` (`chatparts.js` `subagentItems`, `subagentsFold`), for every subagent of the chat, whichever started it, the workflows with them: the agent's own from the chat's parts (a top-level agent or workflow part; one inside another is that one's work), these from the row's `subagents`. One card each (`agentCard`), alike: what it was sent to do, its watch while it runs or how it ended (Done, Failed, Stopped) once it did, what it does now under the wave (the agent's own: its activity; one started here: its chat's digest line) or why it ended, a workflow's bar, one line of its agent, model and type, and **Stop** while it runs (the agent's own: `stop_task` by its task id, where the adapter has it; one started here: `POST /api/subagents/{id}/stop`). Each shows while it runs and for an hour after it ended. An agent of Claude Code's resumed by its `SendMessage` ("Resuming agent …": the call answers at once, the agent works on in the background as a task of that call) is the same card, running again until its task reports back - the adapter keeps the call open as the agent's group, and the fold shows one card an agent id, its latest run (2026-12-08: it used to say Done while the agent worked). A running part of a process that is parked or gone is a card that says Stopped. Antigravity's `invoke_subagent` answers once the subagent is made while the turn waits for it: its part runs until that turn ends (done with a completed turn). A Codex sub-thread whose turn comes before the item that announces it is at work from that turn on. The agent's own card opens its job in the jobs dialog, one started here its chat. Shut, the fold says the one and what it does, or "2 subagents, 1 workflow · 2 running, 1 done" |
| The jobs dialog | The same cards under "2 subagents", over the other background jobs |
| The answer's work fold | While a subagent or workflow the turn started still runs beside it, the fold of the turn's work keeps the running mark and says so ("Worked for 40 s · Ran 1 agent · 1 subagent still at work") rather than the done check (2026-12-08); a call that failed (a command's exit code) makes it the failed mark, as its row is. Words alike everywhere: Done, Failed, Stopped (a stop is asked for: no warning tone), in the cards, the jobs dialog, the rows and a workflow's phases |
| The other folds | The background jobs that are no agent (a shell, a monitor), and one fold of what is scheduled: the agent's own wakeups and cron jobs and the recurring tasks it handed to Socrates in one list, rows alike (`scheduledFold`, TASKS.md). Three folds at most, each one kind of work |
| The agent | Its instructions (`SubagentGuidance`) say which to take: its own subagent tool for quick work on its own agent, `start_subagent` for another agent or model and for long work that must outlive a restart; the person sees both alike |

What stays apart: the sidebar's ring turns while the agent's own subagent works (the CLI calls it at work,
AGENT-HOST.md), where a chat at rest whose subagent started here works wears the subagent mark; and
`list_subagents` lists the ones started here (the agent knows its own).

## The subagent clock (`internal/server/subagents.go`)

A loop like the task clock: a pass at start, then one at least every 5 s, and at once when something changes
(a start, a follow-up, a stop, a chat deleted). Every pass reads the documents again, so a restart loses
nothing: the document says what runs and what was delivered, the chat's journal how its turn stands.

- **A running job ends** when its chat's turn ended *after the job was sent* (`LastTurn.EndedAt ≥ TurnAt`: a
  follow-up is not ended by the turn before it), nothing waits behind it (no queued message, outbox empty)
  and no background work of its agent's runs (a shell, its own subagent) and no wakeup it scheduled for itself is due within its time (2026-12-08): `done` with its report.
  Interrupted is `stopped`; failed is `failed` unless the retry clock (retry.go) is going to try again; a
  limit is given 2 minutes for the automatic switch before it fails.
- **Not started**: the agent did not take the job up in 10 minutes, or 2 minutes when its host could not be
  started (an account that cannot sign in): `failed`, with why.
- **Its message**: a job ended failed or stopped drops its own message from its chat's outbox, if its agent never took it up, so that no later host runs a job that says it ended (2026-12-08; a follow-up's message is the next job's and stays).
- **Past its time**: a job still going after 3 hours is stopped and `failed`.
- **Ended**: its chat is filed done and its host parked, so nothing continues it until a follow-up.
- **Delivery**: a report that has reached nobody and that no call waits for goes to the parent as a message
  (`tellChat`, which picks a parent filed done up again). A parent that is gone: `nobody`. A send that
  failed otherwise is tried again at the next pass.

## The tools (`internal/agent/chattools/subagents.go`)

On the same MCP server and socket as the other chat tools, for every harness (Claude Code's in-process MCP
server, Codex's dynamic tools, `socrates mcp-ask` for OpenCode). `Endpoint.Subagents` with the agents
(`Harnesses`) for a chat, `Endpoint.Sub` for a subagent; the instructions say when to use them
(`SubagentGuidance`): when the person asks for a subagent on another agent or model, use it - never pretend
with your own -, look a model named loosely up and choose it yourself, and never poll with sleeps.

| Tool | What |
|---|---|
| `list_agent_models` | `agent`?, `query`?: the agents and their models (25 an agent, 120 of one agent asked for) |
| `start_subagent` | `prompt`, `agent`?, `model`?, `effort`?, `title`?: returns at once with the id |
| `wait_for_subagents` | `subagents`? (ids; one id alone is taken too): the reports of those done within 4 minutes |
| `message_subagent` | `subagent`, `text`: a follow-up |
| `stop_subagent` | `subagent`, `reason`?: no report follows |
| `list_subagents` | how each of the chat's subagents stands, and whether its report reached the agent |

## Tests

- `internal/server/subagents_linux_test.go`: a subagent on a second scripted agent (`agent.FakeOtherHarness`,
  registered by the server's tests) with a model named by its name; its chat, job and report; the report
  delivered once as a message and the parent's agent woken; a follow-up's second report; `wait_for_subagents`
  returning the report (and no message after it), a wait shorter than the job, a report named again; how the
  agent and model are chosen and refused; `list_agent_models`; stops by the agent and by the person; a chat
  deleted taking its subagents along.
  Further: a restart while a subagent works, a report claimed but not sent before a restart (it goes once), a
  wait the person stops (the report goes as a message), the bound per chat and the parent's repository for a
  subagent's git.
- `e2e/subagents.mjs` (`node e2e/run.mjs chat-subagents`): the same in the browser, the subagent a card in the
  subagents' fold like the agent's own (`chat-agents` in `e2e/run.mjs`).
- `e2e/livesubagents.mjs` (`node e2e/run.mjs livesubagents`, `SOCRATES_LIVE_AGENTS=1`): the real CLIs end to
  end - Claude Code starting Codex by a model's name and "the best Codex model", Codex starting Claude Code,
  OpenCode starting Claude Code, Claude Code starting OpenCode, two subagents at once, a follow-up, long jobs
  waited for by each agent, a model nobody has, Antigravity both ways (`SOCRATES_LIVE_AGY_TOKEN`) and a
  subagent told to ask - each checked for the agent and model chosen, the report coming back once, nobody asked
  (no ask_user call, no open question in the subagent's chat) and the person told. Its comment has the
  environment.

  Results of 2026-12-02 (parents on the small models: haiku, gpt-6-luna, deepseek-v4-flash):

  | Case | Result |
  |---|---|
  | Claude Code → Codex, "GPT-6.1-Sol" named | 3 of 3: `gpt-6.1-sol`, report by the wait, code word told |
  | Claude Code → "the best Codex model" | 3 of 3: looked the models up, took `gpt-6.2-astra` ("most capable") |
  | Codex → Claude Code haiku | 3 of 3 |
  | OpenCode → Claude Code haiku | 3 of 3: ended its turn, the report came as a message |
  | Claude Code → OpenCode deepseek-v4-flash | 2 of 2 (OpenRouter's `~…-latest` alias of it once) |
  | OpenCode → "the best Codex model" | 1 of 1: `gpt-6.2-astra` |
  | A follow-up to the same subagent | 2 of 2: `message_subagent`, two jobs, both answers told |
  | Two subagents at once | 2 of 2: one wait for both |
  | A job of 5 minutes (longer than one wait), waited for by Claude Code, Codex and OpenCode | 3 of 3: each waited again until the report came |
  | A model nobody has (`gpt-9-ultra`) | 1 of 1: nothing started, the person told which models there are |
  | Claude Code → Antigravity, "Gemini 4 Hydrogen" | 1 of 2 (the first round's account was refused before its login was there): `gemini-4-hydrogen` |
  | Antigravity → Claude Code haiku | 2 of 2 |
  | A subagent told to ask the person with ask_user | 1 of 1: told nobody reads its chat, it chose itself and its report said so; no question left open |

  What the rounds taught: a subagent whose CLI cannot start used to fail only after 10 minutes (now 2, with
  the CLI's own words); when one failed, haiku started it again by itself. Never link a real `CODEX_HOME`
  into a test server: a codex killed with the test left that home's state database "backfilling" and every
  codex on the account failed to start (the scenario copies `auth.json` instead). Claude Code asked for a "Claude Code subagent" may use its own
  Agent tool, which is right, so the long case for it starts one on OpenCode. A subagent told to ask used to get
  a question queued that nobody would read; now ask_user answers it at once to decide itself. An Antigravity
  account whose CLI started before its login was there stays refused: the scenario makes the account without a
  chat and puts the login in first.

## Known limits

- A subagent shares its parent's folder: two that edit the same files at once get in each other's way, as
  two of Claude Code's own would. The prompt is where the calling agent divides the work.
- A subagent runs on an account of its agent chosen as a new chat's is; it cannot be pinned to one.
- A report longer than 20 000 characters is cut; the whole answer stays in the subagent's chat.
