# Activity, Status, Agent and Audio mode — binding specification

Extends `docs/design/DESIGN.md` §A/§B/§D/§E/§F; nothing here contradicts `DECISIONS.md`. Where this file and DESIGN.md differ, this file wins for the four features below. Everything marked **[V]** was verified on tmux 3.6 on this machine while writing this.

> **Since the rebuild (REBUILD.md §7; WP9, WP10)** a chat's activity is reported by its journal
> (AGENT-HOST.md §3), not read off a pane, and **Status** reads a chat from its journal; the
> screen-reading layers went with the agents' terminals, and the Shell's process-tree layer holds.
> The **Agent** button and Audio mode were gone before (DECISIONS.md, 2026-09-02 and 2026-09-04).

> **Superseded (2026-09-02, branch `google-tts`):** the local Piper voice and
> `internal/piper` are gone. Reading an answer out loud is now Google Cloud
> Text-to-Speech (`internal/googletts`), called with an API key from
> Admin → Voice; `GET /api/voice/status` was replaced by `POST
> /api/voice/check`. Passages below that describe the local engine are
> history.

(a) per-session busy/idle in the sidebar with an unread mark; (b) a **Status** button that has a model describe the screen and Piper read it out; (c) an **Agent** button running a server-side operator loop that types into the pane; (d) an **Audio mode** for a phone in a car.

---

# A. The activity detector

## A.0 States, ownership, persistence

```go
// internal/termux/activity.go
type State string
const (
    StateUnknown State = "unknown" // no usable evidence yet
    StateBusy    State = "busy"    // the harness is working
    StateIdle    State = "idle"    // waiting for a new instruction
    StateWaiting State = "waiting" // needs the user: permission, question, menu
    StateTasks   State = "tasks"   // turn over, but something it started still runs
)
type Activity struct {
    State  State  `json:"state"`
    Unread bool   `json:"unread"`
    Since  int64  `json:"since"`          // unix ms of the last committed change
    Source string `json:"source"`         // "exact"|"screen"|"quiet"|"pane" — hover-only detail
    Note   string `json:"note,omitempty"` // e.g. "permission prompt" — hover-only
}
```

<!-- rev: tasks --> **`tasks`** is the turn that has ended while something it started — a background shell, a Monitor, a background terminal, a background sub-agent — is still running. It is neither busy (nothing is being worked on, so no spinner) nor done (Claude Code and OpenCode take the turn up again the moment that work reports back), and it is drawn as such (§D.1). `working(s)` = busy or tasks is the test every "the work finished" rule below uses. Where each harness says so, all verified on the real programs (Claude Code 2.1.281, Codex 0.158.0, OpenCode 1.18.32):

| Harness | Exact | Screen (visible pane only, `capture-pane -p -J` with no `-S`) |
|---|---|---|
| **Claude** | the session file's `"status":"shell"` — Claude Code's own word for idle with a non-terminal `local_bash` task, which a background Bash and a shell Monitor both are. A background sub-agent is *not* this: Claude keeps its turn open until the agent is done (`✻ Waiting for 1 background agent to finish`, status `busy`), so it is busy, by Claude's own account | the bottom bar's pill, within the last 12 non-blank lines (a background sub-agent's list sits below the bar), first on the bar or straight after its mode: `⏵⏵ bypass permissions on · 1 shell ·`, `⏸ manual mode on · 2 shells, 1 monitor ·`, the same in every permission mode. The transcript's `done 12:55 PM · 1 shell still running` is history, a pill is never followed by a word, and a diff quoting the bar starts with a line number |
| **Codex** | none: the title says idle | `N background terminal(s) running · /ps to view · /stop to close` on the last 10 non-blank lines. Codex does **not** take a turn when the terminal ends; it takes the line away, so `tasks → idle` is how its work ends |
| **OpenCode** | the event stream: a busy sub-agent (a session whose `parentID` is set, learnt from `session.created`/`session.updated`, or `GET /session/:id` for a session the stream never introduced) while no session of its own is busy. Background sub-agents are behind `OPENCODE_EXPERIMENTAL_BACKGROUND_SUBAGENTS` in 1.18; a foreground sub-agent keeps its parent busy, so without the flag this never fires. A session of unknown parentage counts as one of its own (busy) | none |
| **Shell** | — (a tool: no status at all, §D.1) | — |

The screen look runs only on an idle answer that came from the exact layer or a recognised screen — never on thirty seconds of silence alone — and after the runaway guard, which is about a spinner that never stops, not about a pane that is quiet by design. It captures the **visible** pane, because tmux's `scroll-on-clear` keeps a cleared screen in the history and a line a program took away would otherwise still be found. And it captures again only once the pane has printed something since the last look (`#{window_activity} ≥` the second of that look), so an idle screen that sits still for an hour costs one fork, not one every two seconds.

`State` lives **only in memory** on the `Manager`, like `sizeOwner`: it is re-derived from a live pane every second, so a persisted copy could only ever be stale. No store migration.

`Unread` **is** persisted — also without a migration, in the existing kv: key `activity.unread`, value `{"<sessionID>": <unixMilli>}`, written through `store.SetJSON` on every change (rare: one per finished turn) and read back in `StartActivity`, dropping ids that no longer exist.

## A.1 The tick

Own goroutine and ticker, started from `Manager.Start` after `Adopt`, stopped with the manager. `ActivityInterval = 1 * time.Second`. One tmux command per tick for **all** sessions — a second `list-panes -a`, kept apart from the lifecycle poll (§A.9) so neither can break the other's parsing:

```
tmux -S sock list-panes -a -F '#{session_name}|#{pane_dead}|#{pane_pid}|#{window_activity}|#{pane_current_command}|#{pane_title}'
```

parsed with `strings.SplitN(line, "|", 6)`. Every field before the title is `|`-free by construction; **the title is last because Codex's approval title contains a pipe** (`[ . ] Action Required | SocratesAgent`) and `SplitN` hands it back whole. **[V]** all six formats populate on 3.6. `#{pane_activity}` does **not** exist; `#{window_activity}` does, is the epoch second of the pane's last output, and is exact per session because a Socrates session is one window with one pane **[V]**.

Everything else a layer needs is free (a small `os.ReadFile`, a goroutine already running) or is only paid when the layer above is unavailable (`capture-pane`, at most every 2 s per session). A hundred sessions cost one fork per second.

## A.2 Layers, per harness

`L1` exact, `L2` output quiescence (harness-independent, always available), `L3` screen scrape. Confidence: `exact` 3, `screen` 2, `quiet` 1.

| Harness | L1 (exact) | L3 (screen, `capture-pane -p -J -S -40`) |
|---|---|---|
| **Shell** | idle ⇔ `#{pane_current_command}` == the launched shell's basename **and the shell has no child process** (`/proc/<pane_pid>/task/*/children` all empty; `ps -eo pid=,ppid=` elsewhere); anything else → busy. Never `waiting`. **[V]** (`bash` at the prompt, `sleep` while `sleep 4` runs). <!-- rev: fable --> The children check is not optional: `bash script.sh`, `sh -c …`, a `#!/bin/bash` script or a nested interactive shell all report `bash` as the foreground command and would otherwise read as idle for their whole run. A nested idle shell reads as busy under this rule; that is the cheaper mistake. | none needed; L2 only |
| **Claude** | `<home>/.claude/sessions/<pid>.json` → `.status` ∈ `idle`\|`busy`\|`waiting`, `.waitingFor` → `Note` | busy `esc to interrupt`; waiting `Do you want to proceed\?`; idle: neither, and a line `^\s*❯\s*$` or `⏵⏵ ` present |
| **Codex** | `#{pane_title}`: contains `Action Required` → waiting; first rune in U+2800–U+28FF (Braille spinner) → busy; **equal to `filepath.Base(plan.Cwd)`** → idle; anything else (empty, the hostname tmux shows before the first OSC title, an unexpected format) → unavailable <!-- rev: fable --> — an unrecognised title must never *assert* idle, it falls through to L3 | busy `esc to interrupt`; waiting `Press enter to confirm or esc to cancel`, `Would you like to make the following edits\?`, `Press enter to continue`; idle `Ask Codex to do anything` |
| **OpenCode** | SSE `GET http://127.0.0.1:<port>/event` (Basic auth): `session.status` → `.status.type` `busy`\|`retry` → busy, `idle` → idle; `permission.asked` → waiting; `permission.replied` → busy. If SSE will not connect: `GET /session/status?directory=<workdir>` per tick — any `"busy"` entry → busy, empty map → idle **[V]**. <!-- rev: fable --> The port is per Socrates session (`OpenCodeAccessOf(id)`), so several OpenCode instances never share a stream. Within one stream keep a **set of busy `sessionID`s** (parent and sub-agent sessions both emit `session.status`): busy while the set is non-empty, idle when it empties — an `idle` for one id must not clear another's `busy`. On every (re)connect seed the set from one `GET /session/status` first, because the stream carries deltas only and a status change during the gap would otherwise be missed, and seed the waiting set from `GET /permission?directory=<workdir>` (a JSON array of the open prompts, `[]` when there is none) in the same poll — a session holding a prompt reports `busy` in the status map, so without the second seed a prompt raised while the stream was down would read as work in progress for ever. **A successful `/permission` answer is authoritative and replaces the waiting set**; it is also re-read every 12 s *while the stream is up* (same mutex as the events, so the two never interleave), because a prompt can vanish with no reply anybody can match — session aborted or deleted, a lost frame, a `requestID` that is not the id it was asked under — and the reply event is otherwise the only thing that retires one. The answer is worth one of **three** things, not two. *Failed* (transport error, timeout, 5xx, undecodable body) is ignored rather than believed: it costs neither the busy seed nor the prompts, and each read gets its own 5 s budget so it cannot spend the status poll's; three consecutive failures drop the waiting set, because an unconfirmable prompt must not pin a row to `waiting` for the life of the session. *Absent* (404/405 — the server does not serve the endpoint) takes **nothing**: it never touches the waiting set, never counts towards the failure budget, and switches the watcher to events-only, logged once, with no further reconciles. A request cancelled by the watcher stopping is neither — the outcome is dropped before the lock. *OK* replaces the set, with two carve-outs for what the answer cannot have known: a prompt whose `permission.asked` arrived **after the request was sent** is carried over (the answer describes the moment it was computed), and an **empty** `[]` is believed against a prompt only if that prompt was listed by a non-empty `/permission` answer at least once (`confirmed`) or is older than one reconcile interval — `?directory=` filters by directory, so a workdir that does not match the server's answers `[]` to a prompt that is genuinely open, and a just-asked event-only prompt outranks that; an older one does not, or a real directory mismatch would pin the row for the life of the session, and the session-idle rule still covers it. Prompts are **keyed by session**: an **idle** session drops that session's prompts, because a session holding one always reports busy, so idle is proof it is gone. Idle is spelled two ways and only two — a `session.status` of exactly `idle` on the stream, and a session absent from a `/session/status` map that was fetched *and* decoded. Any other `session.status` type leaves the busy set (it is not busy) but retires no prompt: only the idle OpenCode spells out is proof. The seed's half of the rule runs on every poll whose `/permission` answer was not *OK* — *failed*, and *absent* as well, because on an events-only server that poll is the only thing that can retire a prompt answered while the stream was down; an *OK* answer needs no witness, it replaces the set outright. A prompt whose `permission.asked` carried no `sessionID` cannot be retired this way at all — there is nothing to look up in the map — and is left to the reply event, to ageing out against an empty `[]`, or to the failure budget. `permission.asked` → waiting until the matching `requestID` is `replied` (the older `permission.v2.*` names are still accepted, but OpenCode 1.17.13 does not emit them) | waiting: the card's own furniture — `△ Permission required`, or the button row `Allow once   Allow always   Reject … ctrl+f` — asked **before** busy and idle. The **heading alternative is the one that carries narrow widths**: captures at 45, 60, 80, 100 and 120 columns show the button row wrapping onto its own `┃`-prefixed line below ~80 columns, so `Reject … ctrl+f` stops matching at 60 and 45 while `△ Permission required` matches at every width (the verbatim 45×20 and 60×20 cards are rows in `TestScrapeScreens`). The words `Permission required` on their own are *not* the pattern: `capture-pane -S -40` reads 40 rows of history as well as the pane, and the composer paints the same `┃` gutter the card does, so a typed line or a transcript quoting the phrase would otherwise scrape as waiting. At 120×40 the card covers the bottom bar; at taller sizes the bar survives next to it, which is why waiting is still read before the `ctrl+p commands` idle literal; busy `esc interrupt` (no "to" — a different literal from the other two); idle `ctrl+p commands` present and `esc interrupt` absent |

**Claude pid resolution.** `#{pane_pid}` first: tmux `exec`s our argv directly (`new-session … -- argv…`, manager.go:596), so it is the harness's own pid. If `<home>/.claude/sessions/<pane_pid>.json` is absent, walk the pane's descendants once (Linux `/proc/<pid>/task/*/children`, depth ≤ 3, ≤ 64 pids; otherwise `ps -eo pid=,ppid=`) and take the descendant that has such a file, newest mtime. Cache per session; drop it when the file has been absent for 3 ticks, when `pane_pid` changes, or on `ResetActivity`. `<home>` is `plan.Env["HOME"]`, else `os.Getenv("HOME")`. <!-- rev: fable --> A file only counts when its `.pid` equals the candidate pid **and** its mtime is not older than that process's start time (`/proc/<pid>/stat` field 22 against btime; elsewhere `ps -o lstart=`): `~/.claude/sessions/` is never garbage-collected, so after a reboot a recycled pid can point at a dead session's file that still says `busy`. `claude --resume` after re-adoption is the ordinary case — a new pid, a new file, the old one ignored because it is keyed by a pid that is not in the pane's tree. Codex's title needs tmux's `allow-set-title` at its default `on`; the generated conf sets `set-titles off`, which is a different option (the outer terminal's title) and does not interfere.

**OpenCode access.** `harnesses.OpenCodeAccess(id)` falling back to `plan.json` — the existing `termux.openCodeAccess(id, plan)` (ensure.go:423) already does this and is why port and password survive a server restart. Promote it to `func (m *Manager) OpenCodeAccessOf(id string) (harnesses.ServerAccess, bool)` reading `readPlan(id)` itself. One SSE goroutine per running OpenCode session, reconnect backoff 1 s → 15 s, started on launch/adopt, cancelled on exit, delete and `ResetActivity`.

**L2, quiescence** (all harnesses, from `#{window_activity}`): last output ≤ `QuietBusy` (2 s) → busy; ≥ `HardQuiet` (30 s) → idle; between → no answer. This works because all four TUIs repaint a spinner line several times a second while working, so "no bytes for thirty seconds" is a real fact, and a hung harness emits nothing at all.

**No hook or notify injection.** Claude's `Stop`/`Notification` hooks, Codex's `notify` and OpenCode's plugins are deliberately **not** used: each adds a config surface, an argv/TOML quoting risk and a child process running inside the harness, in exchange for confirming what L1 already reports exactly and for free. Claude's file carries `waiting`, which no hook does; Codex's title carries approval, which `notify` does not. The budget buys L3 instead, which is needed regardless.

## A.3 Arbitration

Per session, per tick, in order:

```
1. pane missing or #{pane_dead}=1 -> commit(unknown), source "pane"; stop this session.
2. obs := L1()
   - unavailable but seen within the last ExactMissTicks(3) ticks -> reuse the last L1 answer.
   - Claude's file is NOT judged by statusUpdatedAt: it is only rewritten on a state change, so a
     long turn legitimately carries an old timestamp. It is fresh while the file exists and the
     pid is alive; it is unavailable when the file is gone.
3. obs unavailable -> obs := L3()   (scrape, at most ScrapeEvery(2s) per session)
4. obs unavailable -> obs := L2()
5. obs unavailable -> obs := {unknown}
6. Runaway guard. Committed busy with no L1 answer for BusyCeiling(120s) -> L1 is dropped for this
   session until it answers again, and 3/4 decide. If L2 then says idle (HardQuiet: 30 s with no
   output at all), commit idle whatever L3 thinks. This is what makes "spins for ever" impossible:
   a pane that is alive and silent for thirty seconds with no exact signal is idle.
   <!-- rev: fable --> Quiescence never overrides an exact answer. A live L1 `busy` wins over any
   amount of silence, without a ceiling: a five-minute test suite that prints nothing is `busy`
   for Claude (file says busy), Codex (spinner title keeps animating), OpenCode (SSE busy) and the
   Shell (foreground command is not the shell / the shell has a child). Step 6 exists only for a
   session whose exact source is gone; and since all three TUIs repaint a spinner or a running
   timer several times a second while a tool runs, thirty seconds of no bytes from a TUI with no
   exact signal is idle in practice too. `BusyCeiling` counts from the tick L1 last answered, not
   from the busy commit.
7. Waiting is sticky against quiescence. Once waiting is committed L2 may not move it — a
   permission prompt is silent by nature and may sit for an hour while the user drives; L1, L3
   (a recognised non-waiting screen) and pane death may. <!-- rev: fable --> When L1 and L3 are
   both unavailable, L2 idle releases waiting only after an input frame has been accepted for the
   session since the waiting commit (`NoteInput` records the time): the prompt was answered and
   thirty silent seconds followed. Without such an input, waiting stays — there is no
   `WaitCeiling` to `unknown`, because a prompt that is still on screen is more useful shown than
   blanked, and a static ring cannot "spin for ever".
```

`commit(next)` debounces: `busy` immediately (the spinner must appear at once); `waiting` immediately; `idle` and <!-- rev: tasks --> `tasks` after **2 consecutive ticks** (`IdleSettle`) — this is the anti-flicker between two tool calls; `unknown` after 3 consecutive ticks (`UnknownSettle`) so a transient read failure never blanks a row.

Constants, all in `activity.go`: `ActivityInterval 1s · ScrapeEvery 2s · IdleSettle 2 ticks · UnknownSettle 3 ticks · ExactMissTicks 3 · BusyCeiling 120s · HardQuiet 30s · QuietBusy 2s`. <!-- rev: fable --> (`WaitCeiling` removed, see step 7.)

On a committed change (state, note or unread) the manager fires `Config.OnActivity(sessionID string, a Activity)` — a third callback beside `OnExit`/`OnSize`, wired in `server.go` the same way.

## A.4 Unread

One server-side rule: `markUnread = (working(prev) && !working(next)) || (prev != waiting && next == waiting)` — work finished, or the agent started needing you. `unknown` counts as "not busy", so a pane that dies mid-turn also marks unread: something ended and nobody saw it. <!-- rev: tasks --> `busy → tasks` marks nothing: a turn that leaves a shell running has not finished, and Claude and OpenCode will take it up again when the shell reports back — marking it would chime twice for one piece of work, once too early. The mark comes on the way out of `tasks`: `tasks → busy → idle` when the agent reports on the work, `tasks → idle` when it ends on its own (Codex), `tasks → unknown` when the pane dies. A turn that leaves something running for good (a dev server) stays `tasks` and is never announced, which is what that row honestly is.

`MovesRow` is `next == busy || prev == busy || prev == tasks || next == waiting`: leaving `tasks` is work ending, as leaving busy is, and a detector that comes up to find a session already in `tasks` moves nothing, as one that finds it idle does not.

<!-- rev: fable --> **And only for a session that has been asked something.** Every harness is busy while it starts up and idle the moment it is ready, so the rule above fired once on the first second of every session that was ever created — a bold row, a chime and a notification saying that a window had finished opening. `track.asked()` is the test: has anything been typed into this pane since it was launched (`NoteInput` from the socket, `NoteTyped` from `SendKeys`). A relaunch clears it with the rest of the track. The browser chimes and notifies on `unread` for the same reason, so this one test covers all three. See DEVIATIONS.md, "Starting a session is not work that finished".

Cleared by, and only by: any input frame accepted for that session (`termConn.onInput`, after the write succeeds → `manager.NoteInput(id)`), the `read` control frame, or `POST /api/sessions/{id}/read`. Focus alone does not clear it; the frontend never bolds the attached session (§D.1), so "focus it and type" is covered by the input rule without the server knowing about focus.

## A.5 Lifecycle edges

- **Pane exits / process dies** — step 1: `unknown`, unread per §A.4, OpenCode watcher cancelled, Claude pid cache dropped. The existing `exit` frame is unchanged and still owns the overlay.
- **Harness restart / resume / relaunch** — `Manager.ResetActivity(id)` from `Relaunch` and `resume`: state → `unknown` (uncommitted, so it re-settles), caches dropped, OpenCode watcher restarted. Unread is **not** cleared: work that finished before the restart is still unread.
- **Server restart / re-adoption** — nothing to restore: every state is `unknown` until the first tick, one second later. Unread comes back from kv. `StartActivity` starts an SSE watcher for every adopted OpenCode session.
- **Session created before this feature existed** — no special case: every input comes from the live pane or `plan.json`, and both exist for every session ever created. If `plan.json` is unreadable, Shell falls back to the set `{sh,bash,zsh,fish,dash,ksh,ash,busybox,login}` for "this is the shell itself".
- **Signal source unavailable** (no Claude session file, OpenCode refusing, empty Codex title) — steps 3–6: scrape, then quiescence, then the runaway guard. A session never sticks.
- **tmux unreachable** — the tick returns without touching any state. `unknown` settles only when the command *succeeded* and the session was absent, never on an error.

## A.6 Go surface

New `internal/termux/activity.go`:

```go
func (m *Manager) StartActivity(ctx context.Context)
func (m *Manager) ActivityOf(id string) Activity
func (m *Manager) Activities() map[string]Activity // running sessions only
func (m *Manager) NoteInput(id string)             // clears unread, fires OnActivity
func (m *Manager) MarkRead(id string)              // same, from an explicit read
func (m *Manager) ResetActivity(id string)
```

New `internal/termux/screen.go` — the primitives (b) and (c) also need:

```go
// CapturePane returns the last n lines of the pane, joined, free of escapes.
// tmux: capture-pane -p -J -t soc_<id> -S -<n>   [V]  (trailing blank lines trimmed)
func (m *Manager) CapturePane(ctx context.Context, id string, lines int) (string, error)

type Key struct {
    Text string        // literal UTF-8; sent as send-keys -H <hex bytes…>  [V]
    Name string        // a tmux key name: Enter, Escape, Tab, Up, C-c, …   [V]
    Wait time.Duration // sleep after this action, capped at 10s
}
// SendKeys types into the pane with `tmux send-keys`, which needs no attached viewer — an
// operator run keeps working with every browser closed.
func (m *Manager) SendKeys(ctx context.Context, id string, keys []Key) error
```

`-H` (hex) rather than `-l` for text: byte-exact for UTF-8 and immune to version differences in how `-l` treats backslashes; **[V]** both forms tested.

## A.7 Tests

**Unit, `internal/termux/activity_test.go`, no tmux.** The layers sit behind

```go
type snapshot struct{ row store.Session; pane paneLine; plan harnesses.LaunchPlan; now time.Time }
type observation struct{ state State; note string; ok bool }
type source interface{ Read(ctx context.Context, s snapshot) observation }
```

with a registry `map[config.Harness]source` and a test-only `m.setSource(kind, src)`. A `fakeSource` plus a fake clock drive table tests over tick sequences, asserting the committed state **and** the exact `OnActivity` calls. Required rows: busy→idle debounce (one stray idle tick does not commit); idle→busy immediate; waiting sticky against quiescence; L1 vanishing → L3 → L2 ladder; `BusyCeiling`+`HardQuiet` releasing a stuck busy; **L1 busy with 5 minutes of silence stays busy** (the long silent tool run) <!-- rev: fable -->; waiting with L1/L3 gone is released by L2 only after a `NoteInput`, and never without one; Shell with `pane_current_command == bash` but a child process is busy; Codex with a hostname title is unavailable, not idle; a Claude file older than its process start is ignored; OpenCode two busy ids and one idle keep busy; pane death mid-busy sets unread; `NoteInput` clears it; unread survives a manager rebuild through kv; `ResetActivity` keeps unread and drops state.

**Parsing**: `parseActivityPanes` against a literal Codex line whose title contains a pipe; each harness's L3 regex set against the verbatim busy/idle/prompt screens in the research file, all four harnesses.

**Against real tmux** (existing `main_test.go` harness, isolated socket): `#{pane_current_command}` flipping `bash`→`sleep`→`bash`; `CapturePane` returning what was echoed; `SendKeys` delivering text and named keys with no viewer attached; the six-field format parsing.

**e2e fake — `e2e/fakebin/faketui/main.go`.** New commands, behaviour chosen from `os.Args[0]` so one binary tests all four harnesses:

- `/busy <ms>` — paint that harness's real busy furniture (`✻ …esc to interrupt` for claude, `Working (Ns • esc to interrupt)` for codex, `⠏ Thinking` + `esc interrupt` for opencode), repaint every 100 ms, **and** drive the exact signal: write `~/.claude/sessions/<pid>.json` with `{"pid":…,"status":"busy","statusUpdatedAt":…}`, emit a Braille-prefixed OSC 2 title for codex, emit `session.status`/busy on the opencode SSE stream. After `ms`, revert everything to idle.
- `/ask` — the verbatim permission screen for that harness, plus the one signal that harness really carries: `"status":"waiting","waitingFor":"permission prompt"` in the session file for claude, the `[ . ] Action Required | <dir>` OSC title for **codex only**, `permission.asked` on the SSE stream for opencode (which is also listed by `GET /permission` until it is answered — the `directory` query is ignored, one fake is one session in one directory). Cleared by Enter, `1` or `y`, which also emits `permission.replied` and empties `/permission`.
- `/hang <ms>` — busy furniture on screen, then **no output and no signal updates at all**: the `BusyCeiling`/`HardQuiet` test.
- `/nofile` — stop maintaining the Claude session file: the "signal source unavailable → scrape" test.
- <!-- rev: tasks --> `/bg <ms>` — a turn that ends with work left running, in each harness's own words (§A.0): `"status":"shell"` and the `· 1 shell ·` pill for claude, the idle title and `1 background terminal running` for codex, a `session.created` with a `parentID` and that child busy under an idle parent for opencode (and `GET /session/:id` naming the parent). After `ms`, claude and opencode take a short turn of their own, as the real ones do; codex only clears the line. The `tasks-*` scenarios drive it.
- `/title <text>` — raw `ESC]2;<text>BEL`.
- opencode mode gains, on the HTTP server it already runs: `GET /event` (SSE, heartbeat every 10 s, emitting the events above) and `GET /session/status` (the map form) — the fake OpenCode server.

---

# B. Server API

## B.1 WS frames

Server→client on the per-session socket, `map[string]any` with key `t`, like every existing frame:

```json
{"t":"activity","sessions":{"<id>":{"state":"busy","unread":false,"since":1788362216000,"source":"exact","note":""}}}
```

Sent to **every open `termConn`, whatever session it is attached to** — a new `Server.broadcastAll(frame func(*termViewer) any)` beside `broadcast`. Only changed sessions are in the map. This is what keeps the sidebar live for sessions nobody is watching without a poll; `refreshList()` and `hello` are the catch-up path when no socket is open at all.

`helloFrame` gains `"activity": {"<id>": {…}}` (the full map, every running session) and `"agent": {…}|null` (§B.4), so a reconnect or reload re-renders both without a request.

Client→server, in `onControl`'s switch: `{"t":"read","id":"<sessionID>"}` → `manager.MarkRead(id)`. The id is explicit because the sidebar clears unread for rows that are not the attached session.

## B.2 Session list

`sessionView` (sessions.go:75) gains one field, so the poll path carries everything: `Activity termux.Activity \`json:"activity"\``, populated by `s.view` from `s.manager.ActivityOf(row.ID)`. `GET /api/sessions` and `GET /api/sessions/{id}` are otherwise unchanged.

## B.3 REST

```
POST /api/sessions/{id}/read         -> 200 {"session":<view>}
POST /api/sessions/{id}/status       -> 200 {"text":"…","language":"de","state":"idle","model":"…"}
POST /api/sessions/{id}/agent        {"prompt":"…"} -> 202 {"run_id":"…"} | 409 while a run is live
POST /api/sessions/{id}/agent/cancel -> 200 {"ok":true}
GET  /api/sessions/{id}/agent        -> 200 {"run":<run>|null}
```

All under `s.auth`, all resolving the row with the existing `s.session(w, r)` helper. New file `internal/server/assist.go`.

**TTS is not in the status response.** The browser takes `text` and calls the existing `POST /api/voice/speak` through `voice.js`'s `speak()`. That path already owns the length-scaled deadline, the "Piper is still installing" 503 and the stop/generation logic; the audio is ~150 KB with no business in a JSON body; and the same text is shown as well as spoken. `/api/voice/speak` needs no change. `language` is echoed from `settings.voice.language` so the page can label it.

## B.4 The operator run

One run per session, in a goroutine owned by the `Server` (`agentRuns map[string]*agentRun`, mutex-guarded), started by the POST and **outliving the browser** — a phone that locks mid-run comes back to a finished run. `agent/cancel` cancels its context; so does deleting the session.

```go
type agentRun struct {
    RunID, Prompt, Phase, Action, Note, Summary, Error string // phase: thinking|acting|waiting|done|error
    Step int; Done bool; Started int64                        // Action is a short human sentence
}
```

Every phase change is broadcast with `s.broadcast(sessionID, …)`:

```json
{"t":"agent","run_id":"…","step":3,"phase":"acting","action":"pressed Enter","note":"…","done":false,"error":"","prompt":"…","summary":"","started":1788362216000}
```

<!-- rev: fable --> The `<run>` object in `GET …/agent` and in `hello.agent` is this frame without `t` — the same keys (`run_id, step, phase, action, note, done, error, prompt, summary, started`), so the page renders a run from any of the three sources with one function. `prompt` is included because for a dictated question it is the transcript the user never saw.

WP1 provides the transport (`broadcast`, `broadcastAll`) and a pass-through `func (s *Server) emitAgent(sessionID string, payload map[string]any)`; WP2 only fills the payload.

**The loop.** Budget: `MaxSteps 12 · MaxWall 10m · MaxActionsPerStep 8 · MaxTextRunes 2000` per text action.

```
1. wait until ActivityOf(id).State != busy, up to 120s          (phase "waiting")
2. screen := CapturePane(id, 200)
3. ask the model: temperature 0, max_tokens 800, Chat(ctx, req, nil)   (phase "thinking")
4. validate and execute: one send-keys call per action, 120ms apart    (phase "acting")
5. wait for the state to leave busy again — as long as it takes within MaxWall (phase "waiting");
   the 90s bound applies only while the state is `unknown` (no detector answer to wait for)
6. step++; stop on done, on a cap, or when the pane dies
```

<!-- rev: fable --> Step 5 is bounded by `MaxWall`, not by a per-step timeout, so a single long tool run (a test suite, an install) costs one step and not one step per 90 s: with a 90 s cap a ten-minute build would have exhausted `MaxSteps` on screens that all said "still working". A run that is cancelled or whose pane dies mid-wait ends with `phase:"error"` and a plain `error` string. The run lives only in memory: after a server restart `GET …/agent` answers `null` and `hello.agent` is `null`; the page drops its progress line and says so in a toast.

**Action schema** — a bare JSON object, nothing else:

```json
{"actions":[{"text":"select the fable model"},{"key":"Enter"},{"wait_ms":500}],
 "done":false,"summary":"picked the model, now sending the prompt","note":""}
```

`key` is a fixed vocabulary of tmux key names, a superset of the key bar's (keybar.js `KEYS` has `Left · Down · Up · Right · Enter · Escape · Tab · Ctrl-C · Ctrl-D · Ctrl-Z` — no BSpace/Space/Home/End/Page keys; the operator needs those for TUI menus): `Enter · Escape · Tab · BSpace · Space · Up · Down · Left · Right · Home · End · PageUp · PageDown · C-c · C-d · C-z · C-l`. <!-- rev: fable --> Digits and letters are `text`, never `key`; anything else is a rejected action.

**Guards.** A `text` action containing a newline has it stripped and is noted back to the model — submitting is always an explicit `{"key":"Enter"}`, so a multi-line paste can never fire a turn half-typed. `C-c` may never be sent twice in a row; a second consecutive one is dropped with a note, and the third anywhere in a run aborts it. `C-d` is dropped for a Shell session (it closes the pane). A rejected or dropped action does not abort the step; the note reaches the model on the next one.

**No destructive-command blocklist.** A regex over `rm -rf` would be false safety: the operator types into a terminal that already runs as the user, and a model that wanted to could type the same bytes across two actions. The real guards are the ones above plus a bounded, cancellable run whose every action is visible in the UI. The one policy lever is `settings.agent.allow_shell` (default **true**): with it off, a run on a Shell session is refused with 400, so a shared deployment can restrict the operator to the three coding harnesses.

**Invalid JSON**: strip a ```json fence and parse; on failure retry the same step **once** with the parser's error appended as a user message; a second failure ends the run with `error: "the operator model did not answer with usable JSON"`. No OpenRouter key → 400 "open /admin and pick an agent model".

**System prompt outline** (assembled in `assist.go`, English, one string):

```
You drive a terminal that runs <harness label>. You are given the last 200 lines of the screen and
a goal from the user. Answer with one JSON object and nothing else:
{"actions":[…],"done":bool,"summary":"…","note":"…"}.
An action is {"text":"…"} to type characters, {"key":"NAME"} for one of Enter,Escape,Tab,BSpace,
Space,Up,Down,Left,Right,Home,End,PageUp,PageDown,C-c,C-d,C-z,C-l, or {"wait_ms":N} to pause up to
10000 ms. Text never contains a newline; to submit, send Enter.
Take the smallest step that makes progress, then look again — at most 8 actions.
The screen may show a menu, a model picker or a permission prompt; answer it the way the goal
implies. Set done when the goal is reached or cannot be reached, and say why in summary.
Goal: <the user's prompt>
Screen:
<screen>
```

Each later step appends the previous decision and the new screen as further user messages; the conversation is capped at the last 4 steps to bound the tokens.

## B.5 The status prompt

Input: the harness label, the committed `State`, and `CapturePane(id, 120)` — escape-free by construction, so nothing has to strip ANSI. `Temperature 0.2`, `MaxTokens 300`, `Chat(ctx, req, nil)`.

```
You are told what a terminal running <harness label> currently shows. It is <busy|idle|waiting for
the user|in an unknown state>. In one to three short sentences, say what a person needs to know: if
it is working, what it is working on; if it has finished, what the answer is; if it is waiting, what
it is asking and what the choices are. Speak plainly — this is read out loud, so no markdown, no
code, no file paths unless they are the point. Answer in <English|German>.
Screen:
<screen>
```

**The phases.** The handler broadcasts `{"t":"status","id":"<sessionID>",
"phase":"capturing|asking|speaking|done|error","text":"…"}` to the session's
viewers as it goes: `capturing`/"Reading the screen", `asking`/"Asking <model>",
`speaking`/"Speaking" and `done` carrying the final text, or `error` carrying a
sentence. `speaking` is emitted immediately before the response, because the
browser hands the text to Piper the moment it has it and a second round trip to
announce that would arrive after the voice did. The page shows them in the
ticker (§D.3); the response body is unchanged.

**Language is `settings.voice.language`, not the language of the screen.** Piper renders with the voice of that one setting (voice.go `handleSpeak`), so German text in the English voice would be worse than English text; `config.LanguageName()` already exists to put the name into a prompt, exactly as `transcriptionHint` does. One setting, three sides, per the comment on `VoiceSettings.Language`.

## B.6 The title run

A session names itself when its first prompt is sent, so that the sidebar stops being a list of `Claude Code · 2 Sep 17:42`.

**The moment.** The first committed edge **into `busy`** that was asked for: `termux.Activity.Asked` (`json:"-"`, never sent to a browser) is `track.asked()` at the moment the change was published, i.e. somebody had typed at the session. Every harness is busy while it starts up, before anybody has typed, and that edge carries `Asked == false` and is ignored without spending anything; the first busy after typing is the harness taking up the first prompt, and the prompt is on the screen. `onSessionActivity` hands every committed activity to `titleDriver.observe`, which keeps the previous state per session (the callback carries only the new one). It fires whether or not anybody is watching.

**The run.** A goroutine owned by the `Server`, `context.WithTimeout` of 30 s, one entry per session in `titleDriver.live` so that two edges cannot start two runs, cancelled by `titleDriver.forget(id)` when the session is deleted. The tick is never made to wait for a gateway. It captures the pane (`CapturePane`, 200 lines) and asks the **title model** (`openrouter.title_model`, `config.DefaultTitleModel` when unset) with `temperature 0.3`, `max_tokens 1024` — a ceiling, not a target: a reasoning model spends its thinking out of the same budget, and a ceiling of 60 was an empty answer every time. The prompt (`titlePrompt`): what the user wants, 2 to 5 words, **always English** whatever the prompt is written in, never the harness's name, no quotes, no full stop, no markdown.

**Who may be renamed.** Only the coding harnesses — a Shell's screen is a prompt and a directory, and `cd` is not a subject. Only a session still carrying the placeholder: `store.Session.TitleSource` is `""` (nameless), `user` (typed at creation or renamed since — `UpdateSessionTitle` sets it, so the rename endpoint does) or `auto` (Socrates has had its go). The column is `sessions.title_source`, **schema 4**, added by `addSessionColumns` because `CREATE TABLE IF NOT EXISTS` does nothing to a table that exists. Persisted, so a restart does not retitle.

**Exactly once.** The turn is spent on the attempt, not on the answer: a model that refuses, times out, answers with whitespace or is not a model at all still marks the session `auto`, and a later prompt never renames it. A missing API key is the exception — automatic names are off, nothing was asked, nothing is marked, nothing is said. Every other failure is **reported**, not swallowed (see the frame).

**Sanitising.** `cleanTitle` strips a fence, keeps the first line, drops `**`/`` ` ``/`#`, collapses whitespace, takes quotes and trailing punctuation off in as many passes as it takes (a quoted title that ends in a full stop hides its closing quote behind it), and caps at 60 runes on a word boundary. Empty is a refusal and the old name stays.

**The frame.** `{"t":"title","id":"<sessionID>","phase":"start|done|error","title":"…","text":"…"}` on `broadcastAll` — the name is in the sidebar of *every* browser. `start` is sent when the model is asked, and the name pulses (`.titling`, in the row and, for the attached session, the header) until `done` (with `title`, or without one when a hand rename got there first) or `error` (with `text`: the reason, e.g. `modelProblem`'s "OpenRouter rejected the API key…"). `session.js` handles it before the "is this my session" guard in `onControl`, and an `error` opens an alert dialog (`alertDialog`): a name that silently never arrives is a sidebar nobody can explain.

<!-- rev: subtitles --> A chat filed Background also gets a line under its name from the same model, written again on every change of its state there ([SUBTITLES.md](SUBTITLES.md)).

## B.7 The chat

The Agent button was a form with one field. It is now a conversation, because
"what should I do?" is a question and a question has an answer — and because
the same model that can say what a screen means is the one that decides whether
a request needs the keyboard at all.

```
GET  /api/sessions/{id}/chat            -> 200 {"messages":[<msg>…]}
POST /api/sessions/{id}/chat {text,auto} -> 202 {"ok":true,"msg":<msg>}
```

`<msg>` is `{"role":"user"|"assistant","text":"…","ts":<unix ms>,"run_id"?,"failed"?}`.
Every message is broadcast to the session's viewers as
`{"t":"chat","id":"<sessionID>","msg":<msg>}`, and `helloFrame` gains
`"chat": [<msg>…]` so a reconnect or a reload draws the panel without a request.

**Where it lives.** The key/value store, key `chat.<sessionID>`, the last 50
messages, written through `store.SetJSON` under one mutex; `store.DeleteKV`
removes it when the session is deleted. No migration: this is a small document
per session, like `activity.unread`.

**The answer.** `POST` appends the user's message and returns 202; the answer is
written by a goroutine that outlives the browser, exactly as an operator run
does. It is given the **agent model**, `temperature 0.3`, `max_tokens 600`, a
system prompt (`chatSystemPrompt`, assembled in `chat.go` beside the others,
English) and the last 12 messages of the conversation as ordinary turns. The
system prompt names the harness, carries `CapturePane(id, 150)` and the
committed state, says to answer plainly with no markdown, and — when `auto` is
set — that the reply is read out loud and should be one or two spoken
sentences.

**How it decides to act.** One bare JSON object and nothing else:

```json
{"reply":"what you say to the person","act":"<goal for the operator>"|null}
```

`act` is set **only** when the request cannot be answered in words because
something has to be typed. A question about the screen is answered with words
and `act: null`. When `act` is set, §B.4's operator run is started with that
goal and the reply is stored carrying its `run_id`, which is what makes that
bubble the place the Cancel button lives; the run's ending — its summary, or
the reason it stopped — is appended to the conversation when it finishes, by an
`onEnd` hook on `agentRun`. The steps in between are the `agent` frames the page
already has, and are not stored.

Tool calling was not used: `openrouter.Client` carries no tools field and no
`tool_calls` on the way back, and a protocol for one call site is a protocol
for nothing. An answer that is not an object is taken as the reply with
`act: null` — a model that wrote prose answered the question.

**Refusals.** No key → 400 with the "open /admin, add your key and pick an agent
model" sentence, shown in the panel where the answer was expected. Everything
else that can go wrong — an unknown model, a shell the operator may not drive, a
session with no terminal, a run already going — is stored as an assistant
message with `failed: true`, because the phone that reloads has to find out why
nothing came back.

---

# C. Settings

```go
// internal/config/config.go
const (
    DefaultStatusModel = "google/gemini-2.5-flash"     // fast and cheap; the transcription family
    DefaultAgentModel  = "anthropic/claude-sonnet-4.5" // it has to read a TUI and decide keystrokes
)
type OpenRouterSettings struct { … ; StatusModel string `json:"status_model"`; AgentModel string `json:"agent_model"` }
type AgentSettings struct {
    AllowShell bool `json:"allow_shell"` // default true
    MaxSteps   int  `json:"max_steps"`   // default 12, clamped to 1..40
}
// Settings gains: Agent AgentSettings `json:"agent"`
```

Seeded in `Default()` and filled in `Normalize()` exactly as `TranscribeModel` is (config.go:263-270): an empty model id takes the shipped default, `MaxSteps` outside 1..40 is clamped. <!-- rev: fable --> Nothing in the code validates a chat model id at runtime (`openrouter.Client` only remembers transcription routes; `Normalize` cannot reach the network), so the defaults are the ids known to exist on OpenRouter at the time of writing: `google/gemini-2.5-flash` is already `DefaultTranscribeModel` here, and `anthropic/claude-sonnet-4.5` is OpenRouter's id for that model. The implementer of WP2 should run `Client.Models()` once against a real key before merging and, if a newer Sonnet is listed, prefer it; and a model refusal from OpenRouter (400/404 on `/chat/completions`) must surface in the status/agent response as `"unknown model <id> — open /admin"`, never as a bare 500. There is no model catalogue endpoint any more, so both ids are free-text comboboxes with the current value offered back — the pattern `MODEL_PICKERS` already uses for `orTranscribe`.

**Admin placement**: a new card `#assistCard` in `admin.html`, immediately after `#voiceCard` and before `#tunnelCard`, headed "Status & Agent", with the same hairline layout as its neighbours and four controls: `#orStatus` (combobox → `openrouter.status_model`), `#orAgent` (combobox → `openrouter.agent_model`), `#agentAllowShell` (switch → `agent.allow_shell`), `#agentMaxSteps` (number → `agent.max_steps`). `admin.js`: two rows in `MODEL_PICKERS`, two in `FIELDS`. Nothing else in admin changes.

---

# D. Frontend

New module `internal/web/static/js/assist.js` — status, the ticker and the chat — imported by `session.js`, added to `sw.js`'s `SHELL` and to the import-graph assertion in `internal/web/embed_test.go`. Sidebar and frame handling stay in `session.js`.

## D.1 Sidebar row

`buildRow` is unchanged; `updateRow` gains the activity classes.

- **busy** — <!-- rev 6 --> `.row-mark.busy::after`: a 1 px `--line-strong` ring around the existing agent mark with one `--accent` arc, `animation: spin 900ms linear infinite`. The spinner *is* the agent mark, so "agent marks everywhere a harness is named" holds and no new glyph is invented. **The arc is the page's ink and not a grey**: the whole of the motion is that one arc, and drawn in `--text-faint` on a `--line` ring — 1.4:1, at 26 px, at arm's length on a phone — it turned where nobody could see it turning, which is reported as "the ring does not spin". The `design` scenario asserts the ratio, not the token. Paused by the existing `body.stale` rule; under `prefers-reduced-motion` it has **no behaviour of its own** — it turns at the same `900ms` there as everywhere else, which still costs one `animation-duration: .9s !important` line inside that block, because the `*` rule at the top of it would otherwise squash the ring to `.01ms`. That is not a slower ring, it is a still one: a mark whose whole meaning is "this is happening right now" cannot be drawn still, and drawn still it was read as a session that had stopped.
- **waiting** — the same ring, static, and the state dot turns `--amber`. Distinct from busy at a glance without introducing a second colour.
- <!-- rev: tasks --> **tasks** — no ring, because nothing is being worked on, and a 13 px `.row-tasks` hourglass (sand in the lower bulb) on the mark's lower right corner, on a disc of the row's own background (`--bg`, `--bg-hover`, `--bg-sunken`) so it reads over an 18 px logo. `--text-soft`, not amber: it asks nothing of anybody. The mark's title is "Turn finished · a background task is still running"; a closed folder counts it with busy for its dot. <!-- rev: outcome --> The same hourglass is drawn (`.row-mark.checking`) while a finished turn's outcome is being read, and the outcome's own mark (`.row-outcome[data-kind]`) takes the corner once it is in (HOME.md §5); neither is an activity state.
- **unread** — `.chat-item.unread .label { font-weight: 600 }`, applied only when `session.id !== state.current?.id`: the session being looked at is never bold.
- `Activity.source`, `.note` and `.since` join `rowFacts()` behind the existing `infoTip` — technical strings stay hover-only.
- One visually-hidden `<div id="activityLive" aria-live="polite">` in the sidebar, written on a committed change ("Claude Code finished", "Codex needs an answer"), throttled to one message per 2 s. <!-- rev: fable --> On the same edge the chime fires on, so it says nothing a phone would not have said (§D.6).
- <!-- rev: fable --> **A Shell and a VS Code row carry none of it.** `activityOf(session)` — the one accessor the rows, the folder heads, `rowFacts`, the announcement and the chime all read through — answers `null` for the two harnesses in `harnesses.TOOLS`. "Working" and "finished" are words about a turn, and neither of those programs takes one: a shell is busy for as long as `ls` runs and an editor is busy while it boots. The detector still watches them, because the server needs to know whether a pane is doing anything; what changes is that the page does not draw it.

`onControl` gains `case 'activity':` — merge `frame.sessions` into a new `state.activity` Map, `renderList()` and update the header. <!-- rev: fable --> Nothing else hangs off a committed change any more: the auto-status trigger went with Auto mode (§D.4). `hello` seeds the same map; `refreshList()` seeds it from each view's `activity` field. `selectSession(id)` sends `{"t":"read","id":id}` on the open socket, or `POST /api/sessions/{id}/read` when there is none.

## D.2 Header

<!-- rev: fable --> Two `.icon-btn`s in the `.topbar` before `#sessionMenu`,
hidden until a session is attached: `#statusBtn` (speech bubble, **"Summarize
this session"**, and **"Stop reading"** while the voice is going) and
`#agentBtn` (spark, **"Ask the agent"**). Both carry `disabled` whenever
`!state.live` — offline, nothing can be started and the control says so by
being unavailable rather than by failing. There is no third control: the switch
that used to sit beside them is gone with Auto mode (§D.4).

New modules: `internal/web/static/js/chat.js` (the panel) beside `assist.js`
(status, the ticker, auto mode), both in `sw.js`'s `SHELL` and both reached by
the import-graph assertion in `internal/web/embed_test.go`.

<!-- rev 8 --> **What `#statusBtn` is drawn as, and what it does while it
works.** The mark is a screen with two lines of text on it and the loudspeaker's
own two arcs coming off the side — not a speech bubble: a bubble is somebody
talking, and what this button does is read out what is already on the pane.
While the answer is being made it takes `.icon-btn.working`, which is **a ring
around the mark and never the mark itself**: `.icon-btn.working::after`, 25 px
across on a 17 px glyph, a 1 px `--line-strong` ring with one `--accent` arc,
`animation: spin 900ms linear infinite`. The button turning as a whole was the
bug — a drawing of a screen, spinning, is a drawing of nothing, and the one
moment the mark has to be readable is the moment somebody is waiting on it. It
is the same ring, ink, hairline and beat as the one a working session wears in
the sidebar (§D.1), for the same reason and with the same
`prefers-reduced-motion` carve-out: still, it says the opposite of what it is
for. `.icon-btn.working:disabled` keeps `opacity: 1` and dims only the glyph,
because the button *is* shut while it works and the `:disabled` rule would
otherwise take the ring down to 35 % — which is the one thing on the page
nobody could then see.

<!-- rev 9 --> **`#kbBtn`** sits with the sound and notification switches
rather than with Status, because like them it is about this device and is in
the bar whether or not a session is attached. §D.7 is what it does.

## D.3 Status, the ticker and the chat

**Status** — `POST …/status`, and pressing it must visibly do something: the
button takes a spinner (`.icon-btn.working`) at once and the ticker shows the
first phase locally before the request has even left, then follows the server's
`status` frames. The final text lands in `#termNotice` (`kind:'status'`,
dismissible, model and state behind the "i") **and** in `speak()`.
`onSpeechError((msg, kind) => toast(msg, kind))` is registered once in
`mountAssist`.

**The ticker** — `#termTicker`, one window one line high, inside `.term-lines`
under `#termNotice`. Each new line is appended with `.enter`
(`translateY(100%)`, transparent), the class is dropped on the next frame and
the outgoing line takes `.leave` (`translateY(-100%)`): a departure board, 250
ms, `transform`/`opacity` only. Under `prefers-reduced-motion` the transition is
removed and the swap is plain.

There is **one** ticker and it is the only such indicator on the page. What it
says, in order of precedence:

1. a status being made, or one just finished (held 6 s);
2. the live operator run — "Step 3 · pressed Enter" — held 6 s after it ends.

<!-- rev: fable --> There is no third line: what the session is doing
continuously went with Auto mode (§D.4). With neither of the two happening the
ticker is hidden, which is most of the time.

**The chat** — `#chatPanel`, opened by `#agentBtn` and by nothing else. On a desk it is a 360 px column beside the terminal inside
`.stage`, and the pane refits when it opens or closes; under 860 px it is a
full-height sheet over the terminal with a close button. The log is user and
assistant bubbles, white with a hairline, distinguished by which edge they sit
on; assistant text is markdown-lite (paragraphs and inline code, nothing
heavier); a "Thinking…" placeholder stands where the answer will be. A message
carrying `run_id` grows a run row — the step, what it just did, and **Cancel**.
Everything arrives on the socket, so two devices watching one session see the
same conversation.

**The input row is one row, and everybody gets it.** <!-- rev: fable --> A text
field (Enter sends), a microphone and Send. The microphone is `dictateOnce`
from `voice.js`; while it records it is replaced by the two endings a recording
has — **Send recording** (transcribe and submit) and **Discard recording**
(throw the audio away: nothing is transcribed and nothing is said about it) —
with the elapsed clock between them. A dictated question is posted with
`auto: true`, which is what makes the server phrase the answer for the ear, and
its answer is read out with `speak()`; a typed one is posted with `auto: false`
and is not read out. It is counted per outstanding question rather than held as
a mode, so a spoken question is still answered out loud if something was typed
in the meantime. Any assistant bubble can be read out afterwards by
double-tapping it (`dblclick`, or two `touchend`s inside 350 ms), and the same
gesture while it is being read is silence.

**Speech-to-text and text-to-speech never overlap.** <!-- rev: fable -->
`voice.js` counts open microphones: `Recorder`'s start silences whatever is
playing, and `speak()` while any recording runs resolves at once having played
nothing. Nothing is queued — a sentence read out minutes later answers a
question nobody is still holding.

## D.4 Auto mode — removed

<!-- rev: fable --> Auto mode is gone: the switch, `#audioBar` with
`#audioStatus` and `#audioAgent`, `localStorage['socrates.audio.mode']`,
`body.audio-mode`, the activity line in the ticker, the auto-status on every
busy→idle, and `term.setTyping` with it.

**Why.** It was a mode with two differences — the answer was read out loud and
the input was a microphone — and both of those are properties of a single
question, not of the device. They are now in the ordinary chat: ask by voice and
you are answered by voice (§D.3). A mode also meant a promise the page had to
keep everywhere at once ("nothing may open a keyboard"), which cost the pane its
own field and the ticker a second voice; a question that was spoken costs
nothing when the next one is typed. A summary read out on every transition out
of busy was the other half of it, and unasked speech in a car is worse than
silence: **Summarize this session** is one tap, and a bubble is a double-tap.

## D.5 Offline

`#statusBtn`, `#agentBtn`, the chat's field, its Send and its microphone are
all `disabled` while `!state.live` (stopping a recording and stopping the voice
stay available: both are on this device and ask the server nothing). The conversation stays on screen — it is history, not a live
view — and a run in flight keeps running on the server: the ticker and the run
row hold the last step they knew and pick up from `hello.agent` on reconnect,
while `hello.chat` re-seeds the panel. Activity goes stale with the rest of the
page under the existing `body.stale` rule, which stops the sidebar spinner and
the Status button's.

## D.6 The chime and the notification

The sidebar is only news to somebody looking at it. There is one moment worth
interrupting a person for — the same committed edge §A.4 marks unread on — and
`internal/web/static/js/notify.js` is the whole of what happens at it.

**The moment.** `mergeActivity` is the one door every change comes through, so
`notifier.completed(id, next, prev)` is called from it, beside
`state.assist.activity`. A **completion** is `prev` existing, `prev.state ===
'busy'` <!-- rev: tasks --> or `'tasks'`, and `next.state` being `idle` or
`waiting` — so a turn that ends with a shell still running rings once, when
that work is over, and not at the end of the turn (§A.4). It fires for **every**
session, attached or not — the session nobody is watching is the point of it.
It fires for none of: a first sighting (`prev` is null, which is also what a
`hello` replay and a reload look like), `unknown → anything` (nothing
finished; the detector merely found its footing), or a state that did not
change. <!-- rev: fable --> It fires for none of: a session whose `next.unread`
is false — that is the server's own answer to whether anything happened that
nobody has seen, and it is only set for a session somebody has typed at (§A.4),
so a harness finishing its own start-up is silent — and a session running Shell
or VS Code, which have no status at all (§D.1).

**The chime.** Two sine notes on one oscillator — 880 Hz then 1175 Hz, ~120 ms
each, a gentle envelope with a dip between them, the whole of it under 400 ms —
through a lazily created `AudioContext`, resumed if suspended. One oscillator
and not two, so one chime is one voice. No audio file, nothing to fetch, and
nothing to precache. At most **one chime per 1.5 s** across all sessions: six
sessions finishing inside a second are one piece of news. Notifications are
not rate limited — the `tag` handles duplicates. Every failure is silent: a
chime that did not happen is not worth a sentence on the screen.

**The notification.** `new Notification(session.title, { body, tag:
'socrates:' + id, renotify: true, icon: '/static/img/logo.png' })`, with
`body` the sidebar's own words — "Finished" for `idle`, "Needs an answer" for
`waiting`. The tag is the session, so a session that finishes twice while the
phone is locked leaves one line in the tray. Clicking it focuses the window,
calls `selectSession(id)` and closes itself. There is no visibility rule: a
session that finishes while its own page is open and visible still notifies,
because the person who asked for notifications asked for that too.

**The two switches**, both `.icon-btn` in the `.topbar` before `#sessionMenu`
and — unlike everything else in that bar — present whether or not a session is
attached, because they are facts about the device and not about a session:

- `#soundBtn`, `localStorage['socrates.sound']`, default **on**. Off shows a
  speaker with a stroke through it and `aria-pressed="false"`; the title and
  the accessible name are "Sound on" / "Sound off". Turning it on is the
  gesture the browser was waiting for, so the context is woken and the chime
  is played once as a preview.
- `#notifyBtn`, `localStorage['socrates.notify']`, default **off**, because it
  cannot be honoured without asking and asking unprompted is how a page gets
  blocked for ever. Turning it on calls `Notification.requestPermission()`
  from inside the click and only stays on for `granted`; anything else raises
  "Notifications are blocked for this site in the browser." and leaves it off.
  With no `Notification` at all — iOS Safari outside a home-screen app — the
  button is disabled and titled "Notifications are not available in this
  browser". A permission revoked between two visits turns the stored flag off
  at boot rather than being ignored on every completion.

Both are read at boot, every `localStorage` access is wrapped, and each glyph
pair is one drawing and the same drawing with a stroke through it, at the same
stroke weight, swapped by CSS off `aria-pressed` so nothing has to be kept in
step in script.

**e2e `notify`** stubs `window.Notification` and `window.AudioContext` with
`page.addInitScript` and measures counts, not clocks: the defaults, the ask,
both choices surviving a reload, one chime and one correctly titled note per
completion, muting silencing the chime and not the note, both off saying
nothing, a reload during a running turn firing nothing on the replay, and a
refused permission leaving the switch off with the reason in a toast.

---

## D.7 The keyboard switch

<!-- rev 9 --> `internal/web/static/js/keyboard.js`, imported by `session.js`,
`combobox.js` and `harnesses.js`; in `sw.js`'s `SHELL`. It replaces rev 8's
hands-free mode, which muted the keyboard for good when armed and let every
field raise it when not.

**The problem.** Touch anything on a device with no keys of its own and half
the display becomes a keyboard — over the pane, over the sheet somebody was
reading — and it opens again on the next tap. In a CLI, where the pane takes
the focus back by design so that what is typed lands in the session, it opens
on every tap.

**The rule.** On a touch screen the on-screen keyboard is raised and put away
by `#kbBtn` in the `.topbar` before `#soundBtn`, and by nothing else.
`aria-pressed`, filled while the keyboard is up (`.icon-btn.on`), and not
remembered: it starts put away on every load. On a device with a mouse and no
sign of a finger none of this applies: the fields are ordinary fields and the
button is not shown.

- **A touch screen is asked generously**, because a button too many is cheap
  and a keyboard over half the display on every tap is not. Any one of
  `(hover: none)`, `(pointer: coarse)`, `(any-pointer: coarse)`,
  `(any-hover: none)`, `navigator.maxTouchPoints > 0`, `ontouchstart`, a
  `Tesla/` or `QtCarBrowser` user agent (the car's Chromium reports a fine
  pointer that hovers), or a `touch`/`pen` pointerdown or a `touchstart` seen
  on the page makes it one, and once one it stays one for the page.
  `keyboard.js` decides, sets `html.touch` for the stylesheet, and exports
  `touchScreen()` for the key bar's default.
- **Real keys still type.** A trusted keydown of a printable key, Backspace,
  Delete or Enter on a muted field other than the pane unmutes that field
  before the key lands — a tablet in its case, a laptop with a touch screen.
  No on-screen keyboard is up while the switch is off, so such a key came from
  keys of the device's own.
- **`:modal` is not assumed**: a browser that does not know the selector (an
  older Chromium) is answered by the dialog's `position: fixed` in the top
  layer.

- **The pane is muted while the switch is off** — the terminal's hidden
  textarea and the fields of the VS Code frame: `inputmode="none"` *and*
  `readOnly` — one is a request a browser is asked to honour, the other a fact
  it cannot argue with. What a field had before is kept and given back. The
  pane's hidden textarea keeps taking keydowns from a real keyboard and pastes,
  because xterm reads both from events a read-only textarea still receives.
- **Every other field takes a tap** — the chat's composer, the dialogs', the
  sheet's, a prepared session's prompt: a finger landing on it frees it before
  the browser moves the focus, so the tap's own focus raises the keyboard and
  what is typed lands at once. Only a focus the page gives by itself (a dialog
  that opens on its field, the composer after a chat starts or a menu closes)
  leaves such a field muted until it is tapped, and it is muted again once the
  focus has left it. Fields are found by a `MutationObserver` on the document;
  one focused in the same tick it was built is muted by `guard(input)` or,
  failing that, on `focusin`.
- **The VS Code frame is covered too**: it is served from the same origin, so
  `watchFrame(frame)` puts its document under the same observer on every load.
- **A press raises it** for the pane, by unmuting it and giving it the focus
  **synchronously inside the `click` handler** (iOS raises a keyboard for
  nothing else). A second press mutes it again and hands the focus back, so the
  keyboard goes and the focus stays where a real keyboard needs it.
- **The switch follows the keyboard.** The focus leaving every field (asked on
  the next tick, because a tap on the pane blurs and refocuses its textarea),
  or the visual viewport growing back after it had shrunk (Android's back key),
  puts it back to off.
- **It is shown only where it raises something**: a keyboard icon in the top
  bar while a terminal or VS Code is on the stage, and nowhere else (not on
  Home, not beside a chat). A dialog's fields take a tap of their own, so no
  copy of the button is laid over a dialog any more.
- **The key bar has no `⌨` key any more** (`DESIGN.md` §E.6), and is shown on
  this device's own answer alone.
- **Every field has a microphone beside it** — `dictated(control, input)`,
  which wraps the field in `.dictate` and adds a `.mic-btn` that opens the one
  recording sheet `dictate.js` owns (`record()`). With the keyboard put away it
  is how a field is filled without raising it.

**Which fields.** The switch: the terminal pane and the VS Code frame. The tap
rule: every other field of the session page.
`login.html`, `setup.html` and the admin page are separate documents that load
none of this.

# E. Work packages

WP2 and WP3 run in parallel after WP1. Everything they need from each other is in §B and §C.

## WP1 — the detector, the frames, the session API

**Files.** New: `internal/termux/activity.go`, `activity_test.go`, `screen.go`, `screen_test.go`. Changed: `internal/termux/manager.go` (`Config.OnActivity`, `StartActivity` in `Start`, `ResetActivity` in `Relaunch`), `internal/termux/ensure.go` (`OpenCodeAccessOf`, `ResetActivity` in `resume`), `internal/server/ws.go` (`activity` frame, `read` control frame, `hello.activity`/`hello.agent`, `NoteInput` in `onInput`, `broadcastAll`, `emitAgent`), `internal/server/server.go` (wire `OnActivity`, route `POST …/read`), `internal/server/sessions.go` (`sessionView.Activity`, `handleMarkRead`), `internal/server/ws_test.go`, `sessions_test.go`, `e2e/fakebin/faketui/main.go`.

**Acceptance.** `make check` green. The §A.7 unit table passes, fake source and fake clock included. Real-tmux tests cover `CapturePane`, `SendKeys` with no viewer attached, and the six-field format. `GET /api/sessions` carries `activity` for every session. A `read` frame and `POST …/read` both clear unread and both broadcast. An input frame clears unread. Unread survives a manager rebuild. `faketui` answers `/busy`, `/ask`, `/hang`, `/nofile`, `/title` and serves `/event` and `/session/status` in opencode mode.

## WP2 — Status, Agent, settings

**Files.** New: `internal/server/assist.go`, `assist_test.go`. Changed: `internal/server/server.go` (four routes), `internal/config/config.go` (`StatusModel`, `AgentModel`, `AgentSettings`, `Default`, `Normalize`), `internal/config/config_test.go`, `e2e/harness.mjs` (`openRouterStub` gains a `replies: []` queue returning each in turn and falling back to `text` when empty — the operator loop needs a different answer per step).

**Acceptance.** `make check` green. `POST …/status` returns the sentence the stub produced and sends the configured `status_model` with a screen of at most 120 lines. `POST …/agent` starts a run, returns 202, refuses a second with 409, and drives the fake pane through `send-keys`. `agent/cancel` ends it within a second. `GET …/agent` mirrors the live run and answers `null` afterwards. A stub returning prose instead of JSON produces exactly one retry and then an `error` run. Two consecutive `C-c` actions produce one `send-keys`. `allow_shell:false` refuses a Shell run with 400. A stub that never says `done` stops at `max_steps`.

## WP3 — Frontend, admin, e2e

**Files.** New: `internal/web/static/js/assist.js`. Changed: `js/session.js`, `js/voice.js` (`dictateOnce`), `index.html`, `css/app.css`, `sw.js`, `admin.html`, `js/admin.js`, `internal/web/embed_test.go`, `e2e/run.mjs`.

**Acceptance.** New e2e scenarios, fake CLIs on PATH and `openRouterStub` throughout: `activity-claude`, `activity-codex`, `activity-opencode`, `activity-shell` (each: `/busy 3000` → the row spins within 2 s → it stops and the title goes bold within 3 s of the end); `activity-waiting` (`/ask` → static ring, amber dot, unread); `activity-fallback` (`/nofile` + `/hang 20000` → the row still leaves busy inside 35 s, proving the ladder); `unread` (bold clears on typing, and on tapping the row from another session); `status-speak` (the text appears in the notice and `/api/voice/speak` is called with it); `agent-run` (prompt → progress line → the fake pane received the keystrokes → done); `agent-cancel`; <!-- rev: fable --> `chat-dictate` and `no-overlap` in place of the deleted `audio-mode`, `auto-switch` and `chat-audio` (a recording with two endings, a discarded one that costs nothing, `auto:true` for a spoken question and its answer read out loud, a bubble read again by double-tap, and the microphone and the voice never open at once); `design` (the existing scenario extended: the spinner is `--text-faint` on white, motion is 120–900 ms and off under reduced motion, no technical string is visible outside an `infoTip`).

---

## Review verdict

**APPROVED WITH CHANGES** — reviewer: fable, 2026-09-02. All edits are marked `<!-- rev: fable -->` in place.

Verified against the code: `voice.js` exports `speak`, `onSpeechError`, `isSpeaking`, `stopSpeaking`, `Recorder`, `plainSpeech` (no `dictateOnce` yet — WP3 adds it as specified); routes `POST /api/voice/transcribe|speak`, `GET /api/voice/status` exist under `s.auth`; `openrouter.Client.Chat(ctx, req, nil)` and `Models()` exist, `Temperature` is a `*float64`; `Config.OnExit/OnSize` are the only callbacks (manager.go:76-77); `new-session … -- argv` execs the harness directly (manager.go:591-597); `openCodeAccess(id, plan)` is at ensure.go:423; `s.session(w, r)` at sessions.go:268; `onControl` cases are `ping|lag|resize|bye`; faketui commands today are `/exit /spin /alt /id` plus an HTTP `/session` handler in opencode mode; `DefaultTranscribeModel` is already `google/gemini-2.5-flash`; the generated tmux conf sets `remain-on-exit on` and `set-titles off` and leaves `allow-set-title` at its default.

Changes made:

1. **Shell L1** — added the "shell has no child process" condition. Without it `bash script.sh`, `sh -c`, any `#!/bin/bash` script and a nested shell read as idle for their whole run (the 5-minute silent command case for the Shell harness).
2. **Codex L1** — idle only when the title equals `filepath.Base(plan.Cwd)`; any other title is *unavailable*, not idle. tmux reports the hostname before the first OSC title, and "non-empty → idle" would have asserted idle from it.
3. **Claude pid** — a session file counts only if `.pid` matches and its mtime is not older than the process start (pid recycling after reboot; `~/.claude/sessions/` is never cleaned).
4. **OpenCode** — per-`sessionID` busy set (sub-agent sessions emit `session.status` too), seed from `/session/status` on every (re)connect, waiting cleared by the matching `requestID`.
5. **Arbitration step 6** — made explicit that L1 always overrides quiescence, with no ceiling; `BusyCeiling` counts from the last L1 answer. Long silent tool runs are safe on every harness because every harness has an L1 that says busy; step 6 only applies when the exact source is gone.
6. **Arbitration step 7** — removed `WaitCeiling → unknown`. A permission prompt may sit for an hour while the user drives; blanking it after 5 minutes is the wrong outcome. Waiting is now released by L1, L3, pane death, or — only when both are unavailable — by L2 idle after an input frame was accepted since the commit.
7. **Operator loop step 5** — the wait for busy→not-busy is bounded by `MaxWall`, not 90 s per step; otherwise one long build burns all 12 steps. Documented that a run does not survive a server restart.
8. **Key vocabulary** — the spec claimed it equals keybar.js `KEYS`; it does not (`KEYS` lacks BSpace/Space/Home/End/Page keys and names Ctrl keys `Ctrl-C`). The vocabulary is now stated as its own fixed list.
9. **`<run>` shape** — defined for `GET …/agent` and `hello.agent` (the `agent` frame minus `t`, plus `prompt`/`summary`/`started`) so WP2 and WP3 agree without talking.
10. **Model ids** — noted that nothing validates a chat model id at runtime; keep the defaults but check `Models()` against a real key before merging and surface a model refusal as a readable 4xx.
11. **Unit table** — rows added for each of the above.

Non-blocking notes for the implementers:

- **Unread after watching it finish.** Rule §A.4 marks unread on busy→idle even when the user is looking at that very session with the tab visible; they only notice when they switch away and the row is bold. Consider having the page send `{"t":"read"}` for the attached session when a busy→non-busy frame arrives while `document.visibilityState === 'visible'` — the owner's "until the user interacts" is satisfied either way; this is a call for the owner.
- **Restart/resume by the user.** `Relaunch`/`resume` keep unread (§A.5). A restart the user clicked is an interaction; consider `MarkRead` in the two HTTP handlers (not in the manager) so a crash-driven relaunch still keeps it.
- **Claude `L1` on a slow start.** Until the file appears the ladder goes L3 → L2; a Claude that is starting up prints nothing for a few seconds and L2 will say nothing, so the row stays `unknown` (no mark) — fine, but the e2e `activity-claude` scenario should start the fake with the file already written.
- **`#{window_activity}` and the user's own keystrokes.** Echoed input updates it, so L2 sees "busy" for 2 s after typing at an idle prompt. Harmless (L2 is last resort, `IdleSettle` absorbs it), but the L2 unit rows should include that case.
- **OpenCode SSE goroutines on a server with many sessions.** One long-lived HTTP connection per running OpenCode session is fine at the expected scale; cap reconnect attempts per minute so a dead port does not log every second.
- **`SendKeys -H` and Enter.** `send-keys -H 0d` and `send-keys Enter` are both fine, but keep the operator's `Enter` as the named key so Claude's multi-line input does not see a bare CR as "newline in text".
- **Status endpoint while the run is acting.** Allowed by the spec; the summary will describe a half-typed screen. Acceptable, but say "the agent is typing" in the notice when a run is live instead of calling the model.
- **e2e `activity-fallback`** — with `WaitCeiling` gone the scenario is unchanged (`/nofile` + `/hang 20000` → leaves busy within 35 s via `HardQuiet`); add `activity-waiting-sticky`: `/ask` + `/nofile`, wait 40 s, the ring must still be amber.
