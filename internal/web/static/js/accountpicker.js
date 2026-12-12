// The account picker of a chat (REBUILD.md §4.3): the account the chat runs
// on, at the start of the line under the top bar, and a menu of the agent's
// accounts with how much of each window is used, when a limit renews and
// which one has the most left. Picking another while a turn runs asks
// whether to stop the turn and go on with the new account now, or to let
// the turn finish first.
//
// The chat view hands it the line's account slot (drawAccount). With one
// account there is nothing to pick, and the slot says its name only. A chat
// whose account was deleted says "No account" and opens the menu on any
// number of accounts; its composer holds a message until one is chosen
// (holdForAccount).

import { el, toast, errorMessage, openDialog } from './api.js';
import * as accounts from './accounts.js';
import { chatOutbox } from './chatoutbox.js';
import { DS, html, raw, icon, morph, showOverlay, hideOverlay } from './ui.js';

// The latest chat each slot was drawn for, so a press and a new list read
// what the composer last said rather than what it said when it was wired.
const drawnFor = new Map();
let menu = null;

// removedOf is the name of the account a chat ran on when it was deleted:
// the chat has none until the person chooses one (the server's
// accountremoval.go), and '' for a chat that has one.
function removedOf(session) {
  return (session.options && session.options.account_removed) || '';
}

// currentOf is the account a chat runs on: what its journal says, else what
// its row was started with; none for a chat whose account was deleted.
function currentOf(session, chat) {
  if (removedOf(session)) return '';
  return (chat && chat.account) || (session.options && session.options.account) || '';
}

// pendingOf is the account a switch asked for is on its way to, or null.
function pendingOf(session, chat) {
  const to = chat && chat.pendingSwitch ? chat.pendingSwitch.to : '';
  return to && to !== currentOf(session, chat) ? accounts.byId(to) : null;
}

/**
 * drawAccount draws a chat's account into slot: its name as a link that
 * opens the menu when the agent has accounts to choose between, else the
 * name as a label. It answers whether there is anything to show.
 */
export function drawAccount(slot, ctx) {
  const shown = draw(slot, ctx);
  slot.hidden = !shown;
  return shown;
}

function draw(slot, { session, chat, error }) {
  if (!session) return false;
  drawnFor.set(slot, { session, chat, error });
  for (const known of drawnFor.keys()) if (!known.isConnected && known !== slot) drawnFor.delete(known);
  const removed = removedOf(session);
  if (removed && !pendingOf(session, chat)) {
    // No account: the link says so and opens the menu to choose one, with
    // however many accounts there are to choose from.
    const tip = removed + ' was deleted. Choose an account to go on.';
    morph(slot, html`<span class="so-chat__account-none">${raw(icon('alertCircle', 16))}</span><button class="ds-link-btn ds-link-btn--quiet so-chat__account-btn" type="button" data-action="account" aria-haspopup="menu" aria-expanded="false" aria-label="${'No account: ' + tip}" data-tip="${tip}" data-state="none"><span class="so-chat__account-text so-ellipsis">No account</span></button>`);
    wire(slot);
    return true;
  }
  if (offered(session, currentOf(session, chat)).length < 2) {
    const id = currentOf(session, chat);
    // The id stands in for a name only once the server's list is in: on a
    // first visit the line stays empty while the list is on its way rather
    // than read as a raw "a-…" id until it comes.
    const label = id ? accounts.labelOf(id) || (accounts.settled() ? id : '') : '';
    const account = id ? accounts.byId(id) : null;
    morph(slot, label ? html`<span class="so-chat__account-label" data-tip="${'Account: ' + label}">${raw(icon(accounts.glyph(account), 16))}<span class="so-ellipsis">${label}</span></span>` : '');
    return !!label;
  }
  const current = accounts.byId(currentOf(session, chat));
  const pending = pendingOf(session, chat);
  const name = current ? current.label : 'Account';
  const words = pending ? name + ' → ' + pending.label : name;
  const usage = current ? accounts.usageWords(current) : '';
  const renew = current ? accounts.renewal(current) : '';
  const tip = [pending ? pending.label + ' takes over after this turn' : '', usage, renew].filter(Boolean).join(' · ') || 'Account';
  // The name is a link that opens the menu, not a padded button: the line
  // stays as low as its text.
  morph(slot, html`${raw(icon(renew ? 'clock' : accounts.glyph(current), 16))}<button class="ds-link-btn ds-link-btn--quiet so-chat__account-btn" type="button" data-action="account" aria-haspopup="menu" aria-expanded="false" aria-label="${'Account: ' + words}" data-tip="${tip}"${renew ? html` data-state="limited"` : ''}><span class="so-chat__account-text so-ellipsis">${words}</span></button>`);
  wire(slot);
  return true;
}

function wire(slot) {
  if (slot.dataset.wired) return;
  slot.dataset.wired = '1';
  slot.addEventListener('click', (event) => {
    const button = event.target.closest('[data-action="account"]');
    if (button) openMenu(slot, button);
  });
}

/**
 * holdForAccount is the composer's word before it sends: for a chat without
 * an account it opens the account menu, says why in the chat's dock, and
 * answers true - the message stays where it was written until an account is
 * chosen. A chat with an account answers false.
 */
export function holdForAccount(slot) {
  const ctx = drawnFor.get(slot);
  if (!ctx || !ctx.session) return false;
  const removed = removedOf(ctx.session);
  if (!removed || pendingOf(ctx.session, ctx.chat)) return false;
  if (ctx.error) ctx.error('This chat has no account: ' + removed + ' was deleted. Choose an account, then send again.');
  const button = slot.querySelector('[data-action="account"]');
  if (button && !(menu && !menu.hidden)) openMenu(slot, button);
  return true;
}

// A new list - a sign-in, a switch elsewhere, fresh usage - is drawn into
// every slot on screen at once.
accounts.onChange(() => {
  for (const [slot, ctx] of drawnFor) {
    if (!slot.isConnected) {
      drawnFor.delete(slot);
      continue;
    }
    drawAccount(slot, ctx);
  }
});

// A limit renews on the clock, not on a new reading: a slot that says when
// is drawn again as the minutes go by, and is an ordinary one once the limit
// has renewed - with the network gone as much as with it.
const RENEWAL_TICK = 15000;
setInterval(() => {
  for (const [slot, ctx] of drawnFor) {
    if (!slot.isConnected) {
      drawnFor.delete(slot);
      continue;
    }
    if (slot.querySelector('[data-state="limited"]')) drawAccount(slot, ctx);
  }
}, RENEWAL_TICK);

// metaOf is an account's quiet line in the menu: who it is, its usage, when
// its limit renews - in how long, and by the clock - and why it is the one
// to take or cannot be taken.
// offered is the accounts the chat's account menu lists: the enabled ones of
// its agent, and the one the chat is on even when it is disabled (it stays
// on it until it is moved).
function offered(session, current) {
  return accounts.forAgent(session.harness).filter((a) => accounts.enabled(a) || a.id === current);
}

function metaOf(account, best, { all = false, current = false } = {}) {
  const parts = [accounts.who(account)];
  if (!accounts.enabled(account)) parts.push('disabled');
  if (!accounts.usable(account)) parts.push(account.state === 'error' ? 'sign-in failed' : 'not signed in');
  if (account.verify_url) parts.push('Google asks to verify it');
  const usage = accounts.usageWords(account, Date.now(), { all });
  if (usage) parts.push(usage);
  const renew = accounts.renewal(account);
  if (renew) parts.push(renew + ', ' + accounts.renewalAt(account));
  if (current) parts.push('this chat’s');
  if (best) parts.push(accounts.pickWords(account));
  return parts.join(' · ');
}

// The menu a limit card opens (chooseAccount), apart from the picker's.
let choice = null;

/**
 * chooseAccount opens, from a limit card's button, every account of an
 * agent it may go on with (accounts.continuesWith: those Socrates may use by itself) in the order to take them, each with all its windows and when its
 * limit renews. The account the chat is on is listed too, and cannot be
 * chosen. pick is called with the id chosen.
 */
export function chooseAccount(button, { harness, current, pick }) {
  if (choice && !choice.hidden && button.getAttribute('aria-expanded') === 'true') {
    hideOverlay(choice);
    return;
  }
  if (choice) choice.remove();
  const menu = document.createElement('div');
  choice = menu;
  menu.className = 'ds-menu so-account-menu';
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', 'Continue with');
  menu.hidden = true;
  const fill = () => {
    const best = accounts.recommended(harness);
    // The one it is on, and those it may go on with: the ones Socrates may
    // use by itself.
    const list = accounts.ranked(harness).filter((a) => a.id === current || accounts.continuesWith(a));
    // It opens on the first account that can be taken (autofocus).
    const first = list.find((a) => a.id !== current);
    morph(menu, html`${list.map((a) => html`<button class="ds-menu__item" role="menuitem" type="button" data-account="${a.id}"${a.id === current ? html` aria-disabled="true"` : ''}${first && a.id === first.id ? html` autofocus` : ''}>${raw(icon(accounts.renewal(a) ? 'clock' : accounts.glyph(a), 20))}<span class="ds-menu__label"><span class="so-account-menu__text"><span class="so-account-menu__name">${a.label}</span><span class="so-account-menu__meta">${metaOf(a, a.id === best, { all: true, current: a.id === current })}</span></span></span></button>`)}<div class="ds-menu__divider" role="separator"></div><button class="ds-menu__item" role="menuitem" type="button" data-action="manage">${raw(icon('settings', 20))}<span class="ds-menu__label">Manage accounts</span></button>`);
  };
  fill();
  menu.addEventListener('click', (event) => {
    if (event.target.closest('[data-action="manage"]')) {
      location.href = '/admin#accountsCard';
      return;
    }
    const item = event.target.closest('[data-account]');
    if (!item || item.dataset.account === current) return;
    // Chosen, the card it hung from goes; so does the menu.
    hideOverlay(menu, { remove: true });
    if (choice === menu) choice = null;
    pick(item.dataset.account);
  });
  showOverlay(menu, button);
  // The usage moves: the menu opens on the copy this browser has and is
  // drawn again with the server's.
  accounts.load().then(() => { if (!menu.hidden) fill(); }).catch(() => {});
}

function openMenu(slot, button) {
  const ctx = drawnFor.get(slot);
  if (!ctx) return;
  if (menu && !menu.hidden && button.getAttribute('aria-expanded') === 'true') {
    hideOverlay(menu);
    return;
  }
  if (menu) menu.remove();
  menu = document.createElement('div');
  menu.className = 'ds-menu so-account-menu';
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', 'Account');
  menu.hidden = true;
  const fill = () => {
    const { session, chat } = drawnFor.get(slot) || ctx;
    const current = currentOf(session, chat);
    const pending = pendingOf(session, chat);
    const best = accounts.recommended(session.harness);
    // It opens on the account the chat is on (autofocus), not on the first;
    // a chat without one opens on the account to take.
    const focus = current || best;
    morph(menu, html`${offered(session, current).map((a) => html`<button class="ds-menu__item" role="menuitemradio" type="button" data-account="${a.id}" aria-checked="${a.id === current ? 'true' : 'false'}"${a.id === focus ? html` autofocus` : ''}${pending && pending.id === a.id ? html` data-state="pending"` : ''}>${raw(icon('check', 20, 'ds-menu__check'))}<span class="ds-menu__label"><span class="so-account-menu__text"><span class="so-account-menu__name">${a.label}</span><span class="so-account-menu__meta">${metaOf(a, a.id === best)}</span></span></span></button>`)}<div class="ds-menu__divider" role="separator"></div><button class="ds-menu__item" role="menuitem" type="button" data-action="manage">${raw(icon('settings', 20))}<span class="ds-menu__label">Manage accounts</span></button>`);
  };
  fill();
  menu.addEventListener('click', (event) => {
    if (event.target.closest('[data-action="manage"]')) {
      location.href = '/admin#accountsCard';
      return;
    }
    const item = event.target.closest('[data-account]');
    if (!item) return;
    const now = drawnFor.get(slot) || ctx;
    hideOverlay(menu);
    choose(now, item.dataset.account, button);
  });
  showOverlay(menu, button);
  // The usage moves: the menu opens on the copy this browser has and is
  // drawn again with the server's.
  accounts.load().then(() => { if (menu && !menu.hidden) fill(); }).catch(() => {});
}

// choose switches the chat to an account: at once when it is idle, and when
// a turn or background work runs, now (the turn stops and the new account
// carries it on) or once the agent is done, quietly, as the person says. An account that is not signed
// in is signed in first. What does not happen is said in the chat's dock
// (`error`), where the composer is, never over it.
async function choose({ session, chat, error }, id, opener) {
  const say = error || ((text) => toast(text, 'error'));
  const target = accounts.byId(id);
  if (!target) return;
  const current = currentOf(session, chat);
  const pending = pendingOf(session, chat);
  if (id === current && !pending) return;
  if (!accounts.usable(target)) {
    if (target.kind === 'api_key') {
      say('The key of ' + target.label + ' was not taken. Replace it on the dashboard.');
      return;
    }
    if (!await accounts.signIn(target, opener)) return;
    if (!accounts.usable(accounts.byId(id))) return;
  }
  let when = 'now';
  let goOn = false;
  if (chat && (chat.turn || chat.tasks > 0) && id !== current) {
    when = await askWhen(accounts.byId(current), target, opener, !!chat.turn);
    if (!when) return;
    goOn = when === 'now' && !!chat.turn;
  }
  try {
    await accounts.switchChat(session.id, id, { when, goOn });
    if (when === 'after_turn') toast(target.label + ' takes over after this turn.');
    // What the server refused for want of an account goes again, now that
    // the chat has one.
    if (removedOf(session)) {
      for (const item of chatOutbox().items) {
        if (item.state === 'failed' && item.payload && item.payload.chat === session.id
          && (item.payload.kind === 'message' || item.payload.kind === 'command')) chatOutbox().retry(item.id);
      }
    }
  } catch (err) {
    say('The chat could not switch to ' + target.label + ': ' + errorMessage(err));
  }
}

// askWhen is the question a switch during a turn (or while background work
// runs) asks: "now" or "after_turn", or null for neither. After the turn the
// switch waits for the agent and its background work, and the agent goes on
// without being told anything; a limit that stops the agent first makes the
// switch at once, and the new account carries the turn on.
async function askWhen(from, to, opener, turn) {
  const cancel = el('button', { class: 'ds-btn ds-btn--text', type: 'button', 'data-ds-close': true, text: 'Cancel' });
  const now = el('button', { class: 'ds-btn ds-btn--tonal', type: 'button', 'data-when': 'now', text: 'Switch now' });
  const later = el('button', { class: 'ds-btn ds-btn--filled', type: 'button', 'data-when': 'after_turn', text: 'After this turn' });
  const { dialog, shown } = openDialog({
    title: 'Switch to ' + to.label + '?',
    body: (turn ? 'A turn is running' : 'The agent has background work running') + (from ? ' on ' + from.label : '') + '. Switch now stops it, and '
      + to.label + ' is told to go on. After this turn waits until the agent is done, then switches quietly: the agent goes on as if nothing happened. If '
      + (from ? from.label + '’s' : 'the') + ' limit stops it first, it switches then and ' + to.label + ' carries on.',
    actions: [cancel, now, later],
    opener,
  });
  for (const button of [now, later]) {
    button.addEventListener('click', () => {
      dialog.answer(button.dataset.when);
      DS.overlay.close(dialog);
    });
  }
  const answer = await shown;
  return answer || null;
}

