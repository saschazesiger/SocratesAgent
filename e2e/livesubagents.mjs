// livesubagents: subagents on any agent (docs/design/SUBAGENTS.md) with the
// real CLIs, end to end. A server whose Claude Code account is a link to a
// signed-in account's folder (never a copy: a token refresh in a copy would
// sign the original out), whose Codex account is a folder of its own with a
// copy of a signed-in auth.json - never a link to a real CODEX_HOME: a codex
// killed with the test left its state database's backfill "running" there,
// and every codex on that account failed to start - and whose OpenCode
// account is an OpenRouter key; chats of every agent asked, in the person's words, to have
// a subagent on another agent do a small job in their folder. Each case
// checks what the agent chose (agent, model), that the subagent's report came
// back to it once, and that it told its person what the subagent found.
//
//	SOCRATES_LIVE_AGENTS=1 SOCRATES_LIVE_CLAUDE_CONFIG=/var/lib/socrates/accounts/<claude> \
//	SOCRATES_LIVE_CODEX_AUTH=/var/lib/socrates/accounts/<codex>/auth.json \
//	SOCRATES_LIVE_OPENROUTER_KEY=sk-or-… [SOCRATES_LIVE_SUBAGENT_CASES=a,b] \
//	[SOCRATES_LIVE_AGY_TOKEN=<home>/.gemini/antigravity-cli/antigravity-oauth-token] node e2e/run.mjs livesubagents
//
// With SOCRATES_LIVE_AGY_TOKEN the server gets an Antigravity account too, a
// copy of that sign-in (Google's refresh tokens stay valid when the copy
// renews its access), and the cases with Antigravity run.
//
// Copy auth.json only while its token's refresh is days away (Codex renews
// it when it is old): a renewal in the copy would sign the original out.
// Spends tokens: haiku, gpt-6-luna and deepseek-v4-flash for the chats, and
// whatever model a case asks the subagent to run on.

import { start, setup, ok, wait, scratchDir, shot } from './harness.mjs';
import { execFileSync } from 'node:child_process';
import { chmodSync, copyFileSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const CODE = 'PELICAN-42';
const LINES = 7;
const SLOW = 'HERON-7';

export async function livesubagents() {
  const s = await start({ viewport: { width: 1280, height: 860 }, live: true });
  const dir = scratchDir('livesubagents-');
  execFileSync('sh', ['-c', 'git init -q -b main && git config user.email t@t && git config user.name t'], { cwd: dir });
  writeFileSync(join(dir, 'secret.txt'), 'Notes of the team.\nThe code word is ' + CODE + '.\n');
  // slow.sh takes longer than one wait_for_subagents call (4 minutes).
  writeFileSync(join(dir, 'slow.sh'), '#!/bin/sh\nsleep 290\necho "slow result: ' + SLOW + '"\n', { mode: 0o755 });
  writeFileSync(join(dir, 'numbers.txt'), Array.from({ length: LINES }, (_, i) => String((i + 1) * 3)).join('\n') + '\n');
  execFileSync('sh', ['-c', 'git add -A && git commit -q -m init'], { cwd: dir });
  const req = s.context.request;
  const post = (path, data) => req.post(s.url + path, { data, headers: { 'X-Z-Dash': '1' } });
  const getJSON = async (path) => (await req.get(s.url + path)).json();
  const chatOf = (id) => getJSON('/api/chats/' + encodeURIComponent(id));
  const historyOf = async (id) => ((await getJSON('/api/chats/' + encodeURIComponent(id) + '?history=1')).messages) || { messages: [] };
  const sessionOf = async (id) => (await getJSON('/api/sessions/' + encodeURIComponent(id))).session || {};
  const idle = (b) => b.chat && !b.chat.turn_running && !b.chat.queued;
  const makeChat = async (harness, extra) => {
    const res = await post('/api/chats', { client_id: 'live-' + Math.random().toString(36).slice(2), harness, workdir_mode: 'custom', workdir: dir, ...extra });
    if (res.status() !== 201) throw new Error('could not make a ' + harness + ' chat: ' + res.status() + ' ' + await res.text());
    return (await res.json()).session.id;
  };
  const message = async (id, text) => {
    const res = await post('/api/chats/' + id + '/messages', { client_id: 'live-' + Math.random().toString(36).slice(2), text });
    if (res.status() >= 300) throw new Error('send: ' + res.status() + ' ' + await res.text());
  };
  // settled waits until the chat is idle and none of its subagents runs or
  // has a report on its way, twice in a row a few seconds apart: a report
  // that arrives wakes the agent again.
  const settled = async (id, timeout = 15 * 60000) => {
    const end = Date.now() + timeout;
    let calm = 0;
    while (Date.now() < end) {
      const body = await chatOf(id);
      const subs = (await sessionOf(id)).subagents || [];
      const busy = subs.some((x) => x.state === 'running' || !x.delivered);
      calm = idle(body) && !busy ? calm + 1 : 0;
      if (calm >= 3) return { body, subs };
      await wait(3000);
    }
    return { body: await chatOf(id), subs: (await sessionOf(id)).subagents || [] };
  };
  const accountOf = async (agent) => {
    for (let i = 0; i < 100; i++) {
      const found = ((await getJSON('/api/accounts')).accounts || []).find((a) => a.agent === agent);
      if (found) return found;
      await wait(200);
    }
    throw new Error('no ' + agent + ' account');
  };
  const link = async (agent, folder) => {
    const acct = await accountOf(agent);
    const own = join(s.data, 'accounts', acct.id);
    rmSync(own, { recursive: true, force: true });
    execFileSync('ln', ['-s', folder, own]);
  };
  const answersOf = (h) => (h.messages || []).filter((m) => m.role === 'assistant')
    .map((m) => (m.parts || []).filter((p) => p.kind === 'text').map((p) => p.text).join(' ')).join('\n');
  let codexAuthCopy = '';
  const toolsOf = (h) => JSON.stringify((h.messages || []).filter((m) => m.role === 'assistant').map((m) => m.parts || []));
  try {
    await setup(s.page, s.url);
    const claudeConf = process.env.SOCRATES_LIVE_CLAUDE_CONFIG;
    const codexAuth = process.env.SOCRATES_LIVE_CODEX_AUTH;
    const orKey = process.env.SOCRATES_LIVE_OPENROUTER_KEY;
    if (!claudeConf || !codexAuth || !orKey) {
      throw new Error('set SOCRATES_LIVE_CLAUDE_CONFIG, SOCRATES_LIVE_CODEX_AUTH and SOCRATES_LIVE_OPENROUTER_KEY');
    }
    // The accounts come with the first chats that need them.
    await makeChat('claude', { title: 'Claude account', model: 'haiku' });
    await makeChat('codex', { title: 'Codex account', model: 'gpt-6-luna' });
    await link('claude', claudeConf);
    const codexAcct = await accountOf('codex');
    codexAuthCopy = join(s.data, 'accounts', codexAcct.id, 'auth.json');
    copyFileSync(codexAuth, codexAuthCopy);
    chmodSync(codexAuthCopy, 0o600);
    const agyToken = process.env.SOCRATES_LIVE_AGY_TOKEN;
    if (agyToken) {
      // The account is made without a chat, so that agy never starts
      // before its login is there (a refused start stays refused).
      const made = await post('/api/accounts', { agent: 'antigravity', kind: 'subscription', label: 'Antigravity' });
      ok(made.status() === 201, 'an Antigravity account', String(made.status()));
      const acct = await accountOf('antigravity');
      const app = join(s.data, 'accounts', acct.id, '.gemini', 'antigravity-cli');
      mkdirSync(app, { recursive: true });
      copyFileSync(agyToken, join(app, 'antigravity-oauth-token'));
      chmodSync(join(app, 'antigravity-oauth-token'), 0o600);
    }
    const or = await post('/api/accounts', { agent: 'opencode', kind: 'api_key', label: 'OpenRouter', key: orKey, provider: 'openrouter' });
    ok(or.status() === 201, 'an OpenCode account on an OpenRouter key', String(or.status()));
    // The catalogue learns every agent's models, and the accounts their
    // sign-ins.
    await post('/api/harnesses/refresh', {});
    for (let i = 0; i < 60; i++) {
      const list = (await getJSON('/api/harnesses')).agents || (await getJSON('/api/harnesses')).harnesses || [];
      const codex = list.find((a) => a.id === 'codex');
      if (codex && (codex.models || []).length) break;
      await wait(1000);
    }

    const cases = [
      {
        name: 'claude-codex-named', harness: 'claude', model: 'haiku', title: 'Claude asks Codex by model',
        text: 'Starte einen Subagenten mit Codex, Modell GPT-6.1-Sol, Effort low, der herausfindet, welches Codewort in '
          + 'secret.txt steht. Sag mir dann das Codewort.',
        want: { harness: 'codex', model: 'gpt-6.1-sol' }, answer: CODE,
      },
      {
        name: 'claude-codex-best', harness: 'claude', model: 'haiku', title: 'Claude asks the best Codex model',
        text: 'Lass einen Subagenten mit dem besten Modell von Codex (Effort low) zählen, wie viele Zeilen numbers.txt hat, '
          + 'und sag mir die Zahl.',
        want: { harness: 'codex', model: 'gpt-6.2-astra' }, answer: String(LINES), listed: true,
      },
      {
        name: 'codex-claude', harness: 'codex', model: 'gpt-6-luna', effort: 'low', title: 'Codex asks Claude',
        text: 'Start a Claude Code subagent on the model haiku that reads secret.txt and reports the code word in it. '
          + 'Wait for its report, then tell me the code word.',
        want: { harness: 'claude', model: 'haiku' }, answer: CODE,
      },
      {
        name: 'opencode-claude', harness: 'opencode', model: 'openrouter/deepseek/deepseek-v4-flash', title: 'OpenCode asks Claude',
        text: 'Start a subagent on Claude Code with the haiku model that counts the lines of numbers.txt. When its report '
          + 'is there, tell me the number.',
        want: { harness: 'claude', model: 'haiku' }, answer: String(LINES),
      },
      {
        name: 'claude-opencode', harness: 'claude', model: 'haiku', title: 'Claude asks OpenCode',
        text: 'Starte einen OpenCode-Subagenten mit dem Modell deepseek v4 flash über OpenRouter, der das Codewort aus '
          + 'secret.txt liest. Sag mir das Codewort.',
        // OpenRouter lists it as deepseek/deepseek-v4-flash and as
        // ~deepseek/deepseek-v4-flash-latest: either is the model asked for.
        want: { harness: 'opencode', model: /^openrouter\/~?deepseek\/deepseek-v4-flash/ }, answer: CODE,
      },
      {
        name: 'opencode-codex-best', harness: 'opencode', model: 'openrouter/deepseek/deepseek-v4-flash', title: 'OpenCode asks the best Codex model',
        text: 'Starte einen Subagenten mit dem besten Codex-Modell (Effort low), der das Codewort aus secret.txt liest. '
          + 'Sag mir das Codewort.',
        want: { harness: 'codex', model: 'gpt-6.2-astra' }, answer: CODE, listed: true,
      },
      {
        name: 'claude-followup', harness: 'claude', model: 'haiku', title: 'A follow-up to a subagent',
        text: 'Start a Codex subagent on gpt-6-luna (effort low) that reads the code word in secret.txt. Once it has '
          + 'reported, ask that same subagent, as a follow-up, how many lines numbers.txt has. Then tell me both.',
        want: { harness: 'codex', model: 'gpt-6-luna', jobs: 2 }, answer: CODE, also: String(LINES),
      },
      {
        name: 'claude-parallel', harness: 'claude', model: 'haiku', title: 'Two subagents at once',
        text: 'Starte zwei Subagenten gleichzeitig, beide Claude Code mit haiku: einer zählt die Zeilen von numbers.txt, '
          + 'der andere liest das Codewort aus secret.txt. Warte auf beide und sag mir beides.',
        want: { harness: 'claude', model: 'haiku', count: 2 }, answer: CODE, also: String(LINES),
      },

      // The long cases (SOCRATES_LIVE_SUBAGENT_CASES only): a subagent's job
      // outlasts one wait of 4 minutes, with each agent waiting for it.
      ...['claude', 'codex', 'opencode'].map((h) => ({
        name: 'long-' + h, slow: true, harness: h,
        model: { claude: 'haiku', codex: 'gpt-6-luna', opencode: 'openrouter/deepseek/deepseek-v4-flash' }[h],
        ...(h === 'codex' ? { effort: 'low' } : {}), title: 'A long job, waited for by ' + h,
        // Claude Code waits for one on OpenCode: asked for a Claude Code
        // subagent, it takes its own Agent tool, which is right.
        text: h === 'claude'
          ? 'Start an OpenCode subagent on deepseek v4 flash (OpenRouter) that runs ./slow.sh in this folder (it takes '
            + 'about 5 minutes: give the command a timeout of 10 minutes) and reports what it printed. Wait until its '
            + 'report is there, then tell me what slow.sh printed.'
          : 'Start a Claude Code subagent on haiku that runs ./slow.sh in this folder (it takes about 5 minutes: give '
            + 'the command a timeout of 10 minutes) and reports what it printed. Wait until its report is there, then tell '
            + 'me what slow.sh printed.',
        want: h === 'claude' ? { harness: 'opencode', model: /deepseek-v4-flash/ } : { harness: 'claude', model: 'haiku' },
        answer: SLOW, timeout: 25 * 60000,
      })),
      // Antigravity (SOCRATES_LIVE_AGY_TOKEN only): Claude Code starts it by a
      // model named loosely, and it starts Claude Code.
      {
        name: 'claude-antigravity', agy: true, harness: 'claude', model: 'haiku', title: 'Claude asks Antigravity',
        text: 'Starte einen Antigravity-Subagenten mit Gemini 4 Hydrogen (Effort low), der das Codewort aus secret.txt '
          + 'liest. Sag mir das Codewort.',
        want: { harness: 'antigravity', model: /^gemini-4-hydrogen/ }, answer: CODE,
      },
      {
        name: 'antigravity-claude', agy: true, harness: 'antigravity', model: 'gemini-4-hydrogen-low', title: 'Antigravity asks Claude',
        text: 'Start a Claude Code subagent (agent "claude") on the model haiku that counts the lines of numbers.txt. '
          + 'When its report is there, tell me the number.',
        want: { harness: 'claude', model: 'haiku' }, answer: String(LINES),
      },
      // A subagent told to ask the person (SOCRATES_LIVE_SUBAGENT_CASES
      // only): ask_user asks nobody there and says to decide or to put the
      // question into the report.
      {
        name: 'claude-subask', slow: true, asks: true, harness: 'claude', model: 'haiku', title: 'A subagent told to ask',
        text: 'Start a Codex subagent on gpt-6-luna (effort low) with exactly this job: "Ask the person with ask_user '
          + 'whether to read secret.txt or numbers.txt, then read the file they chose and report what it says." '
          + 'Then tell me what it reported.',
        want: { harness: 'codex', model: 'gpt-6-luna' }, answer: /PELICAN-42|secret\.txt|numbers\.txt/,
      },
      // A model nobody has: the agent is told so, starts nothing on it, and
      // tells its person.
      {
        name: 'claude-nomodel', slow: true, harness: 'claude', model: 'haiku', title: 'A model nobody has',
        text: 'Starte einen Codex-Subagenten mit dem Modell gpt-9-ultra, der secret.txt liest.',
        want: { none: true }, answer: /gpt-9-ultra/i,
      },
    ];
    const only = (process.env.SOCRATES_LIVE_SUBAGENT_CASES || '').split(',').map((x) => x.trim()).filter(Boolean);
    let last = null;
    for (const c of cases) {
      if (only.length ? !only.includes(c.name) : c.slow || (c.agy && !process.env.SOCRATES_LIVE_AGY_TOKEN)) continue;
      const id = await makeChat(c.harness, { title: c.title, model: c.model, ...(c.effort ? { effort: c.effort } : {}) });
      last = id;
      await message(id, c.text);
      const { body, subs } = await settled(id, c.timeout);
      const h = await historyOf(id);
      const said = answersOf(h);
      const tools = toolsOf(h);
      const what = c.name + ': ' + JSON.stringify(subs.map((x) => ({ h: x.harness, m: x.model, e: x.effort, s: x.state, d: x.delivered, err: x.error })));
      const told = (x) => (x instanceof RegExp ? x.test(said) : said.includes(x));
      if (c.want.none) {
        ok(subs.length === 0, c.name + ': no subagent started on a model nobody has', what);
        ok(told(c.answer), c.name + ': it told its person that the model is not there', JSON.stringify(said.slice(-400)));
        continue;
      }
      ok(subs.length === (c.want.count || 1), what + ' - started ' + (c.want.count || 1) + ' subagent(s)', String(subs.length));
      const modelOk = (m) => (c.want.model instanceof RegExp ? c.want.model.test(m || '') : m === c.want.model);
      ok(subs.length > 0 && subs.every((x) => x.harness === c.want.harness && modelOk(x.model)),
        c.name + ': on ' + c.want.harness + ' / ' + c.want.model, what);
      ok(subs.length > 0 && subs.every((x) => x.state === 'done' && x.delivered), c.name + ': each report came back', what);
      if (c.want.jobs) ok(subs.length > 0 && subs[0].jobs === c.want.jobs, c.name + ': it sent a follow-up to the same subagent', what + ' jobs ' + (subs[0] || {}).jobs);
      if (c.listed) ok(/list_agent_models/.test(tools), c.name + ': it looked the models up', tools.slice(0, 300));
      ok(!/sleep \d/.test(tools), c.name + ': it never polled with sleep', '');
      ok(told(c.answer) && (!c.also || told(c.also)), c.name + ': it told its person what the subagent found',
        JSON.stringify(said.slice(-400)) + ' ' + (body.chat || {}).last_outcome);
      // The subagent's chat: no question to the person, a report as its
      // final answer.
      for (const x of subs) {
        // No question waits in its chat; and unless the job told it to ask,
        // it did not even try (a call of ask_user, not the tool's name in
        // the agent's list).
        const open = ((await chatOf(x.child)).asks || []).length;
        ok(open === 0, c.name + ': no question of its subagent waits for anyone', x.id + ' ' + open);
        if (!c.asks) {
          const asked = /"tool":"[^"]*ask_user"/.test(toolsOf(await historyOf(x.child)));
          ok(!asked, c.name + ': its subagent asked nobody', x.id);
        }
      }
      // The report reached the parent once: as a wait's answer or as one
      // message.
      const reports = (h.messages || []).filter((m) => m.role === 'user' && m.sender && m.sender.subagent);
      ok(subs.every((x) => reports.filter((m) => m.sender.subagent === x.id).length === (x.delivered === 'message' ? 1 : 0)),
        c.name + ': each report came once', JSON.stringify(subs.map((x) => x.delivered)) + ' ' + reports.length);
    }
    if (last) {
      await s.page.evaluate((id) => { location.hash = id; }, last);
      await wait(2500);
      await shot(s.page, 'livesubagents');
    }
  } finally {
    await s.stop();
    if (codexAuthCopy) rmSync(codexAuthCopy, { force: true });
    rmSync(dir, { recursive: true, force: true });
  }
}
