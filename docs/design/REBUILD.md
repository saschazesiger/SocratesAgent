# Socrates rebuild: web-native agents, local-first storage, accounts (plan, 2026-10-23)

Status: **binding** (product owner's answers of 2026-10-23 in §1). This document is binding for the rebuild, the same way DECISIONS.md was for the terminal rewrite.
Research behind every claim (verified by experiment against claude 2.1.309, codex-cli 0.164.0,
opencode 1.19.4) is in `docs/design/research/01..05-*.md`.

## 0. What changes, in one paragraph

Agent sessions stop being terminals. Claude Code, Codex and OpenCode are driven through their
structured protocols (`claude -p` stream-json + control protocol, `codex app-server` JSON-RPC,
`opencode serve` HTTP+SSE), and the whole conversation is rendered by Socrates' own web components:
messages, tool calls, diffs, plans, todos, and questions. The answer operator and the screen digest
go away. A plain **Shell** terminal stays (tmux, as today), and so does VS Code. All state lives in
**one local data folder**; S3 becomes a **periodic encrypted backup** of that folder and is never
read at runtime. **Accounts** (subscription logins and API keys, per agent) become first-class and
a running chat can switch account. Questions use a Socrates tool, **`ask_user`**, that is richer
than any agent's built-in one.

## 1. Fixed decisions (from the product owner, 2026-10-23)

| Topic | Decision |
|---|---|
| Agent UI | Fully web-native for Claude Code, Codex, OpenCode. No agent TUI in the browser any more. |
| Terminal | Stays, **Shell only** (plus VS Code, which rides the same tmux substrate). No "open chat in CLI" escape hatch. |
| Accounts | Several accounts per agent: **subscription logins and API keys**. Switchable while a chat is open. |
| Storage | One local folder holds everything incl. all chats; S3 = periodic backup only, never used live. |
| Backup scope | Everything **except working directories** (code lives in git). |
| Permissions | **Always allow everything** (as today's HARNESS-POLICY). No approval UI for tool use. |
| Limit reached | Per-chat option "Switch account automatically when a limit is reached", on by default; it goes only to accounts Socrates may use automatically, each account's own setting, which also governs "Continue with" and which account is taken when none is chosen (revised 2026-12-11; an agent-wide setting from 2026-12-02, off for every chat before): **on** for Claude Code's, Codex's and OpenCode's accounts, **off** for Antigravity's (HARNESS-POLICY.md "Accounts"). Off, or with no such account: the chat stops with a one-tap "Continue with <account>" card and a push. |
| Existing agent sessions | **Clean cut.** Claude/Codex/OpenCode terminal sessions are not carried over; Shell sessions stay. |
| `ask_user` | **Never blocks** (revised 2026-11-27; it always waited before). A question goes into the person's queue and the call returns at once; the agent does all the work that does not depend on the answer, then ends its turn, and the answer arrives as a message (§5). |
| Outside multi-account setups | `~/.codex-multi` and `~/.config/opencode-multi-auth` are **ignored**; accounts are created in Socrates. |

Unchanged from earlier decisions: English everywhere in the product, phone-in-a-car first (offline
resilience, nothing typed is lost, push, voice), Dashboard-Style design system, auth/tunnel/PWA/push
as they are, one implementer pass + one Fable review per package.

## 2. Architecture overview

```
browser ── /api/stream (WS, as today: list, activity, home, push badge)
        ── /api/chats/{id}/stream (WS, new: one open chat, seq replay)
        ── /api/terminals/{id}/ws (socrates.term.v1, unchanged, Shell only)
   │
socrates serve (systemd: socrates.service)  ── store (SQLite), backup, accounts, push, voice, ...
   │  unix socket per chat, versioned JSON protocol
   ▼
socrates agent-host --chat <id>   (one per *active* chat; own systemd scope socrates-agents-<id>,
   │                               survives service restarts and updates, like tmux today)
   │  owns: the CLI child, the adapter, the chat's event journal, ask_user
   ▼
claude -p … | codex app-server | opencode serve      (child of the host, env = the chat's account)
```

### 2.1 The agent host (durability)

The terminal rewrite got durability from tmux. Stdio protocols die with their pipe, so each active
chat gets a small holder process, `socrates agent-host` (same binary, new subcommand; prior art:
`git show 5d7b420^:internal/agenthost/`).

- Started via `systemd-run --scope --unit=socrates-agents-<chat>` (same pattern and OOM policy as
  the tmux scope), so `systemctl restart socrates` and nightly updates never kill a running turn.
- Holds the CLI child and its stdio, runs the harness **adapter** (§3), writes the chat's
  normalized **event journal** (§2.2), owns pending `ask_user` calls (§5).
- Listens on `<data>/run/chats/<id>.sock`. The server is a client: `hello{since: seq}` → replay
  from the journal, then live events; commands: `send`, `interrupt`, `answer`, `set_model`,
  `switch_account`, `compact`, `command`, `park`, `stop`. Commands carry a `client_id`; the host is
  idempotent on it (exactly-once sends across reconnects).
- Host protocol is versioned. After an update an idle host is **parked** (CLI stopped cleanly,
  resumed on the next message, +0.2–0.5 s); a busy one finishes first. "Idle" excludes a pending
  `ask_user` and CLI background tasks, so a host of the previous protocol version can live for
  about a day and the server keeps speaking that version (spike S4: re-exec keeping the child
  works but does not pay off yet).
- Process hygiene (spike S4, research/07): one scope per chat; the CLI is started from a locked
  OS thread with `Pdeathsig=SIGKILL` in its own process group, so a killed host takes the CLI
  along; tool children that escape are ended by stopping that chat's scope — only after the host
  is confirmed dead (stopping a "stale" scope would kill a live host). Dead-host recovery: confirm
  dead → stop scope → record the turn as interrupted → resume.
- Exactly-once (verified across server restarts and a new host): the server keeps an outbox of
  unacknowledged commands, the host journals each `client_id` before acting and rebuilds its
  dedupe set from the journal; Claude's `--replay-user-messages` serves as the delivery receipt
  for the remaining window (host dies between journaling and writing to the CLI).
- **Parking:** a chat idle for 20 min (setting) stops its CLI child and then the host. The next
  message starts a host again and resumes the CLI conversation (`--resume`, `thread/resume`,
  OpenCode session id). This keeps process count proportional to *active* chats and makes "resume
  after reboot" the same code path as "resume after idle".
- On server start: reattach to every live host socket; chats whose host is gone and that were busy
  show the existing "resumed after restart" notice when they are opened.

### 2.2 The normalized event model and journal

One model for all three agents, so the UI, Home, push, titles and outcomes only know one shape.

- **Journal:** `<data>/chats/<id>/events.jsonl`, append-only, every line `{seq, at, type, ...}`.
  Deltas are coalesced before they are written (one line per ~250 ms per part, plus the final
  state). This journal **is** the chat history Socrates renders and backs up; the CLIs' own
  transcripts remain the source for *resuming the model's context*.
- **Types:** `turn.started`, `turn.ended{outcome, usage, cost}`, `message{role, id}`,
  `part{message_id, part_id, kind: text|reasoning|tool|diff|plan|todo|image|file|notice, state,
  content}` (a part is replaced by later events with the same id), `ask{ask_id, payload}`,
  `ask.answered{ask_id, answer, by_device}`, `account.switched{from, to}`, `model.changed`,
  `rate_limit{window, used, resets_at}`, `process{state: starting|ready|parked|exited|failed,
  detail}`, `error`.
- **Rebuild:** a chat whose journal is missing or damaged is rebuilt once from the CLI's own
  transcript (Claude jsonl, Codex `thread/items/list`,
  OpenCode `GET /session/{id}/message`).

### 2.3 Browser transport

- `/api/chats/{id}/stream`: WebSocket, `hello{since}` → journal replay → live. Same resilience
  rules as `/api/stream` (handshake deadline, quiet ping, hidden grace, 4401 on revoked login).
  Live text deltas are sent uncoalesced to an attached browser.
- Sending: the composer uses the existing (currently unused) `Outbox` in `net.js`. Every message
  has a `client_id`; `POST /api/chats/{id}/messages` is idempotent on it. Messages typed offline
  are queued and delivered exactly once; a message sent while the agent is busy is queued by the
  agent (all three support it) and shown as "queued".
- Answers to `ask_user` are idempotent on `(ask_id, client_id)`; the second device sees
  "Answered on another device" (existing UX contract).

## 3. Harness adapters

Every adapter maps its protocol onto §2.2 and implements the host commands. Launch policy stays
fixed (HARNESS-POLICY.md, minus everything TUI-related).

### 3.1 Claude Code

- Argv: `claude -p --input-format stream-json --output-format stream-json --verbose
  --include-partial-messages --permission-prompt-tool stdio --setting-sources project,local
  --strict-mcp-config --dangerously-skip-permissions --disallowedTools AskUserQuestion
  --append-system-prompt <ask_user guidance> [--resume <id>] --model <m>`; env built from scratch:
  `CLAUDE_CONFIG_DIR=<account dir>`, `IS_SANDBOX=1` as root, no `ANTHROPIC_*` unless the account is
  an API key, `CLAUDE_CODE_ENABLE_TODO_TOOLS=1`.
- `initialize` control request registers the in-process MCP server `socrates` with `ask_user`
  (verified: blocks 20 min without timeout; wall clock limit ~27.8 h).
- Commands: `interrupt`, `set_model`, `set_permission_mode` (plan mode), slash commands as user
  text (`/compact`, custom commands verified headless).
- Subagents and workflows: headless 2.1.309 offers `Task` (subagents; `task_*` events in the
  stream), `Workflow` (dynamic multi-agent workflows), background agents, `Monitor` and
  `ScheduleWakeup` (verified in `system/init` 2026-10-23). They must work exactly as in the TUI:
  the adapter maps subagent and workflow progress to nested parts (one group per agent with its
  own tool rows and status), a background task that finishes may start a turn by itself, and the
  session option "Ultracode" stays. WP3 captures the exact event shapes of a real workflow run.
  WP3 also proves a running workflow survives `systemctl restart socrates` (S4 proved it for a
  plain streamed turn only) and records what a machine reboot does to one in flight.
- Plan mode: `ExitPlanMode` arrives as a permission request carrying the plan → rendered as a plan
  card with Approve / Keep planning (the one approval that stays, because it is a question, not a
  permission).
- Shared transcripts: every account's `CLAUDE_CONFIG_DIR/projects` is a relative symlink to
  `<data>/agents/claude/projects` (verified: resume under a second config dir via shared
  `projects/` works). Same for `tasks/` (TaskCreate/TaskUpdate state), `plans/`. Per account
  stay: `.credentials.json`, `.claude.json`, `sessions/`, caches and policy files (spike S1,
  research/08).
- Spike S1 (two real subscriptions in different orgs): a conversation moves A → B → A with full
  context between turns, after an interrupt, after `/compact` and with signed thinking. Claude
  Code drops the other org's thinking itself (stream warning, no 400s), so no stripping is needed.
  A switch therefore always **interrupts gracefully** before relaunching: after a SIGKILL the
  resumed model may repeat the interrupted tool call.

### 3.2 Codex

- One `codex app-server` (stdio) per active chat, child of the host, `CODEX_HOME=<account dir>`,
  `capabilities.experimentalApi`, `approvalPolicy: never`, `sandbox: danger-full-access`.
- `ask_user` as a **dynamic tool** on `thread/start` (verified: no timeout; persisted and restored
  on `thread/resume`). Also handled because the model uses them on its own: `request_user_input`
  (plan mode), async questions (`delivery: "async"`), MCP elicitations — all rendered with the
  same ask component.
- gpt-6 "code mode" models poll a blocking tool every ~30 s (one cached model request each). For
  those models `ask_user` runs in **async mode** (§5.3).
- Shared rollouts: every account's `CODEX_HOME/sessions` and `archived_sessions` symlink to
  `<data>/agents/codex/…` (verified: thread found and resumed under a second CODEX_HOME).
- Commands: `turn/interrupt`, `turn/steer`, model/effort per turn, `thread/compact/start`,
  `review/start`, `thread/fork`, `thread/shellCommand`.

### 3.3 OpenCode

- One `opencode serve` per active chat, child of the host,
  `OPENCODE_SERVER_PASSWORD`, `OPENCODE_CONFIG_CONTENT` (share disabled, autoupdate off,
  `permission: allow` incl. `external_directory`/`doom_loop`/`.env` reads, `question: deny`, MCP
  `socrates` = local command `socrates mcp-ask --socket <host sock>` with a 24 h timeout and
  progress notifications), skills import off.
- Spike S3 (research/06) settled the layout:
  - **One `opencode serve` per active chat, child of the agent host**, started with `--hostname 127.0.0.1 --port 0` (replaces the fixed-port argv above). The adapter reads the port from the `listening on` stdout line. Env: `OPENCODE_SERVER_PASSWORD`, `OPENCODE_CONFIG_CONTENT` as planned, `OPENCODE_DISABLE_AUTOUPDATE=1`, `OPENCODE_DISABLE_MODELS_FETCH=1`.
  - **Store layout:**
    - One shared DB, `OPENCODE_DB=<data>/agents/opencode/opencode.db` (an absolute path), for every process.
    - **Per account,** `XDG_DATA_HOME=<data>/agents/opencode/accounts/<acct>`, holding that account's own `opencode/auth.json` (0600).
    - `snapshot`, `storage`, `tool-output`, `plans`, `worktree` and `repos` inside it are relative symlinks to `<data>/agents/opencode/…`.
    - One shared `XDG_CONFIG_HOME`/`XDG_CACHE_HOME` for OpenCode, with `node_modules/@opencode-ai/plugin` pre-installed.
    - Verified: there were no lock errors under 4 × concurrent writers, credentials stayed isolated, writes stayed in the account's own file, and handover kept history, context, events and revert.
  - **Credentials:**
    - OAuth accounts **must** live in the account's `auth.json`. **Never** put them in `OPENCODE_AUTH_CONTENT`: it is read-only, so refreshed tokens would be lost and leak into the data root.
    - API-key accounts may use `OPENCODE_AUTH_CONTENT` to keep the key off disk (verified isolated). Socrates must then never call `PUT /auth` on that process.
    - Sign-in through `/provider/{id}/oauth/*` runs on a process of the target account, so the result is written to its file.
  - **Account switch** = park and resume on the same session ID:
    1. If the chat is busy: interrupt or wait for the turn (`abort` → `session.idle`).
    2. Stop the process: SIGTERM, then SIGKILL after 5 s.
    3. Start the new account's process and continue the session there.
    - Never run two processes on one session. A live loop in the old process picks up messages written through the new one (verified).
    - No `PUT /auth` or dispose dance, and no export/import.
  - **Install/update step:** run `opencode db "select 1"` once with the shared `OPENCODE_DB` before any serve starts (concurrent first starts race on migrations, verified).
  - **Sizing:** ~2 s per start, ~0.4 GB PSS per active chat. Parking stays mandatory.
  - **Adapter details:**
    - Render a dangling `running` tool part on an incomplete assistant message as interrupted.
    - Map `session.status retry` with a limit `action.reason` to the limit-reached flow (§4.3).
    - Tell the person when a second chat on the same OAuth account hits a refresh conflict ("sign in again").
- Events from `/event`; recovery after reconnect via `GET …/message`, `/session/status`.
- Commands: `prompt_async` (queues while busy), `abort`, `command`, `summarize`, `revert`, `fork`,
  model + variant + agent per prompt.

## 4. Accounts

### 4.1 Model

An **account** belongs to one agent and is one of:

| Kind | Claude Code | Codex | OpenCode |
|---|---|---|---|
| Subscription login | own `CLAUDE_CONFIG_DIR`, signed in through Claude's own flow | own `CODEX_HOME`, ChatGPT device-code login | provider OAuth (e.g. ChatGPT, Anthropic) via `/provider/{id}/oauth/*` |
| API key | key stored encrypted in the store, passed as `ANTHROPIC_API_KEY` | `account/login/start {type: apiKey}` into its `CODEX_HOME` | `OPENCODE_AUTH_CONTENT` per process (never `PUT /auth`) |

Accounts replace today's profiles (a profile was one directory per agent; an account is one agent
each, which is what switching needs). Fields: id, agent, label, kind, created, order, last known
plan/email (read from the agent, shown behind the info tip), limits snapshot.

### 4.2 Signing in from the web

- **Claude subscription:** "Sign in" runs `claude auth login --claudeai` on a pseudo terminal of the
  server's, with `CLAUDE_CONFIG_DIR` set to the account; the card shows the page it prints and
  types the code that page shows (pasted in the card) into its prompt. The login completes through
  Anthropic's own flow and the credentials are written by Claude Code itself; Socrates never sees
  or stores them. This keeps
  Socrates inside Anthropic's rules for third-party tools (no collecting or intermediating claude.ai
  tokens; an end user signing in to the unmodified binary is allowed).
- **Codex subscription:** device code shown natively in the web UI (`account/login/start
  {type: chatgptDeviceCode}` → URL + code → `account/login/completed`).
- **OpenCode:** "Sign in" opens a Shell terminal running OpenCode's own TUI on the account's data
  home, where every provider OpenCode offers is signed in to (`/connect`); the shell stays when
  OpenCode is quit. OpenCode writes the account's `auth.json` itself.
- **API keys:** a form; stored with the existing vault (AES-GCM) in the store.

### 4.3 Switching account in a running chat

- The chat header shows the account next to the model; a tap lists the agent's accounts with their
  5 h / weekly usage and "renews in" (existing usage strip data), the recommended one marked
  (existing headroom recommender).
- Switching while busy: interrupt is offered, or "switch after this turn" (queued).
- Mechanics: the host parks the CLI and relaunches it with the other account's env and the same
  conversation (`--resume` / `thread/resume` / same OpenCode session). The journal gets an
  `account.switched` divider in the chat.
- **Codex caveat:** encrypted reasoning items may be rejected under another ChatGPT account
  (openai/codex #25290, #36704). Spike S2 was waived by the product owner ("nice if it works, fine
  if not"): WP4 tries the switch with a real resume first; on `invalid_encrypted_content` it
  retries once with reasoning/compaction items stripped from the rollout, and only if that fails
  starts a fresh thread seeded with a handoff summary, telling the person.
- When an account hits its limit mid-turn (`rate_limit` event / error):
  - **Auto-switch on** (per-chat option in the chat's ⋮ and in the new-session sheet, default
    on since 2026-12-11): the host switches to the recommended account of the same agent that
    still has headroom, among the accounts Socrates may use automatically (each account's own
    setting in Admin → Accounts), and re-sends the interrupted turn ("continue"); the chat shows an `account.switched` divider
    with the reason. If no account has headroom it behaves as "off".
  - **Off:** the chat stops with a "Limit reached — renews in 2 h 10 min" card and one-tap
    "Continue with <account>" buttons; a push is sent.

### 4.4 Usage and costs

Limits are read per account (Claude OAuth usage endpoint per config dir, Codex
`account/rateLimits/read`, stream `rate_limit` events). The cost ledger keeps scanning the shared
transcript folders; each turn's account is recorded in the journal so costs can be split per
account.

### 4.5 Deleting an account a chat runs on

Decided 2026-12-02: deleting an account is always possible (except the agent's own sign-in the
migration moved in from HOME). Its chats are not moved anywhere by themselves - another account may
bill differently (a subscription or a key paid by use), and an Antigravity chat must never be moved
between Google accounts on its own - nor deleted: they are left **without an account**.

- The delete dialog says how many chats run on it and that they stay, with their history, without
  an account until one is chosen in each; the snackbar says the same afterwards.
- A chat at work finishes its turn on the deleted account and is then put to rest (park). The
  account's row goes at once; its folder (the sign-in, the CLI's own settings) goes once no agent of
  its chats runs on it any more, kept as a waiting removal across a restart. The conversations live
  in the agent's shared folder, so nothing of the history goes with it.
- The chat's row says `account_removed` (the deleted account's name) instead of `account`. The line
  over the chat says "No account" with a warning sign, as a link that opens the account menu with
  however many accounts there are. Send keeps the message in the composer, opens the menu and says
  why in the dock. The server refuses a message or a command (409, `code: no_account`) and starts
  no agent for such a chat; a message refused there (a page that did not know yet) is "Not sent",
  and goes again by itself once an account is chosen.
- Choosing an account is a switch as in §4.3: the row has the account at once, the agent starts on
  it with the same conversation, and the journal gets the `account.switched` divider.

## 5. `ask_user` — Socrates' own question tool

Yes, it has to be ours: Claude's AskUserQuestion is capped at 4 questions × 4 options with a 12-char
header and no explanation field, Codex's at 3 questions × 3 options, OpenCode's similar. One
Socrates tool, the same in all three agents, removes the limits and gives one UI.

### 5.1 Schema (what the model sees)

One question per call (revised 2026-11-27: a call held up to 20 before). A small model fills a flat
schema far more reliably than a nested batch, and the person's queue is global anyway: Home and
the question dialog walk the open questions of every chat, oldest first.

```jsonc
ask_user({
  "question": "Which database should the service use?",   // required, one sentence
  "blocks": "The schema migration and everything after it", // required: the work that waits for
                                             // the answer, in one sentence
  "header": "Database",                      // optional chip, ≤ 24 chars
  "kind": "single" | "multi" | "text" | "confirm" | "number",
  "options": [                               // 0..12 (single/multi)
    { "id": "pg", "label": "PostgreSQL", "description": "one line",
      "details": "markdown shown when expanded (snippets, diffs, pros/cons)",
      "recommended": true }
  ],
  "min": 1, "max": 3,                        // multi: how many; number: the range
  "default": "pg",                           // preselected
  "allow_other": true,                       // free-text answer (default true)
  "allow_delegate": true,                    // "You decide" button (default true)
  "context": "markdown",                     // why it matters, trade-offs, code, links
  "steps": ["markdown", "..."],              // 0..20: what the person must do before answering
  "sections": [                              // 0..10: further texts of the agent's own
    { "title": "What I tried", "body": "markdown",
      "tone": "note" | "info" | "warning" | "success", "open": false }
  ]
})
```

`askuser.Parse` turns it into the `ask` payload of one question (`Payload.Questions[0]`, its
`header` the chip, `blocks` the payload's own field), so the journal, the dialog and the answer line
keep one shape. A call in the earlier batch shape (`{title?, context?, steps?, sections?, questions:
[...]}`) is still taken, unadvertised, for a conversation that started before.

A call stands on its own: the person often answers from a notification or Home's list of
questions without the chat in front of them, so the tool description and the guidance tell the
model to put everything an answer needs into the call and never to point at earlier messages.

Beside it, on the same `socrates` server:

| Tool | Arguments | Returns at once |
|---|---|---|
| `check_questions` | none | the chat's `ask_user` questions, newest last (at most 20): id, state (`open`, `answered`, `withdrawn`, `closed`), the question, what it blocks, and an answered one's answer in words; with open ones, the reminder that answers arrive by themselves and are not to be polled for |
| `withdraw_question` | `question_id`, `reason` | takes an open question out of the person's queue (`ask.closed{code: withdrawn, text: reason}`): a message or an answer settled it, the agent found the answer itself, the plan changed, or a new question replaces it |

### 5.2 Answer (what the model gets back)

The call itself returns only the question's id (`ask_` and 8 hex digits) and what to do now:

```text
Question ask_3fa9c1d2 is now with the person. Their answer arrives by itself as a message, maybe
hours from now: do not wait for it and do not check for it. Now do all the work that does not
depend on it (waiting for it: <blocks>). Do not build on a guessed answer, except for a small
decision that is easy to undo: then go on with the option you recommended and say that you
assumed it. When only work that waits for open questions is left, end your turn with a short
summary of what is done and what waits for which question.
```

With other questions of the chat still open, the text goes on with them (`askuser.Queued`), one
line each (`- ask_…: the question`), and says to withdraw any that the new one replaces or that no
longer matter: the person should only see questions the agent still needs answered.

The answer arrives as a user message (`askuser.MessageText`): "The person answered your question
ask_3fa9c1d2", the question and the answer in words, what was waiting for it, then the JSON:

```jsonc
{ "answers": { "q1": { "selected": ["pg"], "other": null, "note": "keep it on 16",
                       "delegated": false, "skipped": false,
                       "attachments": [ { "name": "error.png", "path": "<data>/chats/<id>/attachments/error.png",
                                          "size": 48213, "mime": "image/png" } ] } },
  "general_note": "markdown or dictated text",
  "follow_up": null,     // or a counter-question from the person, which the model must answer
  "attachments": []      // files that go with the whole answer (the general note or the question back)
}
```
The person may skip the question, delegate it ("You decide"), add a note, or reply with a
counter-question instead of an answer, and attach files as to a message: the paperclip beside every
field of their words, a file pasted into the field or dropped on the dialog (`attach.js`, shared with
the composer). A file belongs to the question on screen (`answers.<id>.attachments`), or to the whole
answer when it is given with "Anything else?" or a question back (`attachments`); a file alone
answers a question. Each is uploaded to the chat at once, and only paths the upload route handed
out are taken (`checkAnswerFiles`, as `checkAttachments` for a message); `attachments` is left out
when empty. The message the answer becomes names each file by its path in its words, and carries
the files as a message does (`agent.AnswerAttachments`), so an image reaches the model as an image.

### 5.3 Delivery

- **Every agent, every `ask_user` call:** the adapter journals `ask{via: "message"}` and the call
  returns the text above at once; the answer goes as a user message (AGENT-HOST.md §4.4). Claude
  Code takes a message that comes during a turn at its next tool boundary, Codex as a steer, and
  OpenCode after the turn; an answer to an idle chat starts a turn. Nothing holds a tool call open
  for hours, so a parked host, a reboot or an interrupt changes nothing for a question.
  - **Claude:** the in-process MCP server; `check_questions` and `withdraw_question` read and
    close the host's asks directly (`agent.Questions`, `StartSpec.Questions`).
  - **Codex:** dynamic tools, the same on every model (the code-mode models had this already).
  - **OpenCode:** `socrates mcp-ask` sends the `ask` op with `via: "message"` and gets the ask id in
    the ack; `questions` and `withdraw_ask` (host protocol 6) serve the other two tools.
- **Waiting is ending the turn.** There is no tool that waits for an answer, so no model can poll.
  `check_questions` says that answers are not to be polled for.
- **Guidance** (`askuser.Guidance`, in every system prompt): ask as soon as the need shows, one
  question per call; then do all independent work; never build on a guess except a small decision
  that is easy to undo (a name, a default, a layout), which goes ahead with the recommended option
  and is said to be assumed - never for what is hard to undo (deleting, pushing to a shared branch,
  deploying, sending, migrating, paying); end the turn with what is done and what waits for which
  question; keep the open questions current - withdraw one the moment a message, an answer, the
  agent's own findings, a change of plan or a new question settles it; never end a reply with a
  question in text.
- **The open questions go with every message.** A message of the person's and an answer that goes
  to the agent carry, in a Socrates note after the text (`<socrates-note>`, `agent.AgentText`), the
  agent's open `ask_user` questions but the one answered (`askuser.OpenNote`, written by the host
  into the message's `note_after`), with the rule: withdraw a question only when the message settles
  it (gives the answer, decides the same thing, drops the work it was for); something else asked or
  said settles nothing. After the text, because weak models read a note before it as boilerplate
  and act on the words alone; the rule against withdrawing too much, because they took "may settle"
  as an order (measured with `TestLiveQuestionsStayCurrent`, below). Another chat's
  message and a scheduled start carry none.
- **A question is asked once.** An `ask_user` call that asks, word for word (case, spacing and the
  closing mark aside), what an open question of the chat asks puts nothing into the person's queue
  and returns "Nothing new was asked: question ask_… asks this already" (`askuser.AlreadyAsked`, in
  the MCP server and Codex's dynamic tool). A weak model (Mistral Small) went round asking the same
  question, withdrawing the last one as "replaced", and asking again; every lap was a notification.
- **Measured on real weak models.** `TestLiveQuestionsStayCurrent` (internal/agenthost, gated by
  `SOCRATES_LIVE_QUESTIONS=1`) runs the built binary's agent host with the real CLI on a real model
  through five cases: the person writes the answers as a message (withdraw them), writes about
  something else (keep the question), changes the plan (withdraw), answers one question with a note
  that settles another (withdraw that one), and makes the question wrong with a message that needs
  a new one (withdraw the old). Its doc comment says how to run it on Claude, on Codex and OpenCode
  through OpenRouter; a model is not a function, so it logs what the agent did and repeats a case
  with `SOCRATES_LIVE_RUNS`.
- **Subagents do not ask.** An answer reaches the main thread only, so a subagent's call is
  refused with "Only the main agent can ask the person: put this question into your result for
  the main agent." Claude: a call whose tool part has a parent (a subagent's); Codex: a call from
  a subagent thread. OpenCode cannot tell a subagent's call from the main agent's at the MCP
  server, so there only the description and the guidance say it.
- **Native questions** stay disabled (Claude `--disallowedTools AskUserQuestion`, OpenCode
  `question: deny`) and the system prompt points at `ask_user`. What still arrives (Codex Plan
  mode's `request_user_input`, MCP elicitations) is converted to the same payload and waited for
  as before: those mechanisms need their answer in their call.
- **Robustness:** a question survives everything. It is journaled when asked and stays open until
  it is answered or withdrawn: neither a message of the person's nor a Stop closes it, because the
  agent did not stop for it.

### 5.4 UI

- In the chat: an inline card with the title, a progress line ("2 of 5 answered") and the first
  open question; a question's `blocks` shows under it as "Waiting for this: …". A question the
  agent withdrew says so, with its reason, and can no longer be answered.
- A question reaches the person the moment it is asked: a chat with an open question counts as
  waiting for the person (Home's Questions card, the badge, the push, the chat list) even while its
  turn runs on; inside, the projection keeps the turn `busy` (AGENT-HOST.md §3).
- Touch mode / phone: the existing full-screen question dialog, one question per step, 64 px
  options, expandable option details, context collapsible, "Read aloud" (Google TTS) for question
  and context, dictation for free text and notes, Back/Next, "Send answers" at the end. A
  question of options has one field for the person's words: the answer (`other`) while nothing is
  chosen, a note to the choice (`note`) once something is.
- Steps show as a numbered list "Before you answer" above the questions (the batch's on the first
  step, a question's above its options); sections fold under their own titles (open ones and
  warnings show unfolded, a warning as a warning alert).
- Home's Questions card and the push notification carry the first question's text; the badge
  counts chats with an open `ask` (replaces the screen-digest logic in `asking.go`).

## 6. Storage: one local folder, S3 as backup

### 6.1 Layout (`SOCRATES_DATA_DIR`, default `/var/lib/socrates`)

```
socrates.db                 settings, logins, chats index, drafts, accounts, push, cost ledger
chats/<id>/events.jsonl     normalized chat history (§2.2)
chats/<id>/attachments/     files sent with messages (also copied to <workdir>/.socrates/uploads)
agents/claude/projects/     shared Claude transcripts (+ todos/, plans/)
agents/codex/sessions/      shared Codex rollouts (+ archived_sessions/)
agents/opencode/            OpenCode data dir (opencode.db, storage/) and config
accounts/<id>/              per account: CLAUDE_CONFIG_DIR | CODEX_HOME | OpenCode auth
                            (shared folders above are relative symlinks)
terminals/<id>/             Shell journal
vscode/, vscode-extensions/  the editors' kept settings (User/settings.json, keybindings, tasks, snippets)
                            and extensions; an editor's own data is sessions/<id>/vscode-data (not backed up)
backup.json                 S3 target + passphrase, 0600            (not backed up)
run/                        sockets, pids                          (not backed up)
cache/                      cloudflared, catalog, codex logs       (not backed up)
```
Working directories stay outside (workspace root, presets, custom paths) and are not backed up.
HOME-level agent folders (`~/.claude`, `~/.codex`, `~/.local/share/opencode`) are no longer used by
Socrates; every child gets its paths explicitly.

### 6.2 Backup engine (`internal/backup`, replaces `internal/mirror`)

- **Snapshot:** walk the data folder minus exclusions; SQLite files (Socrates' own and the agents'
  `opencode.db`, Codex `*.sqlite`) are copied with the SQLite online-backup API so a running agent
  never produces a torn copy.
- **Chunks:** files are split into 8 MiB chunks, each encrypted (existing vault, AES-256-GCM) and
  stored content-addressed as `chunks/<sha256>`. Append-only files (journals, transcripts) only
  upload their last chunk. A snapshot is a manifest `snapshots/<host>/<time>.json` (encrypted) of
  path → chunk list, mode, mtime.
- **Cadence:** every 10 min when something changed, on clean shutdown, and "Back up now".
  Retention: all snapshots for 48 h, one per day for 30 days, one per week for 6 months; unreferenced
  chunks are garbage-collected.
- **S3 client:** add multipart upload and streamed downloads (today's client caps responses at
  256 MiB and has no multipart).
- **Never on the hot path:** the app starts and runs without S3; a failing backup shows in Admin
  and as a notice after 24 h without a successful snapshot, nothing else.
- **Restore:** on a fresh server the setup page offers "Restore from backup": bucket credentials +
  passphrase → list of snapshots (host, time, size) → restore into the data folder → start.
  Absolute workdir paths that do not exist on the new machine are shown per chat with a "point to
  folder" action (chats stay readable either way). Two servers backing up into one bucket are
  told apart by host id; Admin warns when another host wrote a snapshot in the last 24 h.

### 6.3 Removed

`internal/mirror` (lease, fencing, hydrate, pending queue), `store/mirror.go` and its `touch()`
calls, `storage.go` bootstrap/connect mode/re-exec, `server/connect.go`, `server/storage.go`, the
storage step in `setup.html`, `js/storage.js`, the "Backed up" draft flag, the scheduler's lease
gate, `e2e/fakebin/fakes3` (replaced by a simpler fake for backup tests). About 10.7k lines.

## 7. What happens to every existing feature

Full inventory: research `02-feature-inventory.md`. Summary:

| Feature | Fate |
|---|---|
| Auth, logins, tunnel, Web Push, badge, PWA/sw.js, voice (dictation, TTS), admin, updates, diagnostics, watchdog, costs page, folders sidebar, shelves, Done sweep, rename, PreStart + scheduler, Home | **Keep** |
| Activity states, unread rule, `seq`, MovesRow | **Keep the model, change the sources** to journal events (busy = turn running, waiting = open `ask`, idle = turn ended) |
| Titles, spoken Status, Home one-line summary, turn outcome | **Adapt**: read the journal instead of the screen |
| New-session sheet | **Adapt**: agent → folder → model/effort → **account**; Shell → folder only |
| PreStart | **Adapt**: the draft becomes the first message |
| Uploads, paste/drop images | **Adapt**: message attachments (images as image parts, files as paths) |
| Usage strip, headroom recommender | **Keep**, keyed per account |
| Profiles | **Replaced** by accounts (§4) |
| Answer operator (`operator.go`), question extraction in `digest.go`, screen/title activity layers, Codex/OpenCode id discovery, theme forcing, initial-prompt file, agent key bar | **Delete** |
| tmux layer, `socrates.term.v1`, journal, `term.js`, key bar | **Keep for Shell** (and VS Code) |
| S3 store of record | **Replaced** by backup (§6) |

### 7.1 The chat view (new front end, Dashboard-Style rules)

- Message list keyed by `data-ds-key` (streaming never restarts animations), `morph()` only.
- Assistant text as Markdown (vendored renderer + sanitizer, pinned and checksummed like DS).
- Reasoning collapsed by default; tool calls as compact rows (icon, one-line summary, duration)
  that expand to input/output; file edits as a diff viewer; commands with their output; todo list
  pinned above the composer while a turn runs and its own place in the conversation is less than
  half in view; subagents and workflow agents as nested collapsible
  groups (a workflow shows its phases and every agent's live status, like `/workflows`); plan card.
  A question is never drawn in the conversation, where it scrolled away while the agent worked on:
  the top bar's Questions (`#questionsBtn`, shown while the chat has open questions, their count on
  its badge) opens the question dialog at them. Its answer is one quiet line where it was given
  (`answerLine`: "Answered: …", the questions and answers behind its "i"), not a message of the
  person's; an answer of this browser on its way is that line at the end, with its chip.
- Header: agent mark, title, model + effort picker, account picker with usage, Status (spoken),
  ⋮ (the chat's own menu - rename, statuses, compact, download, switch accounts at a limit,
  Ultracode, delete - with "This device…" last; an action sheet on a phone).
- Composer: autosaving draft (per chat, same conflict rules as PreStart), Outbox, attachments,
  dictation (a mic icon), slash-command palette (from the agent's command list), Stop as an icon
  in Send's place while busy (Stop and Send side by side once something is written during a
  turn), "queued" chips for messages sent during a turn.
- Phone: composer above the keyboard (existing `--app-h` handling), 48 px targets in touch mode,
  the bar one row; the chat's usage is the model menu's last item, and "Sent now, it waits until
  the agent is done" a line of its own above the bar.

## 8. Migration of this installation

Runs once, automatically, on the first start of the new version, with a backup of the old data
folder first (`<data>.pre-rebuild.tar`).

1. Create the new layout. Move `~/.claude` + `~/.claude.json` into a "Default" Claude account,
   `~/.codex` into a "Default" Codex account, `~/.local/share/opencode` + `~/.config/opencode` into
   `agents/opencode`; move transcripts into the shared folders and link them.
2. The five profiles whose folders were lost in the Docker → systemd move ("Team Sascha", …) become
   accounts **without** a login, marked "Sign in again".
3. Clean cut for agent sessions: their tmux TUIs are stopped and their rows removed (the CLIs'
   transcripts stay in the moved agent folders and in the backup, but Socrates does not show
   them). Shell sessions stay terminals. `~/.codex-multi` and `~/.config/opencode-multi-auth` are
   left alone.
4. The old S3 mirror objects are left untouched; the backup writes under a new prefix. Admin offers
   to delete the old objects once the first snapshot exists.

## 9. Tests

- Protocol fakes replace `faketui` for agents: `fakeclaude` (stream-json + control protocol),
  `fakecodex` (app-server JSON-RPC), `fakeopencode` (HTTP+SSE), each scriptable like `faketui`
  (slash commands drive scenarios: stream text, call tools, ask, hit a limit, crash).
- Host tests: kill the server mid-turn → turn completes, browser replays from seq; kill the host →
  resume; reboot simulation → park/resume path; two devices answering one question.
- Backup tests against a fake S3: incremental chunks, retention, GC, restore into an empty folder,
  torn-write safety of SQLite copies.
- e2e scenarios: the ~50 ADAPT scenarios ported, the operator/screen scenarios dropped, new ones
  for chat streaming, offline send, ask_user (phone + desktop), account switch, backup/restore,
  `design`. Real-binary smoke tests (one tiny prompt per agent, cheapest model) gated behind an
  env flag.

## 10. Work packages

Each package: one Opus implementer pass, one Fable review, fixes verified once (PROCESS.md).

| # | Package | Depends on | Content |
|---|---|---|---|
| WP0 | Spikes | – | S1 Claude: switch between two real logins mid-conversation. S2 Codex: resume across two ChatGPT accounts (needs fresh logins; both on this host are expired). S3 OpenCode: several `serve` on one data dir with per-process auth. S4 host in a systemd scope survives `systemctl restart socrates`. Results amend §3/§4. |
| WP1 | Data folder + backup | – | Layout, migration step 1, `internal/backup`, S3 multipart, restore on setup page, Admin backup card, removal of mirror/lease/connect |
| WP2 | Agent host + event model | WP0 (S4) | `socrates agent-host`, socket protocol, journal, parking, reattach, server client, fake adapter |
| WP3 | Claude adapter | WP2 | §3.1 incl. plan mode |
| WP4 | Codex adapter | WP2 | §3.2 |
| WP5 | OpenCode adapter | WP2 | §3.3 |
| WP6 | `ask_user` | WP3–5 | Tool, three transports, continue mode, fallback to message, native-question conversion |
| WP7 | Accounts | WP1, WP3–5 | Model, sign-in flows, API keys, switching, limits per account, recommender |
| WP8 | Chat UI | WP2 (API), then WP6/WP7 | §7.1, ask card + dialog, account picker |
| WP9 | Adapt the rest | WP8 | Activity sources, Home, push/badge, titles, Status, outcomes, PreStart, costs, new-session sheet |
| WP10 | Terminal = Shell only + cleanup | WP9 | Delete operator, digest questions, agent TUI paths, profiles; migration steps 2–4 |
| WP11 | e2e + docs | with every WP, final pass at the end | Fakes, scenarios, README, screenshots, DECISIONS/DESIGN updated |

WP1 and WP2 run in parallel; WP3–5 run in parallel.

## 11. Risks

| Risk | Mitigation |
|---|---|
| Protocols marked experimental change between CLI versions | Pin known-good versions in the catalog, generate Codex schema on update and diff it, real-binary smoke test in the update script before switching |
| Account switch breaks a Codex conversation | Spike S2; fallback handoff thread, explicit notice |
| Feature parity with the TUIs (commands the web UI does not know) | Slash-command palette passes unknown commands through; Shell terminal remains for anything else |
| Many processes | Parking idle chats; at most the active ones run |
| Anthropic's usage rules | Claude login only through Claude's own flow, unmodified binary; each subscription used by its owner |

## 12. Open questions

All questions of 2026-10-23 are answered and recorded in §1. WP0 is done: S1 (research/08),
S3 (research/06) and S4 (research/07) passed and are folded into §2.1, §3.1 and §3.3; S2 (Codex
across accounts) was waived, see §4.3.
