# Subtitles: the line under a chat's name

Asked for by the owner on 2026-12-11. A row in the sidebar can carry a second line under its name, so a chat
that is out of the way still says where it stands.

| Shelf | The line | Written by |
|---|---|---|
| **Recurring** | when its task runs next, with the date: "Next run today, 14:30", "Next run Fri 12 Dec, 09:00", "Running now" | the page (`session.js` `nextRunLine`), from the task |
| **Background** | what the chat is at, or what is still open: "Deploy finished, two warnings left" | Socrates (`internal/server/subtitle.go`), or the person |
| anywhere else | none | - |

The line takes up to two lines of the row's meta type, under the name and aligned with it; its tip has all of
it. The time of a chat that starts by itself stays on the right of its row, as before.

## Background: written by Socrates, kept current

- **When.** A chat (never a Shell or an editor) filed **Background** gets a line, and a new one each time its
  state changes while it is there: working (`busy`), at rest (`idle`), waiting for the person (`waiting`), or
  at rest with work of its own going on behind it (`tasks`). The state a line was written for is stored with
  it (`sessions.subtitle_for`). A state nobody knows yet (a host coming up) changes nothing.
- **Changed state, new line.** The moment the state changes, the line is taken away - the person's too - and
  the new one is written once the state has lasted: 4 s, or 20 s for a turn that starts, so the line can say
  what the answer is doing rather than repeat the message. A line the model was asked for under a state that
  has gone since is not saved (`store.SetAutoSubtitle` checks `subtitle_for`).
- **Out of Background,** filed anything else, the line is taken away and none is written. A chat filed
  Background whose recurring task runs on is on the Recurring shelf (TASKS.md): its line there is its next
  run, so no line is asked for (`Server.wearsRecurringMark`) and "Edit subtitle" is not offered.
- **How.** `subtitleDriver.observe` runs after every committed activity change (`onSessionActivity`) and
  every filing (`store.OnStatus`), each from a goroutine: neither the detector's tick nor a caller's lock
  waits for it. The model is the title model (`openrouter.title_model`), with the title's gateway, timeout
  and token ceiling; no OpenRouter key means no lines, as it means no automatic names. It reads the chat's
  name, its state in words, its first message and its latest exchange (6,000 characters), and answers one
  line of at most 10 words, in English, without the program's name; `cleanSubtitle` keeps the first line,
  takes markdown and quotes off and cuts at 90 characters on a word. A failure is logged, not shown: nobody
  asked for the line.
- **Cost.** One short call to the title model per change of state of a chat in Background - a run of a
  recurring task is about two (it works, then rests), a subagent one per turn and per wait.

## Written by the person

**Edit subtitle** - in the ⋮ of the chat's header and of its row, offered for a chat in Background - opens the
rename dialog's twin (`promptLine`): one field, dictation, and a hint that says the line is written again
when the chat starts or stops working. `PUT /api/sessions/{id}/subtitle {"subtitle":"…"}` stores it as the
person's (`subtitle_source = user`, up to 200 characters, spaces collapsed); Socrates never writes over it, but
the next change of state takes it away like any other. Empty takes the line away and has Socrates write one
now. Out of Background the call answers 409.

## Stored

`sessions.subtitle`, `subtitle_source` (`auto` | `user` | empty) and `subtitle_for` (schema 15). The session's
JSON carries `subtitle` and `subtitle_source`; `subtitle_for` stays on the server.

## Tests

- `internal/server/subtitle_test.go`: filed into Background, the line comes, with the name, the state, the
  first message and the latest exchange in the prompt; the person's line, answered in the session's JSON; a
  turn takes it away and a new line comes at rest; empty has one written again; filed in progress, none, and
  none can be set (409). `cleanSubtitle`.
- `internal/store/subtitle_test.go`: a line for a state that has gone, and one over the person's, are not
  saved.
- Browser `session-subtitle`: the line on the Background shelf, under the name and aligned with it; Edit
  subtitle from the ⋮ and its hint; the person's line gone when the chat works, a new one at rest; none
  after it is filed in progress. `chat-tasks` checks the Recurring shelf's "Next run …" line.
