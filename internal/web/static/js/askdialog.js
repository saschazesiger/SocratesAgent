// The question dialog of a chat: an agent's ask_user call (REBUILD.md §5),
// one question per step, as the biggest buttons the screen allows. On a
// phone and in touch mode it is the whole screen (so-question.css).
//
// A question arrives structured: there is no screen to read and nobody to
// type the answer into a terminal - the answer goes to the chat as JSON,
// through the chats' Outbox, once by its client_id. The shape it answers with is REBUILD §5.2:
//
//   { answers: { <question id>: { selected, other, note, delegated, skipped } },
//     general_note, follow_up }
//
// `selected` holds the ids of the chosen options ("yes" or "no" for a
// confirm question); `other` is the person's own words instead of an option,
// the whole answer of a text question, and a number question's number as it
// was typed. A question of options has one field for the person's words:
// with an option chosen (or "You decide") they go as its `note`, with none
// as the answer itself (`other`) - nobody has to choose between "Other" and
// "Add a note" first. A number question keeps "Add a note" beside its number.
// A question can be answered, delegated ("You decide"), given a note, or
// skipped; instead of answering, the person can ask back (follow_up), which
// the agent answers before it asks again.
//
// Like a message, an answer can carry files: every field of the person's
// words has a paperclip beside its microphone, a file pasted into a field
// or dropped on the dialog is attached too, and each is uploaded to the
// chat at once (attach.js). A question's files go with its answer
// (`answers.<id>.attachments`), those of "Anything else?" and of a question
// back with the whole answer (`attachments`); a file alone answers a
// question. Send waits until every file is uploaded.
//
// What is being answered is kept in this browser while it is written, so
// the card in the chat can say how far it is and a dialog that was closed
// opens where it was left; it stays until the question is answered, so an
// answer the server refused can be written again from it. It is live: a
// question answered on another device says so, and the next one takes the
// dialog. An answer still in the Outbox is shown as on its way, never as a
// question to answer again.
//
// A plan (payload.kind "plan") is not a question: the plan card in the chat
// answers it, and this dialog leaves it out. Nor is a question the agent
// withdrew (withdraw_question): one withdrawn while it is shown says so, as
// one answered on another device does, and is not answered any more.

import { api, restoreFocus, toast, errorMessage, isOffline, ANY_FILE } from './api.js';
import { DS, html, raw, icon, morph, showOverlay, hideOverlay, M, faces } from './ui.js';
import { markdown, chatImages } from './md.js';
import { lightbox } from './lightbox.js';
import { agentMarkHtml } from './logos.js';
import { askQuestions, askBlocks } from './chatparts.js';
import { queueAnswer, answeredHere, onOutbox, pendingAnswer, chatOutbox } from './chatoutbox.js';
import { newChat, apply, openAsks, askWithdrawn } from './chatfold.js';
import { ChatStream } from './chatstream.js';
import { record, recPhase, explainNoKey } from './dictate.js';
import { touchScreen, typeHere } from './keyboard.js';
import { speak, stopSpeaking, ttsKey, ttsMissing } from './voice.js';
import { newFile, keptFile, uploadEntry, letGo, notReadyWords, filesHtml } from './attach.js';

// A phone on its side (so-question.css "Phones and short screens"): the
// chrome above a question then takes the room its first option needs, and
// the question is scrolled up to the top.
const SHORT_SCREEN = window.matchMedia('(max-height: 500px)');
// Up to this width the question is the whole screen (so-question.css).
const FULL_SCREEN = window.matchMedia('(max-width: 900px)');

// How long "Answered" stays before the next question takes the dialog.
const MOVE_ON = 1200;

// A question - a new one, or the next step of one - is drawn on the tap that
// asked for it, and what is drawn under the finger then takes no tap for this
// long: the second tap of a double tap on Home's Questions card would
// otherwise choose the option drawn where the card was, and a double tap on
// Next would skip the step after it. A key (Enter, a digit) is never a stray
// tap, and is taken at once.
const TAP_ARM = 600;
const ARMED = '.so-q-scroll button, .so-q-actions button, .so-q-open';

// How often the dialog says its connection again while it is not live: the
// age in "Offline · updated 40 s ago" moves on (HOME.md, "The dialog says it
// too").
const CONN_EVERY = 2000;

/* ------------------------------------------------------------ the drafts */

const draftKey = (askId) => 'socrates.ask.' + askId;

// Bumped by every write of a draft, so the chat view draws a card again only
// when what it reads from the drafts may have changed.
let draftsRev = 0;

/** askDraftsRev is the revision of this tab's writes to the drafts. */
export function askDraftsRev() { return draftsRev; }

function readDraft(askId) {
  try {
    const parsed = JSON.parse(localStorage.getItem(draftKey(askId)) || 'null');
    if (parsed && typeof parsed === 'object' && parsed.answers && typeof parsed.answers === 'object') return parsed;
  } catch { /* nothing kept */ }
  return null;
}

function writeDraft(askId, draft) {
  draftsRev += 1;
  try { localStorage.setItem(draftKey(askId), JSON.stringify(draft)); } catch { /* full or private */ }
}

function forgetDraft(askId) {
  draftsRev += 1;
  try { localStorage.removeItem(draftKey(askId)); } catch { /* private */ }
  for (const [key, list] of trays) {
    if (key.startsWith(askId + '|')) { letGo(list); trays.delete(key); }
  }
}

/* ------------------------------------------------------------ the files */

// ALL is the scope of the files that go with the whole answer: those of
// "Anything else?" and of a question back. Every other scope is a
// question's id, which is never empty and so never this.
const ALL = '';

// The files being attached, by ask and scope ("<ask id>|<scope>"): kept
// in this page while the dialog is closed and opened again, so that an
// upload still running goes on. Only the uploaded ones are in the draft
// (its answers' `files`, and its own for ALL): those are what is sent,
// and what a later visit shows again.
const trays = new Map();

// shownDraft is the draft the dialog has in hand, which a finished upload
// writes its file into rather than into the one stored under it.
let shownDraft = null;

function trayOf(chatId, draft, askId, scope) {
  const key = askId + '|' + scope;
  if (!trays.has(key)) {
    const kept = scope === ALL ? draft.files : (draft.answers[scope] || {}).files;
    trays.set(key, (Array.isArray(kept) ? kept : []).filter((one) => one && one.path).map((one) => keptFile(chatId, one)));
  }
  return trays.get(key);
}

// storeFiles writes the uploaded files of one scope into the ask's draft.
// An ask settled meanwhile (forgetDraft let its files go) keeps no draft.
function storeFiles(askId, scope) {
  if (!trays.has(askId + '|' + scope)) return;
  const list = (trays.get(askId + '|' + scope) || []).filter((entry) => entry.state === 'ready').map((entry) => entry.attachment);
  const shown = shownDraft && shownDraft.askId === askId ? shownDraft : null;
  const draft = shown ? shown.draft : readDraft(askId) || { step: 0, answers: {}, general: '', followUp: '', asking: false };
  if (scope === ALL) draft.files = list;
  else {
    draft.answers[scope] = { ...emptyAnswer(), ...(draft.answers[scope] || {}), files: list };
    if (list.length) draft.answers[scope].touched = true;
  }
  if (shown) shown.save(); else writeDraft(askId, draft);
}

/** forgetAskDraft lets the draft of an answered question go. */
export function forgetAskDraft(askId) { forgetDraft(askId); }

// chatsWord is "1 more chat", "2 more chats".
// sectionsOf is a batch's or a question's own sections, those with a body.
function sectionsOf(of) {
  const list = of && Array.isArray(of.sections) ? of.sections : [];
  return list.filter((sec) => sec && typeof sec.body === 'string' && sec.body.trim())
    .map((sec) => ({ title: String(sec.title || 'Details'), body: sec.body, tone: String(sec.tone || 'note'), open: sec.open === true }));
}

function chatsWord(n) { return n + (n === 1 ? ' more chat' : ' more chats'); }

// An answer as the dialog keeps it: what is sent (selected, other, note,
// delegated; a question of options keeps its one field in `other`, wordsOf),
// whether the note of a number question is open, and whether the person has had
// it in hand - changed it, or moved past it - which is what the card's
// "2 of 5 answered" counts: a preselected default the person never saw is
// not an answer they gave yet.
function emptyAnswer() {
  return { selected: [], other: '', note: '', delegated: false, noting: false, touched: false, files: [] };
}

// filesOfAnswer is the uploaded files of one answer, as they are sent.
const filesOfAnswer = (a) => (a && Array.isArray(a.files) ? a.files : []);

/** kindOf is a question's kind, read the way the schema means it. */
export function kindOf(q) {
  const kind = String(q.kind || '');
  if (['single', 'multi', 'text', 'confirm', 'number'].includes(kind)) return kind;
  return (q.options || []).length ? 'single' : 'text';
}

// hasOptions is whether a question is answered by choosing (single, multi,
// confirm): its one field is the person's words, an answer or a note.
const hasOptions = (q) => ['single', 'multi', 'confirm'].includes(kindOf(q));

// ownAllowed is whether a question of options takes the person's words
// instead of an option; where it does not, they are always a note.
const ownAllowed = (q) => q.allow_other !== false && kindOf(q) !== 'confirm';

/**
 * wordsOf is what the person wrote to one question, as the agent gets it:
 * `other` (their words instead of an option) and `note`. To a question of
 * options the words are the answer while nothing is chosen, and a note to
 * the choice once something is (or "You decide").
 */
function wordsOf(q, a) {
  const own = String(a.other || '').trim();
  const note = String(a.note || '').trim();
  if (!hasOptions(q) || !own) return { other: a.delegated ? '' : own, note };
  if (a.delegated || a.selected.length > 0 || !ownAllowed(q)) {
    return { other: '', note: [own, note].filter(Boolean).join('\n\n') };
  }
  return { other: own, note };
}

/** answered says whether one question has an answer of any kind: a file alone is one. */
function answered(q, a) {
  return !!a && (a.delegated || a.selected.length > 0 || !!wordsOf(q, a).other || filesOfAnswer(a).length > 0);
}

/**
 * askProgress is how far this browser is with an ask: the questions it has
 * an answer for, for the card in the chat ("2 of 5 answered").
 */
export function askProgress(ask) {
  const draft = readDraft(ask.id);
  const set = new Set();
  if (draft) {
    for (const q of askQuestions(ask)) {
      const a = draft.answers[q.id];
      if (a && a.touched && answered(q, { ...emptyAnswer(), ...a })) set.add(q.id);
    }
  }
  return { answered: set, count: set.size };
}

function startDraft(ask) {
  const draft = readDraft(ask.id) || { step: 0, answers: {}, general: '', followUp: '', asking: false, files: [] };
  for (const q of askQuestions(ask)) {
    const kept = draft.answers[q.id];
    const a = { ...emptyAnswer(), ...(kept || {}) };
    // The question's own default, preselected the first time it is shown.
    if (!kept && q.default !== undefined && q.default !== null) {
      const kind = kindOf(q);
      if (kind === 'confirm') a.selected = [q.default === true || q.default === 'yes' ? 'yes' : 'no'];
      else if (kind === 'number' || kind === 'text') a.other = String(q.default);
      else a.selected = (Array.isArray(q.default) ? q.default : [q.default]).map(String);
    }
    draft.answers[q.id] = a;
  }
  return draft;
}

/** answerOf is what the agent gets back for an ask (REBUILD §5.2). */
export function answerOf(ask, draft) {
  const out = {};
  for (const q of askQuestions(ask)) {
    const a = { ...emptyAnswer(), ...(draft.answers[q.id] || {}) };
    const words = wordsOf(q, a);
    out[q.id] = {
      selected: a.delegated ? [] : a.selected.map(String),
      other: words.other || null,
      note: words.note || null,
      delegated: !!a.delegated,
      skipped: !answered(q, a),
    };
    if (filesOfAnswer(a).length) out[q.id].attachments = filesOfAnswer(a);
  }
  const followUp = String(draft.followUp || '').trim();
  const answer = {
    answers: out,
    general_note: String(draft.general || '').trim() || null,
    follow_up: draft.asking && followUp ? followUp : null,
  };
  if (filesOfAnswer(draft).length) answer.attachments = filesOfAnswer(draft);
  return answer;
}

/**
 * problemOf is what is wrong with one question's answer, in words, or ''.
 * Only what can be wrong is checked: a number out of its range, fewer
 * options than the question asks for, a required question left open
 * (`final`, at Send).
 */
export function problemOf(q, a, { final = false } = {}) {
  if (!a || a.delegated) return '';
  const kind = kindOf(q);
  const own = String(a.other || '').trim();
  if (kind === 'number' && own) {
    const value = Number(own);
    if (!Number.isFinite(value)) return 'That is not a number.';
    if (q.min !== undefined && value < Number(q.min)) return 'The smallest number it takes is ' + q.min + '.';
    if (q.max !== undefined && value > Number(q.max)) return 'The largest number it takes is ' + q.max + '.';
  }
  // The person's words count as one choice of a multi-select towards its
  // least (an agent may ask for more than its options, allow_other), never
  // towards its most: beside chosen options they are a note.
  const words = own && ownAllowed(q) ? 1 : 0;
  if (kind === 'multi' && (a.selected.length || words)) {
    const min = Number(q.min) || 0;
    const max = Number(q.max) || 0;
    if (min && a.selected.length + words < min) return 'Choose at least ' + min + '.';
    if (max && a.selected.length > max) return 'Choose up to ' + max + '.';
  }
  if (final && q.required === true && !answered(q, a)) return 'This question needs an answer, or “You decide”.';
  return '';
}

/* ----------------------------------------------------------- the asks */

/** fromServer is an open ask as GET /api/chats/{id} has it, as the fold keeps it. */
function fromServer(a) {
  return {
    id: a.id, turnId: a.turn_id || '', payload: a.payload || {}, at: a.at || 0, seq: Number(a.seq) || 0,
    answered: !!a.answered, answer: a.answer === undefined ? null : a.answer, byDevice: a.by_device || '',
    clientId: a.client_id || '', delivered: a.delivered || '', deliver: a.deliver || '',
    closed: !!a.closed, closedBy: a.closed_by || '', closedReason: a.closed_reason || '',
  };
}

const isPlan = (ask) => !!ask && !!ask.payload && ask.payload.kind === 'plan';

/**
 * watchStream follows one ask of a chat that is not on screen: a stream of
 * its own, from the ask on, folded the way the view folds it. It does not
 * speak for the connection bar - the page is showing something else.
 */
function watchStream(chatId, ask, listener) {
  const fold = newChat();
  fold.lastSeq = Math.max(0, ask.seq - 1);
  const stream = new ChatStream({
    chatId,
    global: false,
    since: () => fold.lastSeq,
    onFrame: (frame) => {
      if (frame.t !== 'ev') return;
      apply(fold, frame);
      if (frame.ask_id !== ask.id) return;
      const now = fold.asks.get(ask.id);
      if (now) listener(now);
    },
  });
  stream.start();
  return () => stream.stop();
}

// collect reads the open questions of chats, the oldest chat first and each
// chat's questions in the order they were asked: from the view's fold for
// the chat on screen, from the server for the others. `all` has the plans,
// which the dialog leaves to their cards; `failed` is the last read that did
// not work.
async function collect({ sessions, chatId = '', askId = '', view }) {
  let failed = null;
  const lists = await Promise.all(sessions.map(async (session) => {
    const live = view ? view.liveChat(session.id) : null;
    if (live) {
      const asks = openAsks(live);
      const closed = session.id === chatId && askId ? live.asks.get(askId) : null;
      if (closed && closed.closed && !closed.answered && !askWithdrawn(closed)) asks.unshift(closed);
      return asks.map((ask) => ({ chatId: session.id, session, ask }));
    }
    try {
      const data = await api('/api/chats/' + encodeURIComponent(session.id), { attempts: 2, timeout: 12000 });
      return (data.asks || []).map(fromServer).filter((ask) => !ask.answered && !askWithdrawn(ask))
        .sort((a, b) => a.seq - b.seq)
        .map((ask) => ({ chatId: session.id, session: data.session || session, ask }));
    } catch (err) {
      failed = err;
      return [];
    }
  }));
  const all = lists.flat();
  return { all, items: all.filter((item) => !isPlan(item.ask)), failed };
}

/**
 * openChatAsks opens the dialog over the open questions of chats, the
 * oldest chat first and each chat's questions in the order they were asked.
 *
 *   sessions   the chats to walk, in that order (the one asked for among them)
 *   chatId     the chat to open at
 *   askId      the ask to open at, else that chat's oldest; a closed one
 *              (the chat moved on, ask.closed) is walked too when it is the
 *              one asked for: "Answer anyway" on its card
 *   view       the chat view (chatview.js): the chat on screen is read
 *              from its fold and followed by its stream
 *   openChat(id)  the dialog's "Open chat"; also where a chat whose only
 *              open question is a plan goes, because its card answers it
 *   unreachable()  the questions could not be read for want of a
 *              connection: the caller asks again once there is one, rather
 *              than the dialog saying that it failed
 *   asking()   the chats asking now, for the walk to take up what was asked
 *              while it went, once it is at its end
 *   connection()  the page's connection line (home.js connectionLine), which
 *              the dialog says too: it is a modal over Home's
 */
export async function openChatAsks({ sessions, chatId, askId = '', view, openChat, unreachable, asking, connection, docLink = null }) {
  const { all, items, failed } = await collect({ sessions, chatId, askId, view });
  if (!items.length) {
    if (all.some((item) => item.chatId === chatId) && openChat) openChat(chatId);
    else if (failed && isOffline(failed) && unreachable) unreachable();
    else if (failed) toast('The questions could not be loaded: ' + errorMessage(failed), 'error');
    else toast('Nothing is waiting for an answer any more.');
    return;
  }
  let start = items.findIndex((item) => item.chatId === chatId && (!askId || item.ask.id === askId));
  if (start < 0) start = items.findIndex((item) => item.chatId === chatId);
  // The chat asked for asks nothing any more - its question was answered on
  // another device, or it moved on: another chat's question is not what was
  // asked for.
  if (start < 0 && chatId) {
    toast('Nothing is waiting for an answer any more.');
    return;
  }
  openAskDialog({
    items,
    start: Math.max(0, start),
    watch: (item, onAsk) => (view && view.watchAsk(item.chatId, item.ask.id, onAsk))
      || watchStream(item.chatId, item.ask, onAsk),
    openChat,
    // The card in the chat says how far this browser got: it is drawn again
    // once the dialog is put away.
    closed: () => { if (view) view.redraw(); },
    more: asking ? async () => (await collect({ sessions: asking(), view })).items : null,
    connection,
    docLink,
  });
}

/**
 * refreshAskDialog takes into the open dialog what the chats asking now ask
 * that it does not walk yet - a question asked while it was open, the one
 * that follows an answer - and the new name of a chat renamed meanwhile.
 */
export async function refreshAskDialog({ sessions, view }) {
  if (!current) return;
  const { items } = await collect({ sessions, view });
  if (current) current.extend(items, sessions);
}

/* ------------------------------------------------------------ the dialog */

let current = null;

/** askDialogOpen says whether the dialog is on screen. */
export function askDialogOpen() { return !!current; }

/**
 * closeAskDialog closes the dialog, for a page that is about to put a
 * session in front of the person: a modal left open would hold it inert.
 */
export function closeAskDialog() { if (current) current.close(); }

/**
 * openAskDialog walks open questions.
 *
 *   items       [{ chatId, session, ask }]
 *   start       the index to open at
 *   watch(item, onAsk)  follows one ask live; onAsk(ask) with its newest
 *               state; answers a function that stops following
 *   openChat(id)        the "Open chat" of the dialog
 *   closed()            the dialog has been put away
 *   more()              the questions open now, for the walk to take up at
 *               its end what was asked while it went
 *   connection()        the page's connection line, {kind, words}: while it
 *               is not live the dialog says so under its top bar, that the
 *               question may already have been answered, and dims it
 */
export function openAskDialog({ items, start = 0, watch, openChat, closed, more = null, connection = null, docLink = null }) {
  if (current) { current.jump(items, start); return current; }
  const opener = document.activeElement;
  const dialog = document.createElement('dialog');
  dialog.className = 'ds-dialog so-question so-askdlg';
  dialog.setAttribute('aria-label', 'Questions');
  // A phone, a tablet and touch mode (a car, a kiosk): the dialog is the
  // whole screen (DS .ds-dialog--full).
  const fitScreen = () => dialog.classList.toggle('ds-dialog--full', touchScreen() || FULL_SCREEN.matches);
  fitScreen();
  FULL_SCREEN.addEventListener('change', fitScreen);
  const backdrop = document.createElement('div');
  backdrop.className = 'ds-dialog__backdrop';
  const shell = document.createElement('div');
  shell.className = 'ds-dialog__box so-q-shell';
  shell.tabIndex = -1;
  // The paperclips' file dialog: one for the dialog, told whose files it
  // chooses (data-scope) as a paperclip opens it. It is not in the shell,
  // which every draw patches.
  const picker = document.createElement('input');
  picker.type = 'file';
  picker.multiple = true;
  if (ANY_FILE) picker.accept = ANY_FILE;
  picker.hidden = true;
  picker.tabIndex = -1;
  picker.setAttribute('aria-hidden', 'true');
  picker.className = 'so-q-picker';
  dialog.append(backdrop, shell, picker);

  const st = {
    items: items.slice(), at: Math.max(0, Math.min(start, items.length - 1)), draft: null, phase: 'ask',
    details: new Set(), speaking: false, unwatch: null, timer: null, closed: false, problem: null,
    refused: null, armTimer: null, connTimer: null, connSaid: '',
  };

  // arm makes the buttons take no tap for TAP_ARM (the CSS takes the tap
  // away; the capture below is for a click the CSS did not stop).
  function arm() {
    clearTimeout(st.armTimer);
    shell.setAttribute('data-arming', '');
    st.armTimer = setTimeout(() => { st.armTimer = null; shell.removeAttribute('data-arming'); }, TAP_ARM);
  }

  // bringQuestionUp scrolls a question to the top on a phone on its side,
  // the batch's title and context a swipe above it.
  function bringQuestionUp() {
    if (!SHORT_SCREEN.matches) return;
    const scroller = shell.querySelector('.so-q-scroll');
    const at = shell.querySelector('.so-q-step') || shell.querySelector('.so-q-text');
    if (scroller && at) scroller.scrollTop += at.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
  }

  // bringUp shows where a question opens: the question itself, or, for one
  // left asking the agent back (the draft keeps that), the field of that
  // question to the agent - below the options, and what Send question sends.
  function bringUp() {
    if (st.phase === 'ask' && st.draft.asking) showField(shell.querySelector('#ask-all-followUp'));
    else bringQuestionUp();
  }

  // showField brings a field into sight in the scroller, with its label and,
  // under the question to the agent, the line that says what happens to it.
  // A field a button brings comes below that button, and the button is often
  // near the end of what is in sight.
  function showField(field) {
    if (!field) return;
    const box = field.closest('.so-ask-followup') || field.closest('.ds-field');
    if (box) box.scrollIntoView({ block: 'nearest' });
    field.scrollIntoView({ block: 'nearest' });
  }

  function item() { return st.items[st.at] || null; }
  // md is an agent's text of the question as markup, with the images of
  // files on this machine it shows drawn small (md.js chatImages): the
  // server serves those a question of the chat names.
  function md(text) { return markdown(text, { images: chatImages((item() || {}).chatId) }); }

  function settledPhase(ask) {
    if (!ask.answered && askWithdrawn(ask)) return 'withdrawn';
    return answeredHere(ask.clientId) ? 'answered' : 'elsewhere';
  }

  // settledNow says whether the question shown is no longer to be answered
  // here: answered, here or on another device, or withdrawn by the agent.
  function settledNow() {
    return st.phase === 'answered' || st.phase === 'elsewhere' || st.phase === 'withdrawn';
  }

  function load() {
    if (st.unwatch) { st.unwatch(); st.unwatch = null; }
    const one = item();
    if (!one) return;
    st.draft = startDraft(one.ask);
    shownDraft = { askId: one.ask.id, draft: st.draft, save };
    st.problem = null;
    st.details.clear();
    // A section the agent wants read starts unfolded.
    const asked = one.ask.payload && typeof one.ask.payload === 'object' ? one.ask.payload : {};
    sectionsOf(asked).forEach((sec, i) => { if (sec.open) st.details.add('sec:' + i); });
    askQuestions(one.ask).forEach((q) => sectionsOf(q).forEach((sec, i) => { if (sec.open) st.details.add('qsec:' + q.id + ':' + i); }));
    st.phase = one.ask.answered || askWithdrawn(one.ask) ? settledPhase(one.ask) : 'ask';
    // An answer from here is already on its way: the dialog says so. One
    // the server refused is said above the questions, to be sent again.
    const pending = one.ask.answered ? null : pendingAnswer(one.chatId, one.ask.id);
    st.refused = pending && pending.state === 'failed' ? pending : null;
    if (pending && !st.refused) st.phase = 'sent';
    st.unwatch = watch ? watch(one, (ask) => {
      if (st.closed || item() !== one) return;
      one.ask = ask;
      if (ask.answered && (st.phase === 'ask' || st.phase === 'sent' || st.phase === 'withdrawn')) {
        st.phase = settledPhase(ask);
        forgetDraft(ask.id);
        draw();
        if (st.phase === 'answered') moveOnSoon();
      } else if (askWithdrawn(ask) && st.phase === 'ask') {
        // The agent took the question back while it was being answered:
        // the draft goes, and the dialog says why. An answer already on
        // its way is left to land.
        st.phase = 'withdrawn';
        forgetDraft(ask.id);
        draw();
      } else if (st.phase === 'elsewhere') {
        draw();
      }
    }) : null;
  }

  function save() {
    const one = item();
    if (one && st.phase === 'ask') writeDraft(one.ask.id, st.draft);
  }

  /* ---------------------------------------------------------- the files */

  // tray is the files of one scope of the question shown: a question's id,
  // or ALL for the whole answer.
  function tray(scope) {
    const one = item();
    return trayOf(one.chatId, st.draft, one.ask.id, scope);
  }

  function upload(one, scope, entry) {
    // The dialog that shows the ask when the upload ends draws it - this
    // one, or the one opened after it was closed.
    uploadEntry(one.chatId, entry, () => {
      storeFiles(one.ask.id, scope);
      if (current) current.filesChanged(one.ask.id);
    });
  }

  function addFiles(scope, files) {
    const one = item();
    if (!one || st.phase !== 'ask' || typeof scope !== 'string') return;
    const list = tray(scope);
    for (const file of files) {
      if (!file) continue;
      const entry = newFile(file);
      list.push(entry);
      upload(one, scope, entry);
    }
    if (scope === ALL && !st.draft.asking) st.details.add('general');
    draw();
  }

  // dropScope is whose files are dropped on the dialog: a question back's
  // while one is written, else the question's on screen.
  function dropScope() {
    if (st.draft.asking) return ALL;
    const q = questionsOf()[st.draft.step || 0];
    return q ? q.id : ALL;
  }

  // waitingFiles is why the answer cannot go yet for its files, or ''.
  function waitingFiles() {
    return notReadyWords([...questionsOf().map((q) => q.id), ALL].flatMap((scope) => tray(scope)));
  }

  function moveOnSoon() {
    clearTimeout(st.timer);
    st.timer = setTimeout(() => next(), MOVE_ON);
  }

  async function next() {
    clearTimeout(st.timer);
    // At its end the walk takes up what was asked while it went: the
    // question that follows the one just answered, another chat's.
    if (st.at >= st.items.length - 1 && more && !st.closed) {
      try { extend(await more()); } catch { /* the walk ends here */ }
      if (st.closed) return;
    }
    if (st.at < st.items.length - 1) {
      st.at += 1;
      load();
      draw(true);
    } else close();
  }

  // extend adds the questions the walk does not have yet, and the new names
  // of its chats, without taking the step it is at away from the person.
  function extend(list, sessions = []) {
    if (st.closed) return;
    const known = new Set(st.items.map((one) => one.ask.id));
    let changed = false;
    for (const one of list || []) {
      if (known.has(one.ask.id) || one.ask.answered) continue;
      known.add(one.ask.id);
      st.items.push(one);
      changed = true;
    }
    for (const session of sessions) {
      for (const one of st.items) {
        if (one.chatId === session.id && one.session && session.title && one.session.title !== session.title) {
          one.session = { ...one.session, title: session.title };
          changed = true;
        }
      }
    }
    if (changed) draw();
  }

  function close() {
    if (st.closed) return;
    st.closed = true;
    clearTimeout(st.timer);
    clearTimeout(st.armTimer);
    clearInterval(st.connTimer);
    if (st.unwatch) st.unwatch();
    unlisten();
    unrefused();
    if (window.visualViewport) window.visualViewport.removeEventListener('resize', keepFieldInView);
    FULL_SCREEN.removeEventListener('change', fitScreen);
    if (st.speaking) stopSpeaking();
    save();
    shownDraft = null;
    drops.destroy();
    current = null;
    if (closed) closed();
    hideOverlay(dialog, { remove: true }).then(() => restoreFocus(landing(opener)));
  }

  // landing is where the focus goes back to: the opener - unless that was
  // Home's Questions card and nothing is left to answer there, a grey "0
  // Nothing to answer" with a ring (or its Answer, hidden by now): Home's
  // heading then (home.js does the same when the last answer lands later).
  function landing(was) {
    const card = was && was.closest ? was.closest('.so-home__questions') : null;
    if (!card || card.dataset.state === 'asking') return was;
    return document.querySelector('#home .ds-page-head__title') || was;
  }

  // A keyboard that comes up shrinks what can be seen: the field being
  // typed into is brought into the part of the dialog that is left, above
  // its buttons, once the new height is laid out - with the question it
  // answers above it when the two fit together (on a phone on its side the
  // field alone was brought in, and the question was cut in half above
  // it), else the field alone.
  function keepFieldInView() {
    requestAnimationFrame(() => {
      const field = document.activeElement;
      if (st.closed || !field || !shell.contains(field) || !field.matches('textarea, input')) return;
      const scroller = shell.querySelector('.so-q-scroll');
      const question = shell.querySelector('.so-q-text');
      if (scroller && question && scroller.contains(field) && scroller.contains(question)) {
        const box = scroller.getBoundingClientRect();
        const pad = parseFloat(getComputedStyle(scroller).paddingTop) || 0;
        const top = question.getBoundingClientRect().top - box.top + scroller.scrollTop - pad;
        const bottom = field.getBoundingClientRect().bottom - box.top + scroller.scrollTop;
        if (top >= 0 && bottom - top <= scroller.clientHeight) {
          scroller.scrollTop = top;
          return;
        }
      }
      field.scrollIntoView({ block: 'nearest' });
    });
  }
  if (window.visualViewport) window.visualViewport.addEventListener('resize', keepFieldInView);

  // An answer of this browser that the server refused because another
  // device had answered first: the question is settled, and says by whom
  // once the stream has it.
  const unlisten = onOutbox((news) => {
    const one = item();
    if (news.type !== 'elsewhere' || !one || news.payload.ask !== one.ask.id || st.closed) return;
    st.phase = 'elsewhere';
    forgetDraft(one.ask.id);
    draw();
  });

  // An answer on its way that the server refused for good gives the
  // questions back, with the reason, to be sent again.
  const unrefused = chatOutbox().onChange(() => {
    const one = item();
    if (st.closed || !one || st.phase !== 'sent') return;
    const pending = pendingAnswer(one.chatId, one.ask.id);
    if (!pending || pending.state !== 'failed') {
      // "Saved" or "Sending" follows the connection.
      draw();
      return;
    }
    st.refused = pending;
    st.phase = 'ask';
    draw();
  });

  /* ---------------------------------------------------------- drawing */

  function questionsOf() { return askQuestions(item().ask); }

  // waitingAfter is how many other chats have questions the walk comes to
  // after this one: still open, and not answered from here already.
  function waitingAfter(one) {
    const chats = new Set();
    for (const other of st.items.slice(st.at + 1)) {
      if (other.chatId === one.chatId || other.ask.answered) continue;
      const pending = pendingAnswer(other.chatId, other.ask.id);
      if (pending && pending.state !== 'failed') continue;
      chats.add(other.chatId);
    }
    return chats.size;
  }

  // doubt is the connection line while what the dialog shows may be old -
  // connecting again, checking a quiet stream, offline - and null while it
  // is live, or polled and current. The page's first connect is no doubt:
  // the dialog read its questions from the server as it opened.
  function doubt() {
    const conn = connection ? connection() : null;
    return conn && !conn.first && (conn.kind === 'connecting' || conn.kind === 'offline') ? conn : null;
  }

  // connHtml is Home's connection line as the dialog says it: a DS alert
  // under the top bar. A question still to be answered may have been
  // answered on another device meanwhile, and nothing would have said so.
  function connHtml(conn) {
    return html`<div class="${'ds-alert ' + (conn.kind === 'offline' ? 'ds-tone-error' : 'ds-tone-warning') + ' so-q-conn'}" role="status" data-ds-key="conn" data-status="${conn.kind}">${raw(icon('wifiOff', 20))}<span class="ds-alert__text"><span class="so-q-conn-words">${conn.words}</span>${
      st.phase === 'ask' ? html`<span class="so-q-conn-detail">This question may already have been answered.</span>` : ''
    }</span></div>`;
  }

  function draw(focus = false) {
    const one = item();
    if (!one) { close(); return; }
    const ask = one.ask;
    const payload = ask.payload || {};
    const questions = questionsOf();
    const step = Math.max(0, Math.min(st.draft.step || 0, Math.max(0, questions.length - 1)));
    st.draft.step = step;
    const q = questions[step];
    const last = step >= questions.length - 1;
    const session = one.session || {};
    const others = waitingAfter(one);
    const settled = settledNow();
    const conn = settled ? null : doubt();
    st.connSaid = conn ? conn.kind + ':' + conn.words + ':' + st.phase : '';
    shell.toggleAttribute('data-stale', !!conn);
    // The top bar: Close, whose questions these are - the chat's agent and
    // name - and, when the walk goes on to other chats' questions after
    // these, how many chats wait ("+1 more chat"); Open chat at its end.
    // "Questions · 1 of 2" over "Question 1 of 5" counted two different
    // things the same way (B-38). The connection line comes under it while
    // the connection is not live. The batch's title, when it has context,
    // is the context's own row rather than a row of its own.
    const title = session.title || 'Chat';
    morph(shell, html`<div class="so-q-top" data-ds-key="top"><button class="ds-btn ds-btn--quiet ds-btn--icon so-q-close" type="button" data-action="close" aria-label="Close" data-tip="Close">${raw(icon('close', 20))}</button><span class="so-q-top-mark" aria-hidden="true">${raw(agentMarkHtml(session.harness || '', 24))}</span><span class="so-q-top-title so-ellipsis" data-tip="${title}">${title}</span>${
      others ? html`<span class="so-q-top-more">${'+' + chatsWord(others)}</span>` : ''
    }${
      openChat ? html`<button class="ds-btn ds-btn--quiet ds-btn--icon so-q-open" type="button" data-action="open-chat" aria-label="Open the chat" data-tip="Open the chat">${raw(icon('external', 20))}</button>` : ''
    }</div>${
      conn ? connHtml(conn) : ''
    }
<div class="so-q-scroll" data-ds-key="${'scroll:' + ask.id}">${settled ? doneHtml(ask) : html`<div class="so-q-body so-ask-body" data-ds-key="${'q:' + ask.id + ':' + step}"${st.phase === 'sent' ? html` data-state="pending"` : ''}>${
      step === 0 && payload.context ? contextHtml('ctx', payload.context, payload.title || 'About these questions', !!payload.title)
        : step === 0 && payload.title ? html`<p class="so-ask-title">${payload.title}</p>` : ''
    }${step === 0 ? sectionsHtml('sec', sectionsOf(payload)) : ''}${step === 0 ? stepsHtml('steps', payload.steps) : ''}${st.refused ? html`<div class="ds-alert ds-tone-error so-refused" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${'Your answer was not taken: ' + (st.refused.error || 'the server refused it.') + ' Send it again, or change it first.'}</span></div>` : ''}${q ? questionHtml(q, place(one, step, questions.length), step, last) : ''}${
      st.draft.asking ? followUpHtml() : ''
    }${last && !st.draft.asking ? generalHtml() : ''}</div>`}${
      st.phase === 'sent' ? html`<div class="ds-alert so-q-status" role="status">${raw(icon('clock', 20))}<span class="ds-alert__text">${navigator.onLine === false ? 'Saved. Your answer goes out when the connection is back.' : 'Sending your answer…'}</span></div>` : ''
    }</div>
<div class="so-q-actions" data-ds-key="actions">${actionsHtml({ step, last })}</div>`);
    if (focus) {
      arm();
      firstFocus().focus({ preventScroll: true });
      bringUp();
    }
  }

  // firstFocus is where a question is read from: its heading, which a
  // screen reader starts on and where no key chooses anything - or, at a
  // desk, a question whose answer is typed (text, a number): its field, so
  // that what is typed lands in it without a click first. A phone keeps
  // the heading: a field the page focuses raises no keyboard there. A
  // question left asking the agent back opens on that question to the agent
  // (at a desk, its field): it is what is left to type.
  function firstFocus() {
    const heading = shell.querySelector('.so-q-text') || shell;
    if (touchScreen() || st.phase !== 'ask') return heading;
    if (st.draft.asking) return shell.querySelector('#ask-all-followUp') || heading;
    const q = questionsOf()[st.draft.step || 0];
    const kind = q ? kindOf(q) : '';
    if (kind !== 'text' && kind !== 'number') return heading;
    return shell.querySelector('#' + CSS.escape('ask-' + q.id + '-other')) || heading;
  }

  // A context behind its row: "Why this matters", or the batch's title
  // (`titled`), which opens onto what the agent said about the questions.
  // On a short screen "Why this matters" is its icon beside the question
  // (so-question.css), and its words are then its tip.
  function contextHtml(key, text, label, titled = false, glyph = 'info') {
    const open = st.details.has(key);
    const tip = !titled && SHORT_SCREEN.matches ? label : '';
    return html`<details class="ds-collapsible so-ask-context" data-open-key="${key}"${open ? html` open` : ''}><summary class="ds-pressable so-ask-context__head"${tip ? html` data-tip="${tip}"` : ''}>${raw(icon(glyph, 16))}<span${titled ? html` class="so-ask-title"` : ''}>${label}</span>${raw(icon('chevronDown', 20, 'ds-chevron'))}</summary><div class="so-ask-context__body so-md">${md(text)}</div></details>`;
  }

  // stepsHtml is what the person has to do before they can answer, in the
  // agent's order: a numbered list that always shows.
  function stepsHtml(key, steps) {
    const list = Array.isArray(steps) ? steps.filter((step) => typeof step === 'string' && step.trim()) : [];
    if (!list.length) return '';
    return html`<section class="so-ask-steps" data-ds-key="${key}" aria-label="Before you answer"><p class="so-ask-steps__head">${raw(icon('list', 16))}<span>Before you answer</span></p><ol class="so-ask-steps__list">${
      list.map((step, i) => html`<li class="so-md" data-ds-key="${key + ':' + i}">${md(step)}</li>`)
    }</ol></section>`;
  }

  // sectionsHtml is the agent's further texts, each under its own title: a
  // warning always shows, as a warning; the others fold as the context does
  // (unfolded when the agent asked for that).
  function sectionsHtml(key, sections) {
    return sections.map((sec, i) => {
      const k = key + ':' + i;
      if (sec.tone === 'warning') {
        return html`<div class="ds-alert ds-tone-warning so-ask-section" data-ds-key="${k}">${raw(icon('alert', 20))}<div class="ds-alert__text"><p class="ds-alert__title">${sec.title}</p><div class="so-md">${md(sec.body)}</div></div></div>`;
      }
      return contextHtml(k, sec.body, sec.title, true, sec.tone === 'success' ? 'checkCircle' : 'info');
    });
  }

  // place is where the question on screen stands among this chat's
  // questions in the walk, every ask of the chat counted: "Question 2 of
  // 3" when the agent asked three times, as the top bar's count says.
  function place(one, step, count) {
    const mine = st.items.filter((other) => other.chatId === one.chatId);
    let before = 0;
    let total = 0;
    for (const other of mine) {
      const n = other === one ? count : Math.max(1, ((other.ask.payload || {}).questions || []).length);
      if (mine.indexOf(other) < mine.indexOf(one)) before += n;
      total += n;
    }
    return { n: before + step + 1, of: total };
  }

  function questionHtml(q, at, step, last) {
    const a = st.draft.answers[q.id];
    const kind = kindOf(q);
    const options = kind === 'confirm'
      ? [{ id: 'yes', label: 'Yes' }, { id: 'no', label: 'No' }]
      : (q.options || []).slice(0, 12);
    const multi = kind === 'multi';
    const delegate = q.allow_delegate !== false;
    const hintWords = multi ? multiHint(q) : '';
    const problem = st.problem && st.problem.q === q.id ? st.problem.text : '';
    return html`<div class="so-q-step">${at.of > 1 ? html`<span>${'Question ' + at.n + ' of ' + at.of}</span>` : ''}${q.header ? html`<span class="so-q-chip">${q.header}</span>` : ''}${q.required === true ? html`<span class="so-q-chip">Required</span>` : ''}</div>
<h2 class="so-q-text" tabindex="-1">${q.question || q.header || ''}</h2>${blocksHtml()}${q.context ? contextHtml('qctx:' + q.id, q.context, 'Why this matters') : ''}${
      sectionsHtml('qsec:' + q.id, sectionsOf(q))}${stepsHtml('qsteps:' + q.id, q.steps)}${
      hintWords ? html`<p class="so-q-detail">${hintWords}</p>` : ''
    }${options.length ? html`<div class="so-q-options" role="group" aria-label="${q.question || 'Options'}">${options.map((option, i) => optionHtml(q, option, i, multi, a))}</div>` : ''}${
      kind === 'text' ? fieldHtml(q.id, 'other', 'Your answer', a.other, 3, last ? 'send' : 'next') : ''
    }${kind === 'number' ? numberHtml(q, a, !!problem, last ? 'send' : 'next') : ''}${
      hasOptions(q) ? wordsHtml(q, a, last ? 'send' : 'next') : ''
    }${kind === 'number' && (a.noting || a.note) ? fieldHtml(q.id, 'note', 'A note to the agent', a.note, 2, last ? 'send' : 'next') : ''}${filesListHtml(q.id)}${
      problem ? html`<div class="ds-alert ds-tone-error so-ask-problem" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${problem}</span></div>` : ''
    }<div class="so-ask-extras">${
      delegate ? html`<button class="ds-btn ds-btn--quiet so-ask-delegate" type="button" data-action="delegate" data-q="${q.id}" aria-pressed="${a.delegated ? 'true' : 'false'}">${raw(icon('sparkles', 16))}You decide</button>` : ''
    }${kind === 'number' && !(a.noting || a.note) ? html`<button class="ds-btn ds-btn--quiet so-ask-note" type="button" data-action="note" data-q="${q.id}">${raw(icon('compose', 16))}Add a note</button>` : ''
    }</div>`;
  }

  // blocksHtml is what waits for the answer, as the agent said it
  // (askBlocks): one line under the question.
  function blocksHtml() {
    const blocks = askBlocks(item().ask);
    return blocks ? html`<p class="so-q-detail so-q-blocks">${'Waiting for this: ' + blocks}</p>` : '';
  }

  function multiHint(q) {
    const min = Number(q.min) || 0;
    const max = Number(q.max) || 0;
    if (min && max) return 'Choose ' + (min === max ? min : min + ' to ' + max) + '.';
    if (max) return 'Choose up to ' + max + '.';
    if (min) return 'Choose at least ' + min + '.';
    return 'Choose any.';
  }

  function optionHtml(q, option, i, multi, a) {
    const id = String(option.id ?? option.label);
    const chosen = !a.delegated && a.selected.includes(id);
    const detailKey = 'opt:' + q.id + ':' + id;
    const open = st.details.has(detailKey);
    return html`<div class="so-ask-option" data-ds-key="${'o:' + id}"><button class="ds-card ds-card--interactive so-q-option" type="button" data-action="choose" data-q="${q.id}" data-option="${id}" aria-pressed="${chosen ? 'true' : 'false'}"${multi ? html` data-multi` : ''}><span class="so-q-option-row"><span class="so-q-option-key" aria-hidden="true">${chosen ? raw(icon('check', 20)) : String(i + 1)}</span><span class="so-q-option-text"><span class="so-q-option-label">${option.label || id}</span>${
      option.description ? html`<span class="so-q-option-desc">${option.description}</span>` : ''
    }${option.recommended ? html`<span class="ds-status ds-tone-success so-q-recommended">${raw(icon('thumbUp', 16))}<span>Recommended</span></span>` : ''}</span></span></button>${
      option.details ? html`<button class="ds-btn ds-btn--text ds-sm so-ask-more" type="button" data-action="details" data-key="${detailKey}" aria-expanded="${open ? 'true' : 'false'}">${open ? 'Fewer details' : 'Details'}${raw(icon('chevronDown', 16, 'ds-chevron'))}</button>${open ? html`<div class="so-ask-details so-md">${md(option.details)}</div>` : ''}` : ''
    }</div>`;
  }

  // filesListHtml is the files of one scope, as chips under its field.
  function filesListHtml(scope) {
    const list = tray(scope);
    return list.length ? html`<ul class="so-uploads so-q-files" data-ds-key="${'files:' + scope}" aria-label="Attached files">${filesHtml(list, scope)}</ul>` : '';
  }

  // A field of one's own words, with its paperclip and its microphone: a
  // file chosen, or pasted into the field, goes with the answer it belongs
  // to (the question's, or ALL for the whole answer's). Enter in it presses
  // the dialog's main button (`key` names it for the keyboard: "next" on
  // Next, "send" on Send answers or Send question); Shift+Enter is a new
  // line.
  function fieldHtml(qid, field, label, value, rows, key = 'send', scope = qid) {
    const fid = 'ask-' + qid + '-' + field;
    return html`<div class="ds-field so-q-own" data-ds-key="${fid}"><label class="ds-field__label" for="${fid}">${label}</label><div class="ds-field__row ds-field__row--top"><textarea class="ds-input so-q-own-field" id="${fid}" rows="${rows}" enterkeyhint="${key}" data-q="${qid}" data-field="${field}" data-scope="${scope}">${value || ''}</textarea><button class="ds-btn ds-btn--quiet ds-btn--icon so-q-attach" type="button" data-action="attach" data-scope="${scope}" aria-label="Attach files" data-tip="Attach files">${raw(icon('paperclip', 20))}</button><button class="ds-btn ds-btn--quiet ds-btn--icon so-mic" type="button" data-action="dictate" data-target="${fid}" aria-label="${'Dictate ' + label.charAt(0).toLowerCase() + label.slice(1)}" data-tip="Dictate">${faces(raw(icon('mic', 20)), '')}</button></div></div>`;
  }

  // wordsHtml is a question of options' one field for the person's words.
  // Its label says what they are taken as: the answer while nothing is
  // chosen, a note to the choice once something is (wordsOf).
  function wordsHtml(q, a, key) {
    const note = a.delegated || a.selected.length > 0 || !ownAllowed(q);
    const label = note ? 'A note to the agent (optional)' : 'Or answer in your own words';
    return fieldHtml(q.id, 'other', label, a.other, 2, key);
  }

  function numberHtml(q, a, invalid, key) {
    const fid = 'ask-' + q.id + '-other';
    const range = [q.min !== undefined ? 'at least ' + q.min : '', q.max !== undefined ? 'at most ' + q.max : ''].filter(Boolean).join(', ');
    return html`<div class="ds-field so-q-own" data-ds-key="${fid}"><label class="ds-field__label" for="${fid}">A number${range ? html` <span class="so-ask-range">${'(' + range + ')'}</span>` : ''}</label><input class="ds-input so-ask-number" id="${fid}" type="text" inputmode="decimal" enterkeyhint="${key}" autocomplete="off" data-q="${q.id}" data-field="other" value="${a.other || ''}"${invalid ? html` aria-invalid="true"` : ''}></div>`;
  }

  function generalHtml() {
    return st.draft.general || st.details.has('general') || tray(ALL).length
      ? html`${fieldHtml('all', 'general', 'Anything else the agent should know', st.draft.general, 2, 'send', ALL)}${filesListHtml(ALL)}`
      : html`<button class="ds-btn ds-btn--quiet so-ask-general" type="button" data-action="general">${raw(icon('compose', 16))}Anything else?</button>`;
  }

  function followUpHtml() {
    return html`<div class="so-ask-followup">${fieldHtml('all', 'followUp', 'Your question to the agent', st.draft.followUp, 3, 'send', ALL)}${filesListHtml(ALL)}<p class="so-q-detail">The agent answers it first, and then asks again.</p></div>`;
  }

  function doneHtml(ask) {
    if (st.phase === 'withdrawn') {
      return html`<div class="ds-empty so-q-finished" role="status" data-ds-key="withdrawn"><span class="ds-empty__disc" aria-hidden="true">${raw(icon('undo', 24))}</span><p class="ds-empty__title">The agent withdrew this question</p><p class="ds-empty__text">${
        ask.closedReason ? ask.closedReason : 'It no longer needs an answer.'
      }</p></div>`;
    }
    const elsewhere = st.phase === 'elsewhere';
    return html`<div class="ds-empty so-q-finished" role="status" data-ds-key="done"><span class="ds-empty__disc" aria-hidden="true">${raw(icon('check', 24))}</span><p class="ds-empty__title">${elsewhere ? 'Answered on another device' : 'Answered'}</p>${
      elsewhere ? html`<p class="ds-empty__text">${(ask.byDevice ? 'On ' + ask.byDevice + '. ' : '') + 'Nothing was sent from here.'}</p>` : ''
    }</div>`;
  }

  function actionsHtml({ step, last }) {
    const reading = st.speaking ? 'Stop reading' : 'Read aloud';
    // Without a Text-to-Speech key the tip says why a press only explains,
    // as Speak's and Status's do for OpenRouter's.
    const readTip = !st.speaking && ttsKey() === false ? 'Needs a Text-to-Speech key (Admin, Voice)' : reading;
    const read = html`<button class="ds-btn ds-btn--icon so-q-big so-q-read" type="button" data-action="read" aria-pressed="${st.speaking ? 'true' : 'false'}" aria-label="${reading}" data-tip="${readTip}">${raw(icon(st.speaking ? 'stop' : 'speak', 20))}</button>`;
    if (settledNow()) {
      return html`<button class="ds-btn ds-btn--filled so-q-big so-q-send" type="button" data-action="next">${st.at < st.items.length - 1 ? 'Next question' : 'Close'}</button>`;
    }
    if (st.phase === 'sent') {
      const more = st.at < st.items.length - 1;
      return html`${read}<button class="ds-btn so-q-big" type="button" data-action="${more ? 'next' : 'close'}">${more ? 'Next question' : 'Close'}</button>`;
    }
    if (st.draft.asking) {
      return html`${read}<button class="ds-btn ds-btn--icon so-q-big so-q-back" type="button" data-action="ask-cancel" aria-label="Back to the questions" data-tip="Back to the questions">${raw(icon('arrowLeft', 20))}</button><button class="ds-btn ds-btn--filled so-q-big so-q-send" type="button" data-action="send">Send question</button>`;
    }
    return html`${read}<button class="ds-btn ds-btn--icon so-q-big so-ask-back" type="button" data-action="ask-back" aria-label="Ask the agent back" data-tip="Ask back: a question to the agent first">${raw(icon('chat', 20))}</button>${
      step > 0 ? html`<button class="ds-btn ds-btn--icon so-q-big so-q-back" type="button" data-action="back" aria-label="Previous question" data-tip="Previous question">${raw(icon('arrowLeft', 20))}</button>` : ''
    }<button class="ds-btn ds-btn--filled so-q-big so-q-send" type="button" data-action="${last ? 'send' : 'forward'}">${last ? 'Send answers' : 'Next'}</button>`;
  }

  /* ---------------------------------------------------------- reading */

  // sayable is what Read aloud says: the batch's title and context with the
  // first question, then the question, its context and its options.
  function sayable() {
    const one = item();
    const payload = one.ask.payload || {};
    const step = st.draft.step || 0;
    const q = questionsOf()[step];
    const parts = [];
    if (step === 0) parts.push(payload.title || '', payload.context || '', ...sayableExtras(payload));
    if (q) {
      parts.push(q.question || q.header || '');
      const blocks = askBlocks(one.ask);
      if (blocks) parts.push('Waiting for this: ' + blocks);
      if (q.context) parts.push(q.context);
      parts.push(...sayableExtras(q));
      const options = kindOf(q) === 'confirm' ? [{ label: 'Yes' }, { label: 'No' }] : (q.options || []);
      options.forEach((option, i) => {
        parts.push((i + 1) + ': ' + (option.label || option.id) + (option.description ? '. ' + option.description : '') + '.');
      });
    }
    return parts.filter(Boolean).join('\n');
  }

  // sayableExtras is what Read aloud says of a batch's or a question's own
  // texts: the warnings and the sections shown unfolded, then the steps.
  function sayableExtras(of) {
    const out = sectionsOf(of).filter((sec) => sec.tone === 'warning' || sec.open).map((sec) => sec.title + '. ' + sec.body);
    const steps = Array.isArray(of.steps) ? of.steps.filter((step) => typeof step === 'string' && step.trim()) : [];
    if (steps.length) out.push('Before you answer:', ...steps.map((step, i) => (i + 1) + '. ' + step));
    return out;
  }

  async function toggleRead(opener) {
    if (st.speaking) { st.speaking = false; stopSpeaking(); draw(); return; }
    // Nothing is sent that the server can only refuse: without a key the
    // press says where one is added (Close / Open Admin), no error toast
    // over the question.
    if (ttsKey() === false && await ttsMissing()) {
      if (!st.closed) draw();
      explainNoKey('read', opener && opener.isConnected ? opener : null);
      return;
    }
    st.speaking = true;
    draw();
    try { await speak(sayable()); } catch { /* voice.js says why */ }
    st.speaking = false;
    if (!st.closed) draw();
  }

  /* ---------------------------------------------------------- answering */

  // submit puts the answer on its way. The draft stays until the question is
  // answered: a refusal gives the questions back as they were.
  function submit(answer) {
    const one = item();
    save();
    st.refused = null;
    st.phase = 'sent';
    queueAnswer(one.chatId, one.ask.id, answer);
    draw();
  }

  // check holds the step on a problem with its answer, and says what it is.
  function check(q, final = false) {
    const text = q ? problemOf(q, st.draft.answers[q.id], { final }) : '';
    st.problem = text ? { q: q.id, text, final } : null;
    return !text;
  }

  function sendAnswers() {
    const questions = questionsOf();
    if (!st.draft.asking) {
      for (let i = 0; i < questions.length; i += 1) {
        if (!check(questions[i], true)) {
          st.draft.step = i;
          save();
          draw(true);
          return;
        }
      }
    }
    submit(answerOf(item().ask, st.draft));
  }

  function choose(qid, optionId) {
    const q = questionsOf().find((one) => one.id === qid);
    const a = st.draft.answers[qid];
    a.delegated = false;
    a.touched = true;
    if (kindOf(q) === 'multi') {
      const at = a.selected.indexOf(optionId);
      if (at >= 0) a.selected.splice(at, 1);
      else if (!(Number(q.max) && a.selected.length >= Number(q.max))) a.selected.push(optionId);
      else toast('Choose up to ' + q.max + '.');
    } else {
      // A second tap lets the option go again (a preselected default too):
      // what was written is then the answer, not a note (wordsOf). What was
      // written stays either way.
      a.selected = a.selected.length === 1 && a.selected[0] === optionId ? [] : [optionId];
    }
    if (st.problem && st.problem.q === qid) st.problem = null;
    save();
    draw();
  }

  shell.addEventListener('click', async (event) => {
    // A link in the agent's text to a page or a Markdown file of the chat
    // opens in a new tab (session.js chatDocTab): the dialog covers the chat
    // and the column beside it, and the browser alone would ask Socrates for
    // a file path as if it were one of its own pages.
    const link = event.target.closest('.so-md a[href]');
    if (link && docLink && event.button === 0 && !event.shiftKey && !event.altKey && item()
      && docLink(link.getAttribute('href'), item().chatId)) {
      event.preventDefault();
      return;
    }
    // Opening and closing a context is the dialog's own state, so that a
    // redraw keeps it the way the person left it.
    const summary = event.target.closest('summary');
    if (summary && summary.parentElement && summary.parentElement.dataset.openKey) {
      event.preventDefault();
      const key = summary.parentElement.dataset.openKey;
      if (st.details.has(key)) st.details.delete(key); else st.details.add(key);
      draw();
      return;
    }
    const target = event.target.closest('[data-action]');
    if (!target || !shell.contains(target)) return;
    const qid = target.dataset.q;
    switch (target.dataset.action) {
      case 'close': close(); break;
      case 'image': {
        // Every image of the question, in its order, from this one.
        const all = [...shell.querySelectorAll('[data-action="image"]')];
        lightbox(all.map((one) => ({ src: one.dataset.src, name: one.dataset.name })), Math.max(0, all.indexOf(target)), target);
        break;
      }
      case 'open-chat': { const one = item(); close(); if (openChat) openChat(one.chatId); break; }
      case 'choose': choose(qid, target.dataset.option); break;
      case 'delegate': {
        const a = st.draft.answers[qid];
        a.delegated = !a.delegated;
        a.touched = true;
        // What was written stays, as a note to "You decide" (wordsOf); a
        // text or number answer goes with the answer it was.
        if (a.delegated) { a.selected = []; if (!hasOptions(questionsOf().find((one) => one.id === qid))) a.other = ''; }
        st.problem = null;
        save();
        draw();
        break;
      }
      case 'note': st.draft.answers[qid].noting = true; draw(); focusField('ask-' + qid + '-note'); break;
      case 'general': st.details.add('general'); draw(); focusField('ask-all-general'); break;
      case 'details': {
        const key = target.dataset.key;
        if (st.details.has(key)) st.details.delete(key); else st.details.add(key);
        draw();
        break;
      }
      case 'forward': {
        const q = questionsOf()[st.draft.step || 0];
        if (!check(q)) { draw(); break; }
        if (q) st.draft.answers[q.id].touched = true;
        st.draft.step += 1;
        save();
        draw(true);
        break;
      }
      case 'back': st.problem = null; st.draft.step = Math.max(0, st.draft.step - 1); save(); draw(true); break;
      case 'ask-back': st.draft.asking = true; st.problem = null; save(); draw(); focusField('ask-all-followUp'); break;
      case 'ask-cancel': st.draft.asking = false; save(); draw(); break;
      case 'send':
        if (st.draft.asking && !String(st.draft.followUp || '').trim()) {
          focusField('ask-all-followUp');
          toast('Write the question first.');
          break;
        }
        if (waitingFiles()) {
          toast(waitingFiles());
          break;
        }
        sendAnswers();
        break;
      case 'attach':
        picker.dataset.scope = target.dataset.scope || ALL;
        picker.click();
        break;
      case 'file-remove': {
        const scope = target.dataset.scope || ALL;
        const list = tray(scope);
        const at = list.findIndex((entry) => entry.key === target.dataset.key);
        if (at >= 0) letGo(list.splice(at, 1));
        storeFiles(item().ask.id, scope);
        draw();
        break;
      }
      case 'file-retry': {
        const scope = target.dataset.scope || ALL;
        const entry = tray(scope).find((one) => one.key === target.dataset.key);
        if (entry) { upload(item(), scope, entry); draw(); }
        break;
      }
      case 'next': next(); break;
      case 'read': toggleRead(target); break;
      case 'dictate': {
        if (recPhase() !== 'idle') return;
        const field = shell.querySelector('#' + CSS.escape(target.dataset.target));
        const text = await M.busy(target, () => record({ opener: target }));
        if (text && field && field.isConnected) {
          field.value = field.value ? field.value.replace(/\s*$/, ' ') + text : text;
          field.dispatchEvent(new Event('input', { bubbles: true }));
        }
        break;
      }
      default: break;
    }
  });

  // focusField is a field a button just brought (Add a note,
  // Anything else?, Ask the agent back): asked for by a tap, so it takes the
  // keyboard at once, not at a second tap, and comes into sight with it.
  function focusField(fid) {
    const field = shell.querySelector('#' + CSS.escape(fid));
    typeHere(field);
    showField(field);
  }

  shell.addEventListener('input', (event) => {
    const field = event.target.closest('[data-field]');
    if (!field) return;
    const name = field.dataset.field;
    if (name === 'general' || name === 'followUp') {
      st.draft[name] = field.value;
      save();
      return;
    }
    const qid = field.dataset.q || '';
    const q = questionsOf().find((one) => one.id === qid);
    const a = st.draft.answers[qid];
    if (!a || !q) return;
    a[name] = field.value;
    a.touched = true;
    let redraw = false;
    // A text or number answer typed takes the place of "You decide"; to a
    // question of options the words go beside the choice (wordsOf).
    if (name === 'other' && field.value.trim() && !hasOptions(q) && a.delegated) {
      a.delegated = false;
      redraw = true;
    }
    // A problem said about this answer is asked again as it is typed, the
    // way it was asked at first: once the answer is right it goes, and the
    // field is no longer marked, rather than staying beside a good value
    // until the next Send.
    if (st.problem && st.problem.q === qid) {
      const text = problemOf(q, a, { final: st.problem.final });
      if (text !== st.problem.text) {
        st.problem = text ? { ...st.problem, text } : null;
        redraw = true;
      }
    }
    save();
    // The field keeps its focus and its text through the redraw (morph
    // never replaces the focused element); it only runs when the buttons
    // beside it, or the problem under it, have something new to say.
    if (redraw) draw();
  });

  picker.addEventListener('change', () => {
    addFiles(picker.dataset.scope || ALL, [...picker.files]);
    picker.value = '';
  });
  // A file pasted into a field of the person's words goes with that field's
  // answer, as one pasted into the composer goes with the message.
  shell.addEventListener('paste', (event) => {
    const field = event.target.closest && event.target.closest('.so-q-own-field');
    const pasted = [...(event.clipboardData ? event.clipboardData.files : [])];
    if (!field || !pasted.length) return;
    event.preventDefault();
    addFiles(field.dataset.scope || ALL, pasted);
  });
  // Files dropped on the dialog go with the question on screen (DS's drop
  // edge while they are over it).
  const drops = DS.dom.dropzone(shell, { input: null, multiple: true, onFiles: (files) => addFiles(dropScope(), files) });

  // A click with a pointer behind it (detail > 0: a key's click has none)
  // on a button that is still arming is a stray tap, and goes nowhere.
  shell.addEventListener('click', (event) => {
    if (!event.detail || !shell.hasAttribute('data-arming')) return;
    if (!event.target || !event.target.closest || !event.target.closest(ARMED)) return;
    event.preventDefault();
    event.stopPropagation();
  }, true);

  dialog.addEventListener('close', () => close());
  dialog.addEventListener('keydown', (event) => {
    // Enter in a field of the dialog presses its main button - Next, Send
    // answers or Send question - as everywhere a message is written;
    // Shift+Enter is a new line.
    if (event.key === 'Enter' && !event.shiftKey && !event.isComposing && st.phase === 'ask'
      && event.target.closest('.so-q-own-field, .so-ask-number')) {
      event.preventDefault();
      shell.querySelector('.so-q-send')?.click();
      return;
    }
    if (event.target.closest('textarea, input') || st.phase !== 'ask') return;
    if (!/^[1-9]$/.test(event.key)) return;
    const option = shell.querySelectorAll('.so-q-option')[Number(event.key) - 1];
    if (option) { event.preventDefault(); option.click(); }
  });

  current = {
    jump(list, at) {
      st.items = list.slice();
      st.at = Math.max(0, Math.min(at, list.length - 1));
      load();
      draw(true);
    },
    extend,
    close,
    filesChanged(askId) {
      const one = item();
      if (!st.closed && one && one.ask.id === askId && st.phase === 'ask') draw();
    },
  };
  load();
  draw();
  arm();
  // The line follows the connection, and is said again while it is down;
  // a dialog whose line has not changed is not drawn again.
  if (connection) {
    st.connTimer = setInterval(() => {
      if (st.closed || !item()) return;
      const conn = settledNow() ? null : doubt();
      if ((conn ? conn.kind + ':' + conn.words + ':' + st.phase : '') !== st.connSaid) draw();
    }, CONN_EVERY);
  }
  showOverlay(dialog).then(() => {
    firstFocus().focus({ preventScroll: true });
    bringUp();
  });
  return current;
}
