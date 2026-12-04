# Research 10: Google's Antigravity CLI (agy 1.5.22, 2026-12-02)

What Socrates' Antigravity chats are built on. Everything here was verified against the installed
binary (`agy --version` 1.5.22, linux x64, about 285 MB, a Go program) with a real Google AI Pro
account and a second, free one, unless it says otherwise. The adapter is
`internal/agent/antigravity` (AGENT-HOST.md §5.4); the launch policy is HARNESS-POLICY.md
"Antigravity".

## 1. Terms of service: what keeps an account safe

Google rewrote the Antigravity terms on 2026-12-01. They come down to this:

| Allowed | Forbidden |
|---|---|
| The **unmodified** `agy` binary, driven through its documented interfaces: interactive, headless, and the Agent Client Protocol (`agy acp`) | Using the OAuth token **outside** the Antigravity runtime (calling Google's endpoints with it, a proxy that resells or relays the models) |
| Several accounts of your own, each signed in by agy's own sign-in | **Pooling** entitlements across users, or **rotating** accounts to get past a quota |
| An API key (Gemini Developer API), billed by use | Hidden or undocumented flags that change where agy sends its requests |

The forum adds, from Google staff: switching accounts automatically when one runs into its limit
is treated as rotation, and so is running several accounts in parallel to multiply a quota.

So Socrates:

- runs only the unmodified binary, over ACP, with `--dangerously-skip-permissions` as its only
  non-default flag (a documented one);
- never reads, copies or refreshes the login file: it only checks that the file exists
  (`antigravity.SignedIn`), and agy writes it itself (`agy acp --login`);
- never uses the hidden `--cloud_code_endpoint` and does not set `GOOGLE_GEMINI_BASE_URL`;
- by default never moves an Antigravity chat to another Google account by itself: no automatic
  switch at a limit, a new chat on the first account, and a limit card's "Continue with" offering
  API keys only. These are Antigravity's account settings (HARNESS-POLICY.md "Accounts"), the
  "Safe" defaults the owner chose on 2026-12-02; the person may change them, and may switch a
  chat by hand in the account picker and run different chats on different accounts.

## 2. Installing and updating

- Manifest: `https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_amd64.json`
  (also `linux_arm64.json`): `{version, url, sha512}`. `url` is on `storage.googleapis.com`. The
  tarball holds one file, `antigravity`, at its root.
- `scripts/deps.sh` `dep_antigravity` installs it under `/opt/socrates/antigravity/<version>` and
  links it as `~/.local/bin/agy`, checking the SHA-512.
- agy updates itself unless `AGY_CLI_DISABLE_AUTO_UPDATE=true` is set. Every agy that Socrates
  starts has it set, so only Socrates' updater moves it.

## 3. Where agy keeps its state

`--gemini-dir <dir>` (default `~/.gemini`) holds everything:

| Path under the gemini dir | What |
|---|---|
| `antigravity-cli/antigravity-oauth-token` | the Google login, written with `AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1` (otherwise the desktop keyring). Never read by Socrates |
| `antigravity-cli/conversations/<session>.db` | a conversation (SQLite) |
| `antigravity-cli/brain/<session>/` | what agy keeps beside it (plans, task lists, artifacts) |
| `antigravity-cli/annotations/`, `conversation_summaries.db`, `implicit/`, `cache/` | indexes and caches |
| `antigravity-cli/log/`, `crashes/`, `builtin/`, `bin/agentapi` | logs, crash dumps, bundled assets |
| `config/mcp_config.json`, `config/projects`, `config/config.json` | settings |

Each Socrates account is a folder `<data>/accounts/<acct>/` whose `.gemini` is the gemini dir.
`conversations` and `brain` are relative links into `<data>/agents/antigravity/` that every
account shares (`antigravity.PrepareHome`). The link is computed from the physical path: a folder
that is itself a link on the way would otherwise make the link point elsewhere, and agy then fails
every save with "mkdir …/conversations: file exists".

**An account switch works.** Verified with two different Google accounts
(`TestLiveAntigravitySwitch`): a conversation started on one is resumed by the other's agy, and it
remembers. agy's `isForeignSession` / `foreignConversationDir` is about conversations of another
Antigravity app (the IDE), not of another account.

`agy models` and `agy usage` know no `--gemini-dir`: they run with `HOME` set to the account's
folder.

## 4. Signing in

`agy acp --login --gemini-dir <dir>` prints Google's OAuth page (PKCE, redirect
`https://antigravity.google/oauth-callback`), then
`Then paste the authorization code, or the full URL of the page you land on, and press Enter:`.
A wrong code: `Invalid authorization code. Try again.` Success: `Logged in as <email>.` It has no
timeout. Socrates runs it on a pseudo terminal, exactly like Claude Code's sign-in
(`accounts.StartAntigravity`), and takes the account's address from the last line.

## 5. The Agent Client Protocol as agy speaks it

`agy acp --gemini-dir <dir> --dangerously-skip-permissions`, JSON-RPC 2.0 over stdio, one message
a line.

**initialize** answers `protocolVersion 1`, `agentCapabilities{loadSession, promptCapabilities{image,
embeddedContext}, sessionCapabilities{resume, load, list, close, additionalDirectories},
_meta.antigravity{tier: true, systemPrompt{append: true}}}`, `agentInfo{name: "Antigravity ACP
Server", version}` and `authMethods`: `oauth-personal`, `oauth-business`, `gemini-api-key`,
`agent-platform`.

**authenticate** `{methodId: "gemini-api-key", _meta: {"api-key": <key>}}` (`apiKey` works too)
answers `{}` for any key, and nothing is written to disk. A bad key fails at the first turn (§6).
Without a login and without a key, `session/new` answers -32000 "Authentication required".

**session/new | resume | load** `{cwd, mcpServers, _meta: {antigravity: {systemPrompt: {append}}}}`.
The appended system prompt is taken on every new, resume and load, so a resumed chat gets the
current one. The result has `sessionId` (new only), `models`, `modes` (default, accept-edits,
plan), `configOptions`, and `_meta.antigravity.tier{name}` (e.g. "Google AI Pro").

- resume of an unknown session: -32603 "Failed to read session …; retry, or load it with
  session/load". Resume replays nothing.
- load of an unknown session: -32002 "Session not found: …". Load replays the history as
  `user_message_chunk`, `agent_message_chunk`, `agent_thought_chunk` and `tool_call` (final state)
  before it answers.

**configOptions**:

- `model`, whose values are families: gemini-4-neon, gemini-4-carbon, gemini-4-hydrogen,
  gemini-pro-orchestrator(-neon/-argon), claude-opus-5-5, claude-sonnet-5-5;
- `thought_level`: low, medium, high, xhigh;
- `mode`.

`session/set_config_option {sessionId, configId, value}` answers `{configOptions}` and also sends
`config_option_update`. `agy models` prints `slug\tLabel` lines with the effort as a suffix
(`gemini-4-neon-high`), which the model list folds into one model with its efforts.

**session/prompt** answers `{stopReason, usage{inputTokens, outputTokens, cachedReadTokens,
cachedWriteTokens, thoughtTokens, totalTokens}}`, with input + output + cachedRead = total. The
input excludes the cache, and the output includes the thinking. `session/cancel` (a notification)
makes it answer `cancelled`, and a running command ends `failed` with exit code -1.

**session/update** kinds: `agent_message_chunk`, `agent_thought_chunk`, `tool_call`,
`tool_call_update`, `plan`, `available_commands_update` (goal, compact, schedule, browser, plan,
grill-me, teamwork, learn, boost, agy-customizations, antigravity-guide, run-workflow, swarm),
`usage_update{used, size: 1048576}`, `session_info_update{title}`, `current_mode_update`,
`config_option_update`.

**Tool calls** carry agy's own `name` and `args` besides ACP's `title`, `kind`, `status`,
`rawInput`, `rawOutput{output, exit_code}`, `content` (`content` and `diff`) and `locations`:

| name | args | Socrates shows |
|---|---|---|
| `run_command` | `CommandLine`, `WaitMsBeforeAsync`, `toolSummary` | a command with its output and exit code |
| `read_file` | `Path` | a read (Read), the file's text once |
| `edit_file` | `Path`, `Target`, `Replacement` | a diff (Edit) |
| `write_file` | `Path`, `Content`, `Overwrite`, `ArtifactMetadata{RequestFeedback, Summary}` | a diff (a `diff` content without `oldText`; added when not `Overwrite`), or the plan card (below) |
| `search_web` | `query` | a web search (WebSearch); agy reports no result. agy has no tool that fetches a page |
| `invoke_subagent` | `Prompt`, `Role`, `TypeName` | one of agy's subagents (Agent), its role and task |
| `update_steps` | `steps[{title, status: pending\|in_progress\|done}]` | the turn's task list |
| `mcp_<server>_<tool>` | the tool's arguments | the MCP call, e.g. `mcp_socrates_ask_user` |
| `ask_question` | (arrives as `elicitation/create`) | a question in the person's Questions |

`run_command`'s output (in `content` and in `rawOutput.output`) is a report, not just what the
command printed:

```
Created At: 2026-12-02T12:02:50Z
Completed At: 2026-12-02T12:02:51Z
Command exited with code 0.

Command output:
notes.txt\r
```

The command runs on a terminal (CRLF line ends). Without output the last part is
"No output from the command.". A command a `session/cancel` cuts short ends `failed`, exit code -1,
"Command was terminated by signal or canceled.", before the prompt answers `cancelled`. The chat
shows only what was printed, and a cut-short command as interrupted.

**Plan mode.** In mode `plan`, agy writes its plan with `write_file` to
`<gemini>/antigravity-cli/brain/<session>/implementation_plan.md` with
`ArtifactMetadata.RequestFeedback: true`, and ends the turn. Socrates shows it as the plan card
(the plan's text, Approve or Keep planning), and the person's choice goes to agy as the next
message ("Answer to your plan: approved. Go ahead with it."). agy then carries the plan out
(`TestLiveAntigravityPlan`).

**`/compact`** compacts without a word: no text, no update, `end_turn`. The chat says it with a
compaction notice.

**elicitation/create** (agy's own `ask_question`) holds the turn until it is answered:
`{sessionId, toolCallId, mode: "form", message: "The agent has a question.", requestedSchema:
{properties: {q1: {type: string, title, oneOf: [{const: "1", title: "apple"}, …]}, q1_other:
{type: string, title: "Other", description: "Optional free-form answer to: …"}}}}`. Socrates
folds `qN_other` into `qN` as the answer in one's own words. The system prompt tells the model to
use `ask_user` instead, which never holds a turn.

**session/request_permission** does not come with `--dangerously-skip-permissions`. Socrates
answers one with `allow_always` (else `allow_once`) and a notice.

agy ignores an MCP server's `instructions`: the guidance for Socrates' tools goes through the
system prompt append.

## 6. Errors

- A quota or rate limit can come as a JSON-RPC error (`RESOURCE_EXHAUSTED`, 429).
- An error of the model's backend comes **inside the answer**: agy writes
  `⚠ agent executor error: generating and executing: Error 400, Message: API key not valid.
  Please pass a valid API key., Status: INVALID_ARGUMENT, Details: [...]` as an
  `agent_message_chunk` and ends the prompt with `end_turn`. The adapter takes the marker and
  everything after it as the turn's failure: a limit for `RESOURCE_EXHAUSTED` or a quota (its
  renewal read from "reset after 2h17m58s"), a refused sign-in for an invalid key or a 401, and a
  plain failure otherwise. The person reads "API key not valid. … (INVALID_ARGUMENT)".

**AI credits.** agy's `/config` has "Use AI Credits": with it on, a Google account's model keeps
running on paid credits after its quota instead of stopping. Socrates leaves the setting to the
person (it is the account's own, in its gemini dir), and an API key never uses credits.

## 7. Usage

`agy usage --json` (about 2 s) prints `command.data.groups[{name, buckets[{id, window: weekly|5h,
remaining_fraction, reset_time}]}]`. Groups are "Gemini Models" and "Claude and GPT models". A
bucket that was never used says it resets in 1970. Socrates reads it every 5 minutes at most per
account: Gemini's windows are the account's `5h` and `7d`, and the other group's are
"Claude and GPT 5h" / "… 7d".

For an account Google wants verified first (HTTP 403, reason `VALIDATION_REQUIRED`, seen on
2026-12-04 with 1.5.x), `agy usage` exits 1 and prints to stderr "Error: Eligibility check failed:
Your current account is not eligible for Antigravity. Verify your account to continue." followed
by "Please verify your account in your browser to continue:" and an
`https://accounts.google.com/v3/signin/continue?plt=…` page. A turn's error says
"transport error (PermissionDenied, HTTP 403): Verify your account to continue." with no page.
`agy models` still lists the models.

## 8. What is not used

- `--cloud_code_endpoint`, `GOOGLE_GEMINI_BASE_URL`: they would point agy elsewhere.
- `agy acp --login` with another flow, the keyring (`DBUS_SESSION_BUS_ADDRESS` is removed from agy's
  environment, and file storage is forced).
- `session/list`, `session/close`: Socrates keeps its own list.
- agy's own `/schedule`, `/teamwork`, `/swarm` and so on are in the chat's palette as agy's
  commands, sent as `/name args`. Socrates neither builds on them nor hides them.
