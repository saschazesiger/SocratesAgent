// Home: what is going on, at a glance and always live (HOME.md §2.4).
//
// The sidebar already says everything Home says - a ring that turns, an amber
// ring, a bold name, a mark after it - but it says it one row at a time, in a
// column that is a drawer on a phone and a rail on a desk. Home says it as
// numbers: how many sessions need an answer, how many are working, how many
// finished something nobody has read. And under the numbers, the sessions
// behind them, each with the one line a model wrote about what it is doing.
//
// Every number is worked out here from the same list and the same activity
// the sidebar is drawn from, with the sidebar's own tests - whether a session
// is a tool, whether it is live, what it was filed as - handed in by the page
// rather than written again. Two drawings of one state that are each
// computed their own way are two drawings that will one day disagree, and a
// count that says three where the list shows two is a page nobody trusts.
//
// The module draws and nothing else: what a tap does - open a session, open
// the questions, start a new one - is the page's.

import { api, setClass, toast, errorMessage } from './api.js';
import { M, html, raw, icon, morph, flipMorph, ms, tone as toneClass } from './ui.js';
import { agentMarkHtml } from './logos.js';
import { folderNames, isTool } from './harnesses.js';
import { recurringOf, recurringLine, taskDialog } from './tasks.js';
import { subagentsOf, subagentLine, taskStanding } from './chatparts.js';
import { foldersOf, folderKeyOf, momentOf, notStarted as unstarted } from './folders.js';
import {
  OUTCOME_WORDS, OUTCOME_ICON, CHECKING_WORDS, LIMIT_ICON, RECURRING_ICON, SUBAGENTS_ICON, outcomeMark, outcomeLine, outcomeIconHtml, limitOf, limitLine,
} from './outcome.js';

// How often the times on the page are worked out again: "2 min ago" turns
// into "3 min ago" from the data the page already has, never from a guess at
// what happened in between.
const REDRAW_EVERY = 15000;

// How long a page that has heard nothing may still call itself current. Past
// this, the line under the title stops saying "Reconnecting…" and says how old
// the numbers are.
const STALE_AFTER = 30000;

// How long the answer to a task's Run now, Pause or Resume stands in for
// the listed task at most, should the list not be read again before.
const FRESH_FOR = 10000;

// How often the connection line is said again while it is not live: the age
// it gives is counted in seconds, and a count that only moved every fifteen
// would be the stale number this line is there to warn about.
const CONN_EVERY = 2000;

const LIVE_STATES = new Set(['running', 'starting', 'resuming']);
const STOPPED_STATES = new Set(['needs_resume', 'exited', 'failed']);

// The tiles, in the order they are drawn, each with the DS glyph its label
// wears. Questions is not among them: it is the first and the largest card,
// and the only one a tap answers rather than filters with.
const CARDS = [
  { key: 'running', label: 'Running', glyph: 'activity', none: 'Nothing is working' },
  { key: 'tasks', label: 'Background tasks', glyph: 'background', none: 'No background work' },
  { key: 'recurring', label: 'Recurring', glyph: RECURRING_ICON, none: 'No recurring task runs' },
  { key: 'finished', label: 'Finished', glyph: 'checkCircle', none: 'Nothing unread' },
  { key: 'ready', label: 'Ready', glyph: 'compose', none: 'Nothing is idle' },
  { key: 'review', label: 'Review pending', glyph: 'review', none: 'Nothing to review' },
  { key: 'pending', label: 'Pending', glyph: 'waiting', none: 'Nothing pending' },
  { key: 'unstarted', label: 'Not started', glyph: 'pencil', none: 'Nothing waits to start' },
  { key: 'stopped', label: 'Not running', glyph: 'ban', none: 'Everything is running' },
  { key: 'done', label: 'Done', glyph: 'archive', none: 'Nothing done yet' },
];
const CARD_LABELS = { questions: 'Questions', ...Object.fromEntries(CARDS.map((c) => [c.key, c.label])), recurring: 'Recurring tasks' };

// The list under the cards. "Needs you" is what the page opens on: the
// sessions that are waiting for the person, in one of the three ways a
// session can be - and running: one that has stopped or ended is mostly
// something nobody will take up again, and is under "Not running" and "All".
const NEEDS_YOU = ['questions', 'finished', 'review'];

// The verdicts on a turn that are the person's to act on, read or not: a
// session waiting on them, and one that is stuck. They are in "Needs you"
// too, wherever else they are counted - unless the session is filed Done or
// Background: work the person has put away is not on their list, whatever
// its last turn said.
const NEEDS_YOU_OUTCOMES = new Set(['needs_input', 'blocked']);
const PUT_AWAY = new Set(['done', 'background']);

// The status-chip colour of each verdict: green for work that is complete,
// amber for a session that waits on the person, red for one that is stuck;
// work left over is said in words and the list glyph, without a colour.
const OUTCOME_TONE = { complete: 'ok', needs_input: 'warning', blocked: 'error' };

/**
 * waitsOnYou says whether the verdict on a session's last turn is one the
 * person has to act on (NEEDS_YOU_OUTCOMES), in a session not put away.
 */
function waitsOnYou(ctx, session) {
  if (PUT_AWAY.has(ctx.statusOf(session))) return false;
  const outcome = ctx.outcomeOf ? ctx.outcomeOf(session) : null;
  return !!outcome && outcome.phase === 'ready' && NEEDS_YOU_OUTCOMES.has(outcome.kind);
}

/**
 * needsYou says whether a session is in "Needs you": running, and waiting on
 * the person in one of the ways NEEDS_YOU and NEEDS_YOU_OUTCOMES name.
 */
export function needsYou(ctx, session, cards = cardsOf(ctx, session)) {
  if (!LIVE_STATES.has(session.state)) return false;
  return NEEDS_YOU.some((key) => cards.includes(key)) || waitsOnYou(ctx, session);
}

// The order of "All": what needs the person first, then what is working,
// then what is finished, then what has not started, is not running or is
// done. The number is a session's rank (urgencyOf); within a rank a question
// is the oldest first and everything else the most recent first.
const URGENCY = { questions: 0, needs: 1, running: 2, ready: 3, unstarted: 4, stopped: 5, done: 6 };

// notStarted says whether a session is a chat nobody has sent anything yet
// (folders.js).
function notStarted(ctx, session) {
  return unstarted(session, ctx.activityOf(session));
}

/**
 * cardsOf is every card one session counts in. A session is in several at
 * once - working and waiting for a review - except a done one, which is in
 * Done and nowhere else: what is finished is not also running or ready.
 */
export function cardsOf(ctx, session) {
  const status = ctx.statusOf(session);
  if (status === 'done') return ['done'];
  // A tool has no turn to be in, so it has no activity to be counted by and
  // no work to be filed: it is in the list, and in "Not running" when it is
  // not.
  if (isTool(session.harness)) return STOPPED_STATES.has(session.state) ? ['stopped'] : [];
  const cards = [];
  if (status === 'review') cards.push('review');
  if (status === 'pending') cards.push('pending');
  // A chat that has not started has nothing to be ready for, nor anything
  // to have finished: it is Not started and nothing else it does.
  if (notStarted(ctx, session)) {
    cards.push('unstarted');
    return cards;
  }
  const act = ctx.activityOf(session);
  // Work nobody has read is Finished whatever the session is doing now, as
  // the sidebar's bold name says it is: a pane that died mid-turn, a reboot
  // that left a finished turn behind, a session the detector cannot read.
  // A service filed in the background finishes turns so as not to interrupt
  // anyone, so its turns are not news (no chime, no notification) and it
  // is Ready rather than Finished. Nor are its questions: they wait in the
  // chat, out of the Questions card and the question dialog's walk, and
  // the chat is Ready meanwhile.
  const background = status === 'background';
  const unread = !!act && !!act.unread && !background;
  if (STOPPED_STATES.has(session.state)) {
    cards.push('stopped');
    if (unread) cards.push('finished');
    return cards;
  }
  if (!LIVE_STATES.has(session.state)) return cards;
  if (!act) return cards;
  if (act.state === 'waiting') cards.push(background ? 'ready' : 'questions');
  else if (act.state === 'busy') cards.push('running');
  else if (act.state === 'tasks') {
    // Work of the agent's own behind a finished turn; a chat whose
    // recurring task runs on is Recurring with it.
    cards.push('tasks');
    if (recurringRest(ctx, session)) cards.push('recurring');
  }
  // A turn whose verdict is still being read is over, with something about
  // it still going on, as background work is - and it is counted there until
  // the verdict is in.
  else if (act.state === 'idle' && ctx.checking && ctx.checking(session)) cards.push('tasks');
  else if (act.state === 'idle') {
    // A chat at rest whose recurring task runs on is Recurring, read or
    // not; one whose subagents work on has work in the background.
    const rest = restsOn(ctx, session, act);
    if (unread) cards.push('finished');
    if (rest === 'recurring') cards.push('recurring');
    else if (!unread) cards.push(rest ? 'tasks' : 'ready');
  } else if (unread) cards.push('finished');
  return cards;
}

/**
 * recurringRest says whether a chat is at rest while its recurring task
 * runs on: what Home counts under Recurring. (The sidebar's Recurring
 * shelf is wider: every chat that wears the task's mark, session.js
 * placeOf.) Its agent runs, its turn is over - work of the agent's
 * own in the background (a shell, a subagent) is no turn - and nothing
 * about it waits on the person: no question, no verdict being read, no
 * limit, a verdict that asks nothing (none, or complete). Read or not: an
 * update nobody has read stays where the task is. A chat filed done is
 * Done. An activity not known yet counts as rest, which a chat with a task
 * mostly is, so a page that loads does not move its rows a moment later.
 */
export function recurringRest(ctx, session) {
  if (!recurringOf(session) || !LIVE_STATES.has(session.state)) return false;
  if (ctx.statusOf(session) === 'done') return false;
  const act = ctx.activityOf(session);
  if (act && (act.state === 'busy' || act.state === 'waiting')) return false;
  if (ctx.checking && ctx.checking(session)) return false;
  if (limitOf(ctx.digestOf ? ctx.digestOf(session.id) : null)) return false;
  const kind = outcomeMark(ctx.outcomeOf ? ctx.outcomeOf(session) : null);
  return !kind || kind === 'complete';
}

// restsOn is what a chat at rest stands for while work it handed over goes
// on: its recurring task ('recurring') or its subagents ('subagents': one
// runs, or a report is still to come), else ''. At rest is no verdict being
// read, no limit, a verdict that asks nothing of the person (none, or done),
// and, while its agent runs, idle. A recurring task counts while the chat
// runs and is not filed done (its mark is the card's anyway); subagents
// started here count filed done or with the agent ended too - each is a
// chat of its own that goes on, and its report picks the chat up again.
// The card, its mark and its words all go by it.
function restsOn(ctx, session, act) {
  const live = LIVE_STATES.has(session.state);
  if (live && (!act || act.state !== 'idle')) return '';
  if (ctx.checking && ctx.checking(session)) return '';
  if (limitOf(ctx.digestOf ? ctx.digestOf(session.id) : null)) return '';
  const kind = outcomeMark(ctx.outcomeOf ? ctx.outcomeOf(session) : null);
  if (kind && kind !== 'complete') return '';
  if (live && ctx.statusOf(session) !== 'done' && recurringOf(session)) return 'recurring';
  return subagentsOf(session) ? 'subagents' : '';
}

// restLine is what a chat at rest stands for, in one line (restsOn).
function restLine(rest, session, now) {
  return rest === 'subagents' ? subagentLine(subagentsOf(session), now) : recurringLine(recurringOf(session), now);
}

/**
 * liveTask says whether a recurring task still has a say: it is active or
 * paused, or a run of it is going on. A task that is done, stopped or ended
 * is history, and is in its chat's dialog only.
 */
export function liveTask(task) {
  return !!task && (task.state === 'active' || task.state === 'paused' || !!task.run);
}

// taskDue is where a task stands in the Recurring list: a run going on
// first, then the next run soonest, then what is paused (or otherwise not
// due), alphabetically among equals.
function taskDue(task) {
  if (task.run) return 0;
  if (task.state === 'active') return Number(task.next_run_at) || 1;
  return Number.MAX_SAFE_INTEGER;
}

/**
 * recurringTasks is every live recurring task of every chat, each with the
 * chat it belongs to, in the order of the Recurring list (taskDue). `swap`
 * may hand a task's newer view in place of the listed one.
 */
export function recurringTasks(sessions, swap = (task) => task) {
  const all = [];
  for (const session of sessions) {
    for (const listed of (session && session.recurring) || []) {
      const task = swap(listed);
      if (liveTask(task)) all.push({ task, session });
    }
  }
  return all.sort((a, b) => taskDue(a.task) - taskDue(b.task)
    || String(a.task.title).localeCompare(String(b.task.title)));
}

/**
 * recurringNote is what the Recurring tile says under its figure: what runs
 * now, else the task that runs next and when, else how many wait paused.
 * `tasks` is recurringTasks' list.
 */
export function recurringNote(tasks, now = Date.now()) {
  if (!tasks.length) return '';
  const running = tasks.filter(({ task }) => task.run);
  if (running.length) return running.length === 1 ? running[0].task.title + ' · running now' : running.length + ' running now';
  const next = tasks.find(({ task }) => task.state === 'active');
  if (next) return next.task.title + ' · ' + taskStanding(next.task, now).words.toLowerCase();
  return tasks.length === 1 ? tasks[0].task.title + ' · paused' : tasks.length + ' paused';
}

// postLine is the first line of a task's last update, as plain words: the
// server cuts it to a line, and a heading's hashes or bold's stars read as
// noise outside the chat that renders them.
function postLine(text) {
  return String(text || '').replace(/^\s*(?:#+|[-*>])\s+/, '').replace(/\*\*|__|`/g, '').trim();
}

// When a session started asking: the commit of the activity it is in, which
// is what "oldest question first" is ordered by.
function askedAt(ctx, session) {
  const act = ctx.activityOf(session);
  return Number(act && act.since) || momentOf(session);
}

/**
 * urgencyOf is a session's rank in "All" (URGENCY): a question, then what
 * else waits on the person - work nobody has read, a review, a turn that
 * needs input or is stuck - then work going on, then work at rest.
 */
function urgencyOf(ctx, session, cards) {
  if (cards.includes('done')) return URGENCY.done;
  if (cards.includes('questions')) return URGENCY.questions;
  if (cards.includes('finished') || cards.includes('review') || waitsOnYou(ctx, session)) return URGENCY.needs;
  if (cards.includes('running') || cards.includes('tasks') || cards.includes('recurring')) return URGENCY.running;
  if (cards.includes('unstarted')) return URGENCY.unstarted;
  if (cards.includes('stopped')) return URGENCY.stopped;
  return URGENCY.ready;
}

/**
 * questionQueue is every session that is asking something, oldest question
 * first. The question dialog walks it, and the Questions card counts it, so
 * the two are the same list by construction.
 */
export function questionQueue(ctx) {
  return ctx.sessions()
    .filter((session) => cardsOf(ctx, session).includes('questions'))
    .sort((a, b) => askedAt(ctx, a) - askedAt(ctx, b));
}

/**
 * agoWords is how long ago a moment was, the way a person says it. A moment
 * in the future - a clock that is a little ahead of the server's - is now.
 */
export function agoWords(at, now = Date.now()) {
  const ms = now - Number(at);
  if (!Number(at) || Number.isNaN(ms)) return '';
  if (ms < 45000) return 'just now';
  const minutes = Math.round(ms / 60000);
  if (minutes < 60) return minutes + ' min ago';
  const hours = Math.round(minutes / 60);
  if (hours < 24) return hours + ' h ago';
  const days = Math.round(hours / 24);
  return days === 1 ? 'yesterday' : days + ' d ago';
}

/**
 * staleWords is how old the numbers on a page that has stopped hearing from
 * the server are. Unlike agoWords it never says "just now": it is only used
 * once the numbers are past STALE_AFTER, so its least is half a minute, and
 * it says that in seconds.
 */
export function staleWords(at, now = Date.now()) {
  const ms = now - Number(at);
  if (!Number(at) || Number.isNaN(ms)) return '';
  if (ms < 90000) return Math.max(1, Math.round(ms / 1000)) + ' s ago';
  return agoWords(at, now);
}

/**
 * connectionLine is how live what the page shows is, in words, by one rule
 * for Home and for the question dialog over it (HOME.md §2.2). `conn` is the
 * event stream's {status, updatedAt, blocked, pollEvery, resuming, quiet};
 * `reachable` whether the last attempt to read the list got through. The
 * kind is 'live' or 'polling' (current: nothing is dimmed), or 'connecting'
 * or 'offline' (old: dimmed); `first` marks the first look, before anything
 * has been heard.
 */
export function connectionLine(conn, reachable, now = Date.now()) {
  const { status, updatedAt, blocked, pollEvery, resuming, quiet } = conn;
  if (status === 'live' && quiet) {
    // Live by its own account, and its ping not answered: what is shown may
    // be old, and in a few seconds it is either confirmed or opened again.
    return { kind: 'connecting', words: 'Checking…' };
  }
  if (status === 'live') return { kind: 'live', words: 'Live' };
  if (!updatedAt && status !== 'offline' && reachable) {
    // The first look, before anything has been heard at all - and before
    // anything has failed: a page whose every read has failed is offline,
    // not still connecting, whatever it has never heard.
    return { kind: 'connecting', words: 'Connecting…', first: true };
  }
  if (resuming) {
    // Shown again after its stream was closed for being hidden, and on its
    // way back: old numbers, dimmed, but nothing has failed - not offline.
    return { kind: 'connecting', words: 'Reconnecting…' };
  }
  const old = now - updatedAt > STALE_AFTER;
  if (status === 'offline' || old || !reachable) {
    const ago = updatedAt ? staleWords(updatedAt, now) : '';
    return { kind: 'offline', words: 'Offline' + (ago ? ' · updated ' + ago : '') };
  }
  if (blocked) {
    // The stream is refused every time - a proxy that does not pass
    // WebSockets - and the poll keeps the numbers a few seconds old. That
    // is current, said as what it is, and not dimmed as if it were not.
    return { kind: 'polling', words: 'Updated every ' + Math.round((pollEvery || 5000) / 1000) + ' s' };
  }
  return { kind: 'connecting', words: 'Reconnecting…' };
}

/**
 * connectionChip is the connection line as a DS status chip: always an icon
 * and the words, in the colour of how far the numbers can be trusted. A
 * stream on its way back turns the chip's own spinner, the one DS draws for
 * something that is happening now.
 */
function connectionChip({ kind, words }) {
  if (kind === 'connecting') {
    return html`<span class="ds-status ds-status--running"><span class="ds-spinner ds-status__spinner" aria-hidden="true"></span><span>${words}</span></span>`;
  }
  const [modifier, glyph] = {
    live: [' ds-tone-success', 'wifi'],
    polling: ['', 'clock'],
    offline: [' ds-tone-warning', 'wifiOff'],
  }[kind] || ['', 'info'];
  return html`<span class="ds-status${modifier}">${raw(icon(glyph, 16))}<span>${words}</span></span>`;
}

/**
 * mountHome wires the page to its host. ctx:
 *
 *   host               the section Home is drawn in (#home)
 *   sessions()         the list, as the sidebar has it
 *   activityOf(s)      what a session is doing, or null (a tool has none)
 *   statusOf(s)        what it was filed as
 *   digestOf(id)       its digest, or null
 *   words              {state, activity}: the sidebar's own words for both
 *   connection()       {status, updatedAt, blocked, pollEvery, resuming,
 *                      quiet} of the event stream (connectionLine)
 *   serverNow()        the server's clock now, which the ages are measured on
 *   reachable()        whether the last attempt to read the list got through
 *   loading()          whether the first list is still being read
 *   select(id)         open a session
 *   newSession()       start one
 *   openQuestions(id)  open the question dialog, at that session or the oldest
 *
 * It hands back show, hide, shown and render.
 */
export function mountHome(ctx) {
  const host = ctx.host;
  let built = null;
  let filter = 'needs';
  let timer = null;
  let connTimer = null;
  // The Recurring list's buttons: the request each task has going (its
  // button is busy meanwhile), and the task as the answer to the last one
  // said it, until the list says the same or a while has passed - so a
  // task paused reads Paused at once, not after the list is read again.
  const taskBusy = new Map();
  const taskFresh = new Map();

  // The frame is drawn once; what changes in it - the figures, the notes,
  // the connection chip, the list - is patched in place from then on, so a
  // figure counts on from what it shows and a ring that turns keeps turning.
  function build() {
    morph(host, html`<div class="ds-content">
      <div class="ds-page so-home__page">
        <header class="ds-page-head">
          <div class="ds-page-head__row">
            <div class="ds-page-head__text">
              <h1 class="ds-page-head__title" tabindex="-1">Home</h1>
              <div class="ds-page-head__status so-home__conn" role="status"></div>
            </div>
            <div class="ds-page-head__actions">
              <button class="ds-btn so-home__new" type="button" data-action="new">${raw(icon('plus', 16))}New session</button>
            </div>
          </div>
        </header>
        <section class="so-home__numbers" aria-label="At a glance">
          <div class="ds-card ds-card--interactive so-home__questions" data-card="questions" data-value="0" data-state="none">
            <div class="so-home__q">
              <span class="so-home__q-figure" aria-hidden="true">0</span>
              <span class="so-home__q-words">
                <button class="ds-card__action so-home__q-action" type="button" data-action="questions" aria-pressed="false">Questions</button>
                <span class="so-home__q-note"></span>
                <span class="ds-meta so-home__q-meta" hidden></span>
              </span>
              <span class="so-home__q-end">
                <span class="ds-status ds-tone-warning so-home__q-status" hidden>${raw(icon('waiting', 16))}<span>Waiting for you</span></span>
                <button class="ds-btn ds-btn--filled so-home__q-answer" type="button" data-action="questions" hidden>Answer</button>
              </span>
            </div>
          </div>
          <div class="so-home__tiles">${CARDS.map((card) => html`<button class="ds-tile so-home__tile" type="button" data-action="card" data-card="${card.key}" data-value="0" aria-pressed="false">
            <span class="ds-tile__label">${raw(icon(card.glyph, 20))}<span>${card.label}</span></span>
            <span class="ds-tile__value">0</span>
            <span class="ds-tile__note">${card.none}</span>
          </button>`)}</div>
        </section>
        <section class="so-home__sessions" aria-labelledby="homeListTitle">
          <div class="so-home__list-head">
            <h2 class="so-home__list-title" id="homeListTitle">Needs you</h2>
            <div class="so-home__segs" role="group" aria-label="Show">
              <button class="ds-btn ds-btn--quiet so-home__seg" type="button" data-action="seg" data-filter="needs" aria-pressed="true">Needs you</button>
              <button class="ds-btn ds-btn--quiet so-home__seg" type="button" data-action="seg" data-filter="all" aria-pressed="false">All</button>
            </div>
          </div>
          <div class="so-home__list"></div>
          <div class="so-home__empty" hidden></div>
        </section>
      </div>
    </div>`);
    host.addEventListener('click', onClick);
    const $ = (selector) => host.querySelector(selector);
    const tiles = new Map();
    for (const node of host.querySelectorAll('.so-home__tile')) {
      tiles.set(node.dataset.card, {
        node, value: node.querySelector('.ds-tile__value'), note: node.querySelector('.ds-tile__note'),
      });
    }
    return {
      conn: $('.so-home__conn'),
      numbers: $('.so-home__numbers'),
      questions: $('.so-home__questions'),
      qFigure: $('.so-home__q-figure'),
      qAction: $('.so-home__q-action'),
      qNote: $('.so-home__q-note'),
      qMeta: $('.so-home__q-meta'),
      qStatus: $('.so-home__q-status'),
      qAnswer: $('.so-home__q-answer'),
      tiles,
      segs: [...host.querySelectorAll('.so-home__seg')],
      listTitle: $('.so-home__list-title'),
      list: $('.so-home__list'),
      empty: $('.so-home__empty'),
    };
  }

  // One listener for every control on Home: the list is patched from markup,
  // so its buttons carry what they do rather than a handler each.
  function onClick(event) {
    const target = event.target.closest('[data-action]');
    if (!target || !host.contains(target)) return;
    const card = target.closest('.so-home__card');
    const row = target.closest('.so-home__task');
    switch (target.dataset.action) {
      case 'new': ctx.newSession(); break;
      case 'questions':
        if (questionQueue(ctx).length) ctx.openQuestions('');
        else { choose('questions'); showList(); }
        break;
      case 'card':
        choose(filter === target.dataset.card ? 'all' : target.dataset.card);
        showList();
        break;
      case 'seg': choose(target.dataset.filter); break;
      case 'open': if (card) ctx.select(card.dataset.id); break;
      case 'answer': if (card) ctx.openQuestions(card.dataset.id); break;
      case 'jobs': if (card && ctx.openJobs) ctx.openJobs(card.dataset.id); break;
      case 'task': if (row) taskDialog(row.dataset.task, target); break;
      case 'task-chat': if (row) ctx.select(row.dataset.chat); break;
      case 'task-run': case 'task-pause': case 'task-resume':
        if (row) taskAct(row.dataset.task, target.dataset.action.slice(5));
        break;
      default: break;
    }
  }

  // taskAct asks for a recurring task to run now, pause or resume. The
  // list follows by itself (a task's change moves the list's revision), and
  // the answer stands in for the listed task until it does (swapTask).
  async function taskAct(id, action) {
    if (!id || taskBusy.has(id)) return;
    taskBusy.set(id, action);
    render({ live: false });
    try {
      const answer = await api('/api/tasks/' + encodeURIComponent(id) + '/' + action, { method: 'POST', body: {} });
      if (answer && answer.task) taskFresh.set(id, { task: answer.task, was: listedTask(id), until: Date.now() + FRESH_FOR });
      if (ctx.refresh) ctx.refresh();
    } catch (err) {
      toast(errorMessage(err), 'error');
    } finally {
      taskBusy.delete(id);
      render({ live: false });
    }
  }

  // listedTask is the task with that id as the session list has it now.
  function listedTask(id) {
    for (const session of ctx.sessions()) {
      const task = ((session && session.recurring) || []).find((one) => one.id === id);
      if (task) return task;
    }
    return null;
  }

  // swapTask is a listed task, or the answer to a request about it while
  // the list has not been read again since (a new list is new objects).
  function swapTask(task) {
    const fresh = taskFresh.get(task.id);
    if (!fresh) return task;
    if (fresh.was !== task || Date.now() > fresh.until) {
      taskFresh.delete(task.id);
      return task;
    }
    return { ...task, ...fresh.task, run: fresh.task.run };
  }

  function choose(key) {
    filter = key;
    render({ live: false });
  }

  // showList brings the list a tile filtered into view when nothing of its
  // first row can be seen - on a phone the ten tiles fill the screen, and a
  // tap that only changed a list nobody could see looked like a tap that did
  // nothing. Only as far as that row: the tile just tapped and the page's
  // head stay where they are (at a desk, where the list shows already,
  // nothing moves at all).
  const SEEN = 48;
  function showList() {
    if (!built) return;
    const head = built.listTitle.closest('.so-home__list-head');
    const first = [...built.list.children].find((node) => node.getClientRects().length)
      || (built.empty && !built.empty.hidden ? built.empty : null) || head;
    if (!first) return;
    const room = host.getBoundingClientRect();
    const at = first.getBoundingClientRect();
    if (at.top >= room.top && at.top + Math.min(at.height, SEEN) <= room.bottom) return;
    const calm = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    first.scrollIntoView({ block: 'nearest', behavior: calm ? 'auto' : 'smooth' });
  }

  // `live` is false only for the person's own tap: a list they reordered
  // glides at once, one the data reordered waits while it is pointed at.
  function render({ live = true } = {}) {
    if (!built || host.hidden) return;
    const started = performance.now();
    // The connection line is this device's own reckoning (when it last heard
    // anything); every other age on the page is a server timestamp, and is
    // measured on the server's clock - a phone a few minutes fast would
    // otherwise say "10 min ago" of a question asked a second ago.
    const local = Date.now();
    const now = ctx.serverNow ? ctx.serverNow() : local;
    const sessions = ctx.sessions();
    const byCard = new Map([['questions', []], ...CARDS.map((card) => [card.key, []])]);
    const cardsBy = new Map();
    for (const session of sessions) {
      const cards = cardsOf(ctx, session);
      cardsBy.set(session.id, cards);
      for (const key of cards) byCard.get(key).push(session);
    }
    const asking = questionQueue(ctx);
    // Recurring counts tasks, not chats: one chat may keep several.
    const tasks = recurringTasks(sessions, swapTask);
    drawConnection(local);

    // The Questions card: the first and the largest, and the one that is
    // answered rather than filtered with.
    const waiting = asking.length;
    const q = built;
    // The last question answered while the focus is on the card - back
    // from the dialog its Answer opened - leaves nothing there to be on:
    // the focus goes to Home's heading rather than staying on a grey "0
    // Nothing to answer", or on an Answer that hides.
    if (!waiting && q.questions.dataset.state === 'asking' && q.questions.contains(document.activeElement)) {
      const heading = host.querySelector('.ds-page-head__title');
      if (heading) heading.focus({ preventScroll: true });
    }
    q.questions.dataset.state = waiting ? 'asking' : 'none';
    q.questions.dataset.value = String(waiting);
    figure(q.qFigure, waiting);
    q.qAction.setAttribute('aria-pressed', filter === 'questions' ? 'true' : 'false');
    setText(q.qAction, waiting === 1 ? 'Question' : 'Questions');
    q.qAction.setAttribute('aria-label', waiting
      ? waiting + (waiting === 1 ? ' question' : ' questions') + '. Answer'
      : 'No questions');
    // The question itself, as the push and the dialog say it, and under it
    // whose it is; a session whose words are not read yet is named instead.
    const first = waiting ? asking[0] : null;
    const words = first ? questionWords(first) : '';
    setText(q.qNote, !first ? 'Nothing to answer' : words || first.title);
    const meta = !first ? '' : [words ? first.title : '', waiting > 1 ? 'the oldest of ' + waiting : '']
      .filter(Boolean).join(' · ');
    setText(q.qMeta, meta.charAt(0).toUpperCase() + meta.slice(1));
    q.qMeta.hidden = !meta;
    q.qStatus.hidden = !waiting;
    q.qAnswer.hidden = !waiting;

    for (const card of CARDS) {
      const tile = built.tiles.get(card.key);
      const members = byCard.get(card.key);
      const recurring = card.key === 'recurring';
      const count = recurring ? tasks.length : members.length;
      tile.node.dataset.value = String(count);
      tile.node.setAttribute('aria-pressed', filter === card.key ? 'true' : 'false');
      figure(tile.value, count);
      setText(tile.note, !count ? card.none : recurring ? recurringNote(tasks, now) : cardSub(card.key, members, now));
      // A line of names may be cut (so-home.css): the tip has all of it.
      const tip = count ? tile.note.textContent : '';
      if ((tile.note.dataset.tip || '') !== tip) {
        if (tip) tile.note.dataset.tip = tip;
        else delete tile.note.dataset.tip;
      }
    }
    for (const button of built.segs) {
      button.setAttribute('aria-pressed', button.dataset.filter === filter ? 'true' : 'false');
    }

    // The list of the filter. "Needs you" puts the questions first, oldest
    // first, because that is the order they are answered in; "All" is by
    // what is most pressing (urgencyOf), and moves as that changes; every
    // tile's list is the most recent first, the way the sidebar orders a
    // folder.
    let shown;
    if (filter === 'needs') {
      const seen = new Set();
      shown = [];
      const judged = sessions.filter((session) => waitsOnYou(ctx, session));
      for (const key of [...NEEDS_YOU, 'outcomes']) {
        const members = key === 'questions' ? asking
          : [...(key === 'outcomes' ? judged : byCard.get(key))].sort((a, b) => momentOf(b) - momentOf(a));
        for (const session of members) {
          if (seen.has(session.id) || !needsYou(ctx, session, cardsBy.get(session.id))) continue;
          seen.add(session.id);
          shown.push(session);
        }
      }
    } else if (filter === 'all') {
      const rank = new Map(sessions.map((session) => [session.id, urgencyOf(ctx, session, cardsBy.get(session.id))]));
      shown = [...sessions].sort((a, b) => rank.get(a.id) - rank.get(b.id)
        || (rank.get(a.id) === URGENCY.questions ? askedAt(ctx, a) - askedAt(ctx, b) : momentOf(b) - momentOf(a)));
    } else if (filter === 'questions') {
      shown = asking;
    } else if (filter === 'recurring') {
      shown = tasks;
    } else {
      shown = [...byCard.get(filter)].sort((a, b) => momentOf(b) - momentOf(a));
    }
    setText(built.listTitle, filter === 'needs' ? 'Needs you' : filter === 'all' ? 'All sessions' : CARD_LABELS[filter]);
    if (filter === 'recurring') {
      // One row a task, every chat's, in a list of their own (taskHtml).
      built.list.dataset.view = 'tasks';
      flipMorph(built.list, tasks.length
        ? html`<ul class="so-jobs so-home__tasks" data-ds-key="tasks">${tasks.map(({ task, session }) => taskHtml(task, session, now))}</ul>`
        : html``, { items: '.so-home__task', live });
    } else {
      delete built.list.dataset.view;
      const labels = folderLabels();
      const cards = shown.map((session) => cardHtml(session, cardsBy.get(session.id) || [], labels, now));
      flipMorph(built.list, html`${cards}`, { items: '.so-home__card', live });
    }
    drawEmpty(sessions, shown);
    renderCost = performance.now() - started;
  }

  // How long the last render took. A device that needs more than a frame
  // for it has its figures land at once (figure): a count measures its
  // figure every time it starts, which is what such a device has no time for.
  let renderCost = 0;
  const FRAME = 16;

  // A figure counts from what it shows to what it is now (DS.motion.countUp);
  // the number itself is kept in data-value beside it, which is what is read
  // back - a figure halfway through its count is not the count. A figure that
  // changes again while it is still counting shows its number at once: with
  // many sessions at work the counts change faster than they can be watched,
  // and every count measures its figure again. So does every figure on a
  // device too slow to draw Home within a frame.
  function figure(node, value) {
    if (countedTo.get(node) === value) return;
    countedTo.set(node, value);
    const now = performance.now();
    if (countFor < 0) countFor = ms('--ds-dur-glide');
    const recent = now - (countedAt.get(node) ?? -Infinity) < countFor;
    const still = recent || renderCost > FRAME;
    if (!still) countedAt.set(node, now);
    M.countUp(node, value, still ? { duration: 0 } : undefined);
  }
  const countedTo = new WeakMap();
  const countedAt = new WeakMap();
  let countFor = -1;

  function setText(node, text) {
    if (node.textContent !== text) node.textContent = text;
  }

  // questionWords is the first open question of a session, in its own words
  // (REBUILD.md §5.4), from its digest: '' while it has not been read.
  function questionWords(session) {
    const digest = ctx.digestOf(session.id);
    const question = digest && digest.question;
    if (!question) return '';
    const item = Array.isArray(question.items) ? question.items.find((one) => one && String(one.text || '').trim()) : null;
    return String((item && item.text) || '').trim();
  }

  // What a card says under its number: the one fact about its sessions that
  // is worth a second glance.
  function cardSub(key, members, now) {
    if (key === 'tasks') {
      const judging = members.filter((s) => ctx.checking && ctx.checking(s)).length;
      if (judging) return judging === members.length ? CHECKING_WORDS : judging + ' checking how the turn went';
    }
    if (members.length === 1) return members[0].title;
    const newest = [...members].sort((a, b) => momentOf(b) - momentOf(a))[0];
    return 'Latest: ' + newest.title;
  }

  // The chip under the title says how live the numbers are, in words, and
  // the numbers are dimmed while they are not (DS .ds-stale): a count that is
  // a minute old and drawn as if it were current is the one thing this page
  // must not do.
  function drawConnection(now) {
    const line = connectionLine(ctx.connection(), ctx.reachable(), now);
    built.conn.dataset.status = line.kind;
    morph(built.conn, connectionChip(line));
    const stale = line.kind !== 'live' && line.kind !== 'polling';
    setClass(built.numbers, 'ds-stale', stale);
    if (stale) built.numbers.setAttribute('aria-busy', 'true');
    else built.numbers.removeAttribute('aria-busy');
    host.toggleAttribute('data-stale', stale);
    // While it is not live the chip counts the seconds, so "updated 40 s ago"
    // is never a quarter of a minute behind.
    if (line.kind === 'live') stopConnTimer();
    else if (!connTimer) connTimer = setInterval(() => { if (built && !host.hidden) drawConnection(Date.now()); }, CONN_EVERY);
  }

  function stopConnTimer() {
    if (connTimer) { clearInterval(connTimer); connTimer = null; }
  }

  /* ----------------------------------------------------------- the cards */

  // The folder a card works in, by the name the sidebar gives its folder -
  // Admin's name for one of its Folders, else the directory's own name,
  // widened only as far as it takes to tell two of them apart.
  function folderLabels() {
    const labels = new Map();
    for (const folder of foldersOf(ctx.sessions(), undefined, folderNames())) labels.set(folder.key, folder.label);
    return labels;
  }

  // One session is one card, keyed by its id, so a patch keeps its node: a
  // node taken out and put back restarts its animation, and the ring of a
  // working session that starts its turn again every second is a page that
  // looks broken.
  //
  // The card is two buttons side by side - its title, which opens the
  // session and whose hit area DS stretches over the whole card, and Answer
  // (or Jobs, for a chat with work in the background, which opens the chat
  // on its background jobs) - and never one button with another inside it,
  // which a screen reader flattens into one.
  function cardHtml(session, cards, labels, now) {
    const asking = cards.includes('questions');
    const live = LIVE_STATES.has(session.state);
    const act = ctx.activityOf(session);
    const digest = ctx.digestOf(session.id);
    const done = cards.includes('done');
    const unread = cards.includes('finished');
    // The hourglass of background work, and of a verdict being read; the
    // verdict's own mark once it is in - the sidebar's corner, larger.
    const outcome = live && ctx.outcomeOf ? ctx.outcomeOf(session) : null;
    const judging = !!outcome && outcome.phase === 'pending';
    const tasks = live && !!act && act.state === 'tasks';
    const busy = live && !!act && act.state === 'busy';
    // A chat its account's limit stopped: the sidebar's red mark, first.
    const limit = live && !busy && !asking ? limitOf(digest) : null;
    const verdict = outcomeMark(outcome);
    // Work handed to subagents or a recurring task goes on: their mark, not
    // the done check. A recurring task's always, as in the sidebar
    // (session.js rowHtml): only the limit goes before it.
    const rest = !busy && !asking && !tasks && !judging ? restsOn(ctx, session, act) : '';
    const badge = limit ? 'limited' : recurringOf(session) ? 'recurring' : rest || (tasks || judging ? 'tasks' : verdict);
    const ring = asking ? 'waiting' : busy ? 'busy' : '';
    let mark = agentMarkHtml(session.harness, 24);
    if (done) mark = mark.replace('class="so-agent', 'class="so-agent so-agent--quiet');

    const folder = labels.get(folderKeyOf(session)) || '';
    const at = act && Number(act.since) && live ? Number(act.since) : momentOf(session);
    const meta = [folder, agoWords(at, now)].filter(Boolean).join(' · ');

    let line = '';
    if (cards.includes('unstarted')) line = session.draft_preview || '';
    else if (digest && digest.summary) line = digest.summary;
    else if (digest && digest.phase === 'pending') line = '…';
    const offer = asking;
    const state = asking ? 'asking' : unread ? 'unread' : done ? 'done' : '';

    return html`<div class="ds-card ds-card--interactive so-home__card" data-ds-key="${session.id}" data-id="${session.id}" data-state="${state}">
      <div class="so-home__card-head">
        <span class="so-mark"${ring ? html` data-ring="${ring}"` : ''}>${raw(mark)}${
          badge ? html`<span class="so-mark__badge" data-kind="${badge}">${raw(outcomeIconHtml(badge, 16))}</span>` : ''}</span>
        <span class="so-home__card-text">
          <button class="ds-card__action so-home__card-title" type="button" data-action="open">${session.title}</button>
          <span class="so-home__card-status">${stateChip(session, cards, act, outcome, judging, now, limit)}<span class="ds-meta so-home__card-meta">${meta}</span></span>
        </span>
        <button class="ds-btn ds-btn--tonal so-home__answer" type="button" data-action="answer"${offer ? '' : ' hidden'}>Answer</button>
        <button class="ds-btn ds-btn--tonal so-home__jobs" type="button" data-action="jobs" aria-label="Show the background jobs" data-tip="What runs in the background"${tasks && !offer ? '' : ' hidden'}>Jobs</button>
      </div>
      <p class="so-home__card-summary"${digest && digest.phase === 'pending' ? ' data-state="pending"' : ''}${line ? '' : ' hidden'}>${line}</p>
      ${verdictHtml(judging ? null : outcome)}
    </div>`;
  }

  /* ----------------------------------------------------- the recurring tasks */

  // One live recurring task is one row, keyed by its id (the chat's fold
  // over the composer draws the same .so-job row): its title, which opens
  // the task's dialog; the chat it posts to, which opens the chat, and how
  // often it runs; its last update; how it stands; and its buttons. Every
  // control is a button of its own - none inside another - and each says
  // what it does to which task.
  function taskHtml(task, session, now) {
    const standing = taskStanding(task, now);
    const kind = task.run ? 'running' : task.state === 'paused' ? 'paused' : 'active';
    const chat = session.title || 'Untitled chat';
    const every = task.every ? task.every.charAt(0).toUpperCase() + task.every.slice(1) : '';
    const post = task.last_post && postLine(task.last_post.text);
    const ago = post ? agoWords(task.last_post.at, now) : '';
    const busy = taskBusy.get(task.id) || '';
    const lead = standing.tone === 'running'
      ? html`<span class="ds-spinner ds-status__spinner" aria-hidden="true"></span>`
      : raw(icon(kind === 'paused' ? 'pause' : 'clock', 16));
    // Run now waits while a run goes on and while the task is paused: it
    // stays where it is, and its tip says why.
    const runWhy = task.run ? 'A run is going on' : kind === 'paused' ? 'Resume the task first' : '';
    const toggle = kind === 'paused' ? 'resume' : task.state === 'active' ? 'pause' : '';
    return html`<li class="so-job so-home__task" data-ds-key="${task.id}" data-task="${task.id}" data-chat="${session.id}" data-state="${kind}">
      <span class="so-job__icon" aria-hidden="true">${raw(icon(RECURRING_ICON, 18))}</span>
      <span class="so-job__main">
        <span class="so-job__name"><button class="ds-link-btn so-home__task-title" type="button" data-action="task" aria-haspopup="dialog" aria-label="${'Show the recurring task ' + task.title}">${task.title}</button></span>
        <span class="so-home__task-facts"><span class="so-home__task-in">In </span><button class="ds-link-btn ds-link-btn--quiet so-home__task-chat" type="button" data-action="task-chat" aria-label="${'Open the chat ' + chat}">${chat}</button>${every ? html`<span> · ${every}</span>` : ''}</span>
        <span class="so-home__task-post"${post ? '' : ' data-state="none"'}>${post
          ? html`<span class="so-home__task-said">${post}</span><span class="so-home__task-ago">${' · ' + ago}</span>`
          : 'No update yet'}${task.quiet
          ? html`<span class="ds-tag ds-tone-neutral so-home__task-quiet" data-tip="Its updates reach you without waking the chat’s agent">${raw(icon('bellOff', 14))}Quiet<span class="ds-sr">: its updates reach you without waking the chat’s agent</span></span>`
          : ''}</span>
      </span>
      <span class="so-job__state so-home__task-state"><span class="${'ds-status ds-sm' + toneClass(standing.tone) + ' so-home__task-chip'}">${lead}<span>${standing.words}</span></span></span>
      <span class="so-home__task-actions">
        <button class="ds-btn ds-btn--tonal ds-sm so-home__task-run" type="button" data-action="task-run" data-ds-key="run"${
          busy === 'run' ? html` aria-busy="true"` : ''}${runWhy ? html` aria-disabled="true" data-tip="${runWhy}"` : ''} aria-label="${'Run ' + task.title + ' now'}">${raw(icon('play', 16))}<span>Run now</span></button>${
        toggle ? html`<button class="${'ds-btn ds-sm so-home__task-toggle' + (toggle === 'resume' ? ' ds-btn--tonal' : '')}" type="button" data-action="${'task-' + toggle}" data-ds-key="toggle"${
          busy === toggle ? html` aria-busy="true"` : ''} aria-label="${(toggle === 'resume' ? 'Resume ' : 'Pause ') + task.title}">${raw(icon(toggle === 'resume' ? 'play' : 'pause', 16))}<span>${toggle === 'resume' ? 'Resume' : 'Pause'}</span></button>` : ''}
      </span>
    </li>`;
  }

  // verdictHtml is the block under a card's summary that says why its turn
  // was judged so, and what it left open: the reason, then each open task.
  function verdictHtml(outcome) {
    const kind = outcomeMark(outcome);
    const todos = kind === 'partial' && Array.isArray(outcome.todos) ? outcome.todos : [];
    const reason = !kind ? '' : kind === 'error' ? outcomeLine(outcome) : (outcome.reason || '');
    if (!reason && !todos.length) return '';
    return html`<div class="so-home__verdict" data-kind="${kind}">${
      reason ? html`<p class="so-home__reason">${reason}</p>` : ''}${
      todos.length ? html`<ul class="so-home__todos">${todos.map((todo) => html`<li>${todo}</li>`)}</ul>` : ''}</div>`;
  }

  // The state of a card as a DS status chip: always an icon and the words,
  // the words being the card it is counted in, said the way the sidebar says
  // it. The colour is the chip's for what the state asks of the person: amber
  // for a question, green for work that finished, the spinner for work that
  // goes on.
  function stateChip(session, cards, act, outcome, judging, now, limit) {
    if (limit) return html`<span class="ds-status ds-tone-error so-home__chip">${raw(icon(LIMIT_ICON, 16))}<span>${limitLine(limit, now)}</span></span>`;
    const said = stateWords(session, cards, act, now);
    let tone = '';
    // A session counted in none of the cards below is one that is there,
    // running and quiet - a Shell, mostly: its own mark, not "info".
    let glyph = session.harness === 'shell' ? 'shell' : 'activity';
    if (cards.includes('questions')) {
      tone = 'warning';
      glyph = 'waiting';
    } else if (restShown(session, cards, act, judging)) {
      const rest = restsOn(ctx, session, act);
      const running = rest === 'subagents' ? subagentsOf(session).running.length : recurringOf(session).running;
      tone = running ? 'running' : '';
      glyph = rest === 'subagents' ? SUBAGENTS_ICON : RECURRING_ICON;
    } else if (cards.includes('done')) glyph = 'archive';
    else if (cards.includes('running') || cards.includes('tasks') || judging) tone = 'running';
    else if (outcome && outcome.phase === 'ready' && OUTCOME_ICON[outcome.kind]
      && (cards.includes('finished') || cards.includes('ready'))) {
      tone = OUTCOME_TONE[outcome.kind] || '';
      glyph = OUTCOME_ICON[outcome.kind];
    } else if (cards.includes('finished')) { tone = 'ok'; glyph = 'checkCircle'; }
    else if (cards.includes('stopped')) { tone = session.state === 'failed' ? 'error' : ''; glyph = session.state === 'failed' ? 'alertCircle' : 'ban'; }
    else if (cards.includes('ready')) glyph = 'compose';
    else if (cards.includes('unstarted')) glyph = Number(session.start_at) ? 'clock' : 'pencil';
    if (!said) return '';
    const lead = tone === 'running'
      ? html`<span class="ds-spinner ds-status__spinner" aria-hidden="true"></span>`
      : raw(icon(glyph, 16));
    return html`<span class="${'ds-status' + toneClass(tone) + ' so-home__chip'}">${lead}<span>${said}</span></span>`;
  }

  // restShown is whether a card says its chat's subagents or recurring
  // task: the chat is at rest (no question, no turn, no verdict being read,
  // no background work of the agent's own) and they work on.
  function restShown(session, cards, act, judging) {
    if (judging || cards.includes('questions') || cards.includes('stopped')) return false;
    return !!restsOn(ctx, session, act);
  }

  // The state of a card in words: the card it is counted in, said the way
  // the sidebar says it, and what it was filed as when that is not the
  // ordinary.
  function stateWords(session, cards, act, now) {
    const words = ctx.words;
    // What nobody has read: an update of a recurring task, which goes on,
    // or a turn that finished.
    const digest = ctx.digestOf ? ctx.digestOf(session.id) : null;
    const news = digest && (digest.update || digest.post) ? 'Update' : 'Finished';
    // Filed done while a subagent of its works on: both.
    if (cards.includes('done')) return restShown(session, cards, act, false) ? 'Done · ' + restLine(restsOn(ctx, session, act), session, now) : 'Done';
    let said = '';
    if (cards.includes('stopped')) {
      // Not running, and what it finished before it stopped is unread.
      said = words.state[session.state] || '';
      if (cards.includes('finished')) said = said ? said + ' · ' + news : news;
    } else if (cards.includes('questions')) said = words.activity.waiting;
    else if (cards.includes('running')) said = words.activity.busy;
    else if (restShown(session, cards, act, false)) {
      said = (cards.includes('finished') ? news + ' · ' : '') + restLine(restsOn(ctx, session, act), session, now);
    } else if (cards.includes('tasks')) {
      // The sidebar's words for the same.
      said = act && act.state === 'idle' ? (act.unread ? news + ' · ' : '') + CHECKING_WORDS
        : words.activity.tasks;
    } else if (cards.includes('finished')) said = news;
    else if (cards.includes('ready')) said = words.activity.idle;
    else if (cards.includes('unstarted')) {
      const at = Number(session.start_at) || 0;
      said = at ? 'Starts ' + new Date(at).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }) : 'Not started';
    }
    else said = words.state[session.state] || '';
    // How the turn left the work, once that is known.
    const outcome = ctx.outcomeOf ? ctx.outcomeOf(session) : null;
    if (outcome && outcome.phase === 'ready' && OUTCOME_WORDS[outcome.kind]
      && (cards.includes('finished') || cards.includes('ready'))
      && !(outcome.kind === 'complete' && restShown(session, cards, act, false))) {
      const todos = Array.isArray(outcome.todos) ? outcome.todos.length : 0;
      said = (cards.includes('finished') ? news + ' · ' : '') + OUTCOME_WORDS[outcome.kind]
        + (outcome.kind === 'partial' && todos ? ': ' + todos + ' open' : '');
    }
    if (cards.includes('review')) said = said ? said + ' · Review pending' : 'Review pending';
    else if (cards.includes('pending')) said = said ? said + ' · Pending' : 'Pending';
    return said;
  }

  // What stands where the list would (DS empty state): the one thing to do
  // on an empty machine, or a plain sentence for a filter with nothing in it.
  function drawEmpty(sessions, shown) {
    const empty = built.empty;
    if (shown.length) { empty.hidden = true; return; }
    let markup;
    if (!sessions.length && ctx.loading()) {
      markup = html`<div class="ds-loading" role="status"><span class="ds-loader ds-sm" aria-hidden="true"></span>Loading…</div>`;
    } else if (!sessions.length && !ctx.reachable()) {
      markup = html`<div class="ds-empty"><span class="ds-empty__disc" aria-hidden="true">${raw(icon('wifiOff', 24))}</span>
        <p class="ds-empty__title">No connection</p>
        <p class="ds-empty__text">The sessions show up here again as soon as there is signal.</p></div>`;
    } else if (!sessions.length) {
      markup = html`<div class="ds-empty"><span class="ds-empty__disc" aria-hidden="true">${raw(icon('apps', 24))}</span>
        <p class="ds-empty__title">No sessions yet</p>
        <p class="ds-empty__text">Start one and it shows up here, and in the list.</p>
        <button class="ds-btn ds-btn--tonal" type="button" data-action="new">New session</button></div>`;
    } else if (filter === 'recurring') {
      markup = html`<div class="ds-empty so-home__tasks-empty"><span class="ds-empty__disc" aria-hidden="true">${raw(icon(RECURRING_ICON, 24))}</span>
        <p class="ds-empty__title">No recurring tasks</p>
        <p class="ds-empty__text">An agent makes one when you ask it to check on something periodically.</p></div>`;
    } else {
      markup = html`<div class="ds-empty"><span class="ds-empty__disc" aria-hidden="true">${raw(icon(filter === 'needs' ? 'checkCircle' : 'filter', 24))}</span>
        <p class="ds-empty__title">${filter === 'needs' ? 'Nothing needs you right now.' : 'Nothing here right now.'}</p></div>`;
    }
    morph(empty, markup);
    if (empty.hidden) {
      // A filter or live update left nothing: the cards have faded out in
      // place through the flip, and the empty state fades in without a rise.
      empty.hidden = false;
      M.enter(empty, 'fade');
    }
  }

  // countOf is how many sessions a tile's filter holds now.
  function countOf(key) {
    if (key === 'questions') return questionQueue(ctx).length;
    if (key === 'recurring') return recurringTasks(ctx.sessions(), swapTask).length;
    return ctx.sessions().filter((session) => cardsOf(ctx, session).includes(key)).length;
  }

  return {
    show() {
      if (!built) built = build();
      // Coming back to Home from a session is a new visit: it opens at its
      // head, where a question that came meanwhile is, rather than where the
      // list was scrolled to last time, and a tile's filter that has nothing
      // left in it is "Needs you" again rather than a list that says
      // nothing is here. Within a visit both stay as they were put.
      if (host.hidden) {
        if (filter !== 'needs' && filter !== 'all' && !countOf(filter)) filter = 'needs';
        host.hidden = false;
        host.scrollTop = 0;
      }
      if (!timer) timer = setInterval(render, REDRAW_EVERY);
      render();
    },
    hide() {
      host.hidden = true;
      if (timer) { clearInterval(timer); timer = null; }
      stopConnTimer();
    },
    shown: () => !host.hidden,
    render,
  };
}
