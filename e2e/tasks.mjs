// tasks: a chat's recurring tasks (docs/design/TASKS.md). The scripted agent
// makes one with its tool (`/calltool create_recurring_task …`); its first run
// starts at once in a chat of its own that the sidebar does not list, and the
// update that run posts arrives in the chat as a card from the task, which the
// chat's agent answers. The chat shows its task in a fold over the composer;
// opened, the task says how it stands, its instructions, its updates and its
// runs, and Pause, Resume, Run now and Delete act on it. A run opened from
// the task says what it is; deleting the task takes its runs along.

import { start, setup, ok, wait, shot } from './harness.mjs';
import { tell } from './chattests.mjs';

const FAKE_AGENT = { SOCRATES_FAKE_AGENT: '1' };

async function tasksOf(s, chat) {
  return (await (await s.context.request.get(s.url + '/api/tasks?chat=' + encodeURIComponent(chat))).json()).tasks || [];
}

async function taskOf(s, id) {
  const res = await s.context.request.get(s.url + '/api/tasks/' + encodeURIComponent(id));
  return res.ok() ? (await res.json()).task : null;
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

const logText = (page) => page.$eval('#chat .so-chat__log', (n) => n.innerText).catch(() => '');
const foldText = (page) => page.$eval('#chat .so-footfold[data-kind="scheduled"]', (n) => n.innerText.replace(/\s+/g, ' ').trim()).catch(() => '');

export async function tasks() {
  const s = await start({ viewport: { width: 1280, height: 860 }, env: FAKE_AGENT });
  try {
    const { page } = s;
    await setup(page, s.url);
    const res = await s.context.request.post(s.url + '/api/chats', {
      data: { client_id: 'e2e-tasks', harness: 'fake', workdir_mode: 'dynamic', title: 'Model news' },
    });
    if (res.status() !== 201) throw new Error('could not make the chat: ' + res.status() + ' ' + await res.text());
    const chat = (await res.json()).session.id;
    await page.waitForSelector(`#sessionList .so-row[data-id="${chat}"] .so-row__open`, { timeout: 20000 });
    await page.click(`#sessionList .so-row[data-id="${chat}"] .so-row__open`);

    const instructions = 'Check whether Qwen 4 is out.\n/calltool post_task_update {"text": "**Qwen 4** is out: https://example.com/qwen4"}';
    await tell(s, chat, '/calltool create_recurring_task ' + JSON.stringify({ title: 'Qwen watch', every: '6h', instructions }));
    const made = await page.waitForFunction(() => /Made the recurring task “Qwen watch”/.test(document.querySelector('#chat .so-chat__log')?.innerText || ''),
      null, { timeout: 20000 }).then(() => true, () => false);
    ok(made, 'the agent makes the task with its tool', (await logText(page)).slice(-200));

    const fold = await page.waitForSelector('#chat .so-footfold[data-kind="scheduled"]', { timeout: 15000 }).then(() => true, () => false);
    ok(fold, 'the chat shows its task in a fold over the composer', await foldText(page));

    // The first run starts at once; its update comes as the task's card.
    const card = await page.waitForFunction(() => {
      const n = document.querySelector('#chat .so-msg[data-from="task"]');
      return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, null, { timeout: 40000 }).then((h) => h.jsonValue(), () => '');
    ok(/Update from Qwen watch · run 1/.test(card) && /Qwen 4 is out/.test(card) && !(await page.$('#chat .so-msg[data-from="task"] .ds-card')),
      'the run’s update arrives as a line from the task, with its run, its words under it', card);
    const bold = await page.$eval('#chat .so-msg[data-from="task"] .so-peer__text strong', (n) => n.textContent).catch(() => '');
    ok(bold === 'Qwen 4', 'the update is Markdown', bold);
    const answered = await page.waitForFunction(() => /you said: Qwen 4 is out/.test(document.querySelector('#chat .so-chat__log')?.innerText || ''),
      null, { timeout: 30000 }).then(() => true, () => false);
    ok(answered, 'and the chat’s agent takes it up', (await logText(page)).slice(-160));

    const [listed] = await tasksOf(s, chat);
    const task = await until(async () => {
      const t = await taskOf(s, listed.id);
      return t && !t.run && t.history && t.history.length ? t : null;
    });
    ok(!!task && task.history[0].outcome === 'completed' && task.history[0].posted === 1 && task.state === 'active',
      'the run ends completed, with one update, and the task stays active', JSON.stringify(task && { state: task.state, run: task.history[0] }));
    const run = task ? task.history[0].chat : '';
    const sidebar = await page.$(`#sessionList .so-row[data-id="${run}"]`);
    ok(!!run && !sidebar, 'the run’s chat is no row in the sidebar', run);

    // The chat is at rest and its task runs on: its row wears the task's
    // mark, not the done check, and says so.
    const mark = await page.waitForFunction((id) => {
      const badge = document.querySelector(`#sessionList .so-row[data-id="${id}"] .so-mark__badge`);
      const tip = document.querySelector(`#sessionList .so-row[data-id="${id}"] .so-mark`)?.dataset.tip || '';
      return badge && badge.dataset.kind === 'recurring' ? tip : null;
    }, chat, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    ok(/Recurring task “Qwen watch” · next in/.test(mark), 'its row wears the recurring mark and says when it runs next', mark);
    // And it is put away by itself: on its folder's Recurring shelf, which
    // is open, with the time of its next run on the row.
    const shelfOf = (id) => page.evaluate((chatId) => {
      const row = document.querySelector(`#sessionList .so-row[data-id="${chatId}"]`);
      const shelf = row && row.closest('.so-folder--shelf');
      return {
        shelf: shelf ? shelf.dataset.shelf : '', open: !!(shelf && shelf.hasAttribute('data-open')),
        head: shelf ? shelf.querySelector('.so-folder__head').innerText.replace(/\s+/g, ' ').trim() : '',
        next: row ? (row.querySelector('.so-row__text .so-row__sub[data-next-run]')?.innerText || '').trim() : '',
        unread: !!(row && row.hasAttribute('data-unread')),
      };
    }, id);
    const shelved = await until(async () => {
      const at = await shelfOf(chat);
      return at.shelf === 'recurring' ? at : null;
    }, 15000);
    ok(!!shelved && shelved.open && /^Recurring/.test(shelved.head) && /^(Next run (today|tomorrow|\w{3}, \d+ \w{3}|\w{3} \d+ \w{3}|\w{3}, \w{3} \d+).*\d|Running now|Next run starting)/.test(shelved.next),
      'at rest, the chat is on its folder’s Recurring shelf, open, with its next run and its date under its name', JSON.stringify(shelved));
    await shot(page, 'tasks-shelf');
    // Home's Recurring tile is the tasks of every chat: it counts this one,
    // and with it chosen the list is the tasks, a row each, with what the
    // person does to a task in the row. Background tasks no longer counts
    // the chat.
    await page.evaluate(() => { location.hash = '#home'; });
    const tile = await page.waitForFunction(() => {
      const n = document.querySelector('#home .so-home__tile[data-card="recurring"]');
      const other = document.querySelector('#home .so-home__tile[data-card="tasks"]');
      const text = n ? n.innerText.replace(/\s+/g, ' ').trim() : '';
      return n && n.dataset.value === '1' && /^Recurring 1 /.test(text) ? { text, background: other ? other.dataset.value : '' } : null;
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => null);
    ok(!!tile && /^Recurring 1 Qwen watch · next in/.test(tile.text) && tile.background === '0',
      'Home’s Recurring tile counts the task and says when it runs next; Background tasks does not count its chat', JSON.stringify(tile));
    await page.click('#home .so-home__tile[data-card="recurring"]');
    const taskRow = await page.waitForFunction(() => {
      const n = document.querySelector('#home .so-home__task');
      // The session cards of the filter before go away as the tasks come.
      if (!n || document.querySelectorAll('#home .so-home__card').length) return null;
      const run = n.querySelector('[data-action="task-run"]');
      return {
        text: n.innerText.replace(/\s+/g, ' ').trim(), state: n.dataset.state,
        chip: (n.querySelector('.so-home__task-chip')?.innerText || '').trim(),
        run: !!run && run.getAttribute('aria-disabled') !== 'true', pause: !!n.querySelector('[data-action="task-pause"]'),
        cards: document.querySelectorAll('#home .so-home__card').length,
      };
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => null);
    ok(!!taskRow && /Qwen watch/.test(taskRow.text) && /In Model news · Every 6 hours/.test(taskRow.text) && /Qwen 4 is out/.test(taskRow.text)
      && /^Next in/.test(taskRow.chip) && taskRow.run && taskRow.pause && taskRow.cards === 0,
      'its list is the tasks: the task, its chat, how often, its last update, when it runs next, Run now and Pause', JSON.stringify(taskRow));
    await shot(page, 'tasks-overview');
    // Pause and Resume from the row; Resume runs it at once.
    await page.click('#home .so-home__task [data-action="task-pause"]');
    const pausedRow = await page.waitForFunction(() => {
      const n = document.querySelector('#home .so-home__task');
      return n && n.dataset.state === 'paused' && n.querySelector('[data-action="task-resume"]')
        ? (n.querySelector('.so-home__task-chip')?.innerText || '').trim() : null;
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    const [pausedNow] = await tasksOf(s, chat);
    ok(/Paused/.test(pausedRow) && pausedNow.state === 'paused', 'Pause in the row pauses the task, and offers Resume', pausedRow + ' ' + pausedNow.state);
    await page.click('#home .so-home__task [data-action="task-resume"]');
    const resumedRow = await until(async () => {
      const [t] = await tasksOf(s, chat);
      return t && t.state === 'active' && t.runs >= 2 && !t.run ? t : null;
    }, 40000);
    ok(!!resumedRow, 'Resume in the row runs it again', JSON.stringify(resumedRow && { state: resumedRow.state, runs: resumedRow.runs }));
    await page.locator('#home button', { hasText: /^All$/ }).first().click();
    const homeCard = await page.waitForFunction((id) => {
      const n = document.querySelector(`.so-home__card[data-id="${id}"]`);
      const badge = n && n.querySelector('.so-mark__badge');
      return n && badge && badge.dataset.kind === 'recurring' ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, chat, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    ok(/Recurring task “Qwen watch” · next in/.test(homeCard), 'Home shows the chat with the recurring mark and its next run', homeCard);
    await shot(page, 'tasks-home');

    // While its task goes on the chat always wears the task's mark: at work
    // (the ring turns, the corner keeps the mark), and filed done.
    const badgeOf = (id) => page.evaluate((chatId) => {
      const mark = document.querySelector(`#sessionList .so-row[data-id="${chatId}"] .so-mark`);
      const badge = mark && mark.querySelector('.so-mark__badge');
      return { ring: mark ? mark.dataset.ring || '' : '', kind: badge ? badge.dataset.kind : '' };
    }, id);
    await tell(s, chat, '/sleep 4');
    const busy = await until(async () => {
      const b = await badgeOf(chat);
      return b.ring === 'busy' ? b : null;
    }, 15000);
    ok(!!busy && busy.kind === 'recurring', 'at work, the chat’s row turns its ring and keeps the recurring mark', JSON.stringify(busy));
    const working = await shelfOf(chat);
    ok(working.shelf === 'recurring' && working.next !== '', 'and stays on its Recurring shelf while its agent works: the shelf goes by the mark', JSON.stringify(working));
    await until(async () => ((await badgeOf(chat)).ring === '' ? true : null), 20000);
    const rested = await shelfOf(chat);
    ok(rested.shelf === 'recurring', 'its turn over, it is still on the Recurring shelf', JSON.stringify(rested));
    const filed = await s.context.request.post(s.url + '/api/sessions/' + encodeURIComponent(chat) + '/file', { data: { status: 'done' } });
    const doneMark = await until(async () => {
      const b = await badgeOf(chat);
      const status = await page.$eval(`#sessionList .so-row[data-id="${chat}"]`, (n) => n.dataset.status).catch(() => '');
      return status === 'done' ? { ...b, status } : null;
    }, 15000);
    ok(filed.ok() && !!doneMark && doneMark.kind === 'recurring', 'filed done, it still wears the recurring mark', JSON.stringify(doneMark));
    const doneShelf = await shelfOf(chat);
    ok(doneShelf.shelf === 'recurring', 'and stays on the Recurring shelf, not under Done, while its task runs on', JSON.stringify(doneShelf));
    await s.context.request.post(s.url + '/api/sessions/' + encodeURIComponent(chat) + '/file', { data: { status: 'in_progress' } });
    await page.click(`#sessionList .so-row[data-id="${chat}"] .so-row__open`).catch(async () => {
      await page.evaluate((id) => { location.hash = '#' + id; }, chat);
    });
    await page.waitForSelector('#chat:not([hidden]) .so-footfold[data-kind="scheduled"]', { timeout: 15000 });

    // The fold, opened, lists the task; its row opens the task.
    await page.click('#chat .so-footfold[data-kind="scheduled"] > summary');
    await page.waitForSelector('#chat .so-footfold[data-kind="scheduled"] [data-action="task"]', { timeout: 10000 });
    const row = await foldText(page);
    ok(/1 scheduled job/.test(row) && /Qwen watch/.test(row) && /Every 6 hours/.test(row) && /2 runs/.test(row) && /2 updates/.test(row) && /Next in/.test(row),
      'opened, the scheduled jobs’ fold says how often it runs, its runs and updates, and when it runs next', row);
    await page.click('#chat .so-footfold[data-kind="scheduled"] [data-action="task"]');
    await page.waitForSelector('.so-task-dialog[open] .so-task', { timeout: 10000 });
    const dialog = await page.$eval('.so-task-dialog .so-task', (n) => n.innerText.replace(/\s+/g, ' ').trim());
    ok(/Description/.test(dialog) && /Check whether Qwen 4 is out/.test(dialog) && /Last updates/.test(dialog) && /Run 1/.test(dialog) && /Completed/.test(dialog) && /Ends .* in (29|30) days/.test(dialog)
      && /Updates Wake the chat’s agent/.test(dialog),
      'the task, opened: its instructions, what its updates do, its last update and its run', dialog.slice(0, 300));
    await wait(600);
    await shot(page, 'tasks-dialog');

    // The person edits it: the title, the description, how often.
    await page.click('.so-task-dialog [data-task-act="edit"]');
    await page.waitForSelector('.so-task-dialog #taskDescription', { timeout: 10000 });
    const form = await page.evaluate(() => ({
      title: document.getElementById('taskTitle').value, every: document.getElementById('taskEvery').value,
      description: document.getElementById('taskDescription').value,
      updates: document.querySelector('#taskUpdates input:checked')?.value || '',
    }));
    ok(form.title === 'Qwen watch' && form.every === '6h' && /Check whether Qwen 4 is out/.test(form.description) && form.updates === 'wake',
      'Edit shows the title, how often, the description and what its updates do as fields', JSON.stringify(form).slice(0, 200));
    // The person makes it quiet: its updates go to them, not to the agent.
    await page.click('#taskUpdates label[data-value="notify"]');
    // And corrects its notes: the next run starts from them.
    await page.fill('#taskNotes', '## Reported\n- **Qwen 4**, by run 1');
    await page.fill('#taskTitle', 'Qwen 4 watch');
    await page.fill('#taskEvery', '1d');
    const endDay = new Date(Date.now() + 10 * 24 * 3600 * 1000);
    const endText = endDay.getFullYear() + '-' + String(endDay.getMonth() + 1).padStart(2, '0') + '-' + String(endDay.getDate()).padStart(2, '0');
    await page.fill('#taskEnds', endText);
    await page.fill('#taskDescription', instructions.replace('Check whether Qwen 4 is out.', 'Check whether Qwen 4 is out, on Hugging Face too.'));
    await shot(page, 'tasks-edit');
    await page.click('.so-task-dialog [data-task-act="save"]');
    const saved = await page.waitForFunction(() => {
      const title = document.querySelector('.so-task-dialog .ds-dialog__title');
      return title && title.textContent === 'Qwen 4 watch' && !document.getElementById('taskTitle');
    }, null, { timeout: 10000 }).then(() => true, () => false);
    const edited = await taskOf(s, task.id);
    const endsOn = new Date(edited.ends_at);
    ok(endsOn.getDate() === endDay.getDate() && endsOn.getHours() === 23, 'the end is the end of the day chosen', new Date(edited.ends_at).toString());
    ok(saved && edited.title === 'Qwen 4 watch' && edited.every_s === 86400 && /on Hugging Face too/.test(edited.instructions) && edited.quiet === true,
      'Save keeps the change, and the dialog shows it', JSON.stringify({ saved, title: edited.title, every: edited.every_s, quiet: edited.quiet }));
    const shown = await page.$eval('.so-task-dialog .so-task', (n) => n.innerText.replace(/\s+/g, ' ')).catch(() => '');
    ok(/Every day/.test(shown) && /on Hugging Face too/.test(shown) && /Updates Notify you, without waking the chat’s agent/.test(shown)
      && /Notes Changed by the person, .* Reported Qwen 4, by run 1/.test(shown) && /^## Reported\n- \*\*Qwen 4\*\*, by run 1/.test(edited.notes || ''),
      'the task reads as edited, its notes with who changed them', shown.slice(0, 420));
    await shot(page, 'tasks-notes');

    await page.click('.so-task-dialog [data-task-act="pause"]');
    const paused = await page.waitForFunction(() => !!document.querySelector('.so-task-dialog [data-task-act="resume"]'), null, { timeout: 10000 })
      .then(() => true, () => false);
    const pausedTask = await taskOf(s, task.id);
    ok(paused && pausedTask.state === 'paused' && !pausedTask.next_run_at, 'Pause pauses it, and Resume is offered', pausedTask.state);
    await page.click('.so-task-dialog [data-task-act="resume"]');
    const second = await until(async () => {
      const t = await taskOf(s, task.id);
      return t && t.runs >= 3 && !t.run ? t : null;
    }, 40000);
    ok(!!second && second.state === 'active', 'Resume runs it again at once', JSON.stringify(second && { runs: second.runs, state: second.state }));

    // A run opens from the task, and says what it is.
    await page.waitForFunction(() => !!document.querySelector('.so-task-dialog [data-run-open]'), null, { timeout: 10000 });
    await page.click('.so-task-dialog [data-run-open]');
    const banner = await page.waitForFunction(() => {
      const n = document.querySelector('#chat .ds-alert[data-ds-key="taskrun"]');
      return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => '');
    ok(/Run 3 of a recurring task, started by Socrates/.test(banner) && /“Model news”/.test(banner), 'a run opened from its task says what it is', banner);
    const runLog = await page.waitForFunction(() => {
      const text = document.querySelector('#chat .so-chat__log')?.innerText || '';
      return /Run 3 of “Qwen 4 watch” started/.test(text) ? text : null;
    }, null, { timeout: 15000 }).then((h) => h.jsonValue(), () => logText(page));
    const start = await page.$eval('#chat .so-msg[data-from="socrates"][data-why="task"]', (n) => ({
      line: !!n.querySelector('.so-peer__head') && !n.querySelector('.ds-divider') && getComputedStyle(n.querySelector('.so-peer')).borderLeftStyle === 'solid',
      state: n.querySelector('.ds-expandable')?.getAttribute('data-state'),
      toggle: !!n.querySelector('.ds-expandable__toggle:not([hidden])'),
      mine: !!document.querySelector('#chat .so-msg[data-role="user"]'),
    })).catch((e) => ({ error: String(e) }));
    ok(/Run 3 of “Qwen 4 watch” started/.test(runLog) && start.line && start.state === 'closed' && start.toggle && !start.mine,
      'its instructions are a line of Socrates’, shut under it, not the person’s', JSON.stringify(start) + ' ' + runLog.slice(0, 200));
    await shot(page, 'tasks-run');
    await page.click('#chat .so-msg[data-why="task"] .ds-expandable__toggle');
    const opened = await page.waitForFunction(() => document.querySelector('#chat .so-msg[data-why="task"] .ds-expandable')?.getAttribute('data-state') === 'open'
      && /The task.s instructions/.test(document.querySelector('#chat .so-msg[data-why="task"] .so-peer__text')?.innerText || ''),
    null, { timeout: 5000 }).then(() => true, () => false);
    ok(opened, 'Show more opens them whole', String(opened));
    await shot(page, 'tasks-run-open');

    // A quiet task's update goes to the person, not to the agent. With the
    // chat off screen (Home), the next run posts: the chat stays on its
    // Recurring shelf, unread, Home says "Update" with the update's own
    // words, and the chat shows the task's line with no answer under it.
    const answersOf = async () => ((await s.context.request.get(s.url + '/api/chats/' + encodeURIComponent(chat) + '/events?since=0').then((r) => r.text()).catch(() => ''))
      .match(/"type":"turn\.started"/g) || []).length;
    await page.evaluate(() => { location.hash = '#home'; });
    await page.waitForSelector('#home:not([hidden])', { timeout: 15000 });
    const turnsBefore = await answersOf();
    const ranBefore = (await taskOf(s, task.id)).runs;
    await s.context.request.post(s.url + '/api/tasks/' + encodeURIComponent(task.id) + '/run', { headers: { 'X-Z-Dash': '1' } });
    const third = await until(async () => {
      const t = await taskOf(s, task.id);
      return t && t.runs > ranBefore && !t.run ? t : null;
    }, 40000);
    ok(!!third && third.history[0].posted === 1, 'Run now runs it, and the run posts its update', JSON.stringify(third && third.history[0]));
    const quietRow = await until(async () => {
      const at = await shelfOf(chat);
      return at.unread ? at : null;
    }, 15000);
    ok(!!quietRow && quietRow.shelf === 'recurring', 'the quiet update leaves the chat unread, and on its Recurring shelf', JSON.stringify(quietRow || await shelfOf(chat)));
    await page.locator('#home button', { hasText: /^All$/ }).first().click().catch(() => {});
    const updateCard = await page.waitForFunction((id) => {
      const n = document.querySelector(`.so-home__card[data-id="${id}"]`);
      const text = n ? n.innerText.replace(/\s+/g, ' ').trim() : '';
      return /Update · Recurring task/.test(text) ? text : null;
    }, chat, { timeout: 15000 }).then((h) => h.jsonValue(), () => page.$eval(`.so-home__card[data-id="${chat}"]`, (n) => n.innerText.replace(/\s+/g, ' ').trim()).catch(() => ''));
    ok(/Update · Recurring task “Qwen 4 watch”/.test(updateCard) && /Qwen 4 is out/.test(updateCard) && !/Finished/.test(updateCard),
      'Home says Update, not Finished, with the update’s own words', updateCard);
    await shot(page, 'tasks-update-home');
    ok(await answersOf() === turnsBefore, 'and the chat’s agent was not woken for it', turnsBefore + ' turns before, ' + await answersOf() + ' after');
    await page.evaluate((id) => { location.hash = '#' + id; }, chat);
    const quietLine = await page.waitForFunction(() => {
      const all = [...document.querySelectorAll('#chat .so-msg[data-from="task"][data-quiet]')];
      const n = all[all.length - 1];
      return n ? n.innerText.replace(/\s+/g, ' ').trim() : null;
    }, null, { timeout: 20000 }).then((h) => h.jsonValue(), () => '');
    ok(/Update from Qwen 4 watch · run \d/.test(quietLine) && /Not sent to the agent/.test(quietLine) && /Qwen 4 is out/.test(quietLine),
      'the chat shows the quiet update as the task’s line, saying the agent was not sent it', quietLine);
    await shot(page, 'tasks-quiet');

    // Back in the chat, Delete takes the task and its runs.
    await page.evaluate((id) => { location.hash = '#' + id; }, chat);
    await page.waitForSelector('#chat .so-footfold[data-kind="scheduled"]', { timeout: 15000 });
    await shot(page, 'tasks-chat');
    if (!(await page.$('#chat .so-footfold[data-kind="scheduled"][open]'))) await page.click('#chat .so-footfold[data-kind="scheduled"] > summary');
    await page.click('#chat .so-footfold[data-kind="scheduled"] [data-action="task"]');
    await page.waitForSelector('.so-task-dialog[open] .so-task', { timeout: 10000 });
    await page.click('.so-task-dialog [data-task-act="delete"]');
    await page.waitForSelector('.ds-dialog[open] [data-ds-accept], .ds-dialog[open] .ds-btn--filled', { timeout: 10000 });
    await page.click('.ds-dialog[open] [data-ds-accept], .ds-dialog[open] .ds-btn--filled');
    const gone = await page.waitForFunction(() => !document.querySelector('#chat .so-footfold[data-kind="scheduled"]'), null, { timeout: 15000 })
      .then(() => true, () => false);
    const left = await tasksOf(s, chat);
    const runRow = await s.context.request.get(s.url + '/api/sessions/' + encodeURIComponent(run));
    ok(gone && left.length === 0 && runRow.status() === 404, 'Delete takes the task, its fold and its runs’ chats', JSON.stringify({ gone, left: left.length, run: runRow.status() }));
  } finally {
    await s.stop();
  }
}
