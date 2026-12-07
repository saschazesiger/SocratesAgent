// subagents: a chat's agent starts subagents on any agent (docs/design/
// SUBAGENTS.md). The scripted agent starts one with its tool (`/calltool
// start_subagent …`); the subagent is a chat of its own that the sidebar does
// not list, whose job (`/do /md 60`, a Markdown answer that takes a while)
// says whose it is. The chat that started it shows its subagents in a fold
// over the composer, whose rows open their chats; the report arrives in it as
// a line from the subagent. A second, long subagent is stopped from the fold,
// and the chat hears of it as a line too.

import { start, setup, ok, wait, shot } from './harness.mjs';
import { tell } from './chattests.mjs';

const FAKE_AGENT = { SOCRATES_FAKE_AGENT: '1' };

async function subagentsOf(s, chat) {
  const res = await s.context.request.get(s.url + '/api/sessions/' + encodeURIComponent(chat));
  return res.ok() ? ((await res.json()).session.subagents || []) : [];
}

// until polls fn until it answers something true, and answers the last.
async function until(fn, timeout = 30000) {
  const end = Date.now() + timeout;
  let last = await fn();
  while (!last && Date.now() < end) {
    await wait(250);
    last = await fn();
  }
  return last;
}

const FOLD = '#chat .so-footfold[data-kind="subagents"]';

// rowMark is the kind on the corner of a chat's row in the sidebar and the
// words of its mark, once they are the subagent mark with words that match
// `words` (a pattern's source), or, when `words` is '', once the chat is at
// rest (no ring) without it.
const rowMark = (page, id, words, timeout = 20000) => page.waitForFunction(([chat, src]) => {
  const badge = document.querySelector(`#sessionList .so-row[data-id="${chat}"] .so-mark__badge`);
  const tip = document.querySelector(`#sessionList .so-row[data-id="${chat}"] .so-mark`)?.dataset.tip || '';
  const kind = badge ? badge.dataset.kind : '';
  const ring = document.querySelector(`#sessionList .so-row[data-id="${chat}"] .so-mark`)?.dataset.ring || '';
  const marked = kind === 'subagents' || /Subagent/.test(tip);
  return (src ? marked && new RegExp(src).test(tip) : !marked && !ring) ? { kind, tip } : null;
}, [id, words], { timeout }).then((h) => h.jsonValue(), () => null);
const foldText = (page) => page.$eval(FOLD, (n) => n.innerText.replace(/\s+/g, ' ').trim()).catch(() => '');
const textOf = (page, sel, timeout = 30000) => page.waitForFunction((q) => {
  const n = document.querySelector(q);
  return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
}, sel, { timeout }).then((h) => h.jsonValue(), () => '');

async function openFold(page) {
  await page.waitForSelector(FOLD, { timeout: 15000 });
  if (!(await page.$(FOLD + '[open]'))) await page.click(FOLD + ' > summary');
  await page.waitForSelector(FOLD + ' .so-agentcard', { timeout: 10000 });
}

async function openChat(page, id) {
  await page.evaluate((to) => { location.hash = '#' + to; }, id);
  await page.waitForFunction((to) => location.hash === '#' + to && !document.querySelector('#chat')?.hidden, id, { timeout: 15000 });
}

export async function subagents() {
  const s = await start({ viewport: { width: 1280, height: 860 }, env: FAKE_AGENT });
  try {
    const { page } = s;
    await setup(page, s.url);
    const res = await s.context.request.post(s.url + '/api/chats', {
      data: { client_id: 'e2e-subagents', harness: 'fake', workdir_mode: 'dynamic', title: 'Release prep' },
    });
    if (res.status() !== 201) throw new Error('could not make the chat: ' + res.status() + ' ' + await res.text());
    const chat = (await res.json()).session.id;
    await page.waitForSelector(`#sessionList .so-row[data-id="${chat}"] .so-row__open`, { timeout: 20000 });
    await page.click(`#sessionList .so-row[data-id="${chat}"] .so-row__open`);

    // The agent starts a subagent; its job takes a while.
    await tell(s, chat, '/calltool start_subagent ' + JSON.stringify({ title: 'Plan the API', prompt: 'Write the plan for the API.\n/do /md 60' }));
    const started = await page.waitForFunction(() => /Started the subagent sub_[0-9a-f]+ “Plan the API”/.test(document.querySelector('#chat .so-chat__log')?.innerText || ''),
      null, { timeout: 20000 }).then(() => true, () => false);
    ok(started, 'the agent starts the subagent with its tool',
      started ? '' : await page.$eval('#chat .so-chat__log', (n) => n.innerText.slice(-400)).catch(() => ''));
    const [first] = await until(async () => {
      const list = await subagentsOf(s, chat);
      return list.length ? list : null;
    }, 15000) || [];
    ok(!!first && first.state === 'running' && !!first.child, 'the chat’s row lists the subagent, running', JSON.stringify(first || {}).slice(0, 200));

    const shut = await page.waitForFunction((q) => {
      const n = document.querySelector(q);
      const text = n ? n.innerText.replace(/\s+/g, ' ').trim() : '';
      return /^Plan the API · \S/.test(text) ? text : null;
    }, FOLD, { timeout: 20000 }).then((h) => h.jsonValue(), () => '');
    ok(!!shut, 'the chat shows its subagent in a fold over the composer, with what it does', shut || await foldText(page));
    await openFold(page);
    const row = await foldText(page);
    const card = await page.$eval(FOLD + ' .so-agentcard[data-source="socrates"]', (n) => ({
      state: n.dataset.state, watch: (n.querySelector('.so-agentcard__state') || {}).textContent || '',
      now: (n.querySelector('.so-agentcard__what') || {}).textContent || '', stop: !!n.querySelector('[data-action="subagent-stop"]'),
      same: n.classList.contains('ds-card') && !!n.querySelector('.so-agentcard__kind'),
    })).catch(() => null);
    ok(/1 subagent/.test(row) && /Plan the API/.test(row) && /Scripted agent · Fake small/.test(row) && !!card && card.state === 'running'
      && /\d:\d\d/.test(card.watch) && !!card.now && card.stop && card.same,
      'opened, it is the same card as the agent’s own subagents: what it is, what it does now, its watch, and Stop', JSON.stringify({ row, card }));

    // It is no row in the sidebar.
    const listedChild = await page.$(`#sessionList .so-row[data-id="${first.child}"]`);
    ok(!listedChild, 'the subagent’s chat is no row in the sidebar', first.child);

    // Its row opens its chat, which says what it is and shows its job.
    await page.click(FOLD + ' a[data-sub-open]');
    await page.waitForFunction((to) => location.hash === '#' + to, first.child, { timeout: 10000 });
    const banner = await textOf(page, '#chat .ds-alert[data-ds-key="subagent"]', 15000);
    ok(/Subagent “Plan the API”, started by the agent of “Release prep”/.test(banner) && /goes back to that agent as its report/.test(banner),
      'the subagent’s chat says what it is, over its composer', banner);
    const job = await textOf(page, '#chat .so-msg[data-from="subagent"][data-sub="job"]', 20000);
    ok(/^Job from the agent of Release prep/.test(job) && /Write the plan for the API/.test(job) && !/A job for you|## Your report|Your report/.test(job),
      'its job is a line from the agent that started it, the job alone under it', job.slice(0, 200));
    const mine = await page.$('#chat .so-msg[data-role="user"]');
    ok(!mine, 'the job is no message of the person’s');
    await shot(page, 'subagents-job');

    // Back in the chat that started it, the report arrives as a line.
    await page.click('#chat .ds-alert[data-ds-key="subagent"] a.ds-btn');
    await page.waitForFunction((to) => location.hash === '#' + to, chat, { timeout: 10000 });
    const report = await textOf(page, '#chat .so-msg[data-from="subagent"][data-sub="report"]', 90000);
    ok(/^Report from subagent Plan the API/.test(report) && /Plan for the API/.test(report),
      'the report arrives in the chat as a line from the subagent, its answer under it', report.slice(0, 200));
    const shape = await page.$eval('#chat .so-msg[data-sub="report"]', (n) => ({
      link: n.querySelector('.so-peer__who a.so-peer__chat')?.getAttribute('href') || '',
      heading: !!n.querySelector('.so-peer__text h2'),
      fold: n.querySelector('.ds-expandable')?.getAttribute('data-state') || '',
      toggle: !!n.querySelector('.ds-expandable__toggle:not([hidden])'),
    })).catch((e) => ({ error: String(e) }));
    ok(shape.link === '#' + first.child && shape.heading && shape.fold === 'closed' && shape.toggle,
      'the subagent’s title opens its chat, and its Markdown report is folded with Show more', JSON.stringify(shape));
    await openFold(page);
    const done = await page.waitForFunction((q) => {
      const n = document.querySelector(q + ' .so-agentcard[data-state="done"]');
      return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, FOLD, { timeout: 20000 }).then((h) => h.jsonValue(), () => '');
    ok(/Done/.test(done) && !(await page.$(FOLD + ' [data-action="subagent-stop"]')), 'its card says it is done, without Stop', done || await foldText(page));
    const answered = await page.waitForFunction(() => /you said: ## Plan for the API/.test(document.querySelector('#chat .so-chat__log')?.innerText || ''),
      null, { timeout: 30000 }).then(() => true, () => false);
    ok(answered, 'the chat’s agent takes the report up');
    // With the report in, nothing goes on for it: no subagent mark.
    const after = await rowMark(page, chat, '');
    ok(!!after, 'with the report in, the chat’s row wears no subagent mark', JSON.stringify(after));

    // A second subagent works long; the person stops it from the fold.
    await tell(s, chat, '/calltool start_subagent ' + JSON.stringify({ title: 'Long audit', prompt: 'Audit every handler.\n/do /sleep 300' }));
    const second = await until(async () => (await subagentsOf(s, chat)).find((a) => a.title === 'Long audit' && a.state === 'running'), 20000);
    ok(!!second, 'a second subagent runs', JSON.stringify(second || {}).slice(0, 160));
    await openFold(page);
    const two = await page.waitForFunction((q) => {
      const n = document.querySelector(q);
      const text = n ? n.innerText.replace(/\s+/g, ' ').trim() : '';
      return /2 subagents/.test(text) && /Long audit/.test(text) && !!n.querySelector('.so-agentcard[data-state="running"] .so-agentcard__state') ? text : null;
    }, FOLD, { timeout: 20000 }).then((h) => h.jsonValue(), () => '');
    ok(!!two, 'the fold lists both', two || await foldText(page));

    // The chat's turn is over while the subagent works on: its row and its
    // card on Home wear the subagent mark and say so, not the done check.
    const marked = await rowMark(page, chat, '^Subagent “Long audit” running');
    ok(!!marked, 'at rest while its subagent runs, the chat’s row wears the subagent mark and says it', JSON.stringify(marked));
    await page.evaluate(() => { location.hash = '#home'; });
    const tile = await page.waitForFunction(() => {
      const all = [...document.querySelectorAll('#home *')].find((n) => n.children.length === 0 && n.textContent.trim() === 'Background tasks');
      const box = all && all.closest('button, a, [role="button"], .ds-card');
      const text = box ? box.innerText.replace(/\s+/g, ' ').trim() : '';
      return /Background tasks 1 /.test(text) ? text : null;
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    ok(/Background tasks 1 Release prep/.test(tile), 'Home counts the chat with the background work', tile);
    await page.locator('#home button', { hasText: /^All$/ }).first().click();
    const homeCard = await page.waitForFunction((id) => {
      const n = document.querySelector(`.so-home__card[data-id="${id}"]`);
      const badge = n && n.querySelector('.so-mark__badge');
      return n && badge && badge.dataset.kind === 'subagents' ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, chat, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    ok(/Subagent “Long audit” running/.test(homeCard), 'Home shows the chat with the subagent mark and its subagent', homeCard);
    await shot(page, 'subagents-home');
    await openChat(page, chat);
    await openFold(page);
    // Its job is under way before it is stopped.
    await until(async () => {
      const r = await s.context.request.get(s.url + '/api/chats/' + encodeURIComponent(second.child));
      const body = r.ok() ? await r.json() : {};
      return body.chat && body.chat.turn_running;
    }, 20000);
    await page.click(`${FOLD} [data-action="subagent-stop"][data-subagent="${second.id}"]`);
    const stopped = await until(async () => (await subagentsOf(s, chat)).find((a) => a.id === second.id && a.state === 'stopped'), 30000);
    ok(!!stopped && /person stopped it/.test(stopped.error || ''), 'Stop stops it', JSON.stringify(stopped || {}).slice(0, 200));
    const rowStopped = await page.waitForFunction((q) => {
      const n = document.querySelector(q);
      return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, `${FOLD} .so-agentcard[data-state="stopped"]`, { timeout: 20000 }).then((h) => h.jsonValue(), () => '');
    ok(/Long audit/.test(rowStopped) && /Stopped/.test(rowStopped) && /The person stopped it/.test(rowStopped), 'its card says it was stopped, and why', rowStopped);
    const word = await page.waitForFunction(() => {
      const all = [...document.querySelectorAll('#chat .so-msg[data-sub="report"]')].map((n) => n.innerText.replace(/\s+/g, ' ').trim());
      return all.find((t) => /^Subagent Long audit stopped/.test(t)) || null;
    }, null, { timeout: 30000 }).then((h) => h.jsonValue(), () => '');
    ok(/The person stopped it/.test(word) && !/The subagent “Long audit”/.test(word),
      'the chat hears of it as a line from the subagent, in Socrates’ words', word.slice(0, 200));
    const unmarked = await rowMark(page, chat, '');
    ok(!!unmarked, 'stopped, and its word delivered, the subagent mark goes', JSON.stringify(unmarked));

    // Neither subagent is a row, in the sidebar or on Home.
    const rows = await page.$$eval('#sessionList .so-row', (list) => list.map((n) => n.dataset.id));
    ok(!rows.includes(first.child) && !rows.includes(second.child) && rows.includes(chat), 'the sidebar lists the chat, not its subagents', rows.join(','));
    const notices = await page.$$eval('#chat .so-chat__log .so-line', (list) => list.map((n) => n.innerText.replace(/\s+/g, ' ').trim()))
      .then((all) => all.filter((t) => /subagent_|report of the subagent/i.test(t)));
    ok(notices.length === 0, 'no stray notice stands before a report', notices.join(' | ') || '0');

    // The picture: the fold opened over the composer, a report above it.
    await openFold(page);
    await page.$eval('#chat .so-msg[data-sub="report"]', (n) => n.scrollIntoView({ block: 'center' }));
    await page.waitForFunction(() => !/The subagent was stopped/.test(document.body.innerText), null, { timeout: 15000 }).catch(() => {});
    await wait(600);
    await shot(page, 'subagents-chat');

    ok(s.errors.length === 0, 'no console errors', s.errors.join(' | ') || '0');
  } finally {
    await s.stop();
  }
}
