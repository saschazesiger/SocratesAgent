<p align="center">
  <img src="internal/web/static/img/logo.png" alt="Socrates" width="96">
</p>

<h1 align="center">Socrates</h1>

<p align="center">
  <b>Claude Code, Codex, OpenCode and Antigravity in your browser — on your own server.</b><br>
  Chat with your coding agents from any device. They keep working when you close the tab.
</p>

<p align="center">
  <a href="#-install">Install</a> ·
  <a href="#-features">Features</a> ·
  <a href="docs/OPERATIONS.md">Operations</a> ·
  <a href="#-development">Development</a>
</p>

<p align="center">
  <img src="docs/screenshot-session.png" alt="A Claude Code chat in the browser: the fix it explains, the edit it made and the tests it ran" width="860">
</p>

---

## ✨ Features

| | |
| --- | --- |
| 🤖 **Four agents, one place** | Claude Code, Codex, OpenCode and Google's Antigravity CLI as chats, plus a real **Shell** (tmux) and **VS Code** in the browser: fresh every time you open it, with your settings kept. |
| 🐙 **GitHub repositories** | Connect GitHub once, pick your repositories, and every chat works in its own copy on its own branch, pushed as it goes. The repository's `AGENTS.md` decides: pull request or straight into `main` ([📐 spec](docs/design/REPOS.md)). |
| 📁 **Folders on the server** | Name a folder in **Admin → Folders** (one OneDrive keeps in sync, say) and start chats right in it, with or without GitHub. |
| 🔁 **Never lose a session** | Closed tab, dead phone, lost network, update: the agent keeps working on the server. |
| 🏠 **Home dashboard** | See at a glance what's running, what's finished and what needs you. |
| 🙋 **Questions, not guesswork** | Agents ask you with buttons (`ask_user`) and keep working on everything that does not need your answer. The questions never scroll away: ❓ in the top bar counts them and opens them. Answer on any device, even offline, whenever you have time, with files too: 📎 beside every field, paste or drop. Agents withdraw a question as soon as it is settled. |
| 📱 **Made for the phone** | Full-screen questions, big buttons, dictation, read-aloud and push notifications. |
| 👥 **Several accounts** | Work and private side by side. Chats pick an unused account first, else the one with the most usage left. 🔀 Per account: may Socrates use it on its own (start a chat on it, switch to it at a limit, offer it in "Continue with"); by hand, always. ⏸️ Disable one and no choice offers it, while Admin still shows its limits. ⚙️ Per agent in Admin: go on when the limit renews, which account to start on. 🛡️ Antigravity's defaults follow Google's terms: a chat stays on its Google account ([📐 policy](docs/design/HARNESS-POLICY.md#accounts)). |
| 🧪 **Tests in every chat** | The agent writes and runs its own tests, step by step with screenshots, and you watch them pass or fail live beside the chat. |
| 🗂️ **Notes per project** | A Kanban board for every repository (and older project folder), in its **⋮** beside the **+**: your own columns, cards with a title and a subtitle, and colours you name (Bug, Idea …). Saved on the server and backed up. |
| 🖼️ **Images in the chat** | A screenshot a tool takes (a browser MCP's), an image the agent shows you (in an answer or a question) and the files you attach are drawn small right in the chat; a tap opens them large, one after another: click (or double tap, pinch) to zoom in and drag around; a full-page screenshot opens at its top and scrolls. |
| 📚 **Docs per project** | Every Markdown file of a project in its own folder tree, opening on the README (for a GitHub repository: its default branch, straight from GitHub): Mermaid diagrams, tables, pictures and GitHub's notes drawn, the page's headings beside it, redrawn live when an agent edits it. A link to a `.md` file in a chat opens it right beside the chat ([📐 spec](docs/design/DOCS.md)). |
| 💾 **Encrypted backups** | Your whole setup is backed up to any S3 bucket, encrypted. Moving to a new server is a single restore. |
| 🔄 **Updates itself** | Every night, with a self-test and automatic rollback. |

---

## 🏠 Home & questions

<table>
  <tr>
    <td width="75%"><img src="docs/screenshot-home.png" alt="Home: one chat asking a question, one running, one finished"></td>
    <td width="25%"><img src="docs/screenshot-phone.png" alt="A question on the phone with big answer buttons"></td>
  </tr>
  <tr>
    <td>👀 <b>Home</b> shows every chat live: running, finished, waiting for you.</td>
    <td>📱 <b>On the phone</b> a question fills the screen. Tap, done.</td>
  </tr>
</table>

- 🔔 **Notifications** arrive even with the browser closed (over HTTPS, see [Notifications](#-notifications)).
- 🗣️ **Voice**: dictate answers, have them read aloud.
- ✅ An answer given on one device disappears from the others.

---

## 🚀 Install

> **You need:** Debian or Ubuntu with systemd (x86_64 or arm64) and root.

```bash
curl -fsSL https://raw.githubusercontent.com/saschazesiger/SocratesAgent/main/scripts/install.sh | sudo bash
```

<details>
<summary>…or from a checkout</summary>

```bash
git clone https://github.com/saschazesiger/SocratesAgent.git
cd SocratesAgent
sudo scripts/install.sh
```

</details>

This installs everything (Go, Node, tmux, Claude Code, Codex, OpenCode, the Antigravity CLI, code-server) and starts Socrates as a service.
You can run it again at any time to repair or update the installation.

### Then, in 4 steps

| | Step | How |
| :---: | --- | --- |
| 1️⃣ | **Open it** | `ssh -L 8080:localhost:8080 root@your-server`, then go to <http://localhost:8080> and choose a password. |
| 2️⃣ | **Sign in the agents** | **Admin → Accounts**: Claude Code, Codex and Antigravity (Google) with their own sign-in, OpenCode in its own terminal (`/connect`), or any agent with an API key. |
| 3️⃣ | **Reach it from anywhere** | **Admin → Remote access** (or right after step 1): paste a Cloudflare API token, pick a subdomain and who may sign in. Socrates sets up the tunnel and Cloudflare Access itself; from outside you sign in with a code by e-mail, no password. |
| 4️⃣ | **Connect GitHub** | **Admin → GitHub → Connect GitHub**, then pick the repositories the chats work in. |

> 💡 Moving from another server? In step 1, choose **Restore from a backup** instead.

---

## 💬 Working with chats

| | |
| --- | --- |
| ✍️ **Start** | A new chat opens on a large text field. Drafts are saved as you type. |
| ⏰ **Schedule** | **Start automatically** sends the first message at a set time, even with no browser open. |
| 🔁 **Recurring tasks** | *"Check every few hours whether the new model is out."* The agent hands it to Socrates: a fresh agent runs it in the background at its interval, across restarts, and posts into the chat only when there is news, then ends the task once the job is done. It picks the model for the job (or the one you name, *"use Sonnet"*). An update either **notifies you** directly (a push and a line in the chat, without a turn of the chat's agent) or **wakes the agent** when it has to act on it. A chat at rest whose task runs on sits on its folder's **Recurring** shelf, with its next run and date under its name; a chat in **Background** says there where it stands, a line Socrates keeps current and you can edit ([📐 subtitles](docs/design/SUBTITLES.md)). Home's **Recurring** tile lists every task. The chat shows its tasks above the composer: open one for its runs, **Edit** its description, interval, model and what its updates do, **Run now**, **Pause** or **Stop** ([📐 spec](docs/design/TASKS.md)). |
| 💡 **Ask about a passage** | Select words in a chat and tap 💬 in the top bar: ask what they mean or why the agent did that, or pick a quick question. The status model answers from the whole chat, follow-ups included. The agent never sees it. |
| 📦 **Compact** | All of a turn's work (thinking, edits, commands) fits in one line: *"Edited 2 files, ran 3 commands"*. Tap to open it. |
| 📊 **Limits** | Below the top bar: the account in use, its usage and when it resets. |
| 📨 **Queue** | Messages written while the agent works wait as *Queued*. **Send now** interrupts the turn, **Withdraw** takes a message back before the agent reads it. |
| ⏯️ **Resume** | A turn stopped by a usage limit continues on its own once the limit resets. |
| 🔁 **Retry** | A turn that failed on an API error (a Cloudflare block, an overloaded or unreachable service, a crashed agent) is tried again on its own, waiting longer each time (30 s up to 30 min, 12 times). |
| 📎 **Files** | Attach, drop or paste them into the chat or the Shell. |
| ✂️ **Short replies** | **Admin → Workspace → Short replies**: the agent leads with the result and leaves out the preamble and the commentary on each step. The work stays just as thorough. Claude Code uses its own *Concise* style, Codex, OpenCode and Antigravity the same rule. Easier to read on a phone; it saves output tokens, but hardly any money ([📐 policy](docs/design/HARNESS-POLICY.md#short-replies)). |
| 🗜️ **Compaction** | **Admin → Workspace**: when Claude Code summarizes a long chat (its own ~967,000 tokens, or earlier), and whether a long chat is summarized before your message after a pause of over an hour, when its prompt cache is gone ([📐 policy](docs/design/HARNESS-POLICY.md#compaction)). |
| 🤝 **Subagents on any agent** | *"Start a Codex subagent with GPT-6.1-Sol for the review"*, *"use the best Codex model"*. Any chat's agent starts a subagent on any agent and model Socrates has, also another than its own: it looks the models up itself, the subagent works in the chat's folder in a chat of its own, and its report comes back to the agent, exactly once. The chat lists its subagents above the composer, each opens and stops there ([📐 spec](docs/design/SUBAGENTS.md)). |
| ⚡ **Ultracode** | Claude Code with dynamic workflows on every task, switched on per chat. |
| 🤝 **Chats talk** | Agents of chats in the same repository list, read and message each other — Claude Code, Codex, OpenCode and Antigravity alike, on any account. |
| 🔌 **MCP** | Set up MCP servers in **Admin** for every chat, on or off by default, and switch them per chat on the new session sheet or later in its ⋮ → **MCP servers**. **Test** a server to see its tools, sign in to remote ones with **OAuth**, switch single tools off. A folder's `.mcp.json` adds its own, with any agent; its `.socrates/mcp.json` adds servers only Socrates sees and turns any `off` by default. When the agent needs a server that is off, it asks you in **Questions**; your yes switches it on for that chat and the agent has it with your answer. |
| 🧠 **Skills** | One skill library for every agent: add a skill in **Admin** from GitHub (e.g. Anthropic's [frontend-design](https://github.com/anthropics/skills/tree/main/skills/frontend-design)) or as a ZIP file, on or off in every chat, and switch it per chat on the new session sheet or in its ⋮ → **Skills**. A folder's `.claude/skills`, `.agents/skills` and `.opencode/skills` add their own. Claude Code, Codex, OpenCode and Antigravity each get them in their own way ([📐 spec](docs/design/SKILLS.md)). |
| 🧪 **Socrates Tests** | Built in, nothing to set up: switch it on in a chat and its agent writes, runs and documents its own tests ([🧪 Tests](#-tests)). |
| 📄 **Pages & files** | Every chat's agent can explain with a page — diagrams, charts, tables — and show any file it made: videos, recordings, pictures, PDFs, HTML reports, CSVs, logs, played or shown beside the chat ([📄 Pages](#-pages)). |
| 📧 **Gmail** | Built in: switch it on and the agent searches and reads your mail, saves attachments, writes drafts, sets labels and sends mail and answers. ✋ It sends a message only after you said yes to exactly that message, and it never deletes. Add the address and an [app password](https://myaccount.google.com/apppasswords) in **Admin**. |
| 🔎 **Search Console & Bing** | Built in: the agent reads **Google Search Console** (clicks, impressions, CTR and positions by query, page, country, device and date, URL inspection, sitemaps) and **Bing Webmaster Tools** (top queries and pages, traffic, crawl statistics, URL facts, sitemaps). Read-only. Add a Google service account's JSON key or a Bing API key in **Admin**, each under a name such as your site's. |
| 📱 **BrowserStack** | Built in: real phones, tablets and desktop browsers for any chat, its screenshots the evidence of the chat's tests. Add the accounts in **Admin** (checked against BrowserStack), switch the server on where you need it. A chat may run several devices at once; each account carries as many sessions as its BrowserStack plan allows in parallel. |

---

## 👥 Accounts

<img src="docs/screenshot-admin.png" alt="Admin → Accounts: two Claude Code accounts, one Codex and one OpenCode account" width="760">

- ➕ Add as many accounts as you like: subscriptions or API keys.
- 🎯 New chats start on an account that is still **unused** (0%), else on the one with the **most usage left**.
- 🔀 Move a chat to another account at any time, or let it switch on its own when it hits a limit.
- ⏸️ **Enabled** off (its pencil): the account is in no picker and nothing new starts on it; Admin keeps it, marked *Disabled*, with its limits.
- 📜 All accounts of an agent share the same chat history.

---

## 🧪 Tests

<img src="docs/screenshot-tests.png" alt="A chat with its Tests panel: every test with its status, one failed at step 3, one running" width="760">

Switch **Socrates Tests** on in a chat and its agent writes its own tests, runs them with whatever it has (a phone on BrowserStack, a browser, a shell) and documents every step. Nothing is set up per repository.

| | |
| --- | --- |
| ✍️ **Written by the agent** | A test is a flow with steps, each with what must be seen. The agent writes it before it tests, and runs it again after a fix. |
| 📸 **Judged on evidence** | Every step gets pass, issue, fail, blocked or n/a with what was seen, and the screenshots and logs that show it. BrowserStack's screenshots attach themselves. |
| 👀 **Live in the chat** | The Tests panel beside the chat (a sheet on the phone) shows every test as it runs: Draft, Running, Passed, Issue, Failed, Blocked or Skipped. |
| 🔎 **Every step** | Open a test for its steps, observations, screenshots (large, ← →), findings and every earlier run. |
| ✋ **You decide** | Override a result with a note, edit a test, delete it, or ask for **Run again**. The agent sees what you set. |

How it works: [docs/design/CHAT-TESTS.md](docs/design/CHAT-TESTS.md).

---

## 📄 Pages

Every chat's agent can show instead of tell: a page with a diagram of the architecture, a chart of the numbers, a comparison table, a plan.

| | |
| --- | --- |
| ✍️ **Written by the agent** | A Markdown file in the chat's own pages folder, with Mermaid diagrams, tables and callouts. Nothing lands in your repository. |
| 👀 **Beside the chat** | Click the link in the chat, or pick it from **Pages** in the chat's head; it stands next to the conversation (full screen on the phone). |
| 🔄 **Live** | When the agent changes a page, you see it at once; the badge counts what you have not seen. |
| 🔗 **Docs too** | Any Markdown file of the project the agent mentions opens the same way. |
| 🎬 **Any file** | A video, a recording, a picture, a PDF, an HTML report, a CSV or a log the agent links opens beside the chat in a player or viewer for it; anything else can be downloaded. **Pages and files** in the chat's head lists them all. |

How it works: [docs/design/PAGES.md](docs/design/PAGES.md).

---

## 💾 Backup

<img src="docs/screenshot-backup.png" alt="Admin → Backup: last backup, size and snapshots" width="760">

| | |
| --- | --- |
| 🪣 **Where** | Any S3-compatible bucket: AWS, Hetzner, Cloudflare R2, MinIO… |
| ⏱️ **When** | Every 10 minutes when something changed, and on **Back up now**. |
| 🔐 **How** | Encrypted on your server (AES-256). Only changed parts are uploaded. |
| 🗂️ **Kept** | 48 h of everything, then 1 per day for 30 days, then 1 per week for 26 weeks. |
| 🚚 **Restore** | New server → setup page → **Restore from a backup**. |

> ⚠️ **Write down your passphrase somewhere other than the server.** Without it, nobody can read the backup, not even you.

---

## 🔔 Notifications

Turn them on under **⋮ → Notifications** (on Home), or **⋮ → This device…** in a chat.

- ✅ A chat is **finished** or 🙋 **needs an answer** → push notification
- 🔢 The app badge shows how many chats are waiting for you
- 🍏 **iPhone:** add Socrates to the Home Screen first (Safari only allows push for installed web apps)
- 🔒 Needs HTTPS (Cloudflare tunnel or `localhost`)

---

## 🔑 Optional extras

| Key (in Admin) | Unlocks |
| --- | --- |
| **OpenRouter** | 🎙️ Dictation (transcribed, then cleaned up by Haiku: no “ähm”, corrections applied, your words, the chat's repository and Socrates' agents and models spelled right), and ✔️ *Check each turn's outcome* (complete / partial / waiting / blocked) |
| **Google Cloud** | 🔊 Read answers aloud |

---

## 🔒 Security

> [!WARNING]
> The agents run **as root, without approval prompts**. Whoever gets into Socrates controls the server.

- 🏠 Socrates listens on `127.0.0.1` only.
- 🔌 A folder's `.mcp.json` and `.socrates/mcp.json` start their MCP servers without asking: open only repositories you trust in a chat.
- 🧠 A skill can bring scripts its agent runs: add only skills you trust to the library.
- 🌐 Expose it **only** through the Cloudflare tunnel with **Cloudflare Access**, never with `SOCRATES_ADDR=:8080` on an untrusted network.

---

## 🛠️ Operations

Updates, file locations, configuration, restoring over SSH and uninstalling:
**📘 [docs/OPERATIONS.md](docs/OPERATIONS.md)**

---

## 👩‍💻 Development

```bash
make check   # gofmt, vet, tidy, tests (race), build
make e2e     # browser suite: needs node, Chromium, tmux ≥ 3.3
```

- 🎨 The frontend has no build step. Edit `internal/web/static`, then run `sudo scripts/update.sh --from=.`
- 🧪 About the test suite and the screenshots: [e2e/README.md](e2e/README.md)
- 📐 Design notes: [docs/design](docs/design)

---

## 📄 License

MIT, see [LICENSE](LICENSE). tmux and the agent CLIs are separate programs with their own licenses, listed in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
