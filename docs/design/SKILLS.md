# Skills: one library, every harness (2026-12-12)

Status: built on 2026-12-12 at the owner's request ("use Anthropic's frontend-design skill in every
harness; choose skills per chat as MCP servers are chosen").

A **skill** is a folder in the [Agent Skills](https://agentskills.io) format: a `SKILL.md` whose
front matter names the skill and says when to use it (`name`, `description`), instructions below it,
and any files beside it (`scripts/`, `references/` …). Claude Code, Codex, OpenCode and Antigravity
all read that one format; they differ only in where they look for it. Socrates keeps one library and
hands each chat's agent the skills that are on in that chat, in the way its CLI takes them, without
touching the account's configuration or the repository.

## What a chat can have

| From | Where it is set up | On in a chat |
|---|---|---|
| **Admin** | Admin → Skills: added from GitHub or uploaded as a ZIP file; kept in `<data>/skills/<name>/` | as Admin's *In every chat* says, unless the chat says otherwise |
| **Folder** | the chat folder's `.claude/skills/`, `.agents/skills/` and `.opencode/skills/`, and those of the folders above it up to the repository's root | on unless the chat switches it off |

A chat switches any of them in ⋮ → *Skills…*, and the new session sheet has the same switches; the
choices are the chat's options' `skills: {name: on}`, as `mcp` is for its MCP servers (MCP.md). A
folder's skill wins a name of Admin's; the nearer folder wins a name, and within one folder
`.claude/skills` before `.agents/skills` before `.opencode/skills`. A switch is a launch setting:
the agent is parked as soon as it is idle and its next start, on the same conversation, has the new
skills. A subagent takes its parent's choices. A run of a recurring task has the defaults.

## How each harness gets them

At every start the host reads the folder's skills again and works out every skill of the chat, on or
off (`agent.StartSkills`, `StartSpec.Skills`). The adapter then:

1. makes the chat's **skills folder** in its state folder, `chats/<id>/agent/skills/` (`agent.LinkSkills`):
   `skills/<name>` a link to each skill that is on and that its CLI would not find in the folder by
   itself, and `.claude-plugin/plugin.json`, which makes the folder a Claude Code plugin;
2. hands that folder to its CLI, and
3. keeps the CLI from loading a skill of the folder that the chat has off.

| Harness | Finds by itself | The chat's skills folder | A folder's skill that is off |
|---|---|---|---|
| **Claude Code** | `.claude/skills` | `--plugin-dir`: the skills are `socrates:<name>` | `skillOverrides: {name: "off"}` in `--settings` |
| **Codex** | `.agents/skills` | `skills/extraRoots/set {extraRoots}` after `initialize`: for this app-server's life, never written down | `-c skills.config=[{path=<SKILL.md>,enabled=false}]` |
| **OpenCode** | `.opencode/skills` (`.claude` and `.agents` are off: `OPENCODE_DISABLE_EXTERNAL_SKILLS`) | `skills.paths` in `OPENCODE_CONFIG_CONTENT` | `permission.skill: {name: "deny"}` |
| **Antigravity** | `.agents/skills` | none: agy takes no skills folder for a session. The skills are listed in its instructions, a line each with the path of their `SKILL.md`, to read when the work fits (`agent.SkillsGuidance`) | named in its instructions as ones to leave alone |

Each row was verified against the CLI on the machine on 2026-12-12 (Claude Code 2.1.346, codex
0.177.3, OpenCode 1.19.6): the skills the session lists, with links into the library followed. The
Antigravity row's fallback is the same thing a skill is to the others (the name and description
up front, the body read when needed), so it works with any agent that can read files.

`TestLiveAgentUsesTheChatsSkills` (`internal/agenthost/live_skills_test.go`) runs the real CLI in a
real host with a skill of the library, one of the folder that only Claude Code finds by itself, and
one of the folder in all three folders that the chat has off; each skill holds a code word only its
`SKILL.md` knows. Passed on 2026-12-12 with Claude Code (haiku), Codex (openai/gpt-5.4-nano on
OpenRouter) and OpenCode (deepseek-v4-flash on OpenRouter); Antigravity's accounts were out of
quota that day.

## The library (`internal/skills`)

- **Files.** `<data>/skills/<name>/` is the skill folder as it came in, `name` the one its
  `SKILL.md` gives (lower-case letters, digits and single hyphens, at most 64). It is backed up with
  the data directory. A skill of that name that comes in again replaces the folder (staged, then
  renamed into place): a chat whose agent runs keeps its link and sees the new files.
- **Bookkeeping.** `skills.library` in the kv table: per name its source, *In every chat* and when
  it came in. Kept out of the settings document, which Admin saves whole.
- **From GitHub.** `POST /api/skills/library/import {url}` takes a repository, a folder in it
  (`…/tree/<ref>/<path>`) or its `SKILL.md` (`…/blob/<ref>/<path>/SKILL.md`), fetches the
  repository's tarball from `codeload.github.com` (public repositories) and takes the folder: the
  one named when it has a `SKILL.md`, else the only folder below it that has one; with several it
  names them and asks for one. The address is the skill's source, and *Update* fetches it again.
- **Upload.** `POST /api/skills/library/upload` with a ZIP file as the body, the folder in it with a
  `SKILL.md` taken the same way.
- **Limits.** An archive of at most 100 MB; a skill of at most 2000 files and 25 MB. A path that
  would leave the skill stays inside it; links in an archive are left out; a script keeps its
  executable bit.
- **Who adds skills.** Only the person, in Admin. A skill can bring scripts its agent runs, as a
  folder's code can: add only skills you trust. An agent cannot add one to the library.

## API

| Route | What |
|---|---|
| `GET /api/sessions/{id}/skills` | a chat's skills: `{skills:[{name, description, from: admin\|folder, where, default, on}], problems}` |
| `POST /api/chats/{id}/skills` | `{name, on: bool\|null}` switches one (null: back to its default) |
| `GET /api/skills?workdir_mode=…&workdir=…` / `?repo=…&base=…` | the skills a new chat there would have, for the sheet |
| `GET /api/skills/library` | Admin's library: `{skills:[{name, description, source, default, updated, files, bytes}], problems}` |
| `POST /api/skills/library/import`, `…/upload` | brings a skill in (above) |
| `GET /api/skills/library/{name}` | one skill and its `SKILL.md` |
| `POST /api/skills/library/{name}` | `{default}`: *In every chat* |
| `POST /api/skills/library/{name}/update` | fetches a GitHub skill again |
| `DELETE /api/skills/library/{name}` | removes it; a chat loses it at its next start |

Code: `internal/agent/skills.go` (the model, the folder, the skills folder, the guidance),
`internal/skills` (the library, GitHub and ZIP), `internal/server/skills.go` (the routes, the
launch spec's `skills` and `skill_choices`), `chatSkills` in `internal/agenthost/host.go`, and each
adapter's part (`claude.go`, `codex/skills.go`, `opencode/config.go`, `antigravity/session.go`).
