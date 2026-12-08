# Chats in repositories: a GitHub App, a worktree and a branch per chat

Status: specification, 2026-11-11. Decided by the owner. Implementation follows in the same change set.
Amended 2026-12-04: chats work in Admin's Folders again, beside the repositories (§4.6).

## 1. Why

Until now a chat worked in a folder on the server: a fresh empty one, a preset or a typed path. Several chats
of one project shared one checkout (`/root/SocratesAgent`), so every agent got a long paragraph on
coordination ("`git status` showing changes you did not make…", commit only your own hunks), and a branch switch,
stash or reset in one chat changed the files under another. The owner's observation that agents "work in
worktrees" came from Claude Code's *subagents* (`isolation: "worktree"`, checkouts under
`.claude/worktrees/agent-*`); the main agent always worked in the shared folder.

The way hosted coding agents work today (Claude Code on the web, Codex cloud, Copilot coding agent, Cursor
background agents) is the model this change takes over:

- **The repository is the unit**, not a folder. Socrates is connected to GitHub, and the person picks the
  repositories it works in.
- **Every chat gets its own isolated checkout** (a git worktree) on **its own branch**, made from a base branch
  the person picks. Nobody else works in that folder.
- **The branch is what lasts**, pushed to GitHub as the work goes on. The worktree is temporary.
- **How work comes back is the repository's rule**, written in its `AGENTS.md`: open a pull request or merge into
  the base branch. Where the file says nothing, the agent opens a pull request. Where it matters, GitHub's branch
  protection enforces the rule; `AGENTS.md` only asks.

The owner's decisions (2026-11-11): repositories only, no more folders on the server for new chats; connection
through a GitHub App of the owner's own; fallback rule "pull request"; a setup script per repository; build it
right away. On 2026-12-04 the owner brought one kind of folder back: the fixed folders Admin names, for a folder
an outside tool keeps in sync (§4.6).

## 2. Terms

| Term | Meaning |
|---|---|
| **App** | The GitHub App this Socrates created for itself through GitHub's manifest flow (§3). One per Socrates. |
| **Installation** | The App installed on the owner's account or an organisation, with the repositories it may reach. Several installations are possible (personal account plus organisations). |
| **Repository** (`owner/name`) | A repository an installation grants. Exactly these are the repositories Socrates offers; the choice is made on GitHub's installation page, Socrates keeps no second list. |
| **Cache** | Socrates' own clone of a repository on the server, `<root>/.repos/<owner>/<name>.git` (bare). It holds the objects every worktree of that repository shares. |
| **Worktree** | A chat's checkout, `<root>/<name>-<id8>` (`git worktree add` from the cache). The agent runs there. |
| **Branch** | The chat's branch, `socrates/<slug>` by default. |
| **Base** | The branch the chat's branch was made from and where its work goes back to. |

`<root>` is the workspace root (`settings.workspace.root`, default `<data>/workspaces`, outside the backup).
`<id8>` is the first eight characters of the chat id.

## 3. Connecting GitHub (Admin → GitHub)

### 3.1 Creating the App: the manifest flow

Admin gets a card **GitHub**. Without an App it shows *Connect GitHub* and an optional field *Organisation*
(empty: the person's own account).

1. *Connect GitHub* posts a form from the browser to `https://github.com/settings/apps/new?state=<state>` (or
   `https://github.com/organizations/<org>/settings/apps/new?state=<state>`) with a `manifest` field:

   ```json
   {
     "name": "Socrates <host>",
     "url": "<origin>",
     "redirect_url": "<origin>/api/github/app/created",
     "setup_url": "<origin>/api/github/app/installed",
     "setup_on_update": true,
     "public": true,
     "hook_attributes": { "url": "<origin>/api/github/hook", "active": false },
     "default_permissions": {
       "contents": "write", "pull_requests": "write", "workflows": "write", "metadata": "read"
     }
   }
   ```

   `<origin>` is the origin the Admin page is open on. `<state>` is a random value the server keeps for ten
   minutes (`POST /api/github/app/start` returns it with the manifest and the target URL). `workflows: write` is
   needed because a push that changes `.github/workflows/` is refused without it. No webhook: Socrates asks
   GitHub when it needs to know. The App is **public**: a private App can only be installed on the account that
   owns it, so not on the person's organisations. Anyone may then install it, which is why only accepted
   installations count (§3.5).
2. The person confirms the name on GitHub. GitHub redirects the browser to `redirect_url?code=…&state=…`.
3. `GET /api/github/app/created` checks the state and exchanges the code (`POST
   https://api.github.com/app-manifests/{code}/conversions`, no authentication). It keeps the App's `id`,
   `slug`, `name`, `owner.login` and `html_url` in the settings document (`settings.github`), and seals `pem`
   (the private key), `client_secret` and `webhook_secret` with the data directory's key (`vault.Seal`, objects
   `github:pem`, `github:client_secret`, `github:webhook_secret`) into the kv table. Then it redirects the
   browser to `https://github.com/apps/<slug>/installations/new?state=<install state>` (below).
4. The person picks the account and the repositories on GitHub and installs. GitHub redirects to
   `setup_url?installation_id=…&setup_action=install&state=<install state>`. `GET /api/github/app/installed`
   accepts that installation (§3.5) only when the browser is signed in **and** the state is one this server
   handed out for an install page in the last fifteen minutes (random, kept in memory, good once); then the App's
   own listing (JWT, §3.2) must have the id, else it goes back with `github_error`. Without a valid state (a
   link someone made up with their own installation's id) or signed out, it only redirects to `/admin#github`
   and the installation waits on the card.

   Install states come from `GET /api/github/app/install`, which redirects to the install page with a new one
   (the card's *Add an organisation* and *Install it* link there), and from step 3.

Admin then shows the App (name, owner, link, *Add an organisation* → `/api/github/app/install` → GitHub's install
page, where GitHub asks for the account), the installations waiting to be accepted (§3.5), every accepted installation
(account, *Choose repositories* → `https://github.com/settings/installations/<id>` or the organisation's
equivalent, *Remove*) and the repositories with their settings (§3.4), and *Disconnect* (forgets the App's keys
and the accepted installations here; the App on GitHub is deleted by the person, Admin links to its settings
page).

An App created before the manifest said `"public": true` is private, and GitHub installs a private App only on
its owner's account: its install page only leads to the existing installation. Whether the App is public is read
from GitHub (§3.5), and the card handles a private one there.

Creating the App needs the person's GitHub login in the browser, which only they can do. A Socrates without an
App offers new chats only without a repository (§4.1) and says in the new-chat sheet where to connect GitHub.

### 3.2 Tokens

`internal/github`:

- **App JWT**: RS256 over `{"iat": now-60, "exp": now+540, "iss": <app id>}`, signed with the private key
  (standard library only: `crypto/rsa`, `crypto/sha256`, base64url). Used for `/app/installations` and to mint
  installation tokens.
- **Installation token**: `POST /app/installations/{id}/access_tokens` with `{"repositories": ["<name>"]}`, so a
  token reaches **only the one repository** it is asked for. Valid one hour; cached per repository until five
  minutes before `expires_at`.
- **Which installation reaches a repository**: from `GET /installation/repositories` per installation (paged),
  cached for a minute and refreshed on demand (Admin, the new-chat sheet, a token for an unknown repository).

The API and web bases come from `SOCRATES_GITHUB_API` (default `https://api.github.com`) and `SOCRATES_GITHUB_WEB`
(default `https://github.com`), so the tests run against a fake. `SOCRATES_GITHUB_GIT` (default
`https://github.com`) is the base of the clone URL `<git>/<owner>/<name>.git`; the tests point it at a folder of
bare repositories (`file://`).

### 3.3 API

| Method and path | What |
|---|---|
| `GET /api/github` | `{connected, app: {name, slug, owner, html_url, settings_url, install_url, advanced_url}, installations: [{id, account, type, settings_url}], pending: [...the same], repos: [{full_name, default_branch, private, installation, setup}], problem, public}`; `installations` and `repos` are the accepted ones only, `pending` the installations not accepted; `public` is `true`, `false` or `null` (not known, §3.5) |
| `POST /api/github/app/start` | `{org}` → `{action, manifest, state}`; the page builds and submits the form. |
| `GET /api/github/app/created` | GitHub's redirect (§3.1). |
| `GET /api/github/app/install` | Redirects to GitHub's install page with a new install state (§3.1). |
| `GET /api/github/app/installed` | GitHub's redirect (§3.1). |
| `DELETE /api/github/app` | Disconnect. |
| `POST /api/github/installations/{id}/accept` | Accepts an installation the App's listing has (§3.5); answers like `GET /api/github`. |
| `DELETE /api/github/installations/{id}` | Uninstalls the App from that account (`DELETE /app/installations/{id}` with the App's JWT; one GitHub no longer has is gone already) and drops it from the accepted ones. |
| `GET /api/github/repos/{owner}/{name}/branches` | Fetches the cache (creating it the first time) and lists `refs/remotes/origin/*`: `{default, branches: [{name, sha, date}]}`, newest first. |
| `PUT /api/github/repos/{owner}/{name}/settings` | `{setup}` (§3.4). |

All of them are Admin-only except `GET /api/github` and the branch list, which every signed-in person may read.

### 3.4 Settings per repository

`settings.github.repos["owner/name"] = {setup: "<shell script>"}`. Admin lists each repository on one short line
(its name, *Private*, *Setup set* when it has a script, and *Setup*), those with a script first, then by name; a
filter above them once there are more than six, and the first eight until *Show all N*. *Setup* opens a dialog with
the script, saved at once (`PUT …/settings`); an empty one removes it. Only the setup script is kept per
repository; everything else comes from the repository itself.

### 3.5 Accepted installations

Anyone may install a public App on their own account, and an installation's repositories would then be
offered to new chats. So `settings.github.accepted_installations` (installation ids) lists the ones the person
accepted, and `internal/github` uses only those: the repositories listed, `Reaches`, the repository tokens and
pull requests. The listing asks for repositories and tokens of accepted installations only; the others are
*pending*.

- **Accepting**: coming back from an install page Socrates sent the browser to, signed in and with its state
  (§3.1 step 4), or *Accept* on a
  pending installation, which the card shows in the warning tone: *installed on <account> — accept only if that
  is yours*. Either way the id must be in the App's own listing.
- **Removing**: *Remove* (on a pending or an accepted installation) uninstalls the App there and drops the id.
- **The owner's installation**: while none is accepted (a connection from before this list), the next listing
  accepts the installations on the App's owner's account on its own and saves them; only that account's owners
  could install it there.
- *Disconnect* and a new App start with an empty list.

**A private App.** GitHub's API answers `GET /apps/<slug>` without authentication for a public App and 404 for a
private one (with the App's JWT, `GET /app` answers either way). `internal/github` `Public` asks that, believes the
answer for a minute (a failure for five seconds) and asks again after a refresh; any other answer or no answer
(a rate limit, GitHub not reached) is not known, `public: null`. With `public: false` the card's *Add an
organisation* does not link the install page but opens a warning: *Your App is private, and GitHub installs a
private App only on its owner's account. Make it public once: App settings → Advanced → Make public. Socrates
still uses only installations you accept.*, with *Open Advanced settings* (`advanced_url`:
`https://github.com/settings/apps/<slug>/advanced`, or `https://github.com/organizations/<owner>/settings/apps/<slug>/advanced`
for an organisation's App) and *Check again* (`GET /api/github?refresh=1`). When public, the card links the install
page and says nothing more; when not known, it links it and keeps a short note with the *Advanced* link.

## 4. A chat in a repository

### 4.1 The new-chat sheet

The folder controls (dynamic, preset, typed path) give way to:

- **Repository**: a `dropdown()` of the repositories (`GET /api/github`), the last one used first, and a last
  entry *No repository* (an empty folder of its own, as the old "dynamic" mode: for questions, research or work
  on the server that is no project). Opened from a repository group's "+" in the sidebar, it is preset. While it
  holds a repository or a folder, an X beside it (DS's `.ds-combo__clear`, `combobox()`'s `clear`) goes back to
  *No repository* in one press (asked for by the owner on 2026-12-08).
- **Base branch** (only with a repository): a `dropdown()` from the branch list, the repository's default branch
  preselected.
- **Branch**: a text field, prefilled `socrates/<8 random hex characters>` (the sheet opens before there is a
  message or a chat id; a request without a branch gets `socrates/<slug of the first message>` or
  `socrates/<id8>` from the server, with `-<id8>` appended when that name is taken). If the name is an existing branch
  on GitHub, the hint says *continues the existing branch* and the base field is disabled: the chat checks that
  branch out instead of making one (picking up a pull request's review, say). The server checks the name with
  `git check-ref-format --branch`.

**What the repository configures** (*as built*): the sheet's model picker and MCP switches follow the repository's
own agent configuration before the chat and its worktree exist. Whenever the repository or the base changes, and
again once the branch list has fetched the cache (debounced, the newest asking wins), the sheet asks
`GET /api/harnesses/folder?repo=<owner/name>&base=<branch>` and `GET /api/mcp?repo=…&base=…` (no base: the
default branch). The server resolves `origin/<base>` in the cache (fetching only when the cache is missing or does
not know the branch; the branch list fetches it anyway) and copies the files the folder probes read, as they are
at that commit, into `<root>/.repos/<owner>/<name>.preview/<sha>/`: `opencode.json`, `opencode.jsonc`,
`.opencode/opencode.json(c)`, the agents' `.opencode/agent(s)/**/*.md`, `.mcp.json` and `.socrates/mcp.json`
(`git ls-tree` and `git cat-file`; no symlink, submodule, file over 1 MB, or path with `..` or `.git` in it, and at
most 256 files). A commit's preview is made once; the four used last per repository are kept. The probes then
answer for that folder exactly as for any folder (OpenCode's models, its model and its subagents'; the MCP
servers), with the config files named as the repository has them (`owner/name/opencode.json`), and the hint says
*This repository's OpenCode config starts on …*. Without GitHub, for a repository the App does not reach, a branch
it does not have or a git that fails, the answer is that of no folder, not an error. Start waits for the newest
answer as it does for a folder (at most 15 seconds). A chat made without a model gets the model of its worktree's
configuration, the worktree being made before the model is resolved. The preview is no git checkout, so OpenCode
there may also read a config in a folder above it (the workspace root's, say) that the worktree, where it stops at
the repository's root, does not.

Presets and typed paths go from Admin and the sheet. Existing chats keep their folder, their group in the sidebar
and their guidance (§6) until they are deleted. *Since 2026-12-04* the presets are back as Admin's **Folders**
(§4.6), listed in the same field; typed paths stay gone. `PUT /api/sessions/{id}/workdir` ("Point to folder") stays for
those chats and is refused for a chat in a repository.

### 4.2 Creating the chat

`POST /api/chats` takes `{repo, base, branch}` instead of `{workdir_mode, workdir}` (both are still accepted for
`workdir_mode: "dynamic"` = *No repository*, and since 2026-12-04 `workdir_mode: "preset"` with `workdir` one of
Admin's Folders, §4.6; custom answers 400 with a sentence that names the three ways). With a repository the handler:

1. Checks that the App reaches the repository. *As built:* the row keeps the name as GitHub spells it (`Reaches`),
   whatever case the request used, and the cache path and the repository's lock follow it (the lock ignores
   case); Admin's setup of a repository is found whatever the case (`GitHubSettings.RepoSetup`).
2. **Fetches the cache** (`git fetch --prune origin`), creating it the first time: `git init --bare`, `git remote
   add origin <url>`, `remote.origin.fetch = +refs/heads/*:refs/remotes/origin/*` (so a fetch never moves a
   chat's local branch), `git fetch`. The repository's git operations run under one lock per repository.
   *As built:* the fetch runs on a context detached from the request (fifteen minutes at most), so a browser
   that gives up does not cut a first clone off half way; a retried request with the same `client_id` waits for
   the first one and answers with its chat. Before every fetch, and before every push, the cache's
   configuration is put back: `remote.origin.url` the expected URL, no `remote.origin.pushurl`, the fetch
   refspec above, `core.logAllRefUpdates = true` (existing caches get it at their next fetch). A cache whose
   `HEAD` is missing is made again only when it is not there at all and has no `worktrees/`; any other
   trouble is an error, never a delete.
3. **Makes the worktree**: `git worktree add -b <branch> <root>/<name>-<id8> origin/<base>`, without an upstream (the branch is not on GitHub yet; the first push sets it); for an
   existing branch `git worktree add -b <branch> <path> origin/<branch>` with upstream `origin/<branch>`. A branch already
   checked out in another chat's worktree answers 409 naming that chat. *As built:* a branch name Socrates
   generated (the request named none) that the cache or GitHub has already gets `-<id8>` appended instead of
   continuing that branch; only a name the person gives continues an existing branch.
   *As built:* a **new, empty repository** (made on GitHub without a README: no commit, no branch) gets its base
   first. The cache has no `origin/*` ref after the fetch, so Socrates makes an empty commit (`Initial commit`, the
   empty tree, the server's git identity or Socrates' own) and pushes it as `<base>` (the default branch GitHub
   names, `main` when it names none) with `--force-with-lease=refs/heads/<base>:`, which only creates the branch.
   GitHub takes that first branch as the repository's default, so the chat's branch, pushed later, never becomes
   it. When somebody pushed meanwhile, the push is refused, the cache is fetched again and the chat starts from
   their branch; any other refusal is the request's error. A base GitHub does not have in a repository that has
   branches is still an error. The sheet says *The repository is empty: main is made on GitHub with an empty first
   commit* under the base, and the preview of a base that does not exist yet is no folder, without a log line.
4. Writes the worktree's own git configuration (`extensions.worktreeConfig`, `git config --worktree`):
   `remote.origin.url` stays the plain HTTPS URL; the credentials come from the helper (§5.2).
   *As built:* nothing is written per worktree. The cache's configuration (shared by its worktrees) has the
   plain URL and `push.autoSetupRemote = true`, so a bare `git push` of a new branch works as well.
5. Stores the row with `workdir = <worktree>`, `repo`, `base`, `branch` (§8) and starts the chat as before.
6. Runs the **setup** (§4.3) before the agent's first turn, in the chat host's boot, so the HTTP request does
   not wait for it. *As built:* it runs in the server's pump just before the host is launched
   (`chatPeer.launch` → `prepareRepo`), which is where the worktree is made again too: the request has
   answered, the first message waits in the outbox, and the agent's instructions can name a failed setup.
   `options.setup.state` is `pending` → `running` → `done`, `failed` or `none`.

### 4.3 Setup

If the repository's *Setup* (§3.4) is set, it runs with `sh -e`; otherwise an executable
`.socrates/setup` in the worktree runs, if there is one. Working directory: the worktree. Environment: the
server's, plus `SOCRATES_REPO=owner/name`, `SOCRATES_BRANCH`, `SOCRATES_BASE`, `SOCRATES_WORKTREE`, and the
credential helper (§5.2), so `npm ci` against private packages on GitHub works. Timeout ten minutes. Output goes to
`<data>/chats/<id>/setup.log`. The chat shows *Setting up the repository…* while it runs and a notice when it
failed (with the log's last lines); the agent's instructions name the log and the failure, and the agent starts
either way. A typical script: `npm ci`, `cp /etc/<project>/.env .env`. *As built:* a worktree made again (the
chat was done and goes on) sets the setup back to `pending`, so it runs again in the fresh checkout.

### 4.4 The chat's lifetime

| When | What Socrates does |
|---|---|
| Every **turn end** (`TypeTurnEnded`, not during a rebuild) | If the branch's tip is not the chat's **lease** (`options.lease`: the commit Socrates last pushed it at, or made it from), it is pushed with `git push --force-with-lease=refs/heads/<branch>:<expected>` (the branch is the chat's own; a rebase onto the base rewrites it). `<expected>` is what GitHub has now (`git ls-remote`), and only when the chat has that commit: the lease, an ancestor of the tip, or an earlier tip of the branch (its reflog: the agent pushed it itself and rewrote it). Anything else is somebody else's commit: no push, never a retry with force, and a notice: *the branch on GitHub has commits this chat does not have: fetch and rebase*. A tip that is the lease is not pushed even when GitHub has no such branch any more, so a branch squash-merged and deleted on GitHub comes back only with new commits. Uncommitted changes are left alone: committing is the agent's work. A failed push is a notice in the chat. |
| **Done** | The turn-end push, then: worktree on its branch (`git symbolic-ref HEAD` is `refs/heads/<branch>`, no rebase, merge, cherry-pick, revert or bisect under way), clean and everything pushed (the tip is the lease, or GitHub's branches have it) → `git worktree remove`, local branch deleted from the cache. Otherwise the worktree stays, and the chat says why. |
| **Reopened**, or started after its worktree was removed | Before the host starts, the worktree is made again from the local branch if the cache still has it, else from `origin/<branch>` (§4.2 step 3, existing branch), else from the base; the setup runs again (§4.3). |
| **Deleted** (by hand or by the retention sweep) | Uncommitted changes are committed to the branch as `WIP: uncommitted changes of chat "<title>"` (no hooks; tracked changes and untracked files, except files over 10 MB and names that look like secrets: `.env`, `.env.*`, `*.pem`, `*.key`, `id_rsa*`, `id_ed25519*`, `*.p12`) and pushed, then the worktree and the local branch go. A worktree not on its branch, or with an operation under way, is kept as it is instead: a WIP commit on its HEAD goes to `socrates/rescue/<id8>` on GitHub, the chat's branch is pushed as it is. A push GitHub refuses (somebody else's commits) goes to the rescue branch as well. Untracked files left out keep the worktree where it is: they are listed in the commit's message and in the log. Any other failure keeps the worktree too and is tried again every hour (`<data>/repo-deletes.json`). The branch on GitHub stays: GitHub's *Automatically delete head branches* removes merged ones. |
| **Every hour** | `git worktree prune` and `git gc --auto` in each cache under the current root; the deletes that failed are tried again. |

*As built:* a chat's cache is found from its worktree (`git rev-parse --git-common-dir`), or, with the worktree
gone, beside where it was (`<dir of the worktree>/.repos/<owner>/<name>.git`): a chat made before the workspace
root changed keeps its own cache. A chat whose cache cannot be found is not pushed, and says so in a notice.

### 4.5 Pull requests and the base

- Chat tool **`open_pull_request`** `{title, body, draft?}`: the server opens the pull request (`POST
  /repos/{owner}/{name}/pulls`, head = branch, base = base) with an installation token, after pushing. It
  answers with the URL, or with the existing pull request of the branch. The chat keeps the URL and number
  (`options.pr`) and shows them.
- Merging into the base is plain git: `git fetch origin && git rebase origin/<base>`, tests, `git push origin
  HEAD:<base>` (fast-forward only). The credential helper has the rights.

### 4.6 Admin's Folders (2026-12-04)

**Why.** The owner keeps folders on the server in sync with an outside tool (`/data/onedrive`, kept by a OneDrive
client) and starts agents on them: documents, not code, and no repository to push to. Repositories alone could not
hold that, so the presets of before came back under a new name, without the typed path.

**Admin → Folders** (`settings.workspace.presets`, `[{label, path}]`, the field it always was): a card beside
GitHub with a row per folder (name, absolute path, remove) and *Add a folder*, saved with the page. `PUT
/api/settings` refuses a path that is not absolute or is a place an agent is never given (`/`, `/etc`, `/proc`
..., `harnesses.CheckFolder`), drops a trailing slash, and saves a folder that is not there with a warning (a
mount may be down); `GET` and `PUT /api/settings` name those in `missing_folders`, and their rows say *Not on this
server right now*. An empty name is the folder's last segment.

**The sheet.** The repository field lists the folders under their own heading *Folders* after the repositories
and *No repository*, each with the folder glyph, its name and its path; the field is called *Repository or
folder* while there is one. It works without GitHub too (then *No repository* and the folders). A folder chosen
asks for no base or branch, says it is the folder itself, shared with every chat in it, and previews the folder's
own agent configuration and MCP servers (`/api/harnesses/folder` and `/api/mcp` with `workdir_mode=preset`). Start
sends `{workdir_mode: "preset", workdir: <path>}`. The choice is remembered with the repositories
(`socrates.recentRepos` holds the path; a full name never starts with `/`), so the sheet starts on it next time.

**The server.** `POST /api/chats` takes a preset on every server, `SOCRATES_FOLDER_CHATS` or not: the path must be
one of Admin's Folders (`presetWorkdir`) and be there; it is not created. A typed-in folder (`custom`) still needs
`SOCRATES_FOLDER_CHATS=1`.

**The chat.** It works in the folder itself, as a folder chat of before: the chats in one folder share its files
and get the shared-tree guidance (`chattools.Guidance`) and each other through `list_chats` (`chatScope`: the
nearest folder with a `.git`, else the folder); there is no branch, no push and no pull request. The sidebar groups
it by the folder, named as Admin names it, and the group has its "+" again, which opens the sheet on the folder; a
folder of older chats that is not one of Admin's still has none. Info says *Folder*.

## 5. The agent in a worktree

### 5.1 Instructions

A chat in a repository gets, instead of the shared-tree paragraph of `chattools.Guidance`:

> You work in your own git worktree of `<owner>/<name>` at `<worktree>`, on branch `<branch>`, made from
> `<base>`. Nobody else works in this folder. Commit as you go and push (`git push -u origin <branch>`); the
> remote and the credentials are set up, and Socrates pushes the branch at the end of every turn too.
> How finished work goes back is the repository's rule: follow its `AGENTS.md` (or `CLAUDE.md`). If it says
> nothing about it, open a pull request into `<base>` with `open_pull_request`. Before you merge or open the pull
> request, bring the branch up to date (`git fetch origin && git rebase origin/<base>`), run the tests again and
> push with `--force-with-lease`. To merge into `<base>` yourself: `git push origin HEAD:<base>` after that
> rebase; never force-push `<base>`, never switch this worktree to another branch.
> Other chats work on their own branches in their own worktrees. Use the chat tools when your work affects
> theirs: the same files on `<base>`, a shared service, a database, the build on the server.

followed by the rest of the chat-tools guidance (when to ask, what not to send). The setup's outcome (§4.3) is
appended when it failed. Chats without a repository and old folder chats keep today's text.

The instructions are passed like today's guidance: Claude Code's `--append-system-prompt` (rebuilt at every
launch), Codex's `developerInstructions` (only for a new thread; a resumed thread keeps them, which is right since
a chat never changes repository or branch), OpenCode's MCP instructions.

### 5.2 Credentials

The agent never sees a long-lived secret. Its environment gets git configuration through
`GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n`:

```
credential.https://github.com.helper = ""                      (drops root's gh helper for this process)
credential.https://github.com.helper = !<socrates> git-credential
credential.https://github.com.useHttpPath = true
```

`socrates git-credential get` reads git's request (`protocol`, `host`, `path`), and asks the server over the
chat's tool socket with the chat's token (both already in the host's environment for the chat tools) for a
token for that repository. The server answers only for **the chat's own repository**; anything else gets no
credentials and git fails with its own message. The answer is `username=x-access-token`, `password=<installation
token>`. Server-side git (cache, push at turn end) passes the same token with `-c
http.extraHeader=Authorization: Basic …` and never writes it to disk. *As built:* the header is scoped to the
clone URL's scheme and host (`http.https://github.com/.extraHeader`), so a remote URL changed to another host
never gets it, and every server-side git runs with `-c core.hooksPath=/dev/null -c core.fsmonitor=false`: the
cache and the worktrees are the agent's to write, and nothing in them is run by the server.

*As built:* the configuration is a file, `<data>/chats/<id>/gitconfig`, named by `GIT_CONFIG_GLOBAL` in the
agent's environment (written by the host at every start and account switch). It includes the person's own
global configuration first, then the three lines above for the scheme and host of the clone URL, the helper
being `<socrates> git-credential --data <data> --chat <id>`, which reads the chat's tool endpoint from
`host.json`. Not `GIT_CONFIG_COUNT/KEY/VALUE` and not the token variable: Codex keeps variables whose names
hold `KEY`, `SECRET` or `TOKEN` out of the commands its agent runs. The setup (§4.3), a child of the server,
gets the helper through `GIT_CONFIG_COUNT`. The server's own git passes the header through `GIT_CONFIG_*`
too, so the token is in no process listing.

`GH_TOKEN` is not given: the installation token expires within the hour, and `open_pull_request` covers what
`gh` would be used for. The agent still runs as root, so root's own `gh` login stays reachable: the App limits
what Socrates hands out, it is not a sandbox.

### 5.3 What else follows the repository

| Feature | Before | Now for a chat in a repository |
|---|---|---|
| Sidebar group | the folder | the repository (`owner/name`, shown as `name`); "+" starts a chat in it |
| `list_chats`, peers note | same git working tree (`chatScope`) | same repository; each entry names its branch and whether it is on the base |
| Notes board | `board:<folder>` | `board:github:<owner>/<name>` |
| Docs of a group | Markdown files of the folder | Markdown files on the default branch as GitHub has it, fetched into the cache and written out per commit (DOCS.md §7); a chat's links resolve in its own worktree |
| Folder agent config and MCP of the folder | read from the folder | read from the worktree (unchanged code: the worktree is a folder); before it exists, from the preview of the base branch (§4.1) |
| Info dialog | Folder | Repository, Branch, Base, Pull request, Worktree |
| Header | — | a chip with the branch, linking to the pull request or the branch on GitHub |

*As built (2026-11-12):* **Docs of a repository group** came a day later than the rest, asked for by the owner
("directly from GitHub"): the group's ⋮ offers Notes and Docs, the Docs page shows the default branch on GitHub
(DOCS.md §7).

## 6. What stays as it was

- Chats made before this change keep their folder, their sidebar group, "Point to folder" and the shared-tree
  guidance. Nothing moves them.
- *No repository* chats are the old dynamic folders.
- Subagents of Claude Code may still use `isolation: "worktree"`; inside a chat's worktree their checkouts land
  under its `.claude/worktrees/`, and they go with the worktree.

## 7. Claude Code's memory

Claude Code keeps a project's auto memory under `<config>/projects/<escaped path>/memory`. Whether that path is a
worktree's own or the repository's shared one decides whether chats of one repository share their memory. The
implementation checks this against the installed binary and, if the path is per worktree, links each worktree's
memory folder to one per repository (`<config>/projects/-socrates-repo-<owner>-<name>/memory`), so memory is
shared per repository as it was per folder. The memories of `/root/SocratesAgent` are copied into the
repository's folder once, the first time a chat of `saschazesiger/SocratesAgent` starts.

*As built (checked against Claude Code 2.1.322):* the default memory path is keyed by the project's
canonical git root, and for a linked worktree of a bare repository that is the common git directory: a
chat in `<root>/app-1234abcd` writes to `<config>/projects/<root with every non-alphanumeric a dash>--repos-
<owner>-<name>-git/memory`. Every worktree of one cache shares it already, so nothing is linked. At the first
start of a Claude chat of a repository on an account, the memory of an older folder chat whose checkout's
`origin` is the same GitHub repository is copied into that folder (`seedClaudeMemory`), once.

## 8. Data

- `sessions` gets `repo TEXT NOT NULL DEFAULT ''`, `base TEXT NOT NULL DEFAULT ''`, `branch TEXT NOT NULL
  DEFAULT ''` (schema version 13, `addSessionColumns`). `repo` empty = a chat without a repository or an old
  folder chat.
- `options.pr = {number, url}` once a pull request is open; `options.setup = {state, at}`; `options.lease`, the
  commit Socrates last pushed the branch at or made it from (§4.4).
- kv: the sealed App keys (§3.1).
- settings: `github = {app_id, slug, name, owner, html_url, repos: {"owner/name": {setup}}}`.
- `workspace.presets` and `workspace.allow_custom` are no longer read for new chats and leave Admin; they stay in
  the document so a downgrade still finds them. *Since 2026-12-04* `workspace.presets` is Admin's Folders again
  (§4.6); `workspace.allow_custom` is still read only with `SOCRATES_FOLDER_CHATS=1`.

## 9. Tests

- `internal/github`: JWT (signature checked with the public key), token cache and scoping, manifest conversion,
  installation and repository listing, pull request creation, all against an `httptest` server.
- Repository workspaces: cache creation and fetch, worktree for a new and an existing branch, the 409 for a branch
  in use, a new empty repository (its base made on GitHub, never over a branch pushed meanwhile, a refused push),
  turn-end push only when ahead, done/reopen/delete with clean, dirty and unpushed worktrees, the WIP
  commit, setup success, failure and timeout. All against bare repositories in a temp folder (`file://`).
- The credential helper end to end: a `git push` through it reaches the fake with the token, a different
  repository gets nothing.
- Guidance: the repository text for a repository chat, the old text for the others.
- e2e: Admin's GitHub card against a fake GitHub (connect, repositories, setup field); the sheet's repository,
  base and branch fields; a chat in a repository grouped under it with its branch chip; the fake CLI committing
  and the push at turn end arriving in the bare remote.
- Admin's Folders (§4.6): `TestAChatWorksInOneOfAdminsFolders` and `TestAdminsFoldersAreChecked`
  (`internal/server/folderchats_test.go`), and the e2e scenario `adminfolders` (Admin's card, the sheet, the chat
  in the folder and its group, on a server without `SOCRATES_FOLDER_CHATS`).

## 10. Operations

`docs/OPERATIONS.md` gets a section *GitHub*: connecting, choosing repositories, the setup script, where caches
and worktrees live (`<root>/.repos`, `<root>/<name>-<id8>`, outside the backup), and that a chat's branch on
GitHub is what survives a lost server. README gets a short row.
