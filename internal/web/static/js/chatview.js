// The chat view: an agent session drawn by the page itself (REBUILD.md §7.1).
//
// It takes the stage where a terminal stands for a Shell: the conversation
// above, the dock below - the connection and the agent's own state when they
// are not what they should be, the task list while a turn works through one,
// and the composer.
//
// The conversation is the chat's journal folded the server's way
// (chatfold.js), kept current by its stream (chatstream.js). Every entry of
// the timeline - a message, a question, a line between them - is an element
// of its own that is patched with morph() only when its markup changed, and
// inside it every part is keyed (data-ds-key): a delta re-renders the one
// message it belongs to, an earlier part keeps its element, and nothing that
// turns ever starts turning again. Rendering is gathered into one frame,
// however many events arrive in it.
//
// Nothing on screen claims to be current when it may not be: while the stream
// is not live the conversation is dimmed and the dock says why, and what the
// person sends meanwhile is on screen as "Not sent yet" until it is, then as
// "Sent" until the journal has it.

import { api, alertDialog, openDialog, promptDialog, toast, errorMessage, fmtTokens, clientKey, CONNECTION_GRACE } from './api.js';
import { DS, M, html, morph, raw, icon, ms } from './ui.js';
import { connectionSaidElsewhere, retryConnection } from './net.js';
import { agentMarkHtml } from './logos.js';
import * as harnesses from './harnesses.js';
import * as accounts from './accounts.js';
import { drawAccount, chooseAccount, holdForAccount } from './accountpicker.js';
import { newChat, apply, applyLive, busy, currentTodo, seenClient, compact, fill, touchPart, askWithdrawn, openAsks } from './chatfold.js';
import { ChatStream, POLL_EVERY } from './chatstream.js';
import { loadChat, saveChat } from './chatcache.js';
import {
  assistantMessage, userMessage, lineHtml, askCard, answerLine, todoList, todoItems, renewsIn, seconds, outboxState,
  backgroundJobs, jobsList, jobDetail, subagentItems, subagentsFold, jobsFold, scheduledFold, clock, infoButton, tickLive,
  peerMessage,
  socratesMessage,
} from './chatparts.js';
import { mountComposer } from './composer.js';
import { taskDialog } from './tasks.js';
import { wheelHooks } from './wheel.js';
import { chatOutbox, pendingFor, pendingAnswer, pendingModel, failedItem, queueAnswer, keptSent, forgetSent } from './chatoutbox.js';
import { forgetAskDraft } from './askdialog.js';
import { record, recPhase } from './dictate.js';
import { typeHere } from './keyboard.js';
import { speak, stopSpeaking, setDictationSource } from './voice.js';
import { lightbox } from './lightbox.js';
import { chatImages } from './md.js';

// How many chats keep their fold in memory, so that going back to one does
// not replay its whole journal.
const KEEP = 8;
// How long a chat drawn from what was kept may wait for its stream before
// the view says it is showing what was kept: a stream that catches up in a
// blink is not worth a line that flashes.
const CATCHUP_QUIET = 400;
// How long after the last event the events of a chat are written to the
// device (chatcache.js); leaving the chat or the page writes them at once.
const SAVE_AFTER = 1500;
// How close to the bottom counts as "at the end", where new content follows.
const STICK = 64;
// How often a running turn is drawn again for its times to move on.
const TICK_MS = 5000;
// How often the live line's watches move.
const LIVE_TICK_MS = 1000;
// What moves as an entry is drawn again: the wheels of a running answer's
// live line roll (wheel.js), and the live line fades in when the answer
// starts to run and out when it stops.
const ENTRY_MOTION = {
  onInsert(node) {
    if (node.classList.contains('so-live')) M.enter(node, 'fade');
    else wheelHooks.onInsert(node);
  },
  onRemove(node) {
    if (node.classList.contains('so-live')) return M.leave(node, '', { then: 'keep' });
    return wheelHooks.onRemove(node);
  },
};

// How long a Stop may go unanswered before the dock says the agent has not
// stopped yet; the host starts it again after 30 s (AGENT-HOST.md §6).
const STOP_SLOW = 5000;
const STOP_RESTART = 30000;

// What the person said to the chat that it shows as theirs until the journal
// has it: a message, and a slash command. A change of model shows in the
// composer, an answer on its question's card.
const SAID = new Set(['message', 'command']);

// A chat opened is drawn from its end: its last FIRST_ENTRIES entries at
// once, the ones before them EARLIER_ENTRIES at a time while nothing else
// happens, so a long chat is there to read before all of it is.
const FIRST_ENTRIES = 20;
const EARLIER_ENTRIES = 40;

// How many answers from the end of a chat have the groups they hold back
// (a workflow's agents, a subagent's calls) asked for once the chat is
// read: a group is drawn open, so it is what is opened next.
const PREFETCH_ANSWERS = 3;

// The names a usage window goes by, for the chat's "i".
const WINDOW_WORDS = { five_hour: '5-hour limit', weekly: 'Weekly limit' };

// limitsOf is a chat's usage windows, the shorter first, whichever the agent
// happened to report first.
function limitsOf(chat) {
  const rank = (name) => { const i = Object.keys(WINDOW_WORDS).indexOf(name); return i < 0 ? 99 : i; };
  return Object.entries(chat.rateLimits).sort(([a], [b]) => rank(a) - rank(b) || (a < b ? -1 : a > b ? 1 : 0));
}

// How long the dock says that something asked for did not happen, unless it
// is closed first. Data cadence, not motion.
const NOTE_MS = 10000;

const two = (n) => String(n).padStart(2, '0');

// localInput is a moment as a datetime-local field spells it: this browser's
// local time, to the minute.
function localInput(at) {
  const d = new Date(at);
  return d.getFullYear() + '-' + two(d.getMonth() + 1) + '-' + two(d.getDate())
    + 'T' + two(d.getHours()) + ':' + two(d.getMinutes());
}

// inWords is a distance in time the way a person says it: "in 2 h 15 min".
function inWords(ms) {
  if (ms < 60000) return 'in ' + Math.max(1, Math.ceil(ms / 1000)) + '\u00a0s';
  const minutes = Math.round(ms / 60000);
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  const rest = minutes % 60;
  if (days > 0) return 'in ' + days + '\u00a0d' + (hours ? ' ' + hours + '\u00a0h' : '');
  if (hours > 0) return 'in ' + hours + '\u00a0h' + (rest ? ' ' + rest + '\u00a0min' : '');
  return 'in ' + rest + '\u00a0min';
}

// The note of "Keep planning" is kept in this browser while it is written,
// so a reload, another chat or a closed tab loses none of it; it goes once
// it is sent.
function planNoteKey(askId) { return 'socrates.plannote.' + askId; }
function readPlanNote(askId) {
  try { return localStorage.getItem(planNoteKey(askId)) || ''; } catch { return ''; }
}
function writePlanNote(askId, text) {
  try {
    if (text) localStorage.setItem(planNoteKey(askId), text); else localStorage.removeItem(planNoteKey(askId));
  } catch { /* full or private */ }
}

/**
 * mountChat makes the chat view in `ctx.host` (#chat).
 *
 * `ctx`:
 *   status()           the stream's state moved (for the page's stale marks)
 *   openAsk(id, askId) open the question dialog at one ask of this chat
 *   questions(id, n)   chat `id` on screen has n questions waiting for an
 *                      answer ('' and 0: no chat on screen)
 *   toastRoom(px)      the room the snackbars need at the bottom of the
 *                      app while the chat shows (0 when it does not)
 */
// TASK_ENDED_SHOWN is how long a recurring task that ended stays in its
// chat's fold.
const TASK_ENDED_SHOWN = 3 * 24 * 3600 * 1000;
// SUB_ENDED_SHOWN is how long a subagent that ended stays in the fold of the
// chat that started it.
const SUB_ENDED_SHOWN = 3600 * 1000;

export function mountChat(ctx) {
  const host = ctx.host;
  const chats = new Map();
  let session = null;
  let chat = null;
  let stream = null;
  let composer = null;
  let frame = 0;
  // Whether the conversation follows its end as it grows. Only the person
  // unsticks it, by moving up (scroll, wheel, keys); moving back down to
  // within STICK of the end sticks it again.
  let stuck = true;
  // A finger is on the conversation: nothing scrolls it to its end under the
  // finger, whatever the stream draws meanwhile.
  let held = false;
  // "Latest" was pressed and the conversation is gliding to its end
  // (jumpToEnd), with the timers that say when the glide is over.
  let jumping = false;
  let jumpIdle = null;
  let jumpCeiling = null;
  // Where the conversation was scrolled to at the last scroll event, or by
  // this view itself.
  let lastTop = 0;
  let synced = false;
  // The chat on screen was drawn from what was kept - in memory, or on the
  // device (chatcache.js) - and its stream has not caught up yet: what it
  // shows may be old, and the view says so. shownAt is when it was put on
  // the stage.
  let catchingUp = false;
  let shownAt = 0;
  let catchupTimer = null;
  // The last seq the server has (its hello), which a first replay counts
  // up to.
  let target = 0;
  // A chat's events as its stream brought them, kept with its fold, which
  // is what the device keeps of it; and whether they changed since.
  const frames = new WeakMap();
  const framesOf = (one) => {
    if (!frames.has(one)) frames.set(one, { list: [], dirty: false });
    return frames.get(one);
  };
  let saveTimer = null;
  // A chat being read from the device, before its stream may start.
  let loadingId = '';
  let lostAt = 0;
  let staleTimer = null;
  // The parts opened or closed by hand, by key; everything else is drawn in
  // its own default (a reasoning part shut, a group open).
  const open = new Map();
  // The expandable texts drawn (foldTexts), each with its controller.
  const foldedTexts = new Map();
  let openRev = 0;
  // The chat whose background jobs dialog is to open once it is read
  // (openJobs).
  let jobsWanted = '';
  // The markup of every timeline entry at its revision, and the element it
  // is drawn into, by the entry's key.
  const renders = new Map();
  const drawn = new Map();
  const askWatchers = new Map();
  // Where the timeline on screen starts (FIRST_ENTRIES): -1 until the chat
  // shown is first drawn, 0 once all of it is.
  let drawFrom = -1;
  let earlier = 0;
  // What a part sent light left out (chatfold.js fill), asked for when it
  // is drawn opened, hovered or about to be opened: 'loading' or 'failed',
  // by chat and part.
  const asked = new Map();
  // What this browser sent that the server took and the journal does not
  // show yet: kept on screen as "Sent" so a message never blinks out between
  // its answer and its event. Keyed by client_id. A message's copy is kept
  // on the device too (chatoutbox.js keptSent), so a reload before its event
  // came does not lose it.
  const sent = new Map(keptSent());
  // The same for answers, by ask: the card says "Sending" until the journal
  // says the question is answered, rather than asking again in between.
  const sentAnswers = new Map();
  let outboxIds = new Map();
  // The answer being read out loud, by message id, and which reading is the
  // current one.
  let speakingId = '';
  let speakGen = 0;
  // Bumped by every change of the Outbox: what a card shows of this
  // browser's own answers and commands is drawn again then, and only then.
  let outboxRev = 0;
  // peersRev counts the changes to the other chats' titles and agents, which
  // a message between the agents names (view.peerChat), and peersSeen is
  // what they were.
  let peersRev = 0;
  let peersSeen = '';
  // The last row update() was handed, as JSON, and whose it was.
  let rowSeen = '';
  let rowSeenId = '';
  // A Send now on its way: the turn is being stopped.
  let interrupting = false;
  // The messages being taken back: their Withdraw is gone until the server
  // answers.
  const withdrawing = new Set();
  // The subagents being stopped, by id: their Stop is busy until their row
  // no longer runs.
  const stoppingSubs = new Set();
  // The chat a "Continue with" is being sent for, until the server answers.
  let continuing = '';
  // The asks whose answer has been seen, whose draft has been let go.
  const settledAsks = new Set();
  // The asks the agent withdrew whose draft has been let go.
  const withdrawnAsks = new Set();
  // What the person asked for that did not happen - a model refused, a Stop
  // that did not reach the agent: said in the dock, beside the composer,
  // for a while (NOTE_MS), never over Send. { text, timer } or null.
  let note = null;
  // The room the snackbars need at the bottom of the app while this view
  // shows, in px (ctx.toastRoom).
  let toastRoom = 0;

  // "Latest" is the scroller's last child and sticks to its bottom edge, so
  // it is always just above the dock, however tall the dock is.
  morph(host, html`<div class="so-chat__sub" data-ds-key="sub"><span class="so-chat__account" data-slot="account" hidden></span><div class="so-chat__limits" role="status" aria-label="Limits" hidden></div></div><div class="so-chat__scroll" data-ds-key="scroll"><div class="so-chat__log" role="log" aria-label="Conversation" aria-live="polite" aria-relevant="additions"></div><button class="ds-btn ds-btn--tonal ds-btn--icon so-chat__jump" type="button" data-action="jump" aria-label="Jump to the latest message" data-tip="Latest" hidden>${raw(icon('arrowDown', 20))}</button></div>
<div class="so-chat__dock" data-ds-key="dock"><div class="so-chat__state" role="status" aria-live="polite"></div><div class="ds-alert so-notice" role="status" hidden></div><div class="ds-alert so-ticker" hidden>${raw(icon('activity', 20))}<span class="ds-alert__text so-ticker__line" role="status" aria-live="polite"></span></div><div class="so-chat__todo" hidden></div><div class="so-chat__bg" hidden></div><div class="so-chat__schedule" hidden></div><div class="so-chat__composer"></div></div>`);
  const scroller = host.querySelector('.so-chat__scroll');
  const log = host.querySelector('.so-chat__log');
  const jump = host.querySelector('.so-chat__jump');
  const stateLine = host.querySelector('.so-chat__state');
  const subLine = host.querySelector('.so-chat__sub');
  const accountSlot = subLine.querySelector('.so-chat__account');
  const limitsSlot = subLine.querySelector('.so-chat__limits');
  // The spoken Status's one line (assist.js) and the notice with its whole
  // answer (session.js), in the dock where a terminal has them over its
  // pane.
  const noticeBox = host.querySelector('.so-notice');
  const tickerBox = host.querySelector('.so-ticker');
  const tickerLine = host.querySelector('.so-ticker__line');
  const todoSlot = host.querySelector('.so-chat__todo');
  const scheduleSlot = host.querySelector('.so-chat__schedule');
  const jobsSlot = host.querySelector('.so-chat__bg');
  const composerSlot = host.querySelector('.so-chat__composer');
  const dock = host.querySelector('.so-chat__dock');

  // The snackbars stand above the dock while a chat is shown, and above
  // "Latest" while it is: the room they need at the bottom of the app is
  // the dock's height and, with "Latest" shown, the button's height and its
  // edge with a little air (the page places them, session.js
  // placeToasts, keyboard included). Heights only, never where the dock
  // stands: a keyboard that comes or goes moves it before or after this
  // is asked, as the listeners happen to run.
  function liftToasts() {
    let room = 0;
    if (session && !host.hidden) {
      room = dock.offsetHeight;
      if (!jump.hidden) {
        const edge = scroller.getBoundingClientRect().bottom - jump.getBoundingClientRect().top;
        if (edge > 0) room += edge + parseFloat(getComputedStyle(jump).marginTop || '0');
      }
    }
    room = Math.round(room);
    if (room === toastRoom) return;
    toastRoom = room;
    if (ctx.toastRoom) ctx.toastRoom(room);
  }
  new ResizeObserver(() => liftToasts()).observe(dock);
  // The limits renew with the clock, and the line under the top bar says
  // when: it is drawn again every half minute while a chat shows.
  setInterval(() => { if (session && chat && !host.hidden) drawSub(); }, 30000);
  // While a turn runs, its running answer says how long its calls have been
  // at it and the dock whether the agent went quiet: both move with the
  // clock, so the answer is drawn again every few seconds (its cache keyed
  // by the tick) even when the agent says nothing.
  let tick = 0;
  setInterval(() => {
    if (!session || !chat || host.hidden || !chat.turn) return;
    tick += 1;
    schedule();
  }, TICK_MS);
  // The watches of the running answer's live line move every second, in
  // place: only their figures change between two drawings.
  // So do those of the agents at the foot of the chat, turn or no turn, and
  // the task at work in the pinned task list.
  setInterval(() => {
    if (!session || !chat || host.hidden) return;
    if (chat.turn) tickLive(log);
    if (!jobsSlot.hidden) tickLive(jobsSlot);
    if (!todoSlot.hidden) tickLive(todoSlot);
  }, LIVE_TICK_MS);

  // "Latest" comes and goes as the person scrolls; the snackbars move with it.
  function showJump(shown) {
    if (jump.hidden === !shown) return;
    jump.hidden = !shown;
    liftToasts();
  }

  /** sayError puts what did not happen into the dock for a while. */
  function sayError(text) {
    if (note) clearTimeout(note.timer);
    note = { text: String(text || ''), timer: setTimeout(() => { note = null; schedule(); }, NOTE_MS) };
    schedule();
  }

  function dropNote() {
    if (note) clearTimeout(note.timer);
    note = null;
  }

  // The task list pinned over the composer is for a list that is out of
  // sight: while the one in the conversation can be read, it is not said a
  // second time.
  let todoInView = false;
  let todoWatched = null;
  const todoWatch = new IntersectionObserver((entries) => {
    const entry = entries.at(-1);
    const seen = !!entry && entry.isIntersecting && entry.intersectionRatio >= 0.5;
    if (seen === todoInView) return;
    todoInView = seen;
    schedule();
  }, { root: scroller, threshold: [0, 0.5, 1] });

  /* ---------------------------------------------------------- the view */

  const view = {
    get chat() { return chat; },
    isOpen(key, fallback) { return open.has(key) ? open.get(key) : fallback; },
    // details is how the asking for what a light part left out goes, and
    // asks when nothing has (chatparts.js detailsHtml).
    details(part) {
      if (!session) return 'loading';
      const state = asked.get(session.id + '\u0000' + part.id);
      if (!state) wantDetails(part);
      return state || 'loading';
    },
    planNote: (askId) => readPlanNote(askId),
    pendingAnswer: (ask) => pendingAnswer(session.id, ask.id) || sentAnswers.get(ask.id) || null,
    failedItem: (clientId) => failedItem(clientId),
    modelLabel(model) {
      const found = session && harnesses.modelOf(session.harness, model, session.workdir);
      if (found) return found.label || found.id;
      const listed = chat && chat.info && Array.isArray(chat.info.models)
        ? chat.info.models.find((one) => one.id === model) : null;
      return listed ? (listed.label || listed.id) : harnesses.readableModel(model);
    },
    effortLabel: (effort) => harnesses.effortLabel(effort),
    // The other chats a message names (chatparts.js peerCard): their title
    // and agent as the sidebar has them now, null for one that is gone.
    peerChat: (id) => (ctx.sessionOf ? ctx.sessionOf(id) : null),
    harnessLabel: (id) => harnesses.label(id),
    modelName: (harness, model) => harnesses.modelName(harness, model),
    // The subagent this chat is (its options' "subagent"), '' for a chat
    // that is none: a message from a subagent's parent is its job here.
    subagentSelf: () => (session && session.options && session.options.subagent ? session.options.subagent.id || '' : ''),
    // What the chat was started on, for the first model line (lineHtml).
    started: () => (session ? { model: session.model || '', effort: session.effort || '' } : null),
    // where is a path as the chat's folder sees it: relative to it when it
    // is inside it - an agent names files by their whole path, which on a
    // phone is mostly the folder's own name over and over - and whole
    // otherwise.
    where(path) {
      const p = String(path || '');
      const dir = session && session.workdir ? String(session.workdir).replace(/\/+$/, '') : '';
      return dir && p.startsWith(dir + '/') ? p.slice(dir.length + 1) : p;
    },
    // imageSrc is where an image part's file is drawn from: the server reads
    // it at the path the part names (chatparts.js imageHtml).
    imageSrc: (part) => (session
      ? '/api/chats/' + encodeURIComponent(session.id) + '/parts/' + encodeURIComponent(part.id) + '/image' : ''),
    // fileSrc is where an image a message carries is drawn from: the
    // chat's attachments, by the name the upload gave it.
    fileSrc: (file) => (session && file && file.path && String(file.path).includes('/attachments/')
      ? '/api/chats/' + encodeURIComponent(session.id) + '/attachments/' + encodeURIComponent(String(file.path).split('/').pop()) : ''),
    // shownImages draws the images of files on this machine an agent's
    // text shows (md.js): the server serves one its text names.
    get shownImages() {
      return session ? chatImages(session.id) : null;
    },
    // Whether the chat goes on by itself once a limit renews (on unless
    // switched off), and whether a limit card is the chat's newest word.
    autoContinue: () => !!session && session.options?.auto_continue !== false,
    lastLimit: (entry) => lastLimit(entry),
    // renewal is when the limit that stopped a turn renews: when the agent
    // said, refusing, else the latest of the account's windows read as used
    // up (server limitRenews).
    renewal(turn) {
      const ended = (turn && turn.endedAt) || 0;
      if (turn && turn.renewsAt * 1000 > ended) return renewsIn(turn.renewsAt);
      let latest = 0;
      for (const limit of Object.values(chat.rateLimits)) if (limit.used >= 1 && limit.resetsAt > latest) latest = limit.resetsAt;
      return latest * 1000 > ended ? renewsIn(latest) : '';
    },
    // verifyAt is the page Google named for verifying the chat's account,
    // for a failure that is Google asking for it (antigravity/verify.go):
    // '' for any other failure, and once the account list no longer says so.
    verifyAt(l) {
      if (!/verify your account/i.test(String((l && l.text) || ''))) return '';
      const id = chat.account || session?.options?.account || '';
      const a = id ? accounts.byId(id) : null;
      return (a && a.verify_url) || '';
    },
    // An id the list does not have (an account deleted since) is said as
    // the journal has it.
    accountLabel: (id) => (id ? accounts.labelOf(id) || id : ''),
    // accountWho is who an account is signed in as, as the agent last said:
    // the e-mail and the plan, for the switch's "i".
    accountWho(id) {
      const a = id ? accounts.byId(id) : null;
      if (!a) return [];
      return [a.email ? 'Signed in as ' + a.email : '', a.plan ? 'Plan: ' + a.plan : ''];
    },
    // continueWith is whether a limit card offers to go on with another
    // account (chooseAccount lists those it may go on with): only under the newest limit
    // nothing has happened after, while no turn runs, for an agent with an
    // account to go to.
    continueWith(entry) {
      // One choice is the choice: while it is on its way - here, or a switch
      // from anywhere the journal already says - the button is gone, so a
      // second tap or a redraw cannot send it again.
      if (!session || chat.turn || !lastLimit(entry) || chat.pendingSwitch || continuing === session.id) return false;
      return accounts.forAgent(session.harness).some((a) => a.id !== chat.account && accounts.continuesWith(session.harness, a));
    },
  };

  // lastLimit says whether a limit card is the newest word of the chat:
  // no message, account change or other turn came after it.
  function lastLimit(entry) {
    for (let i = chat.timeline.length - 1; i >= 0; i -= 1) {
      const one = chat.timeline[i];
      if (one.key === entry.key) return true;
      if (one.type !== 'line' || one.line.kind === 'account' || one.line.kind === 'turn') return false;
    }
    return false;
  }

  // The accounts are read once a chat is shown and whenever they change, and
  // what names them (the switch lines, the limit card) is drawn again then.
  let accountsRev = 0;
  accounts.onChange(() => {
    accountsRev += 1;
    if (session) schedule();
  });

  /* ------------------------------------------------------------- render */

  function schedule() {
    if (frame) return;
    frame = requestAnimationFrame(() => {
      frame = 0;
      render();
    });
  }

  function atEnd() {
    return scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight <= STICK;
  }

  // entryMarkup is one timeline entry, from a cache keyed by what it is
  // drawn from, so that a long chat costs one string per change.
  function entryMarkup(entry) {
    let rev;
    let make;
    // Whether this browser is online is in what its own answers say ("Not
    // sent yet" or "Sending").
    const local = outboxRev + ':' + (navigator.onLine !== false);
    if (entry.type === 'message' || entry.type === 'more') {
      const message = chat.messages.get(entry.id);
      if (!message) return '';
      if (message.role === 'user') {
        if (entry.type === 'more') return '';
        // A message that waits behind a running turn can go now: Stop, and
        // the agent takes it up next.
        const waits = (message.state === 'queued' || message.state === 'pending') && !!chat.turn;
        // It can be taken back while it waits where the agent has not read
        // it: behind a running turn, or held after a limit (queued with no
        // turn). One Codex was steered with is the agent's already.
        // An answer sent as a message is not: its question counts as
        // answered, and would not be asked again.
        const withdraw = (waits || message.state === 'queued') && !message.inTurn && !message.answerTo
          && !withdrawing.has(message.id) ? { message: message.id } : null;
        rev = message.rev + ':' + waits + ':' + interrupting + ':' + !!withdraw;
        // Socrates sent it itself: shown only as far as it tells the person
        // something. Another chat's agent wrote it: a line that says so,
        // with a link to that chat, which the sidebar's list may add or
        // take away.
        if (message.socrates) {
          make = () => socratesMessage({
            key: entry.key, why: message.socrates, text: message.text, view,
            state: message.state === 'delivered' ? '' : message.state, sendNow: waits && !interrupting, withdraw,
          });
        } else if (message.sender) {
          rev += ':' + peersRev;
          make = () => peerMessage({
            key: entry.key, sender: message.sender, text: message.text, view,
            state: message.state === 'delivered' ? '' : message.state, sendNow: waits && !interrupting, withdraw,
          });
        } else if (message.answerTo) {
          // An answer to a question is a quiet line, not a message of the
          // person's: what was chosen, the rest behind its "i".
          rev += ':' + chat.askRev;
          make = () => answerLine({ key: entry.key, ask: chat.asks.get(message.answerTo) || null });
        } else {
          make = () => userMessage({
            key: entry.key, text: message.text, attachments: message.attachments,
            state: message.state === 'delivered' ? '' : message.state,
            sendNow: waits && !interrupting, withdraw, fileSrc: view.fileSrc,
          });
        }
      } else {
        // A plan part is drawn from the question it waits on, and from the
        // answer this browser has on its way to it; so is a question card
        // drawn at its call, and from this browser's draft of it as well.
        rev = message.rev + ':' + chat.askRev + ':' + peersRev + (message.state === 'streaming' ? ':' + tick : '');
        if (message.parts.some((part) => part.kind === 'plan')) rev += ':' + local;
        make = () => assistantMessage(message, view, entry.segment || 0);
      }
    } else if (entry.type === 'ask') {
      const ask = chat.asks.get(entry.id);
      if (!ask) return '';
      // An answered question needs its draft no more, wherever it was
      // answered.
      if (ask.answered && !settledAsks.has(ask.id)) {
        settledAsks.add(ask.id);
        sentAnswers.delete(ask.id);
        forgetAskDraft(ask.id);
      }
      // Nor does one the agent withdrew: it is not to be answered.
      if (askWithdrawn(ask) && !withdrawnAsks.has(ask.id)) {
        withdrawnAsks.add(ask.id);
        forgetAskDraft(ask.id);
      }
      // Only a plan is drawn where it was asked; every other question waits
      // in the questions dialog (the top bar's Questions). Its answer is a
      // line: the answer's message draws it for a question answered as a
      // message (every ask_user question), and the question itself for one
      // a call waited on, whose answer went back to that call.
      if (ask.payload && ask.payload.kind === 'plan') {
        rev = ask.rev + ':' + local;
        make = () => askCard(ask, view);
      } else if (ask.answered && ask.deliver !== 'message' && ask.delivered !== 'message') {
        rev = ask.rev + ':answered';
        make = () => answerLine({ key: entry.key, ask });
      } else return '';
    } else if (entry.line && entry.line.kind === 'turn' && entry.line.outcome === 'limited') {
      // "Renews in" moves with the clock.
      return String(lineHtml(entry, view));
    } else {
      rev = entry.rev;
      // A command line says when the agent refused what this browser sent.
      if (entry.line && entry.line.kind === 'command') rev += ':' + outboxRev;
      // A switch line says the accounts' names, which may come later, and a
      // failure the page to verify the account on (verifyAt).
      if (entry.line && (entry.line.kind === 'account' || (entry.line.kind === 'turn' && entry.line.outcome === 'failed'))) rev += ':' + accountsRev;
      make = () => lineHtml(entry, view);
    }
    const hit = renders.get(entry.key);
    if (hit && hit.rev === rev && hit.openRev === openRev) return hit.markup;
    const markup = String(make());
    renders.set(entry.key, { rev, openRev, markup });
    return markup;
  }

  // noteSent keeps what left the outbox for this chat as sent: an item that
  // went without failing reached the server, which has it once.
  function noteSent(items) {
    const now = new Map();
    for (const item of items) if (item.payload && (SAID.has(item.payload.kind) || item.payload.kind === 'answer')) now.set(item.id, item);
    for (const [id, item] of outboxIds) {
      if (now.has(id) || item.state === 'failed') continue;
      if (item.payload.kind === 'answer') sentAnswers.set(item.payload.ask, { ...item, attempts: 0, error: '' });
      else sent.set(item.payload.client_id, { payload: item.payload, at: Date.now() });
    }
    outboxIds = now;
  }

  // localEntries is what this browser sent to the chat that the journal does
  // not have yet: in the Outbox, on its way or waiting for a connection, or
  // taken by the server a moment ago.
  function localEntries() {
    for (const clientId of [...sent.keys()]) {
      if (!seenClient(chat, clientId)) continue;
      sent.delete(clientId);
      forgetSent(clientId);
    }
    const out = [];
    for (const item of pendingFor(session.id)) {
      if (!SAID.has(item.payload.kind) || seenClient(chat, item.payload.client_id)) continue;
      const state = outboxState(item);
      const failed = state === 'failed';
      out.push({
        key: 'o:' + item.payload.client_id,
        markup: String(html`${userMessage({
          key: 'o:' + item.payload.client_id, text: item.payload.text, attachments: item.payload.attachments, state,
          error: failed ? item.error : '', fileSrc: view.fileSrc,
          // Never tried for want of a connection: it can still stay unsaid.
          // One tried already may have reached the server, its answer lost.
          withdraw: state === 'local' && !item.attempts ? { outbox: item.id } : null,
        })}${failed ? html`<div class="so-msg__actions" data-ds-key="${'oa:' + item.payload.client_id}"><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="outbox-edit" data-id="${item.id}" aria-label="Edit the message" data-tip="Edit">${raw(icon('pencil', 18))}</button><button class="ds-btn ds-btn--tonal ds-btn--icon ds-sm" type="button" data-action="outbox-retry" data-id="${item.id}" aria-label="Send again" data-tip="Send again">${raw(icon('sync', 18))}</button></div>` : ''}`),
      });
    }
    // An answer of this browser's the journal does not have yet: where it
    // is, and, refused, what can be done about it.
    for (const ask of chat.asks.values()) {
      if (ask.answered || (ask.payload && ask.payload.kind === 'plan')) continue;
      const pending = view.pendingAnswer(ask);
      if (!pending) continue;
      const state = outboxState(pending);
      out.push({
        key: 'oq:' + ask.id,
        markup: String(answerLine({ key: 'oq:' + ask.id, ask, answer: pending.payload.answer, state, pending: state === 'failed' ? pending : null })),
      });
    }
    for (const [clientId, one] of sent) {
      if (one.payload.chat !== session.id) continue;
      out.push({
        key: 'o:' + clientId,
        markup: String(userMessage({ key: 'o:' + clientId, text: one.payload.text, attachments: one.payload.attachments, state: 'pending', fileSrc: view.fileSrc })),
      });
    }
    return out;
  }

  // place puts the entries into the log in order: an entry whose markup did
  // not change is not touched at all, a changed one is patched in place, and
  // only entries that came or went are inserted or removed.
  function foldTexts(root) {
    for (const el of root.querySelectorAll('.ds-expandable[data-peer-fold]')) {
      if (!foldedTexts.has(el)) foldedTexts.set(el, DS.expandable.create(el, { open: view.isOpen(el.dataset.peerFold, false) }));
    }
  }

  function unfoldTexts(root) {
    for (const el of root.querySelectorAll('.ds-expandable[data-peer-fold]')) {
      const fold = foldedTexts.get(el);
      if (fold) fold.destroy();
      foldedTexts.delete(el);
    }
  }

  function place(entries) {
    const wanted = new Set();
    let at = log.firstElementChild;
    for (const entry of entries) {
      if (!entry.markup) continue;
      wanted.add(entry.key);
      let one = drawn.get(entry.key);
      if (!one) {
        const node = document.createElement('div');
        node.className = 'so-chat__entry';
        node.dataset.dsKey = entry.key;
        one = { node, markup: '' };
        drawn.set(entry.key, one);
      }
      if (one.markup !== entry.markup) {
        unfoldTexts(one.node);
        morph(one.node, entry.markup, ENTRY_MOTION);
        foldTexts(one.node);
        one.markup = entry.markup;
        for (const field of one.node.querySelectorAll('textarea[data-plan-note]')) {
          if (!field.value) field.value = readPlanNote(field.dataset.planNote);
        }
      }
      if (one.node === at) at = at.nextElementSibling;
      else log.insertBefore(one.node, at);
    }
    for (const [key, one] of drawn) {
      if (wanted.has(key)) continue;
      unfoldTexts(one.node);
      one.node.remove();
      drawn.delete(key);
    }
  }

  function render() {
    if (!session || !chat) return;
    // Not "stuck or near the end": a finger that moves the conversation up
    // a few pixels between two updates of a streaming answer is still near
    // the end, and was put back at it at every update (measured: a drag of
    // 8 or 25 px a move never got away from the end).
    const follow = stuck && !held;
    // A line with nothing to say (a model "change" to the same model) is
    // no entry at all.
    // A chat read for the first time is drawn once its replay is through,
    // not built up before the eyes event by event.
    let timeline = synced ? chat.timeline : [];
    if (synced) {
      if (drawFrom < 0) drawFrom = Math.max(0, timeline.length - FIRST_ENTRIES);
      if (drawFrom > 0) {
        timeline = timeline.slice(drawFrom);
        drawEarlier();
      }
    }
    const entries = timeline.map((entry) => ({ key: entry.key, markup: entryMarkup(entry) })).filter((one) => one.markup);
    const local = localEntries();
    // A chat that has not started - nothing said, nothing on its way - is
    // its first message: the composer is a big field that fills the view
    // (so-chat.css [data-fresh]), and what is written in it is kept as the
    // draft until it is sent.
    const fresh = synced && !local.length && !chat.timeline.some((one) => one.type !== 'line');
    if (fresh !== host.hasAttribute('data-fresh')) {
      host.toggleAttribute('data-fresh', fresh);
      if (composer) composer.grow();
    }
    drawSchedule(fresh);
    if (fresh) {
      entries.push({ key: 'empty', markup: String(html`<div class="ds-empty so-chat__empty"><span class="ds-empty__disc" aria-hidden="true">${raw(agentMarkHtml(session.harness, 24))}</span><p class="ds-empty__title">${'What should ' + harnesses.label(session.harness) + ' do?'}</p><p class="ds-empty__text">Write the first message. It is kept as you type, and starts the chat when you send it.</p></div>`) });
    }
    if (!synced) {
      const share = target > 0 ? Math.min(100, Math.floor((chat.lastSeq / target) * 100)) : 0;
      entries.push({ key: 'loading', markup: String(html`<div class="ds-loading so-chat__loading" role="status"><span class="ds-loader ds-sm" aria-hidden="true"></span><span>Loading the conversation…</span>${
        share ? html`<span class="so-chat__loading-share">${share + '\u00a0%'}</span>` : ''
      }</div>`) });
    }
    place(entries.concat(local));
    // A drawing from the cache brings the watches back to when it was made.
    tickLive(log);
    drawSub();
    drawJobs();
    if (jobsWanted && session.id === jobsWanted && synced) {
      jobsWanted = '';
      jobsDialog(jobsSlot.querySelector('.so-foldbox > summary') || host);
    }
    drawTodo();
    drawState();
    drawQuestions();
    if (composer) composer.paint();
    if (follow) {
      scroller.scrollTop = scroller.scrollHeight;
      lastTop = scroller.scrollTop;
    }
    showJump(!atEnd());
  }

  // drawQuestions tells the page how many questions of the chat on screen
  // wait for an answer, for the top bar's Questions: every open question
  // but a plan, which its card in the chat answers.
  function drawQuestions() {
    if (ctx.questions) ctx.questions(session.id, waitingAsks());
  }

  // waitingAsks is how many questions of the chat wait for the person's
  // answer: every open question but a plan (its card answers it) and one
  // this browser's answer is on its way to (the line at the end of the
  // chat says where it is) - unless the server refused that answer.
  function waitingAsks() {
    if (!synced) return 0;
    return openAsks(chat).filter((ask) => {
      if (ask.payload && ask.payload.kind === 'plan') return false;
      const pending = view.pendingAnswer(ask);
      return !pending || outboxState(pending) === 'failed';
    }).length;
  }

  // drawEarlier draws the entries before the ones on screen, a few at a time
  // while nothing else happens, keeping what is read where it is: at the
  // end, or as far from it as it was.
  function drawEarlier() {
    if (earlier) return;
    const idle = window.requestIdleCallback || ((fn) => setTimeout(fn, 50));
    const showing = session ? session.id : '';
    earlier = idle(() => {
      earlier = 0;
      if (!session || session.id !== showing || drawFrom <= 0) return;
      const fromEnd = scroller.scrollHeight - scroller.scrollTop;
      drawFrom = Math.max(0, drawFrom - EARLIER_ENTRIES);
      render();
      if (!stuck || held) {
        scroller.scrollTop = scroller.scrollHeight - fromEnd;
        lastTop = scroller.scrollTop;
      }
    }, { timeout: 500 });
  }

  // drawAll draws the whole timeline now, for what has to find an entry.
  function drawAll() {
    if (drawFrom <= 0) return;
    drawFrom = 0;
    render();
  }

  // drawTodo pins the task list above the composer while a turn runs: the
  // newest list, when this turn wrote it or it still has work in it. A list
  // an earlier turn finished is history, and stays where it was written.
  function drawTodo() {
    let todo = busy(chat) ? currentTodo(chat) : null;
    if (todo) {
      const message = chat.messages.get(todo.messageId);
      const thisTurn = !!message && !!chat.turn.id && message.turnId === chat.turn.id;
      if (!thisTurn && todoItems(todo).every((item) => item.status === 'completed')) todo = null;
    }
    // The list as the conversation has it, watched for whether it can be
    // read where it is.
    const inline = todo ? log.querySelector('[data-ds-key="' + CSS.escape('p:' + todo.id) + '"] .so-todo') : null;
    if (inline !== todoWatched) {
      if (todoWatched) todoWatch.unobserve(todoWatched);
      todoWatched = inline;
      todoInView = false;
      if (inline) todoWatch.observe(inline);
    }
    if (todo && inline && todoInView) todo = null;
    todoSlot.hidden = !todo;
    morph(todoSlot, todo ? todoList(todo, { pinned: true, open: view.isOpen('foot:todo', false), live: true }) : '', wheelHooks);
  }

  // stale says whether what is on screen may be behind: the stream is not
  // live, and has not been for longer than a blink.
  function stale() {
    if (!session) return false;
    const status = stream ? stream.status() : 'connecting';
    // Polled, the chat is current, only slower (chatstream.js).
    return status !== 'live' && status !== 'polling' && (navigator.onLine === false || (lostAt > 0 && Date.now() - lostAt >= CONNECTION_GRACE));
  }

  // diedInTurn is an agent that exited during a turn: the conversation's
  // last line says so already ("The agent stopped during the turn", with
  // the exit behind its "i"), and the dock does not say it again - least of
  // all as "could not start".
  function diedInTurn() {
    const last = chat.timeline[chat.timeline.length - 1];
    return !!last && last.type === 'line' && last.line.kind === 'turn' && last.line.outcome === 'failed'
      && /^The agent exited during the turn: /.test(String(last.line.text || ''));
  }

  // drawState is the dock's line: the connection when it is not live, else
  // the agent when it is not well.
  function drawState() {
    const old = stale();
    // Drawn from what was kept, and the stream not through yet a moment on:
    // what is on screen is what the chat said last time, dimmed as a stale
    // one is, and the line says so.
    const kept = !old && catchingUp && Date.now() - shownAt >= CATCHUP_QUIET;
    host.toggleAttribute('data-stale', old || kept);
    // While this line says the connection, the page's bar does not say it
    // again (net.js).
    connectionSaidElsewhere(old);
    const said = note ? html`<div class="ds-alert ds-tone-error" data-ds-key="note" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${note.text}</span><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="note-close" aria-label="Dismiss" data-tip="Dismiss">${raw(icon('close', 18))}</button></div>` : '';
    let line = '';
    if (old) {
      line = navigator.onLine === false
        ? html`<div class="ds-alert ds-tone-warning" data-ds-key="offline">${raw(icon('wifiOff', 20))}<span class="ds-alert__text">Offline. The chat may be behind; what you send goes out when the connection is back.</span></div>`
        : html`<div class="ds-alert ds-tone-warning" data-ds-key="reconnecting"><span class="so-chat__spin" aria-hidden="true"><span class="ds-spinner"></span></span><span class="ds-alert__text">Reconnecting… The chat may be behind.</span><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="reconnect" aria-label="Try to connect now" data-tip="Retry">${raw(icon('sync', 18))}</button></div>`;
    } else if (stream && stream.status() === 'polling') {
      // The stream does not get through, and the chat is read by plain
      // requests meanwhile: current, only slower, and the stream is tried on.
      line = html`<div class="ds-alert" data-ds-key="polling" role="status">${raw(icon('clock', 20))}<span class="ds-alert__text">${'No live connection. The chat is updated every ' + Math.round(POLL_EVERY / 1000) + ' s.'}</span><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="reconnect" aria-label="Try to connect now" data-tip="Retry">${raw(icon('sync', 18))}</button></div>`;
    } else if (kept) {
      const when = chat.lastAt ? new Date(chat.lastAt).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }) : '';
      line = html`<div class="ds-alert" data-ds-key="catchup"><span class="so-chat__spin" aria-hidden="true"><span class="ds-spinner"></span></span><span class="ds-alert__text">${'Showing the chat as this device last saw it' + (when ? ' (' + when + ')' : '') + '. Loading what is new…'}</span></div>`;
    } else if (session.workdir_missing && !chat.turn) {
      // A restore brings the chats back, not the code they worked on
      // (REBUILD §6.2): the conversation stays readable, and the agent can
      // go on once it is told where the folder is on this machine.
      line = html`<div class="ds-alert ds-tone-warning" data-ds-key="workdir">${raw(icon('alert', 20))}<span class="ds-alert__text">This chat's folder is not on this machine.</span><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm so-info" type="button" data-action="info" aria-label="The missing folder" data-tip="${session.workdir}">${raw(icon('info', 18))}</button><button class="ds-btn ds-sm" type="button" data-action="point-folder">Point to folder</button></div>`;
    } else if (chat.process === 'failed' && !chat.turn && !diedInTurn()) {
      line = html`<div class="ds-alert ds-tone-error" data-ds-key="failed">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">The agent could not start. Send a message to try again.</span><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm so-info" type="button" data-action="info" aria-label="Why it did not start" data-tip="${chat.processDetail || 'No detail was given.'}">${raw(icon('info', 18))}</button></div>`;
    } else if (chat.turn && stopSlow(chat.turn)) {
      // A Stop the agent has not acted on yet: the host ends the agent and
      // starts it again when it has not by then.
      const by = clock(chat.turn.stopAskedAt + STOP_RESTART, true);
      line = html`<div class="ds-alert ds-tone-warning" data-ds-key="stopping"><span class="so-chat__spin" aria-hidden="true"><span class="ds-spinner"></span></span><span class="ds-alert__text">${'Stopping… The agent has not stopped yet. If it has not by ' + by + ', it is ended and started again.'}</span></div>`;
    } else if (chat.turn && chat.turn.quietSince) {
      // The host's watch: nothing from the agent for minutes while it waits
      // on nobody. It may be stuck; Stop is the way out, and works even when
      // the agent does not listen.
      const since = chat.turn.quietSince;
      const quiet = seconds(Math.max(0, Date.now() - since)).replace(/ \d+\u00a0s$/, '');
      const about = ['Started ' + clock(chat.turn.startedAt, true), 'Last sign of life ' + clock(since, true),
        session.harness === 'claude' ? 'A turn quiet for 30 min is stopped by itself.' : '',
        'Stop ends the turn; an agent that does not stop within 30 s is ended and started again on the same conversation.'];
      line = html`<div class="ds-alert ds-tone-warning" data-ds-key="quiet" role="status">${raw(icon('clock', 20))}<span class="ds-alert__text">${'Nothing from the agent since ' + clock(since) + (quiet ? ' (' + quiet + ')' : '') + '. It may be stuck.'}</span>${infoButton(about, 'About the quiet agent')}<button class="ds-btn ds-sm" type="button" data-action="stop-turn"${interrupting ? html` aria-busy="true"` : ''}>${raw(icon('stop', 16))}<span>Stop</span></button></div>`;
    } else if (chat.process === 'starting') {
      line = html`<div class="ds-alert" data-ds-key="starting"><span class="so-chat__spin" aria-hidden="true"><span class="ds-spinner"></span></span><span class="ds-alert__text">Starting the agent…</span></div>`;
    } else if (session.options && session.options.task) {
      // A run of a recurring task (tasks.go): Socrates started it, nobody
      // has to answer here, and the task is a press away.
      const run = session.options.task;
      const parent = ctx.sessionOf ? (ctx.sessionOf(taskParent(run.id)) || null) : null;
      line = html`<div class="ds-alert" data-ds-key="taskrun" role="status">${raw(icon('repeat', 20))}<span class="ds-alert__text">${'Run ' + run.run + ' of a recurring task, started by Socrates. What it finds goes to ' + (parent ? '“' + parent.title + '”' : 'the chat that made the task') + '.'}</span><button class="ds-btn ds-sm" type="button" data-action="task" data-task="${run.id}">Open the task</button></div>`;
    } else if (session.options && session.options.subagent) {
      // A subagent (subagents.go): the agent of another chat started it,
      // nobody has to answer here, and what it ends its turn with goes back
      // to that agent.
      const sub = session.options.subagent;
      const parent = ctx.sessionOf ? (ctx.sessionOf(sub.parent) || null) : null;
      line = html`<div class="ds-alert" data-ds-key="subagent" role="status">${raw(icon('bot', 20))}<span class="ds-alert__text">${'Subagent “' + session.title + '”, started by the agent of ' + (parent ? '“' + parent.title + '”' : 'a chat that is gone') + '. Its final answer goes back to that agent as its report.'}</span>${
        parent ? html`<a class="ds-btn ds-sm" href="${'#' + parent.id}">Open that chat</a>` : ''
      }</div>`;
    }
    // The questions that wait for the person stand above the composer for
    // as long as they wait: a question is never in the conversation, so
    // this is where the eye finds it, beside the top bar's Questions.
    const waiting = waitingAsks();
    const asking = waiting ? html`<div class="ds-alert ds-tone-warning so-chat__asking" data-ds-key="asking" role="status">${raw(icon('chatDots', 20))}<span class="ds-alert__text">${waiting === 1 ? 'A question waits for your answer.' : waiting + ' questions wait for your answer.'}</span><button class="ds-btn ds-btn--filled ds-sm" type="button" data-action="questions-open">Answer</button></div>` : '';
    morph(stateLine, html`${said}${line}${asking}`);
  }

  // taskParent is the chat that made a recurring task, by the rows' lists
  // of their tasks; '' when no row has it.
  function taskParent(taskId) {
    const all = ctx.sessions ? ctx.sessions() : [];
    const found = all.find((row) => (row.recurring || []).some((t) => t.id === taskId));
    return found ? found.id : '';
  }

  // limitWindows is the chat's account's usage windows - 5-hour and weekly
  // - as { label, used (0-100), resetsAt (ms) }: what the dashboard last read
  // of the account, else what the agent itself reported in this chat.
  function limitWindows(account) {
    const out = [];
    for (const w of (account && account.limits) || []) {
      if (w.label !== '5h' && w.label !== '7d') continue;
      out.push({ label: w.label, used: Number(w.used_percent) || 0, resetsAt: w.resets_at ? new Date(w.resets_at).getTime() || 0 : 0 });
    }
    if (out.length) return out;
    const names = { five_hour: '5h', weekly: '7d' };
    for (const [name, limit] of limitsOf(chat)) {
      out.push({ label: names[name] || name, used: (Number(limit.used) || 0) * 100, resetsAt: (Number(limit.resetsAt) || 0) * 1000 });
    }
    return out;
  }

  // drawSub is the line under the top bar: the account the chat runs on -
  // the picker, when its agent has accounts to choose between
  // (accountpicker.js) - and how much of each of its limits is used and
  // when each renews.
  function drawSub() {
    const now = Date.now();
    // A chat whose account was deleted has no limits to show until it has
    // another one.
    const removed = !!session.options?.account_removed;
    const accountId = removed ? '' : chat.account || session.options?.account || '';
    const account = accountId ? accounts.byId(accountId) : null;
    const windows = removed ? [] : limitWindows(account);
    const limits = windows.map((w) => {
      const used = Math.max(0, Math.min(100, Math.round(w.resetsAt && w.resetsAt <= now ? 0 : w.used)));
      const left = w.resetsAt > now ? harnesses.untilReset({ resets_at: w.resetsAt }, now) : '';
      const when = w.resetsAt > now ? new Date(w.resetsAt).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }) : '';
      const tip = w.label + ': ' + used + '% used' + (when ? ' · resets ' + when + ' (in ' + left + ')' : '');
      return html`<div class="so-chat__limit" data-tip="${tip}" aria-label="${tip}"${used >= 100 ? html` data-full` : used >= 80 ? html` data-high` : ''}><span class="so-chat__limit-name">${w.label}</span><div class="ds-progress ds-progress--flat so-chat__limit-bar" style="${'--ds-progress: ' + used / 100}"><div class="ds-progress__track" role="progressbar" aria-label="${w.label + ' used'}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${used}"><div class="ds-progress__bar"></div></div></div><span class="so-chat__limit-value">${used + '%'}</span>${
        left ? html`<span class="so-chat__limit-reset">${'resets in ' + left}</span>` : ''
      }</div>`;
    });
    const shown = drawAccount(accountSlot, { session, chat, error: sayError });
    limitsSlot.hidden = !limits.length;
    morph(limitsSlot, limits.length ? html`${limits}` : '');
    subLine.hidden = !shown && !limits.length;
  }

  // drawJobs is what runs in the background, at the foot of the chat over
  // the composer, where the eye is while it waits: three folds built alike
  // (chatparts.js footFold), each for one kind of work, whichever keeps it -
  // the subagents (the agent's own, its workflows, and those it started on
  // any agent through Socrates: one card each), the other background jobs (a
  // shell, a monitor, what the agent only counts), and what will start work
  // by itself later (the agent's wakeups and cron jobs, and the recurring
  // tasks it handed to Socrates) - each one quiet line of what it is doing
  // until it is opened, then its cards or its rows. Nothing while nothing
  // runs.
  function drawJobs() {
    const { jobs, others } = backgroundJobs(chat);
    const rest = jobs.filter((job) => !job.kind);
    const schedules = chat.schedules || [];
    // A task that ended stays in the fold for three days, to be read.
    const recurring = ((session && session.recurring) || []).filter((t) => t.state === 'active' || t.state === 'paused' || t.run
      || !t.ended_at || Date.now() - t.ended_at < TASK_ENDED_SHOWN);
    const items = subagentsNow();
    for (const id of stoppingSubs) if (!items.some((item) => item.source === 'socrates' && item.id === id && item.state === 'running')) stoppingSubs.delete(id);
    jobsSlot.hidden = !rest.length && !others && !items.length && !schedules.length && !recurring.length;
    if (jobsSlot.hidden) { morph(jobsSlot, ''); return; }
    const now = Date.now();
    const helpers = items.length ? subagentsFold(items, { open: view.isOpen('foot:subagents', false), now, stopping: stoppingAny() }) : '';
    const background = rest.length || others ? jobsFold(rest, others, { open: view.isOpen('foot:jobs', false), now }) : '';
    const scheduled = schedules.length || recurring.length
      ? scheduledFold(schedules, recurring, { open: view.isOpen('foot:scheduled', false), now }) : '';
    morph(jobsSlot, html`${helpers}${background}${scheduled}`, wheelHooks);
  }

  // subagentsNow is every subagent of the chat on screen, whichever started
  // it (chatparts.js subagentItems): one that ended stays for an hour.
  function subagentsNow() {
    if (!chat) return [];
    return subagentItems(chat, (session && session.subagents) || [], {
      shownFor: SUB_ENDED_SHOWN, harness: session ? session.harness : '', digestOf: ctx.digestOf || null,
      harnessLabel: view.harnessLabel, modelName: view.modelName,
    });
  }

  // stoppingAny is the ids asked to stop, of the agent's own jobs and of
  // the subagents started through Socrates.
  function stoppingAny() {
    return new Set([...stoppingJobs, ...stoppingSubs]);
  }

  // drawSchedule is the scheduled start of a chat that has not started: a
  // time at which the server sends the first message as it stands then, by
  // itself. Drawn again only when the time itself changed, so a field being
  // edited is never written over.
  let scheduleDrawn = null;
  function drawSchedule(fresh) {
    scheduleSlot.hidden = !fresh;
    if (!fresh) { scheduleDrawn = null; return; }
    const at = Number(session.start_at) || 0;
    const key = session.id + ':' + at;
    if (scheduleDrawn === key) return;
    scheduleDrawn = key;
    const fid = 'start-at-' + session.id;
    const now = Date.now();
    const said = at > now
      ? 'Sends the message above by itself ' + inWords(at - now) + ' (' + new Date(at).toLocaleString([], { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' }) + ').'
      : 'Optional: pick a time, and the message above is sent then by itself.';
    morph(scheduleSlot, html`<div class="ds-field so-schedule"><label class="ds-field__label" for="${fid}">${raw(icon('clock', 16))}<span>Start automatically</span></label><div class="ds-field__row"><input class="ds-input so-schedule__at" type="datetime-local" id="${fid}" value="${at ? localInput(at) : ''}" min="${localInput(now)}" aria-describedby="${fid + '-hint'}" data-schedule><button class="ds-btn ds-btn--text ds-sm" type="button" data-action="schedule-clear"${at ? '' : html` hidden`}>Clear</button></div><small class="ds-field__hint" id="${fid + '-hint'}">${said}</small></div>`);
  }

  // setStartAt saves the scheduled start (0: none). One save is on its way
  // at a time, and only the time asked for last is sent after it: iOS's
  // wheels say "change" at every step they turn through, and saves that
  // overlapped could land in any order - the wheels at 14:25 and the chat
  // saved, and said, for 14:22. An answer with a newer time already waiting
  // behind it is not drawn either: the next one is.
  let startSaving = false;
  let startWanted = null;
  async function setStartAt(at) {
    if (!session) return;
    startWanted = { id: session.id, at };
    if (startSaving) return;
    startSaving = true;
    try {
      while (startWanted) {
        const { id, at: next } = startWanted;
        startWanted = null;
        try {
          const data = await api('/api/chats/' + encodeURIComponent(id) + '/start_at', { method: 'PUT', body: { start_at: next } });
          if (startWanted) continue;
          if (data && data.session && session && session.id === id) session = data.session;
          scheduleDrawn = null;
          schedule();
        } catch (err) {
          if (startWanted) continue;
          scheduleDrawn = null;
          schedule();
          sayError('The start time could not be saved: ' + errorMessage(err));
        }
      }
    } finally {
      startSaving = false;
    }
  }

  // The time iOS puts into an empty field the moment its picker opens - now,
  // to the minute - before a wheel has been turned. It is no time anybody
  // chose, so it is not an error to say "has to be in the future" about:
  // it is left alone, and put back to what was saved if the picker closes on
  // it. Any other time that is not in the future is said at once.
  let startPrefill = '';
  const wasEmpty = new WeakSet();
  const nowMinute = (at) => Math.abs(at - Date.now()) < 2 * 60000;
  scheduleSlot.addEventListener('focusin', (event) => {
    const field = event.target.closest('[data-schedule]');
    if (field && !field.value) wasEmpty.add(field);
  });
  scheduleSlot.addEventListener('focusout', (event) => {
    const field = event.target.closest('[data-schedule]');
    if (!field) return;
    wasEmpty.delete(field);
    const at = field.value ? new Date(field.value).getTime() : 0;
    if (!field.value || at > Date.now()) return;
    // The picker closed on the time it opened with, or on one that has
    // gone by meanwhile: the field shows what is saved again.
    if (field.value !== startPrefill) sayError('The start time has to be in the future.');
    startPrefill = '';
    // Set by hand: a redraw changes no value attribute here, so it would
    // leave the live value standing.
    const saved = session ? Number(session.start_at) || 0 : 0;
    field.value = saved ? localInput(saved) : '';
    scheduleDrawn = null;
    schedule();
  });

  scheduleSlot.addEventListener('change', (event) => {
    const field = event.target.closest('[data-schedule]');
    if (!field) return;
    const at = field.value ? new Date(field.value).getTime() : 0;
    if (wasEmpty.has(field) && field.value) {
      wasEmpty.delete(field);
      startPrefill = nowMinute(at) && !(at > Date.now()) ? field.value : '';
    }
    if (field.value && !(at > Date.now())) {
      if (field.value === startPrefill) return;
      sayError('The start time has to be in the future.');
      scheduleDrawn = null;
      schedule();
      return;
    }
    setStartAt(at || 0);
  });

  // sendNow stops the running turn, so the messages waiting behind it go to
  // the agent at once (the owner's choice: the same for every agent).
  function sendNow() { return stopTurn('The message could not be sent now: '); }

  // withdraw takes back a message that waits for the agent. The agent may
  // have taken it up meanwhile - Claude Code takes queued messages up at its
  // next tool call - and then it stays, and the snackbar says so.
  async function withdraw(messageId) {
    if (!session || !messageId || withdrawing.has(messageId)) return;
    withdrawing.add(messageId);
    schedule();
    let gone = false;
    try {
      const answer = await api('/api/chats/' + encodeURIComponent(session.id) + '/messages/' + encodeURIComponent(messageId) + '/withdraw',
        { method: 'POST', body: { client_id: clientKey() } });
      if (answer && answer.queued) toast('The message is taken back if the agent has not read it yet.');
      else if (answer && !answer.withdrawn) toast('Too late: the agent has read this message already.');
      // Taken back: Withdraw stays away, also while the stream has not
      // brought the message's new state yet.
      gone = !!(answer && answer.withdrawn);
    } catch (err) {
      toast('The message could not be taken back: ' + errorMessage(err), 'error');
    } finally {
      if (!gone) withdrawing.delete(messageId);
      schedule();
    }
  }

  // stopTurn interrupts the running turn; failed says what did not happen.
  async function stopTurn(failed = 'The agent could not be stopped: ') {
    if (!session || interrupting) return;
    const id = session.id;
    interrupting = true;
    schedule();
    try {
      await api('/api/chats/' + encodeURIComponent(id) + '/interrupt', { method: 'POST', body: { client_id: clientKey() } });
    } catch (err) {
      sayError(failed + errorMessage(err));
    } finally {
      interrupting = false;
      schedule();
    }
  }

  // stopSlow is whether the turn was asked to stop a while ago and still
  // runs.
  function stopSlow(turn) {
    return !!turn.stopAskedAt && Date.now() - turn.stopAskedAt >= STOP_SLOW;
  }

  // stopJob stops one background job by the task id its part names; the
  // agent says its end as it says any other.
  // The jobs asked to stop, by task id: their button says so until they
  // end.
  const stoppingJobs = new Set();
  async function stopJob(button, task) {
    if (!session || !task || stoppingJobs.has(task)) return;
    stoppingJobs.add(task);
    button.setAttribute('aria-busy', 'true');
    try {
      const answer = await api('/api/chats/' + encodeURIComponent(session.id) + '/tasks/' + encodeURIComponent(task) + '/stop',
        { method: 'POST', body: { client_id: clientKey() } });
      toast(answer && answer.idle ? 'Nothing runs any more.' : 'The job is being stopped.');
    } catch (err) {
      stoppingJobs.delete(task);
      button.removeAttribute('aria-busy');
      toast('The job could not be stopped: ' + errorMessage(err), 'error');
    }
  }

  // stopSubagent stops one of the subagents this chat's agent started
  // (subagents.go): its agent hears of it by a message. Its Stop says it is
  // on its way until the row no longer runs (stoppingSubs).
  async function stopSubagent(button, id) {
    if (!session || !id || stoppingSubs.has(id)) return;
    stoppingSubs.add(id);
    button.setAttribute('aria-busy', 'true');
    try {
      await api('/api/subagents/' + encodeURIComponent(id) + '/stop', { method: 'POST', body: {} });
      toast('The subagent was stopped.');
    } catch (err) {
      stoppingSubs.delete(id);
      button.removeAttribute('aria-busy');
      toast('The subagent could not be stopped: ' + errorMessage(err), 'error');
    }
  }

  // jobsDialog says what runs in the background - a card a subagent or
  // workflow, a row any other job - and keeps saying it while it is open:
  // the times go on, and a job that ends leaves. A card or a row opens its
  // job: what it is and what it has said so far, live, with the way back to
  // the list and to its place in the chat. A job that ends while it is open
  // stays open, saying how it ended. `first` opens on that job (an agent's
  // card at the foot of the chat).
  function jobsDialog(opener, first = '') {
    const body = document.createElement('div');
    body.className = 'so-jobs__body';
    let picked = first;
    const draw = () => {
      if (!chat) return;
      const listed = backgroundJobs(chat);
      const part = picked ? chat.parts.get(picked) : null;
      if (picked && !part) picked = '';
      morph(body, part
        // A subagent at work inside the turn is no background job, and
        // still runs: its card in the fold says so too.
        ? jobDetail(part, view, {
          running: listed.jobs.some((job) => job.id === picked) || subagentsNow().some((item) => item.id === picked && item.state === 'running'),
          stopping: stoppingJobs,
        })
        : jobsList(listed, { items: subagentsNow(), stopping: stoppingAny() }), wheelHooks);
    };
    const pick = (id) => {
      const was = picked;
      picked = id;
      draw();
      const focus = picked ? body.querySelector('.so-jobd__name') : body.querySelector('[data-job="' + CSS.escape(was) + '"]');
      if (focus) focus.focus({ preventScroll: true });
      body.scrollTop = 0;
    };
    body.addEventListener('click', (event) => {
      const row = event.target.closest('[data-job]');
      if (row) { pick(row.dataset.job); return; }
      if (event.target.closest('[data-job-back]')) { pick(''); return; }
      const stop = event.target.closest('[data-job-stop]');
      if (stop) { stopJob(stop, stop.dataset.jobStop); return; }
      // A subagent started through Socrates: Stop, or its card, which
      // opens its chat in place of the dialog.
      const subStop = event.target.closest('[data-action="subagent-stop"]');
      if (subStop) { stopSubagent(subStop, subStop.dataset.subagent || ''); draw(); return; }
      if (event.target.closest('[data-sub-open]')) { DS.overlay.close(dialog); return; }
      const reveal = event.target.closest('[data-job-reveal]');
      if (reveal) {
        const id = reveal.dataset.jobReveal;
        dialog.answer(true);
        DS.overlay.close(dialog);
        shown.then(() => revealPart(id));
        return;
      }
      // A fold inside the job opens and shuts as it does in the chat: the
      // open state is the view's, which the next draw keeps.
      const summary = event.target.closest('summary');
      const details = summary && summary.parentElement;
      if (details && details.dataset.openKey) {
        event.preventDefault();
        toggle(details.dataset.openKey, details.open);
        draw();
        return;
      }
      const again = event.target.closest('[data-action="details-retry"]');
      if (again) { retryDetails(again.dataset.part || ''); draw(); return; }
      const copyBtn = event.target.closest('[data-action="copy-code"]');
      if (copyBtn) {
        const code = copyBtn.closest('.so-code')?.querySelector('code');
        if (code) copy(code.textContent, 'The code could not be copied.');
      }
    });
    draw();
    const close = document.createElement('button');
    close.className = 'ds-btn ds-btn--text';
    close.type = 'button';
    close.dataset.dsClose = '';
    // Opened on a job (a row or a card at the foot), the focus starts on
    // its name, as when it is picked from the list; else on Close.
    const named = picked ? body.querySelector('.so-jobd__name') : null;
    if (named) named.autofocus = true;
    else close.autofocus = true;
    close.textContent = 'Close';
    const { dialog, shown } = openDialog({ title: 'Background jobs', field: body, actions: [close], opener });
    dialog.classList.add('so-jobs-dialog');
    const timer = setInterval(draw, 1000);
    shown.then(() => clearInterval(timer));
  }

  // revealPart scrolls the chat to one part, opening the folds it is in -
  // its turn's work and the calls around it - and marks it for a moment.
  function revealPart(id, tries = 0) {
    if (!chat || !chat.parts.has(id)) return;
    // A part inside one sent light is drawn once that one is filled in: it
    // is asked for, and the part revealed when it is there (for a few
    // seconds at most).
    let waits = false;
    for (let part = chat.parts.get(chat.parts.get(id).parentId); part; part = part.parentId ? chat.parts.get(part.parentId) : null) {
      if (part.lite || part.held) { wantDetails(part); waits = true; }
    }
    if (waits && tries < 25) {
      const chatId = session ? session.id : '';
      setTimeout(() => { if (session && session.id === chatId) revealPart(id, tries + 1); }, 200);
      return;
    }
    drawAll();
    const keys = [];
    for (let part = chat.parts.get(id); part; part = part.parentId ? chat.parts.get(part.parentId) : null) {
      if (part.id !== id) keys.push('p:' + part.id);
      if (!part.parentId && part.messageId) {
        keys.push('w:' + part.messageId);
        for (let n = 2; n <= 12; n += 1) keys.push('w:' + part.messageId + '#' + n);
      }
    }
    const tried = keys.filter((key) => !view.isOpen(key, false));
    for (const key of tried) open.set(key, true);
    openRev += 1;
    render();
    const target = log.querySelector('[data-ds-key="p:' + CSS.escape(id) + '"]');
    // A fold opened in vain - another piece of the same answer - is shut
    // again.
    const needed = new Set();
    for (let n = target ? target.parentElement : null; n && n !== log; n = n.parentElement) {
      if (n.dataset && n.dataset.openKey) needed.add(n.dataset.openKey);
    }
    const spare = tried.filter((key) => !needed.has(key));
    if (spare.length) {
      for (const key of spare) open.delete(key);
      openRev += 1;
      render();
    }
    const found = log.querySelector('[data-ds-key="p:' + CSS.escape(id) + '"]');
    if (!found) return;
    stuck = false;
    found.scrollIntoView({ block: 'center', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    // An animation, not a class: the next draw would take a class away. Its
    // ring is the focus ring's colour, its time and curve DS's.
    if (!matchMedia('(prefers-reduced-motion: reduce)').matches && found.animate) {
      const ease = getComputedStyle(found).getPropertyValue('--ds-ease-out').trim() || 'ease-out';
      found.animate([
        { outline: '2px solid var(--ds-primary)', outlineOffset: '2px' },
        { outline: '2px solid transparent', outlineOffset: '2px' },
      ], { duration: ms('--ds-dur-glide') * 3, easing: ease });
    }
  }

  // usageFacts is the chat's usage for its "i", as named facts ([label,
  // value], the rows Info has): the context it holds, what it has cost,
  // every usage window with when it renews, how long the last turn took
  // (when that is worth a number), the program and the conversation.
  function usageFacts() {
    if (!chat) return [];
    const facts = [];
    const u = chat.usage || {};
    if (u.context && u.window) {
      facts.push(['Context', fmtTokens(u.context) + ' of ' + fmtTokens(u.window)
        + ' (' + Math.round((u.context / u.window) * 100) + '%)']);
    }
    if (chat.cost) facts.push(['Cost so far', '$' + chat.cost.toFixed(4)]);
    for (const [name, limit] of limitsOf(chat)) {
      const renew = renewsIn(limit.resetsAt);
      facts.push([WINDOW_WORDS[name] || name, Math.round(limit.used * 100) + '% used'
        + (renew ? ' · renews in ' + renew : '')]);
    }
    const took = chat.lastTurn && chat.lastTurn.endedAt && chat.lastTurn.startedAt
      ? seconds(chat.lastTurn.endedAt - chat.lastTurn.startedAt) : '';
    if (took) facts.push(['Last turn', took]);
    if (chat.info && chat.info.version) facts.push(['Program', harnesses.label(session.harness) + ' ' + chat.info.version]);
    if (chat.conversation) facts.push(['Conversation', chat.conversation]);
    return facts;
  }

  /* ----------------------------------------------------------- the details */

  // wantDetails asks for what a light part left out (GET
  // /api/chats/{id}/parts/{part}) unless it is on its way, and folds it in
  // when it comes; a failure is said in the part, with a way to ask again.
  function wantDetails(part) {
    if (!session || !(part.lite || part.held)) return;
    const chatId = session.id;
    const key = chatId + '\u0000' + part.id;
    if (asked.has(key)) return;
    asked.set(key, 'loading');
    api('/api/chats/' + encodeURIComponent(chatId) + '/parts/' + encodeURIComponent(part.id), { attempts: 2, timeout: 20000 })
      .then((data) => {
        asked.delete(key);
        const one = chats.get(chatId);
        if (one) fill(one, data);
      })
      .catch(() => {
        asked.set(key, 'failed');
        const one = chats.get(chatId);
        const now = one && one.parts.get(part.id);
        if (now) touchPart(one, now);
      })
      .finally(() => { if (session && session.id === chatId) schedule(); });
  }

  // retryDetails asks again for a part whose asking failed.
  function retryDetails(id) {
    const part = chat ? chat.parts.get(id) : null;
    if (!session || !part) return;
    asked.delete(session.id + '\u0000' + id);
    touchPart(chat, part);
    wantDetails(part);
  }

  // prefetch asks, while nothing else happens, for the groups the last
  // answers hold back: they are drawn open when their answer's work is.
  function prefetch() {
    const chatId = session ? session.id : '';
    const idle = window.requestIdleCallback || ((fn) => setTimeout(fn, 200));
    idle(() => {
      if (!session || session.id !== chatId || !chat) return;
      let answers = 0;
      for (let i = chat.timeline.length - 1; i >= 0 && answers < PREFETCH_ANSWERS; i -= 1) {
        const entry = chat.timeline[i];
        const message = entry.type === 'message' ? chat.messages.get(entry.id) : null;
        if (!message || message.role !== 'assistant') continue;
        answers += 1;
        for (const part of message.parts) if (part.held) wantDetails(part);
      }
    });
  }

  // A part about to be opened - hovered, or touched - is asked for before
  // the tap is through.
  const warm = (event) => {
    const summary = event.target.closest && event.target.closest('summary');
    const key = summary && summary.parentElement ? summary.parentElement.dataset.openKey || '' : '';
    if (!chat || !key.startsWith('p:')) return;
    const part = chat.parts.get(key.slice(2));
    if (part) wantDetails(part);
  };

  /* ------------------------------------------------------------ the stream */

  // persist writes the chat on screen's events to the device, now or a
  // little later.
  function persist(now) {
    clearTimeout(saveTimer);
    saveTimer = null;
    if (!session || !chat) return;
    const kept = framesOf(chat);
    if (!kept.dirty) return;
    if (!now) { saveTimer = setTimeout(() => persist(true), SAVE_AFTER); return; }
    kept.dirty = false;
    // What the device keeps is what the chat needs, not every copy a part
    // was journaled in: the list is compacted as it is written, by the
    // server's rules, and kept compacted in memory too.
    kept.list = compact(kept.list);
    saveChat(session.id, kept.list.slice());
  }

  // take folds one event into a chat, and keeps it with it when it was new.
  function take(one, f) {
    const before = one.lastSeq;
    const changed = apply(one, f);
    if (one.lastSeq > before) {
      const kept = framesOf(one);
      kept.list.push(f);
      kept.dirty = true;
    }
    return changed;
  }

  // forgetFold starts the chat on screen again from nothing, for a server
  // whose journal is shorter than what this browser holds - a restore - so
  // that it is read again from its beginning.
  function forgetFold() {
    chat = newChat();
    chats.set(session.id, chat);
    renders.clear();
    for (const one of drawn.values()) one.node.remove();
    drawn.clear();
    synced = false;
    catchingUp = false;
    stuck = true;
    drawFrom = -1;
  }

  function onFrame(f) {
    switch (f.t) {
      case 'hello':
        target = Number(f.last_seq) || 0;
        // A journal shorter than what this browser holds (a restore), or a
        // history the server holds compacted past it (a snapshot,
        // chatsnapshot.go): what it holds may be what the server no longer
        // has, so it is read again from the beginning.
        if (target < chat.lastSeq || (chat.lastSeq > 0 && chat.lastSeq < (Number(f.base) || 0))) {
          forgetFold();
          framesOf(chat).dirty = true;
          persist(true);
          if (stream) stream.reconnect(0);
        }
        schedule();
        break;
      case 'ev':
        if (take(chat, f)) schedule();
        persist(false);
        if (f.type === 'ask' || f.type === 'ask.answered' || f.type === 'ask.delivered' || f.type === 'ask.closed') tellAsk(f.ask_id);
        // A switch, or a limit, changes what the accounts' list says: the
        // account now in use (perhaps one made since the list was read),
        // and which ones have room left. A replay of old events does not.
        // A failure may be Google asking for the account to be verified,
        // which the list then says with its page (verifyAt).
        if (synced && (f.type === 'account.switched' || (f.type === 'turn.ended' && (f.outcome === 'limited' || f.outcome === 'failed')))) {
          accounts.load().catch(() => {});
        }
        break;
      case 'delta':
        if (applyLive(chat, f)) schedule();
        break;
      case 'synced': {
        // The replay is compacted (agent.Compact): the events it left out
        // at its end are moot, and the chat holds everything up to its seq.
        if (Number(f.seq) > chat.lastSeq) chat.lastSeq = Number(f.seq);
        prefetch();
        const first = !synced;
        synced = true;
        catchingUp = false;
        if (first) stuck = true;
        persist(true);
        schedule();
        break;
      }
      default:
        break;
    }
  }

  function onStatus(status) {
    const current = status === 'live' || status === 'polling';
    if (current) lostAt = 0;
    else if (!lostAt) lostAt = Date.now();
    clearTimeout(staleTimer);
    if (!current) {
      staleTimer = setTimeout(() => { schedule(); ctx.status(); }, CONNECTION_GRACE + 50);
    }
    schedule();
    ctx.status();
  }

  function tellAsk(askId) {
    const ask = chat.asks.get(askId);
    const listeners = askWatchers.get(askId);
    if (ask && listeners) for (const listener of [...listeners]) listener(ask);
  }

  /* ------------------------------------------------------------- actions */

  // toggle opens or shuts one part. The open state is the view's own, so a
  // re-render in the middle of a stream can never take the person's tap back.
  function toggle(key, fallback) {
    open.set(key, !view.isOpen(key, fallback));
    openRev += 1;
    render();
  }

  // A plan's note is kept at every keystroke, and written back into its
  // field whenever the field is drawn anew.
  host.addEventListener('input', (event) => {
    const field = event.target.closest('[data-plan-note]');
    if (field) writePlanNote(field.dataset.planNote, field.value);
  });
  // Enter in a plan's note is Send back, as everywhere a message is
  // written; Shift+Enter is a new line.
  host.addEventListener('keydown', (event) => {
    if (event.key !== 'Enter' || event.shiftKey || event.isComposing) return;
    const field = event.target.closest('[data-plan-note]');
    if (!field) return;
    event.preventDefault();
    host.querySelector('[data-action="plan-send"][data-ask="' + CSS.escape(field.dataset.planNote) + '"]')?.click();
  });

  // A message's text shut to its first lines (chatparts.js peerLine) is
  // DS's expandable text, whose toggle and state the module writes: it is
  // made when its entry is drawn and let go before the entry is drawn anew
  // or goes (the page runs no DS.init that would watch for it). The person
  // opened or shut it: it stays so when the message is drawn anew. Its
  // toggle redraws itself, so nothing is drawn now.
  log.addEventListener('ds:change', (event) => {
    const fold = event.target instanceof Element ? event.target.dataset.peerFold : '';
    if (fold && event.detail) open.set(fold, !!event.detail.open);
  });

  log.addEventListener('pointerover', warm);
  log.addEventListener('pointerdown', warm);
  log.addEventListener('focusin', warm);

  host.addEventListener('click', (event) => {
    if (!session) return;
    const summary = event.target.closest('summary');
    const details = summary && summary.parentElement;
    // The folds of the conversation, and those over the composer (the
    // agents at work, the pinned task list), shut until opened.
    if (details && details.dataset.openKey && (log.contains(details) || dock.contains(details))) {
      event.preventDefault();
      toggle(details.dataset.openKey, details.open);
      return;
    }
    // A link to a Markdown file of the chat's folder opens beside the chat
    // (ctx.docLink, docside.js) rather than in a tab that cannot show it.
    const link = event.target.closest('a[href]');
    if (link && log.contains(link) && ctx.docLink && event.button === 0
      && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) {
      if (ctx.docLink(link.getAttribute('href'), session, link)) {
        event.preventDefault();
        return;
      }
    }
    const target = event.target.closest('[data-action]');
    if (!target || !host.contains(target)) return;
    switch (target.dataset.action) {
      case 'image': {
        // Every image of the conversation, in its order, from this one.
        const all = [...log.querySelectorAll('[data-action="image"]')];
        lightbox(all.map((one) => ({ src: one.dataset.src, name: one.dataset.name })), Math.max(0, all.indexOf(target)), target);
        break;
      }
      case 'copy-code': {
        const code = target.closest('.so-code')?.querySelector('code');
        if (!code) return;
        copy(code.textContent, 'The code could not be copied.');
        break;
      }
      case 'use-next':
        if (composer) composer.insert(target.dataset.text || '');
            break;
      case 'speak-answer':
        speakAnswer(target);
        break;
      case 'copy-answer': {
        const message = chat.messages.get(target.dataset.message);
        if (!message) return;
        copy(answerText(message), 'The answer could not be copied.');
        break;
      }
      case 'jobs':
        jobsDialog(target);
        break;
      case 'job':
        jobsDialog(target, target.dataset.job || '');
        break;
      case 'task':
        if (target.dataset.task) taskDialog(target.dataset.task, target);
        break;
      case 'subagent-stop':
        stopSubagent(target, target.dataset.subagent || '');
        break;
      case 'job-stop':
        stopJob(target, target.dataset.jobStop || '');
        break;
      case 'send-now':
        sendNow();
        break;
      case 'withdraw':
        withdraw(target.dataset.message || '');
        break;
      case 'stop-turn':
        stopTurn();
        break;
      case 'schedule-clear':
        setStartAt(0);
        break;
      case 'note-close':
        dropNote();
        drawState();
        break;
      case 'reconnect':
        retryConnection();
        break;
      case 'info': {
        event.preventDefault();
        // Named facts are rows, as Info's are; any other line a line.
        let said = null;
        try { said = target.dataset.facts ? JSON.parse(target.dataset.facts) : null; } catch { said = null; }
        const lines = said ? said.filter((one) => !Array.isArray(one)) : String(target.dataset.tip || '').split('\n');
        const facts = said ? said.filter((one) => Array.isArray(one)) : [];
        alertDialog({ title: target.getAttribute('aria-label') || 'Details', lines, facts, confirmLabel: 'Close', opener: target });
        break;
      }
      case 'ask-open':
      case 'questions-open':
        ctx.openAsk(session.id, target.dataset.ask || '');
        break;
      case 'plan-approve':
        queueAnswer(session.id, target.dataset.ask, { decision: 'approve' });
        break;
      case 'plan-note':
        open.set('note:' + target.dataset.part, true);
        openRev += 1;
        render();
        // Keep planning was asked for by a tap: its note takes the keyboard.
        typeHere(host.querySelector('[data-plan-note="' + CSS.escape(target.dataset.ask) + '"]'));
        break;
      case 'plan-dictate': {
        // The note's own microphone, as every other field of the chat has:
        // the words go after what is written.
        if (recPhase() !== 'idle') break;
        M.busy(target, () => record({ opener: target })).then((words) => {
          const field = host.querySelector('#' + CSS.escape(target.dataset.target));
          if (!words || !field) return;
          field.value = field.value ? field.value.replace(/\s*$/, ' ') + words : words;
          field.dispatchEvent(new Event('input', { bubbles: true }));
        });
        break;
      }
      case 'plan-send': {
        const field = host.querySelector('[data-plan-note="' + CSS.escape(target.dataset.ask) + '"]');
        queueAnswer(session.id, target.dataset.ask, { decision: 'keep_planning', note: field ? field.value.trim() : '' });
        writePlanNote(target.dataset.ask, '');
        break;
      }
      case 'outbox-retry':
        chatOutbox().retry(target.dataset.id);
        break;
      case 'outbox-drop':
        chatOutbox().drop(target.dataset.id);
        break;
      case 'outbox-edit': {
        const item = chatOutbox().items.find((one) => one.id === target.dataset.id);
        if (!item) return;
        chatOutbox().drop(item.id);
        if (composer) composer.insert(item.payload.text || '');
        break;
      }
      case 'point-folder':
        pointFolder(target);
        break;
      case 'continue-with':
        chooseAccount(target, { harness: session.harness, current: chat.account, pick: (id) => continueWith(target, id) });
        break;
      case 'details-retry':
        retryDetails(target.dataset.part || '');
        render();
        break;
      case 'jump':
        jumpToEnd();
        break;
      default:
        break;
    }
  });

  // A conversation read at its end stays at its end when it gets shorter:
  // a phone's keyboard coming up, the dock growing, a turn of the screen;
  // and when its end moves down: the room kept for a message that stays
  // (session.js placeToasts). What the browser scrolls by itself while the
  // height changes is not the person scrolling away from the end.
  //
  // Which way it moved is what counts: up, by however little, is the person
  // reading back, and lets go of the end; down to within STICK of the end
  // takes it again. A conversation that got shorter under an end it was
  // read at moves up as well, onto the new end: that is not the person.
  let scrollerHeight = 0;
  scroller.addEventListener('scroll', () => {
    const top = scroller.scrollTop;
    const was = lastTop;
    lastTop = top;
    if (scroller.clientHeight !== scrollerHeight) return;
    // A jump to the end is under way: its glide is not the person reading
    // back, whatever a frame of it reads.
    if (jumping) { showJump(!atEnd()); return; }
    const atBottom = scroller.scrollHeight - top - scroller.clientHeight <= 1;
    if (top < was - 1 && !atBottom) stuck = false;
    else if (top > was) stuck = stuck || atEnd();
    showJump(!atEnd());
  }, { passive: true });
  scroller.addEventListener('wheel', (event) => {
    if (event.deltaY < 0) { stuck = false; endJump(false); }
  }, { passive: true });
  scroller.addEventListener('keydown', (event) => {
    if (event.target.closest('input, textarea, select, [contenteditable]')) return;
    if (['ArrowUp', 'PageUp', 'Home'].includes(event.key)) { stuck = false; endJump(false); }
  });
  scroller.addEventListener('touchstart', () => { held = true; endJump(false); }, { passive: true });
  // The finger is lifted: a conversation it left at its end follows it from
  // here. scrollend is there too because a touch whose element the stream
  // replaced ends on that element, out of the document, and never bubbles.
  const letGo = () => {
    if (!held) return;
    held = false;
    if (stuck) schedule();
  };
  scroller.addEventListener('touchend', (event) => { if (!event.touches.length) letGo(); }, { passive: true });
  scroller.addEventListener('touchcancel', letGo, { passive: true });
  scroller.addEventListener('scrollend', letGo, { passive: true });

  // jumpToEnd is "Latest": the conversation glides to its end and follows
  // it from there. The end it glides to is where the end was at the tap;
  // a stream that goes on meanwhile moves it, and a frame of the glide that
  // reads as a move up would let go of the end again - the view stopping
  // part of the way with "Latest" still showing, a second tap needed
  // (B-22). So the end is held while the glide runs, and taken once it is
  // over.
  function jumpToEnd() {
    stuck = true;
    endJump(false);
    if (matchMedia('(prefers-reduced-motion: reduce)').matches) {
      scroller.scrollTop = scroller.scrollHeight;
      lastTop = scroller.scrollTop;
      showJump(!atEnd());
      return;
    }
    jumping = true;
    scroller.addEventListener('scroll', jumpMoved, { passive: true });
    if ('onscrollend' in scroller) scroller.addEventListener('scrollend', jumpLanded);
    jumpCeiling = setTimeout(jumpLanded, ms('--ds-dur-long') * 3);
    scroller.scrollTo({ top: scroller.scrollHeight, behavior: 'smooth' });
  }

  // Where the browser has no scrollend, the glide is over once no scroll
  // came for a moment.
  function jumpMoved() {
    clearTimeout(jumpIdle);
    jumpIdle = setTimeout(jumpLanded, ms('--ds-dur-fast') * 2);
  }

  function jumpLanded() { endJump(true); }

  // endJump ends a jump: `land` takes the end as it is now, for a glide
  // that is over; without it the person took the conversation over.
  function endJump(land) {
    if (!jumping) return;
    jumping = false;
    clearTimeout(jumpIdle);
    clearTimeout(jumpCeiling);
    scroller.removeEventListener('scroll', jumpMoved);
    scroller.removeEventListener('scrollend', jumpLanded);
    if (land && stuck && !held) {
      scroller.scrollTop = scroller.scrollHeight;
      lastTop = scroller.scrollTop;
    }
    showJump(!atEnd());
  }

  const keepEnd = new ResizeObserver(() => {
    scrollerHeight = scroller.clientHeight;
    if (!session || !stuck || held) return;
    scroller.scrollTop = scroller.scrollHeight;
    lastTop = scroller.scrollTop;
    showJump(false);
  });
  keepEnd.observe(scroller);
  keepEnd.observe(log, { box: 'border-box' });

  // Files dropped anywhere on the chat go into the composer (DS.dom.dropzone:
  // only files, and DS's drop edge while they are over it). The composer's
  // own file input sits inside the chat and is its own: the zone takes no
  // input (input: null), or its picks would be added twice.
  DS.dom.dropzone(host, {
    input: null,
    multiple: true,
    onFiles: (files) => { if (composer) composer.addFiles(files); },
  });

  chatOutbox().onChange((items) => {
    noteSent(items);
    outboxRev += 1;
    if (session) schedule();
  });
  // A page put away may not come back: what the chat brought is on the
  // device before it goes.
  document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'hidden') persist(true); });
  window.addEventListener('pagehide', () => persist(true));
  window.addEventListener('online', () => schedule());
  window.addEventListener('offline', () => schedule());

  // speakAnswer reads one answer out loud, said for the ear by the server
  // (code, paths and tables told rather than read); a press while it reads
  // stops it.
  async function speakAnswer(button) {
    const id = button.dataset.message;
    if (speakingId === id) {
      speakGen += 1;
      speakingId = '';
      stopSpeaking();
      return;
    }
    const mine = ++speakGen;
    speakingId = id;
    try {
      const data = await M.busy(button, () => api('/api/chats/' + encodeURIComponent(session.id) + '/spoken', {
        method: 'POST', attempts: 1, timeout: 70000, body: { message_id: id },
      }));
      const text = String((data && data.text) || '').trim();
      if (mine !== speakGen || !text) return;
      await speak(text);
    } catch (err) {
      if (mine === speakGen) sayError(errorMessage(err));
    } finally {
      if (mine === speakGen) speakingId = '';
    }
  }

  // copy puts text on the clipboard and says so above the dock.
  function copy(text, failed) {
    navigator.clipboard.writeText(text).then(
      () => toast('Copied.'),
      () => sayError(failed),
    );
  }

  // answerText is an answer as the agent wrote it: its text parts, in
  // Markdown, without the tool calls and the thinking around them.
  function answerText(message) {
    return message.parts.filter((part) => part.kind === 'text' && part.text)
      .map((part) => part.text.trim()).join('\n\n');
  }

  // continueWith moves the chat to the account a limit card's button names
  // and has the stopped turn carried on there.
  // continueWith switches the chat to the account chosen under its limit
  // and has the turn carried on there; one not signed in is signed in first.
  async function continueWith(button, id) {
    const current = session;
    if (continuing === current.id) return;
    const target = accounts.byId(id);
    if (target && !accounts.usable(target)) {
      if (target.kind === 'api_key') {
        sayError('The key of ' + target.label + ' was not taken. Replace it on the dashboard.');
        return;
      }
      if (!await accounts.signIn(target, button) || !accounts.usable(accounts.byId(id))) return;
    }
    continuing = current.id;
    button.disabled = true;
    schedule();
    try {
      await accounts.switchChat(current.id, id, { goOn: true });
    } catch (err) {
      sayError('The chat could not go on with that account: ' + errorMessage(err));
    } finally {
      // From here the journal's command says the switch is on its way.
      continuing = '';
      schedule();
    }
  }

  // pointFolder asks where the chat's code is on this machine and points the
  // chat there; the agent works in it from the next message on.
  async function pointFolder(opener) {
    const current = session;
    const dir = await promptDialog({
      title: 'Point to folder',
      body: 'Where is this chat\'s code on this machine? The agent works in that folder from the next message on.',
      label: 'Folder',
      value: current.workdir,
      confirmLabel: 'Use this folder',
      opener,
    });
    if (!dir) return;
    try {
      const data = await api('/api/sessions/' + encodeURIComponent(current.id) + '/workdir', { method: 'PUT', body: { workdir: dir } });
      if (session && session.id === current.id && data.session) {
        session = data.session;
        schedule();
      }
      toast('The chat works in that folder now.', 'success');
    } catch (err) {
      sayError('The folder was not taken: ' + errorMessage(err));
    }
  }

  /* --------------------------------------------------------------- api */

  function stop() {
    persist(true);
    endJump(false);
    loadingId = '';
    clearTimeout(catchupTimer);
    if (stream) { stream.stop(); stream = null; }
    if (composer) { composer.destroy(); composer = null; }
    if (frame) { cancelAnimationFrame(frame); frame = 0; }
    clearTimeout(staleTimer);
    dropNote();
    if (todoWatched) { todoWatch.unobserve(todoWatched); todoWatched = null; }
    todoInView = false;
  }

  // lastAnswer is the newest answer of the chat on the stage that has text:
  // what a dictation into it is most likely answering.
  function lastAnswer() {
    if (!session || !chat) return '';
    for (let i = chat.timeline.length - 1; i >= 0; i -= 1) {
      const entry = chat.timeline[i];
      const message = entry.type === 'message' ? chat.messages.get(entry.id) : null;
      if (!message || message.role !== 'assistant') continue;
      const text = answerText(message);
      if (text) return text;
    }
    return '';
  }
  setDictationSource('chat', () => ({ recent: lastAnswer() }));

  return {
    /** show puts a chat on the stage. */
    show(next) {
      if (jobsWanted && jobsWanted !== next.id) jobsWanted = '';
      if (session && session.id === next.id && (stream || loadingId === next.id)) { session = next; rowSeen = ''; schedule(); return; }
      stop();
      session = next;
      rowSeen = '';
      const inMemory = chats.get(next.id);
      chat = inMemory || newChat();
      chats.delete(next.id);
      chats.set(next.id, chat);
      while (chats.size > KEEP) chats.delete(chats.keys().next().value);
      renders.clear();
      for (const one of drawn.values()) one.node.remove();
      drawn.clear();
      open.clear();
      openRev += 1;
      synced = chat.lastSeq > 0;
      stuck = true;
      drawFrom = -1;
      lostAt = 0;
      target = 0;
      // Whatever it shows before its stream is through may be old.
      const keptView = () => {
        catchingUp = true;
        shownAt = Date.now();
        clearTimeout(catchupTimer);
        catchupTimer = setTimeout(() => schedule(), CATCHUP_QUIET + 20);
      };
      catchingUp = false;
      if (synced) keptView();
      host.hidden = false;
      composer = mountComposer(composerSlot, {
        session: () => session,
        chat: () => chat,
        busy: () => busy(chat),
        stale: () => stale(),
        usage: () => usageFacts(),
        sent: () => { stuck = true; schedule(); },
        changed: () => schedule(),
        error: (text) => sayError(text),
        hold: () => holdForAccount(accountSlot),
      });
      const start = () => {
        stream = new ChatStream({ chatId: next.id, since: () => chat.lastSeq, onFrame, onStatus, lite: true });
        stream.start();
      };
      if (inMemory) start();
      else {
        // What the device kept of the chat is drawn first, and the stream
        // asks for what came after it.
        loadingId = next.id;
        loadChat(next.id).then((list) => {
          if (loadingId !== next.id || !session || session.id !== next.id) return;
          loadingId = '';
          for (const f of list) take(chat, f);
          framesOf(chat).dirty = false;
          if (chat.lastSeq > 0) {
            synced = true;
            stuck = true;
            keptView();
          }
          start();
          schedule();
        });
      }
      // Their usage moves, so the accounts are read again for every chat
      // opened; the copy this browser kept is drawn meanwhile.
      accounts.load().catch(() => {});
      render();
      liftToasts();
    },

    /**
     * update takes a newer row of the chat on screen. Every list the server
     * sends brings one, whichever session it changed for; a row that says
     * what the last one said draws nothing.
     */
    update(next) {
      if (!session || session.id !== next.id) return;
      const seen = JSON.stringify(next);
      const same = seen === rowSeen && session.id === rowSeenId;
      session = next;
      rowSeen = seen;
      rowSeenId = next.id;
      if (!same) schedule();
    },

    hide() {
      stop();
      session = null;
      if (ctx.questions) ctx.questions('', 0);
      host.hidden = true;
      host.removeAttribute('data-stale');
      connectionSaidElsewhere(false);
      liftToasts();
    },

    shownId: () => (session ? session.id : ''),

    /**
     * openJobs opens the background jobs dialog of chat `id` once that chat
     * is on screen and read: at once when it already is, else as soon as
     * its stream has caught up. Another chat shown first forgets it.
     */
    // sessionsChanged is the sidebar's list as it is now: a message between
    // the agents is drawn again when a chat it names is renamed or gone. Not
    // when the list only reorders, as it does at every turn of every chat.
    sessionsChanged(list) {
      const seen = (list || []).map((one) => one.id + '\u0000' + (one.title || '') + '\u0000' + (one.harness || '')).sort().join('\n');
      if (seen === peersSeen) return;
      peersSeen = seen;
      peersRev += 1;
      if (session) schedule();
    },
    openJobs(id) {
      jobsWanted = id;
      schedule();
    },
    live: () => !!stream && stream.live(),
    stale,
    insert(text) { if (composer) composer.insert(text); },
    focus() { if (composer) composer.focus(); },
    field: () => (composer ? composer.field() : null),

    /**
     * modelOf is the model and effort a chat's next message goes to, as its
     * composer says: a change still on its way, else what its journal said
     * last. Null for a chat this page has not read (its row knows only the
     * model it started with).
     */
    modelOf(id) {
      const asked = pendingModel(id);
      if (asked) return { model: asked.model, effort: asked.effort || '' };
      const fold = session && session.id === id ? chat : chats.get(id);
      return fold && fold.model ? { model: fold.model, effort: fold.effort || '' } : null;
    },

    /**
     * liveChat is the fold of the chat on screen, kept current by its
     * stream, or null for any other chat.
     */
    liveChat: (id) => (session && session.id === id && stream ? chat : null),

    /**
     * watchAsk follows one ask of the chat on screen: listener(ask) with its
     * newest state. It answers the function that stops following, or null
     * when that chat is not on screen and the caller follows it some other
     * way.
     */
    watchAsk(chatId, askId, listener) {
      if (!session || session.id !== chatId || !stream) return null;
      if (!askWatchers.has(askId)) askWatchers.set(askId, new Set());
      askWatchers.get(askId).add(listener);
      return () => askWatchers.get(askId)?.delete(listener);
    },

    /** redraw draws again what this browser's own drafts show. */
    redraw: () => schedule(),

    /** ticker is where the spoken Status says what it is doing. */
    ticker: () => ({ box: tickerBox, line: tickerLine }),

    /** noticeBox is where a notice about the chat is drawn. */
    noticeBox: () => noticeBox,
  };
}

