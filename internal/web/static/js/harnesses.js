// Which programs this machine can run a session on, where a session is
// allowed to work, and the sheet that binds a new one to all three - drawn
// by settingsForm.
//
// A session is bound to a harness, a working directory and a model before it
// exists, and only the model can be changed afterwards. So the sheet is the
// only thing standing between the person and a terminal - which is why the
// catalogue is kept in local storage and the sheet renders from that copy when
// there is no connection. Everything it produces is checked again by the
// server, which is the real boundary: a stale copy degrades to "the server
// refuses that directory", never to a session in the wrong place.

import { api, el, infoTip, toast } from './api.js';
import * as accounts from './accounts.js';
import { combobox, dropdown } from './combobox.js';
import { dictated } from './keyboard.js';
import { agentMark } from './logos.js';
import { hideOverlay, html, icon, iconEl, morph, raw, showOverlay } from './ui.js';
import { brief, fromWords, labelOf, skillWords } from './mcpview.js';
import * as repos from './repos.js';
import { NO_REPO } from './repos.js';

const CACHE_KEY = 'socrates.harnesses';
// How long Start waits for what the folder chosen makes of the agents.
const FOLDER_PATIENCE = 15000;
// How long the sheet waits for the repository and base to stop changing
// before it asks what their configuration makes of the agents.
const FOLDER_DEBOUNCE = 250;

// The two programs that are not agents. Nothing is asked of a shell or of an
// editor and nothing is reported back by them, so they have no model to run
// on and no status to be in: they are a window onto the machine, and a window
// is either open or it is not. Everywhere those two facts are needed - the
// second row of the sheet, the marks a session row wears - this is the list.
export const TOOLS = ['shell', 'vscode'];

export function isTool(id) { return TOOLS.includes(id); }

// A fresh folder of its own, as internal/harnesses names it: what a chat
// without a repository and a Shell get. Typed paths are gone for new
// sessions (REPOS.md §4.1).
export const DYNAMIC = 'dynamic';
// One of Admin's Folders (settings.workspace.presets): a fixed folder on the
// server that chats work in, beside the repositories (REPOS.md §4.6).
export const PRESET = 'preset';

// How a level reads on a button. A level nobody here has heard of is shown as
// the CLI spells it: the CLI named it, so the CLI takes it.
const EFFORT_LABELS = {
  '': 'Default', none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium', high: 'High',
  xhigh: 'X-High', max: 'Max', ultra: 'Ultra',
};

export function effortLabel(value) {
  return EFFORT_LABELS[value] || value;
}

// effortsFor is the levels to offer: the chosen model's own list - none for
// a model the CLI reported without any, as OpenCode does for a model with no
// variants - or, before a model is chosen or for one the CLI has not
// reported, every level any of its models offers. The levels differ between
// harnesses (Claude Code goes up to max, Codex to xhigh, OpenCode names them
// per model), so there is no fixed row.
export function effortsFor(id, modelId, dir = '') {
  const model = modelOf(id, modelId, dir);
  if (model) return model.efforts || [];
  const found = harness(id, dir);
  if (!found) return [];
  const all = [];
  for (const m of found.models || []) for (const e of m.efforts || []) if (!all.includes(e)) all.push(e);
  return all;
}

let cached = null;       // the catalogue, whatever its provenance
let fromStorage = false; // whether what we have is last visit's copy
let loading = null;

const EMPTY_WORKSPACE = { root: '', default_harness: '', allow_custom: false, presets: [], modes: [DYNAMIC] };

function readCache() {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed.harnesses) ? parsed : null;
  } catch { return null; }
}

function writeCache(data) {
  try { localStorage.setItem(CACHE_KEY, JSON.stringify(data)); } catch { /* private window */ }
}

/**
 * load fetches the catalogue, once. A failure falls back to the copy from the
 * last visit rather than leaving the sheet empty, because a sheet that cannot
 * be drawn is a session that cannot be started.
 *
 * force asks every CLI again through /api/harnesses/refresh - the dashboard's
 * Refresh button.
 */
export async function load(force = false) {
  if (!force && cached && !fromStorage) return cached;
  if (!force && loading) return loading;
  const attempt = (async () => {
    try {
      const data = force
        ? await api('/api/harnesses/refresh', { method: 'POST', attempts: 1, timeout: 60000 })
        : await api('/api/harnesses', { attempts: 2, timeout: 12000 });
      cached = {
        harnesses: data.harnesses || [],
        workspace: data.workspace || EMPTY_WORKSPACE,
        sessions_available: data.sessions_available !== false,
        sessions_error: data.sessions_error || '',
        refreshed_at: data.refreshed_at || Date.now(),
      };
      fromStorage = false;
      writeCache(cached);
      return cached;
    } catch (err) {
      const stored = readCache();
      if (!stored) throw err;
      cached = stored;
      fromStorage = true;
      return cached;
    } finally {
      loading = null;
    }
  })();
  loading = attempt;
  return attempt;
}

// snapshot is what load() last produced, including the stored copy. It never
// fetches, so it is safe to call while drawing.
export function snapshot() {
  if (cached) return cached;
  const stored = readCache();
  if (!stored) return { harnesses: [], workspace: EMPTY_WORKSPACE, sessions_available: true, sessions_error: '' };
  cached = stored;
  fromStorage = true;
  return cached;
}

export function list() { return snapshot().harnesses; }

// A folder can make an agent something else there than everywhere: an
// opencode.json of its own adds providers, names the model OpenCode starts
// on and puts its subagents on models of their own. The server says which
// agents a folder changes, each as a whole entry (/api/harnesses/folder);
// every call that takes a `dir` reads that folder's entry when there is one,
// and the general one otherwise. The last folders' answers are kept on this
// device, as the catalogue is, for a sheet or a chat opened offline.
const FOLDERS_KEY = 'socrates.harnessFolders';
const FOLDERS_MAX = 24;
// How many of the repositories used last the sheet lists above the others.
const RECENT_SHOWN = 5;
let folders = null; // dir -> { harnesses, at }

function readFolders() {
  if (folders) return folders;
  folders = new Map();
  try {
    const parsed = JSON.parse(localStorage.getItem(FOLDERS_KEY) || '{}');
    for (const [dir, entry] of Object.entries(parsed || {})) {
      if (entry && Array.isArray(entry.harnesses)) folders.set(dir, entry);
    }
  } catch { /* nothing kept */ }
  return folders;
}

function writeFolders() {
  const newest = [...readFolders().entries()].sort((a, b) => (b[1].at || 0) - (a[1].at || 0)).slice(0, FOLDERS_MAX);
  folders = new Map(newest);
  try { localStorage.setItem(FOLDERS_KEY, JSON.stringify(Object.fromEntries(newest))); } catch { /* private window */ }
}

// inFolder is the entries the folder's answer changed; none for a folder
// that is like any other, or not asked about yet.
export function inFolder(dir) {
  if (!dir) return [];
  const entry = readFolders().get(dir);
  return entry ? entry.harnesses : [];
}

/**
 * loadFolder asks which agents a folder changes: the folder a new chat would
 * get ({mode, workdir}), the configuration of a repository's base branch a
 * new chat's worktree will be made from ({repo, base}, REPOS.md §4.1), or a
 * chat's own ({session}).
 * It resolves with the folder's path - the `dir` to pass on - or '' when
 * there is no folder to speak of yet. Offline, a folder asked about before
 * keeps its answer.
 */
export async function loadFolder({ mode = '', workdir = '', repo = '', base = '', session = '' } = {}) {
  const query = session ? '?session=' + encodeURIComponent(session)
    : repo ? '?repo=' + encodeURIComponent(repo) + '&base=' + encodeURIComponent(base)
      : '?workdir_mode=' + encodeURIComponent(mode) + '&workdir=' + encodeURIComponent(workdir);
  const data = await api('/api/harnesses/folder' + query, { attempts: 1, timeout: 30000 });
  const dir = (data && data.workdir) || '';
  if (!dir) return '';
  const found = Array.isArray(data.harnesses) ? data.harnesses : [];
  const all = readFolders();
  if (found.length) all.set(dir, { harnesses: found, at: Date.now() });
  else all.delete(dir);
  writeFolders();
  return dir;
}

// folderConfig is what a folder's own configuration of an agent says
// (harnesses.FolderConfig): its files, the model it starts on and the agents
// it puts on a model of their own. null where the folder has none.
export function folderConfig(id, dir) {
  const found = inFolder(dir).find((h) => h.id === id);
  return (found && found.folder) || null;
}
// untilReset is how long a limit window has until it renews, the way a
// person says it: "2h 36m", "3d 4h", "12m". Empty when the window says
// nothing about it, or its reset is already behind it.
export function untilReset(window, now = Date.now()) {
  const at = window && window.resets_at ? new Date(window.resets_at).getTime() : NaN;
  if (!Number.isFinite(at) || at <= now) return '';
  const minutes = Math.ceil((at - now) / 60000);
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  const rest = minutes % 60;
  if (days > 0) return days + 'd' + (hours ? ' ' + hours + 'h' : '');
  if (hours > 0) return hours + 'h' + (rest ? ' ' + rest + 'm' : '');
  return rest + 'm';
}

// resetDetail is a window's renewal for a tooltip: how long, and when.
export function resetDetail(window) {
  const left = untilReset(window);
  if (!left) return '';
  return 'resets in ' + left + ' (' + new Date(window.resets_at).toLocaleString() + ')';
}

export function workspace() { return snapshot().workspace || EMPTY_WORKSPACE; }

// bareDir is a folder's path as the server stores a chat's: without a
// trailing slash.
const bareDir = (path) => String(path || '').trim().replace(/\/+$/, '') || '/';

/**
 * adminFolders is Admin's Folders ({label, path}), in Admin's order: the fixed
 * folders on the server a chat may work in (REPOS.md §4.6).
 */
export function adminFolders() {
  return (workspace().presets || []).filter((one) => one && one.path)
    .map((one) => ({ label: one.label || bareDir(one.path).split('/').pop() || '/', path: bareDir(one.path) }));
}

/**
 * isFolder says whether a choice of the sheet's repository field is a
 * folder: a folder is its absolute path, and a repository's full name never
 * starts with a slash.
 */
export function isFolder(choice) { return String(choice || '').startsWith('/'); }

/** folderOf is the Admin folder at a path, or null. */
export function folderOf(path) {
  if (!isFolder(path)) return null;
  const dir = bareDir(path);
  return adminFolders().find((one) => one.path === dir) || null;
}

/** folderNames is Admin's name of each of its folders, by path: the sidebar's labels. */
export function folderNames() {
  return new Map(adminFolders().map((one) => [one.path, one.label]));
}

export function harness(id, dir = '') {
  return inFolder(dir).find((h) => h.id === id) || list().find((h) => h.id === id) || null;
}

/**
 * isChat says whether a session of this program is a chat - driven through
 * its protocol and drawn by the page (REBUILD.md §3) - rather than a
 * terminal. Every coding agent is one; the Shell and VS Code are the
 * terminals.
 */
export function isChat(id) { return !!id && !isTool(id); }

/**
 * waitsForSignIn says whether a program lists its models only for a signed-in
 * account and has none: Antigravity asks agy as each signed-in Google account
 * (a key has no plan to list), and agy without a login lists nothing. Its
 * error then means "sign in", not "broken".
 */
export function waitsForSignIn(id) {
  return id === 'antigravity'
    && !accounts.forAgent(id).some((a) => accounts.usable(a) && a.kind === 'subscription');
}

/** signInWords is waitsForSignIn's sentence for a program. */
export function signInWords(entry) {
  return entry.label + ' lists its models once a Google account is signed in to it.';
}

/**
 * ideAvailable says whether a folder offers a VS Code: whether the dashboard
 * has it switched on. Whether it is installed is not asked - the probe that
 * says so can time out on a slow start, and a mark that comes and goes with
 * it is worse than an editor that says why it could not start.
 */
export function ideAvailable() {
  const found = harness('vscode');
  return !found || found.enabled !== false;
}

/** label is a harness's own name, for anywhere one is written out. */
export function label(id) {
  const found = harness(id);
  if (found && found.label) return found.label;
  return id ? id.charAt(0).toUpperCase() + id.slice(1) : '';
}

// stale says the catalogue on screen is last visit's rather than this
// machine's answer right now. The sheet says so out loud.
export function stale() { return fromStorage; }

const RECENT_KEY = 'socrates.recentModels';
const RECENT_MAX = 8;

function readRecent() {
  try {
    const parsed = JSON.parse(localStorage.getItem(RECENT_KEY) || '{}');
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch { return {}; }
}

/**
 * rememberModel puts a model at the top of this device's recent ones for a
 * harness: what the pickers offer first after the favourites, as a CLI's own
 * model dialog does.
 */
export function rememberModel(id, modelId) {
  if (!id || !modelId) return;
  const all = readRecent();
  const list = Array.isArray(all[id]) ? all[id].filter((one) => one !== modelId) : [];
  all[id] = [modelId, ...list].slice(0, RECENT_MAX);
  try { localStorage.setItem(RECENT_KEY, JSON.stringify(all)); } catch { /* private window */ }
}

/**
 * favorites is the ids a harness's pickers put first: the dashboard's
 * favourites in their order, then the ones starred in the CLI's own TUI.
 */
export function favorites(id, dir = '') {
  const found = harness(id, dir);
  if (!found) return [];
  const out = [];
  for (const one of [...(found.picks || []).map((p) => p.id), ...(found.favorites || [])]) {
    if (one && !out.includes(one)) out.push(one);
  }
  return out;
}

/**
 * recent is the ids used last, newest first: this device's choices, then
 * the ones the CLI's TUI used on this machine. Only models still on offer.
 */
export function recent(id, dir = '') {
  const found = harness(id, dir);
  if (!found) return [];
  const known = new Set(offered(id, dir).map((m) => m.id));
  const local = readRecent()[id];
  const out = [];
  for (const one of [...(Array.isArray(local) ? local : []), ...(found.recent || [])]) {
    if (one && known.has(one) && !out.includes(one)) out.push(one);
  }
  return out.slice(0, RECENT_MAX);
}

// offered is every model a harness can be run on: the dashboard's
// favourites first - each as the dashboard set it up, with the effort it
// starts on - and then everything else the CLI reported. The favourites are
// what comes first, not all there is: a model left off them is searched for,
// never refused.
export function offered(id, dir = '') {
  const found = harness(id, dir);
  if (!found) return [];
  const picks = found.picks || [];
  const ids = new Set(picks.map((p) => p.id));
  return [...picks, ...(found.models || []).filter((m) => !ids.has(m.id))];
}

// modelItems is the combobox's view of one harness's models: the id is the
// value, because that is what the server is given. The favourites come
// first, then the ones used last, then the rest in the CLI's order; each
// says which it is in its meta line.
export function modelItems(id, dir = '') {
  const all = offered(id, dir);
  const starred = favorites(id, dir);
  const used = recent(id, dir).filter((one) => !starred.includes(one));
  const rank = (m) => {
    const fav = starred.indexOf(m.id);
    if (fav >= 0) return fav;
    const at = used.indexOf(m.id);
    return at >= 0 ? starred.length + at : Infinity;
  };
  const ordered = all.map((m, i) => ({ m, i, r: rank(m) }))
    .sort((a, b) => (a.r === b.r ? a.i - b.i : a.r - b.r));
  return ordered.map(({ m }) => ({
    value: m.id,
    label: m.label || m.id,
    hint: m.hint || '',
    group: m.group || '',
    tag: starred.includes(m.id) ? 'Favourite' : (used.includes(m.id) ? 'Recent' : ''),
  }));
}

// modelOf is a model's entry in what the sheet offers. Claude Code names
// the model an alias resolved to ("claude-sonnet-5-5" for "sonnet") in what
// it reports, which is what a chat's journal holds: that is the alias's
// entry, so a chat says "Sonnet" rather than the id.
export function modelOf(id, modelId, dir = '') {
  const list = offered(id, dir);
  const exact = list.find((m) => m.id === modelId);
  if (exact || !/^claude-/i.test(String(modelId || ''))) return exact || null;
  const wide = /\[1m\]$/i.test(modelId) ? '[1m]' : '';
  const words = String(modelId).toLowerCase().replace(/\[1m\]$/, '').split(/[-_.]/).slice(1);
  for (const word of words) {
    const alias = list.find((m) => m.id === word + wide);
    if (alias) return alias;
  }
  return null;
}

// readableModel is how a model reads where its name is not known: an id the
// listing does not have, or one typed in. A provider/model id reads as its
// model, the end of the path ("deepseek-v4-flash" for
// "openrouter/deepseek/deepseek-v4-flash"), because a narrow field that cut it
// off would keep only the provider - the part everybody's ids share.
export function readableModel(modelId) {
  const text = String(modelId || '').trim();
  // Words are a name typed in, not an id.
  if (/\s/.test(text)) return text;
  const last = text.split('/').filter(Boolean).pop();
  return last || text;
}

// modelName is what a model is called: its name from the listing, else its
// readable id.
export function modelName(id, modelId, dir = '') {
  const model = modelOf(id, modelId, dir);
  return model ? (model.label || model.id) : readableModel(modelId);
}

// modelByWords is the entry a typed model names by its label ("Sonnet 1M"),
// for a field that shows labels and takes ids.
export function modelByWords(id, typed, dir = '') {
  const words = String(typed || '').trim().toLowerCase();
  if (!words) return null;
  return offered(id, dir).find((m) => m.id === typed || String(m.label || '').toLowerCase() === words) || null;
}

// defaultModelFor is what the picker starts on: the model the folder's own
// configuration names, as the CLI starts on it there; else the first of the
// dashboard's favourites the CLI reports, else the dashboard's default model
// or what the CLI says is its default (OpenCode: the model its TUI used
// last), else the entry that flags itself as one. A favourite typed in that
// the CLI does not report is offered but not started on unasked - it may be
// a typo; with no list at all there is nothing to check it against.
export function defaultModelFor(id, dir = '') {
  const found = harness(id, dir);
  if (!found) return '';
  if (found.folder && found.folder.model) return found.folder.model;
  const models = found.models || [];
  const picks = (found.picks || []).filter((p) => !models.length || models.some((m) => m.id === p.id));
  if (picks.length) return picks[0].id;
  if (found.default_model) return found.default_model;
  const flagged = (found.models || []).find((m) => m.default);
  return flagged ? flagged.id : '';
}

// needsModel is false for Shell, which runs a login shell and has nothing to
// choose. §E.3: the whole step is hidden, not disabled. A program that could
// not list its models still has the step: an id typed into it is passed on,
// and an empty one starts the program on its own default (unlisted).
export function needsModel(id, dir = '') {
  const found = harness(id, dir);
  if (!found) return !isTool(id);
  return (found.models || []).length > 0 || !!found.default_model || unlisted(found);
}

// unlisted is an installed program whose model listing failed and that names
// no default: its model field takes an id, and may be left empty.
function unlisted(found) {
  return !!found && !!found.installed && !!found.error
    && !(found.models || []).length && !found.default_model;
}

// harnessCard is one program as the form offers it: a radio card with the
// program's own mark and name. A program that is not installed stays on the
// form rather than disappearing from it - knowing it exists and is not here
// is the answer to "why can I not pick Codex" - and says so in words.
function harnessCard(entry, name) {
  const usable = entry.enabled && entry.installed;
  return el('label', { class: usable ? 'ds-radio so-settings__program' : 'ds-radio ds-radio--disabled so-settings__program', 'data-value': entry.id },
    el('input', { type: 'radio', name, value: entry.id, disabled: !usable }),
    el('span', { class: 'so-settings__program-body' },
      agentMark(entry.id, 24),
      el('strong', { text: entry.label }),
      usable ? null : el('small', { class: 'ds-radio__note' }, iconEl('alert', 16), 'Not installed')));
}

/**
 * limitMeters is an account's limit windows ({label, used_percent,
 * resets_at}) as flat DS progress bars, the five hours and the week, each
 * with how much of it is used and how long until it renews. The figure is
 * always written out: the bar alone would say it by length only.
 */
export function limitMeters(all) {
  const windows = (all || []).filter((w) => w.label === '5h' || w.label === '7d');
  if (!windows.length) return '';
  return html`<div class="so-limits">${windows.map((w) => {
    const used = Math.max(0, Math.min(100, Math.round(Number(w.used_percent) || 0)));
    const left = untilReset(w);
    const title = w.label + ': ' + used + '% used' + (left ? ' · ' + resetDetail(w) : '');
    return html`<div class="so-limits__row" title="${title}"><span>${w.label}</span><div class="ds-progress ds-progress--flat" style="--ds-progress: ${used / 100}"><div class="ds-progress__track" role="progressbar" aria-label="${w.label + ' used'}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${used}"><div class="ds-progress__bar"></div></div></div><span class="so-limits__value">${used + '%'}</span><span class="so-limits__reset">${left ? left + ' left' : ''}</span></div>`;
  })}</div>`;
}

// accountFace is what the closed account field shows: the name, and quieter
// beside it who is signed in there.
function accountFace(name, who) {
  return html`<span class="ds-combo__value so-drop__value">${name}</span>${who ? html`<span class="ds-combo__meta">${who}</span>` : ''}`;
}

// dynamicPreview is the directory a dynamic session will get, spelled the way
// internal/harnesses/workdir.go spells it. It is shown greyed under the row so
// that "Dynamic" is a place and not a promise.
function dynamicPreview(id) {
  const root = workspace().root || '<workspace>';
  const now = new Date();
  const two = (n) => String(n).padStart(2, '0');
  const stamp = now.getFullYear() + two(now.getMonth() + 1) + two(now.getDate())
    + '-' + two(now.getHours()) + two(now.getMinutes()) + two(now.getSeconds());
  return root.replace(/\/$/, '') + '/' + (id || 'session') + '-' + stamp + '-…';
}

// mcpSource is where an MCP server of a chat comes from, and what it is on
// by itself, as the chat's MCP servers dialog says it, with what it is for.
function mcpSource(server) {
  return [fromWords(server), brief(server.description)].filter(Boolean).join('. ');
}

/**
 * settingsForm builds the controls a session is bound by: the program, the
 * repository (its base branch and its own branch), the model, the effort,
 * Ultracode, the account, the MCP servers and the skills. A chat (isChat) is
 * asked for its repository, model, effort and account, whether it may switch
 * accounts by itself at a limit, which MCP servers and skills it has, and
 * Claude Code for
 * Ultracode too; a Shell gets a fresh folder and is asked nothing else.
 *
 * Every element id is `prefix` and the field's name, which is how the sheet
 * keeps the ids it has always had (nsHarness, nsRepo, nsModelField, ...).
 *
 *   include(entry)            which programs are offered at all
 *   onChange(kind)            called after a change the person made; kind is
 *                             harness, repo, base, branch, model, effort,
 *                             ultracode, account, auto_switch, mcp or
 *                             skills - or
 *                             branches and folder, when an answer from the
 *                             server came in.
 *
 * It hands back the node to put on the page and the calls that read and
 * write it.
 */
export function settingsForm(options = {}) {
  const {
    prefix = 'ns',
    include = (entry) => entry.id !== 'vscode',
    onChange = () => {},
  } = options;
  const id = (name) => prefix + name;

  /* ------------------------------------------------------------- markup */

  // The program is one choice of radio cards, one card a program: the agents
  // and the shell side by side, each its mark beside its name, so that all
  // of them fit in a row or two and the form below starts high up. VS Code
  // is not here at all: a folder has one editor, opened from its mark in the
  // sidebar.
  const harnessName = id('HarnessChoice');
  const harnessRow = el('div', { class: 'ds-radios so-settings__programs', id: id('Harness') });
  const harnessField = el('fieldset', { class: 'ds-field', id: id('HarnessField') },
    el('legend', { class: 'ds-field__label', text: 'Program' }), harnessRow);

  // Where a chat works (REPOS.md §4.1): a repository of the GitHub App's,
  // the base branch its own branch is made from, and that branch - or No
  // repository, a fresh folder of its own. A Shell always gets the fresh
  // folder: a worktree is a chat's.
  // Admin's Folders are in the same list, under their own heading: a chat
  // there works in the folder itself (REPOS.md §4.6).
  const repoRow = el('div', { id: id('Repo') });
  const repoHint = el('small', { class: 'ds-field__hint so-break', id: id('RepoHint') });
  const repoLabel = el('label', { class: 'ds-field__label', for: id('RepoInput'), text: 'Repository' });
  const repoField = el('div', { class: 'ds-field', id: id('RepoField') }, repoLabel, repoRow, repoHint);

  const baseRow = el('div', { id: id('Base') });
  const baseHint = el('small', { class: 'ds-field__hint so-break', id: id('BaseHint'), hidden: true });
  const baseField = el('div', { class: 'ds-field', id: id('BaseField'), hidden: true },
    el('label', { class: 'ds-field__label', for: id('BaseInput'), text: 'Base branch' }), baseRow, baseHint);

  const branchInput = el('input', {
    class: 'ds-input', type: 'text', id: id('Branch'), spellcheck: 'false', autocorrect: 'off', autocapitalize: 'none',
    autocomplete: 'off', 'aria-describedby': id('BranchHint'), enterkeyhint: 'go',
  });
  const branchHint = el('small', { class: 'ds-field__hint so-break', id: id('BranchHint') });
  const branchField = el('div', { class: 'ds-field', id: id('BranchField'), hidden: true },
    el('label', { class: 'ds-field__label', for: id('Branch'), text: 'Branch' }), branchInput, branchHint);

  const modelHost = el('div', { id: id('Model') });
  // What the folder's own configuration of the agent says, when it has one:
  // the model it starts on there and the agents it puts on models of their
  // own.
  const modelHint = el('small', { class: 'ds-field__hint so-break', id: id('ModelHint'), hidden: true });
  const modelField = el('div', { class: 'ds-field', id: id('ModelField') },
    el('label', { class: 'ds-field__label', for: id('ModelInput'), text: 'Model' }), modelHost, modelHint);

  // The levels are a handful of words, so they are radio chips: every one in
  // view and one tap away, which is what a phone in a car needs.
  const effortName = id('EffortChoice');
  const effortRow = el('div', { class: 'ds-chips', id: id('Effort') });
  const effortField = el('fieldset', { class: 'ds-field', id: id('EffortField'), hidden: true },
    el('legend', { class: 'ds-field__label', text: 'Effort' }), effortRow);

  // Claude Code only. Off every time the form is drawn, and fixed for the
  // session's life once it is started.
  const ultracodeInput = el('input', { type: 'checkbox', id: id('Ultracode'), 'aria-describedby': id('UltracodeHint') });
  const ultracodeField = el('div', { class: 'ds-field', id: id('UltracodeField'), hidden: true },
    el('label', { class: 'ds-check' }, ultracodeInput, el('span', { text: 'Ultracode' })),
    el('small', {
      class: 'ds-field__hint', id: id('UltracodeHint'),
      text: 'Dynamic workflows on every task: Claude Code orchestrates several agents for each request, '
        + 'which uses much more of the account’s limits.',
    }));

  // A chat runs on an account (REBUILD.md §4): a dropdown of every account
  // of the agent with how full it is and when it renews, the one with the
  // most left marked. Under the closed field, the chosen one's limits: how
  // full it is should not take opening the list to see.
  const accountRow = el('div', { id: id('Account') });
  const accountLimits = el('div', { id: id('AccountLimits'), hidden: true });
  const accountHint = el('small', { class: 'ds-field__hint', id: id('AccountHint') });
  const accountSignIn = el('button', {
    class: 'ds-btn ds-btn--text ds-sm', type: 'button', id: id('AccountSignIn'), hidden: true, text: 'Sign in',
  });
  const accountField = el('div', { class: 'ds-field', id: id('AccountField'), hidden: true },
    el('label', { class: 'ds-field__label', for: id('AccountInput'), text: 'Account' }), accountRow, accountLimits,
    el('div', { class: 'so-settings__note' }, accountHint, accountSignIn));

  // On unless switched off: a chat moves by itself only to the accounts the
  // person allowed it for (Admin → Accounts, each account's own switch).
  const autoSwitchInput = el('input', { type: 'checkbox', id: id('AutoSwitch'), 'aria-describedby': id('AutoSwitchHint') });
  const autoSwitchField = el('div', { class: 'ds-field', id: id('AutoSwitchField'), hidden: true },
    el('label', { class: 'ds-check' }, autoSwitchInput, el('span', { text: 'Switch accounts at a limit' })),
    el('small', {
      class: 'ds-field__hint', id: id('AutoSwitchHint'),
      text: 'When the account reaches a limit, the chat goes on with another one Socrates may use automatically (Admin → Accounts).',
    }));

  // The MCP servers a chat in the chosen folder would have - Admin's and the
  // folder's .mcp.json's - each a switch on its default, as the chat's MCP
  // servers dialog has them later. Asked of the server for the folder, so
  // it follows the working directory.
  const mcpList = el('div', { class: 'ds-switch-list', id: id('Mcp') });
  const mcpHint = el('small', { class: 'ds-field__hint', id: id('McpHint') });
  const mcpField = el('fieldset', { class: 'ds-field', id: id('McpField'), hidden: true },
    el('legend', { class: 'ds-field__label', text: 'MCP servers' }), mcpList, mcpHint);

  // The skills a chat in the chosen folder would have - Admin's library's
  // and the folder's own .claude/skills, .agents/skills and .opencode/skills
  // - the same way, as the chat's Skills dialog has them later.
  const skillList = el('div', { class: 'ds-switch-list', id: id('Skills') });
  const skillHint = el('small', { class: 'ds-field__hint', id: id('SkillsHint') });
  const skillField = el('fieldset', { class: 'ds-field', id: id('SkillsField'), hidden: true },
    el('legend', { class: 'ds-field__label', text: 'Skills' }), skillList, skillHint);

  // agent, repository (its base and branch), model and effort (and
  // Ultracode, Claude Code's), then the account (REBUILD.md §7), the MCP
  // servers and the skills.
  const node = el('div', { class: 'so-settings' }, harnessField,
    repoField, baseField, branchField, modelField, effortField, ultracodeField, accountField, autoSwitchField, mcpField,
    skillField);

  /* -------------------------------------------------------------- state */

  // VS Code is not something a session is started as: a folder has one
  // editor, opened from the folder's own mark in the sidebar.
  const entries = list().filter((entry) => entry.id !== 'vscode' && include(entry));
  const pick = {
    harness: '', model: '', effort: '', ultracode: false,
    account: '', accountChosen: false, autoSwitch: false, autoSwitchChosen: false,
    // The repository (NO_REPO for a fresh folder, an Admin folder's path
    // for that folder), whether the person picked it - an answer from
    // GitHub arriving later does not move a choice - its base and the
    // branch, and whether the branch was typed.
    repo: NO_REPO, repoChosen: false, base: '', branch: '', branchTyped: false,
    // The repository's branches as the server said ({default, branches}),
    // null while they are asked for, and the problem when they could not be.
    branches: null, branchesError: '',
    // The folder whose catalogue the model is picked from (loadFolder), and
    // whether the person picked the model: until then it follows the folder.
    folder: '', modelChosen: false,
    // The MCP and skill switches the person moved, by name; the rest stay
    // on their default.
    mcp: {},
    skills: {},
  };
  // The MCP servers of the folder as the server last said, and which asking
  // is the newest: a slow answer for a folder no longer chosen is dropped.
  let mcpServers = null;
  let mcpProblems = [];
  let mcpAsked = 0;
  // The same for the skills.
  let skillItems = null;
  let skillProblems = [];
  let skillsAsked = 0;
  let folderAsked = 0;
  // The repository or Admin folder the folder answered for is ('' for
  // none): another one drops the answer at once, another base of it keeps
  // it until its own.
  let folderRepo = '';
  let branchesAsked = 0;
  // folderReady settles once the newest asking is answered.
  let folderReady = Promise.resolve();

  // Ultracode starts off on every opening: it costs a great deal more of the
  // account, so it is something asked for each time rather than remembered.
  ultracodeInput.checked = false;
  ultracodeInput.addEventListener('change', () => {
    pick.ultracode = ultracodeInput.checked;
    onChange('ultracode');
  });

  // The agents first, the shell after them: one more card, but the last one.
  const agentsFirst = [...entries.filter((entry) => !isTool(entry.id)), ...entries.filter((entry) => isTool(entry.id))];
  for (const entry of agentsFirst) {
    // The mark and the name are what a person picks by. The build a CLI is and
    // where it was found are not part of that choice, and are not here.
    harnessRow.append(harnessCard(entry, harnessName));
  }
  // A form with no program to offer has no box for one.
  harnessRow.hidden = !harnessRow.childElementCount;
  harnessField.addEventListener('change', (event) => {
    if (event.target.name !== harnessName) return;
    selectHarness(event.target.value);
    onChange('harness');
  });

  effortRow.addEventListener('change', (event) => {
    if (event.target.name !== effortName) return;
    pick.effort = event.target.value;
    onChange('effort');
  });

  // The repository is searched for by its name or its owner: an App can
  // reach dozens of them. While nothing is typed the list shows the ones
  // used last on this device on top, then all the others by name, then
  // Admin's Folders.
  const repoPicker = combobox({
    value: NO_REPO,
    items: repoItems,
    strict: true,
    placeholder: 'Search repositories',
    emptyText: 'Nothing matches',
    // The X beside it goes back to No repository.
    clear: { value: NO_REPO, label: 'No repository' },
    display: (value) => {
      if (!value || value === NO_REPO) return 'No repository';
      const folder = folderOf(value);
      return folder ? folder.label : value;
    },
    onChange: (value) => {
      pick.repoChosen = true;
      selectRepo(value);
      onChange('repo');
    },
  });
  repoPicker.input.id = id('RepoInput');
  repoPicker.input.setAttribute('aria-describedby', id('RepoHint'));
  repoRow.append(repoPicker.node);

  // The base is one of the repository's branches, its default one first.
  const basePicker = dropdown({
    value: '',
    id: id('BaseInput'),
    label: 'Base branch',
    items: baseItems,
    renderItem: (item) => html`<span class="ds-combo__name">${item.label}</span>${item.hint ? html`<span class="ds-combo__meta">${item.hint}</span>` : ''}`,
    renderValue: (item) => html`<span class="ds-combo__value so-drop__value">${item.label}</span>`,
    onChange: (value) => {
      const changed = value !== pick.base;
      pick.base = value;
      // Another base can have another configuration.
      if (changed && inRepo()) {
        askMcp();
        askSkills();
        askFolder();
      }
      onChange('base');
    },
  });
  basePicker.button.setAttribute('aria-describedby', id('BaseHint'));
  baseRow.append(basePicker.node);

  branchInput.addEventListener('input', () => {
    pick.branch = branchInput.value.trim();
    pick.branchTyped = true;
    renderBranch();
    onChange('branch');
  });

  // The field says a model's name, as its list does; what is typed is a
  // name from the list or an id the CLI takes.
  const picker = combobox({
    value: '',
    items: () => modelItems(pick.harness, pick.folder),
    placeholder: 'Pick a model, or type its id',
    display: (value) => modelName(pick.harness, value, pick.folder),
    onChange: (value) => {
      const named = modelByWords(pick.harness, value, pick.folder);
      pick.model = named ? named.id : value.trim();
      pick.modelChosen = true;
      // A model brings its own starting effort - the one set for it in the
      // dashboard, or the CLI's.
      const model = modelOf(pick.harness, pick.model, pick.folder);
      if (model) pick.effort = model.default_effort || '';
      renderEffort();
      onChange('model');
    },
  });
  picker.input.id = id('ModelInput');
  modelHost.append(dictated(picker.node, picker.input));

  const accountPicker = dropdown({
    value: '',
    id: id('AccountInput'),
    label: 'Account',
    items: () => accounts.choosable(pick.harness).map((a) => ({ value: a.id, account: a })),
    renderItem: (item) => accounts.entry(item.account, {
      recommended: item.value === accounts.recommended(pick.harness) && accounts.choosable(pick.harness).length > 1,
    }),
    renderValue: (item) => accountFace(item.account.label, accounts.who(item.account)),
    onChange: (value) => {
      pick.account = value;
      pick.accountChosen = true;
      renderAccountHint();
      onChange('account');
    },
  });
  accountPicker.button.setAttribute('aria-describedby', id('AccountHint'));
  accountRow.append(accountPicker.node);
  // The button under the field signs the chosen account in, or adds the
  // agent's first.
  accountSignIn.addEventListener('click', async () => {
    if (!accounts.forAgent(pick.harness).length) {
      const made = await accounts.addAccountDialog(accountSignIn, pick.harness);
      if (made) {
        pick.account = made.id;
        pick.accountChosen = true;
      }
    } else {
      const chosen = accounts.byId(pick.account);
      if (!chosen) return;
      await accounts.signIn(chosen, accountSignIn);
    }
    renderAccount();
    onChange('account');
  });
  autoSwitchInput.checked = false;
  autoSwitchInput.addEventListener('change', () => {
    pick.autoSwitch = autoSwitchInput.checked;
    pick.autoSwitchChosen = true;
    onChange('auto_switch');
  });
  mcpList.addEventListener('change', (event) => {
    const name = event.target.dataset.name;
    if (!name) return;
    pick.mcp[name] = event.target.checked;
    onChange('mcp');
  });
  skillList.addEventListener('change', (event) => {
    const name = event.target.dataset.name;
    if (!name) return;
    pick.skills[name] = event.target.checked;
    onChange('skills');
  });

  /* ------------------------------------------------------------ drawing */

  // repoItems is the repository field's list: the choices used last on this
  // device (No repository among them when it was one) under Recently used,
  // then every other repository the App reaches by name, No repository last
  // among them, and Admin's Folders under their own heading, each with a
  // folder's mark and its path. Before anything was used here, and with no
  // folder, it is one list without headings.
  function repoItems() {
    const offered = repos.snapshot().repos;
    const places = adminFolders();
    const entry = (choice) => {
      if (choice === NO_REPO) return { value: NO_REPO, label: 'No repository', hint: 'a new folder of its own' };
      const folder = folderOf(choice);
      if (folder) return { value: folder.path, label: folder.label, hint: folder.path, icon: 'folder' };
      const repo = repos.repoOf(choice);
      return {
        value: choice,
        label: repos.nameOf(choice),
        hint: [repos.ownerOf(choice), repo && repo.private ? 'private' : ''].filter(Boolean).join(' · '),
      };
    };
    const known = new Set(offered.map((repo) => repo.full_name));
    const placed = new Set(places.map((one) => one.path));
    // A preset repository the list does not have (yet) is offered as itself:
    // the server says whether it is reached.
    const preset = pick.repo !== NO_REPO && !known.has(pick.repo) && !placed.has(pick.repo) ? [pick.repo] : [];
    const recent = offered.length || places.length
      ? [...preset, ...repos.recent().filter((one) => one === NO_REPO || known.has(one) || placed.has(one))]
        .slice(0, RECENT_SHOWN)
      : preset;
    const rest = offered.map((repo) => repo.full_name).filter((one) => !recent.includes(one))
      .sort((a, b) => a.localeCompare(b));
    if (!recent.includes(NO_REPO)) rest.push(NO_REPO);
    const others = places.map((one) => one.path).filter((one) => !recent.includes(one));
    if (!recent.length && !places.length) return rest.map(entry);
    const repoSection = rest.some((one) => one !== NO_REPO) ? (recent.length ? 'All repositories' : 'Repositories') : 'Other';
    return [
      ...recent.map((one) => ({ ...entry(one), section: 'Recently used' })),
      ...rest.map((one) => ({ ...entry(one), section: repoSection })),
      ...others.map((one) => ({ ...entry(one), section: 'Folders' })),
    ];
  }

  // baseItems is the base dropdown's list: the branches, newest first, with
  // the default one at the top; before they are known, the default one.
  function baseItems() {
    const known = pick.branches ? pick.branches.branches : [];
    const fallback = defaultBranch();
    const names = known.map((one) => one.name);
    const first = names.includes(fallback) || !fallback ? [] : [fallback];
    const all = [...first, ...names];
    if (pick.base && !all.includes(pick.base)) all.unshift(pick.base);
    all.sort((a, b) => (a === fallback ? -1 : b === fallback ? 1 : 0));
    return all.map((name) => ({ value: name, label: name, hint: name === fallback ? 'default' : '' }));
  }

  // defaultBranch is the repository's default branch: the branch list's
  // answer, else what /api/github said.
  function defaultBranch() {
    if (pick.branches && pick.branches.default) return pick.branches.default;
    const repo = repos.repoOf(pick.repo);
    return (repo && repo.default_branch) || '';
  }

  // inRepo says whether the chat about to be made works in a repository:
  // one is chosen and the program is an agent. inPlace says the same of one
  // of Admin's Folders.
  const inRepo = () => pick.repo !== NO_REPO && !isFolder(pick.repo) && isChat(pick.harness);
  const inPlace = () => isFolder(pick.repo) && isChat(pick.harness);

  // existing is whether the branch typed is one GitHub already has: the chat
  // continues it rather than making it from the base.
  function existing() {
    return !!pick.branches && pick.branches.branches.some((one) => one.name === pick.branch);
  }

  function selectRepo(value) {
    const changed = value !== pick.repo;
    pick.repo = value || NO_REPO;
    if (changed) {
      pick.branches = null;
      pick.branchesError = '';
      pick.base = '';
      if (pick.repo !== NO_REPO && !isFolder(pick.repo)) loadBranches();
    }
    renderRepo();
    if (changed && pick.harness) {
      askMcp();
      askSkills();
      askFolder();
    }
  }

  // loadBranches asks for the chosen repository's branches. The base starts
  // on the default branch at once and stays where the person put it.
  function loadBranches() {
    const asked = ++branchesAsked;
    const repo = pick.repo;
    pick.base = pick.base || defaultBranch();
    repos.branches(repo).then((data) => {
      if (asked !== branchesAsked || repo !== pick.repo) return;
      pick.branches = data;
      if (!pick.base) pick.base = data.default || '';
      renderRepo();
      // The branch list has just fetched the repository: its base may have
      // a newer commit than the one looked at.
      if (inRepo()) {
        askMcp();
        askSkills();
        askFolder();
      }
      onChange('branches');
    }, (err) => {
      if (asked !== branchesAsked || repo !== pick.repo) return;
      pick.branchesError = (err && err.message) || 'The branches could not be listed.';
      renderRepo();
      onChange('branches');
    });
  }

  // renderRepo draws the repository, its base and its branch, and what is
  // said under them.
  function renderRepo() {
    const chat = isChat(pick.harness);
    // A Shell works in a folder of its own; a worktree is a chat's.
    repoField.hidden = !chat;
    // `false`: the field is being told what was chosen, not told to choose.
    // An open field is left alone, so an answer arriving while the person
    // types does not wipe what they typed.
    if (!repoPicker.isOpen() || repoPicker.value() !== pick.repo) repoPicker.setValue(pick.repo, false);
    const places = adminFolders().length > 0;
    repoLabel.textContent = places ? 'Repository or folder' : 'Repository';
    repoPicker.input.placeholder = places ? 'Search repositories and folders' : 'Search repositories';
    const github = repos.snapshot();
    const words = [];
    const folder = folderOf(pick.repo);
    if (folder) {
      words.push('This folder on the server, shared with every chat that works in it. Nothing is pushed anywhere.',
        infoTip([folder.path], { label: 'The folder' }));
    } else if (!github.connected) {
      words.push('GitHub is not connected, so a chat works in a new folder of its own. ',
        el('a', { class: 'ds-link', href: '/admin#github', text: 'Connect GitHub in Admin' }), '.');
    } else if (github.problem) {
      words.push(github.problem);
    } else if (!github.repos.length) {
      words.push('The GitHub App reaches no repository yet. ',
        el('a', { class: 'ds-link', href: '/admin#github', text: 'Choose repositories in Admin' }), '.');
    } else if (pick.repo === NO_REPO) {
      words.push('A new folder of its own, made when it starts.',
        infoTip([dynamicPreview(pick.harness)], { label: 'The folder it will get' }));
    } else {
      words.push('Its own worktree and branch, pushed to GitHub as it works.');
    }
    if (!folder && repos.stale() && github.repos.length) words.push(' Showing the repositories from your last visit.');
    repoHint.replaceChildren(...words);

    const repo = inRepo();
    baseField.hidden = !repo;
    branchField.hidden = !repo;
    if (!repo) return;
    if (!pick.base) pick.base = defaultBranch();
    basePicker.setValue(pick.base, false);
    if (!pick.branchTyped && !pick.branch) {
      pick.branch = repos.branchFor();
      branchInput.value = pick.branch;
    }
    renderBranch();
  }

  // renderBranch says what the typed branch will be: a new one made from the
  // base, or an existing one continued - and then the base is not asked.
  function renderBranch() {
    const continues = existing();
    basePicker.button.disabled = continues;
    basePicker.node.querySelector('.ds-combo__toggle').disabled = continues;
    if (pick.branches === null && !pick.branchesError) {
      baseHint.hidden = false;
      baseHint.textContent = 'Loading the branches…';
    } else if (pick.branchesError) {
      baseHint.hidden = false;
      baseHint.textContent = 'The branches could not be listed: ' + pick.branchesError;
    } else if (!continues && !pick.branches.branches.length) {
      // A new repository without a commit: the chat's start makes its base.
      baseHint.hidden = false;
      baseHint.textContent = 'The repository is empty: ' + (pick.base || 'main') + ' is made on GitHub with an empty first commit.';
    } else {
      baseHint.hidden = !continues;
      baseHint.textContent = continues ? 'Not used: the branch exists already.' : '';
    }
    const problem = repos.branchProblem(pick.branch);
    if (problem && pick.branchTyped) branchInput.setAttribute('aria-invalid', 'true');
    else branchInput.removeAttribute('aria-invalid');
    if (problem && pick.branchTyped) branchHint.textContent = problem;
    else if (continues) branchHint.textContent = 'Continues the existing branch.';
    else branchHint.textContent = 'A new branch, made from ' + (pick.base || 'the base') + '.';
  }

  // folderQuery is how the server is asked about the folder a new chat
  // would get: a fresh one, or a worktree of a repository made from its
  // base, whose configuration the server looks at (REPOS.md §4.1).
  function folderQuery() {
    if (inRepo()) return '?repo=' + encodeURIComponent(pick.repo) + '&base=' + encodeURIComponent(pick.base);
    if (inPlace()) return '?workdir_mode=' + PRESET + '&workdir=' + encodeURIComponent(pick.repo);
    return '?workdir_mode=' + DYNAMIC + '&workdir=';
  }

  // askFolder asks what the chosen folder makes of the agents: an
  // opencode.json there can add models and name the one OpenCode starts on.
  // A model the person has not picked follows the answer. A new chat's
  // folder does not exist yet: without a repository the answer is mostly
  // that there is none, with one it is the configuration of its base branch.
  // A repository is asked about once its choice has stopped changing, and
  // only the newest asking counts; Start waits for it (settled).
  function askFolder() {
    const asked = ++folderAsked;
    const repo = inRepo() ? pick.repo : '';
    const base = repo ? pick.base : '';
    // One of Admin's Folders is there already: its own configuration.
    const place = inPlace() ? pick.repo : '';
    const settle = (dir) => {
      if (asked !== folderAsked) return;
      pick.folder = dir;
      if (!pick.harness) return;
      const next = modelField.hidden ? '' : defaultModelFor(pick.harness, dir);
      if (!pick.modelChosen && next !== pick.model) startModel();
      else {
        renderEffort();
        renderModelHint();
      }
      onChange('folder');
    };
    if ((repo || place) !== folderRepo) {
      folderRepo = repo || place;
      settle('');
    }
    const wait = repo ? new Promise((resolve) => { setTimeout(resolve, FOLDER_DEBOUNCE); }) : Promise.resolve();
    const where = place ? { mode: PRESET, workdir: place } : { mode: DYNAMIC, workdir: '', repo, base };
    folderReady = wait
      .then(() => (asked === folderAsked ? loadFolder(where) : ''))
      .then(settle, () => settle(''));
  }

  // renderModelHint says what the folder's own configuration of the agent
  // does to the model: the one it starts on there, and the agents - the
  // subagents a task runs among them - it puts on models of their own.
  function renderModelHint() {
    const config = pick.harness ? folderConfig(pick.harness, pick.folder) : null;
    modelHint.hidden = !config || modelField.hidden;
    if (modelHint.hidden) {
      modelHint.replaceChildren();
      return;
    }
    const name = (model) => modelName(pick.harness, model, pick.folder);
    const words = [];
    if (config.model) words.push('starts on ' + name(config.model));
    for (const one of config.agents || []) words.push('runs its ' + one.name + ' agent on ' + name(one.model));
    const where = inRepo() ? 'repository' : 'folder';
    const text = words.length ? 'This ' + where + '’s ' + label(pick.harness) + ' config ' + words.join('; ') + '.'
      : 'This ' + where + ' has a ' + label(pick.harness) + ' config of its own.';
    modelHint.replaceChildren(text, infoTip(config.files || [], { label: 'Its config files' }));
  }

  // askMcp asks which MCP servers a chat in the chosen folder would have.
  function askMcp() {
    if (!isChat(pick.harness)) {
      renderMcp();
      return;
    }
    const asked = ++mcpAsked;
    api('/api/mcp' + folderQuery(), { attempts: 1, timeout: 8000 }).then((data) => {
      if (asked !== mcpAsked) return;
      mcpServers = (data && data.servers) || [];
      mcpProblems = (data && data.problems) || [];
      renderMcp();
    }, () => {
      // Offline, the list from before stays; with none, the field stays
      // away and the chat starts on every server's default.
      if (asked === mcpAsked) renderMcp();
    });
  }

  // mcpOn is whether a server is on for the chat about to be made.
  const mcpOn = (server) => (Object.hasOwn(pick.mcp, server.name) ? pick.mcp[server.name] : !!server.default);

  function renderMcp() {
    mcpField.hidden = !isChat(pick.harness) || mcpServers === null;
    if (mcpField.hidden) return;
    morph(mcpList, html`${mcpServers.map((server, i) => html`<label class="ds-switch" data-ds-key="${'mcp-' + server.name}"><input type="checkbox" role="switch" data-name="${server.name}" aria-labelledby="${id('McpName') + i}" aria-describedby="${id('McpFrom') + i}"><span class="ds-switch__track" aria-hidden="true"></span><span class="ds-switch__label" id="${id('McpName') + i}">${labelOf(server)}</span><small class="ds-switch__hint" id="${id('McpFrom') + i}">${mcpSource(server)}</small><span class="ds-switch__state" aria-hidden="true"><span class="ds-switch__on">On</span><span class="ds-switch__off">Off</span></span></label>`)}`);
    // The checked state is the property, which a patch of the markup does
    // not carry: it is said here, after it.
    for (const input of mcpList.querySelectorAll('input[data-name]')) {
      const server = mcpServers.find((one) => one.name === input.dataset.name);
      input.checked = !!server && mcpOn(server);
    }
    mcpList.hidden = !mcpServers.length;
    const words = mcpServers.length ? [] : ['None yet. Add one in Admin for every chat, or in the folder\u2019s .mcp.json or .socrates/mcp.json.'];
    mcpHint.textContent = [...words, ...mcpProblems].join(' ');
    mcpHint.hidden = !mcpHint.textContent;
  }

  // askSkills asks which skills a chat in the chosen folder would have.
  function askSkills() {
    if (!isChat(pick.harness)) {
      renderSkills();
      return;
    }
    const asked = ++skillsAsked;
    api('/api/skills' + folderQuery(), { attempts: 1, timeout: 8000 }).then((data) => {
      if (asked !== skillsAsked) return;
      skillItems = (data && data.skills) || [];
      skillProblems = (data && data.problems) || [];
      renderSkills();
    }, () => {
      // Offline, the list from before stays; with none, the field stays
      // away and the chat starts on every skill's default.
      if (asked === skillsAsked) renderSkills();
    });
  }

  // skillOn is whether a skill is on for the chat about to be made.
  const skillOn = (skill) => (Object.hasOwn(pick.skills, skill.name) ? pick.skills[skill.name] : !!skill.default);

  function renderSkills() {
    skillField.hidden = !isChat(pick.harness) || skillItems === null;
    if (skillField.hidden) return;
    morph(skillList, html`${skillItems.map((skill, i) => html`<label class="ds-switch" data-ds-key="${'skill-' + skill.name}"><input type="checkbox" role="switch" data-name="${skill.name}" aria-labelledby="${id('SkillName') + i}" aria-describedby="${id('SkillFrom') + i}"><span class="ds-switch__track" aria-hidden="true"></span><span class="ds-switch__label" id="${id('SkillName') + i}">${skill.name}</span><small class="ds-switch__hint" id="${id('SkillFrom') + i}">${skillWords(skill)}</small><span class="ds-switch__state" aria-hidden="true"><span class="ds-switch__on">On</span><span class="ds-switch__off">Off</span></span></label>`)}`);
    // The checked state is the property, which a patch of the markup does
    // not carry: it is said here, after it.
    for (const input of skillList.querySelectorAll('input[data-name]')) {
      const skill = skillItems.find((one) => one.name === input.dataset.name);
      input.checked = !!skill && skillOn(skill);
    }
    skillList.hidden = !skillItems.length;
    const words = skillItems.length ? [] : ['None yet. Add one in Admin for every chat, or put one in the folder\u2019s .claude/skills, .agents/skills or .opencode/skills.'];
    skillHint.textContent = [...words, ...skillProblems].join(' ');
    skillHint.hidden = !skillHint.textContent;
  }

  // renderEffort follows the model: whether there is an effort to pick at all
  // is the model's own answer.
  function renderEffort() {
    const efforts = effortsFor(pick.harness, pick.model, pick.folder);
    effortField.hidden = efforts.length === 0 || modelField.hidden;
    if (!efforts.length) {
      pick.effort = '';
      morph(effortRow, '');
      return;
    }
    if (pick.effort && !efforts.includes(pick.effort)) pick.effort = '';
    morph(effortRow, html`${['', ...efforts].map((value) => html`<label class="ds-chip" data-value="${value}" data-ds-key="${'effort-' + value}"><input class="ds-chip__input" type="radio" name="${effortName}" value="${value}"><span class="ds-chip__body">${raw(icon('check', 18, 'ds-chip__check'))}<span>${effortLabel(value)}</span></span></label>`)}`);
    // The checked state is the property, which a patch of the markup does not
    // carry: the choice is said here, after it.
    for (const input of effortRow.querySelectorAll('input')) input.checked = input.value === pick.effort;
  }

  // renderAccount offers a chat its agent's accounts. Until somebody picks
  // one, the chat starts on the one recommended: an unused one, else the one
  // with the most usage left. With no account
  // at all the chat would start on
  // a Default account the server makes for it, not signed in yet: the field
  // says so, and adds one.
  function renderAccount() {
    const list = isChat(pick.harness) ? accounts.choosable(pick.harness) : [];
    accountField.hidden = !isChat(pick.harness);
    accountRow.hidden = !list.length;
    // Switching needs somewhere to switch to: a second account, and one a
    // chat may switch to by itself. Until the person unticks it, it is on.
    autoSwitchField.hidden = list.length < 2 || !accounts.automaticOf(pick.harness).length;
    if (!pick.autoSwitchChosen) {
      pick.autoSwitch = true;
      autoSwitchInput.checked = pick.autoSwitch;
    }
    if (!list.length) {
      pick.account = '';
      pick.accountChosen = false;
      if (isChat(pick.harness) && accounts.forAgent(pick.harness).length) {
        // Accounts, but every one disabled: none can be chosen here.
        accountHint.textContent = 'Every ' + label(pick.harness) + ' account is disabled: enable one in Admin → Accounts (its pencil).';
        accountSignIn.hidden = true;
        return;
      }
      accountHint.textContent = 'No ' + label(pick.harness) + ' account yet. Add one, or the chat starts on a new '
        + 'Default account that has to be signed in first.';
      accountSignIn.hidden = !isChat(pick.harness);
      accountSignIn.textContent = 'Add an account';
      return;
    }
    // Preselected is only an account Socrates may use by itself; with none,
    // the person chooses one (missing()).
    const known = list.some((a) => a.id === pick.account);
    if (!pick.accountChosen || !known) {
      pick.accountChosen = false;
      const best = accounts.best(pick.harness);
      pick.account = best ? best.id : '';
    }
    accountPicker.setValue(pick.account, false);
    renderAccountHint();
  }

  function renderAccountHint() {
    const chosen = accounts.byId(pick.account);
    const meters = chosen ? accounts.meters(chosen) : '';
    morph(accountLimits, meters);
    accountLimits.hidden = !meters;
    let words = '';
    accountSignIn.hidden = true;
    if (!chosen && accounts.choosable(pick.harness).length) {
      words = 'None of these accounts may be used automatically: choose one.';
    } else if (chosen && !accounts.usable(chosen)) {
      // A subscription signs in from here; a key that was refused is
      // replaced on the dashboard's Accounts card.
      const key = chosen.kind === 'api_key';
      words = key ? 'The key of ' + chosen.label + ' was not taken; replace it on the dashboard.'
        : chosen.label + ' is not signed in yet.';
      accountSignIn.hidden = key;
      accountSignIn.textContent = 'Sign in';
    } else if (chosen && accounts.renewal(chosen)) {
      words = chosen.label + ' is at its limit and ' + accounts.renewal(chosen) + '.';
    } else if (!pick.accountChosen && chosen && chosen.id === accounts.recommended(pick.harness)
      && accounts.choosable(pick.harness).length > 1) {
      words = accounts.unused(chosen) ? 'Chosen automatically: not used yet.'
        : 'Chosen automatically: the most usage left before it renews.';
    }
    accountHint.textContent = words;
  }

  function selectHarness(harnessId) {
    pick.harness = harnessId;
    // Another agent has other accounts.
    pick.accountChosen = false;
    // Ultracode is Claude Code's option.
    ultracodeField.hidden = harnessId !== 'claude';
    if (ultracodeField.hidden && pick.ultracode) {
      // Ultracode is Claude Code's; another program does not carry it along.
      pick.ultracode = false;
      ultracodeInput.checked = false;
    }
    // Both groups are one choice, so the card is checked by its value across
    // both: a script's choice (selectDefault, set) shows like a tap would.
    for (const input of harnessField.querySelectorAll('input[name="' + harnessName + '"]')) {
      input.checked = input.value === harnessId;
    }
    pick.modelChosen = false;
    startModel();
    renderRepo();
    askMcp();
    askSkills();
    askFolder();
    renderAccount();
  }

  // startModel puts the model field on the model the chosen agent starts on
  // in the chosen folder, with that model's starting effort.
  function startModel() {
    const harnessId = pick.harness;
    // Shell has nothing to run on, so the step is not there at all.
    modelField.hidden = !needsModel(harnessId, pick.folder);
    // With no list to pick from, the field is for an id, or for nothing.
    picker.input.placeholder = unlisted(harness(harnessId, pick.folder))
      ? 'Default, or a model’s id' : 'Pick a model, or type its id';
    pick.model = modelField.hidden ? '' : defaultModelFor(harnessId, pick.folder);
    picker.setValue(pick.model, false);
    const model = modelOf(harnessId, pick.model, pick.folder);
    // The dashboard's default effort goes with the model a chat starts on;
    // any other model brings its own.
    const entry = harness(harnessId, pick.folder);
    pick.effort = entry && entry.default_effort && pick.model === entry.default_model ? entry.default_effort
      : (model && model.default_effort ? model.default_effort : '');
    renderEffort();
    renderModelHint();
  }

  // mcpChoices is the switches that differ from their server's default, for
  // the servers the folder has: the rest is left to the default, which Admin
  // may still change.
  function mcpChoices() {
    const out = {};
    for (const server of mcpServers || []) {
      if (Object.hasOwn(pick.mcp, server.name) && pick.mcp[server.name] !== !!server.default) out[server.name] = pick.mcp[server.name];
    }
    return out;
  }

  // skillChoices is the same for the skills.
  function skillChoices() {
    const out = {};
    for (const skill of skillItems || []) {
      if (Object.hasOwn(pick.skills, skill.name) && pick.skills[skill.name] !== !!skill.default) out[skill.name] = pick.skills[skill.name];
    }
    return out;
  }

  /* ---------------------------------------------------------------- api */

  return {
    node,

    /** harness is the program chosen right now. */
    harness: () => pick.harness,

    /** value is what a session is created with. */
    value() {
      return {
        harness: pick.harness,
        model: modelField.hidden ? '' : pick.model,
        effort: pick.effort,
        ultracode: !ultracodeField.hidden && pick.ultracode,
        // A chat in a repository is made from {repo, base, branch}, one in
        // an Admin folder from its path; every other session gets a fresh
        // folder of its own.
        repo: inRepo() ? pick.repo : '',
        base: inRepo() ? pick.base : '',
        branch: inRepo() ? pick.branch : '',
        workdir_mode: inRepo() ? '' : inPlace() ? PRESET : DYNAMIC,
        workdir: inPlace() ? pick.repo : '',
        account: accountField.hidden ? '' : pick.account,
        // Hidden, the server takes the agent's setting.
        auto_switch: autoSwitchField.hidden ? undefined : pick.autoSwitch,
        mcp: mcpField.hidden ? {} : mcpChoices(),
        skills: skillField.hidden ? {} : skillChoices(),
      };
    },

    /**
     * settled waits - at most a few seconds - for the answer about the folder
     * chosen, which can move the model: a chat started at once still starts
     * where the folder says.
     */
    settled() {
      return Promise.race([folderReady, new Promise((resolve) => { setTimeout(resolve, FOLDER_PATIENCE); })]);
    },

    /** missing is what still has to be chosen, as a sentence; '' when nothing. */
    missing() {
      if (!entries.length) return 'There is no program to start yet.';
      if (!pick.harness || (!modelField.hidden && !pick.model && !unlisted(harness(pick.harness, pick.folder)))) return 'Pick a program and a model first.';
      if (inRepo()) {
        const problem = repos.branchProblem(pick.branch);
        if (problem) return problem;
        if (!pick.base && !existing()) return 'Pick the base branch.';
      }
      // A chat needs an account it can run on, chosen by hand when none may
      // be taken automatically.
      const chosen = accountField.hidden ? null : accounts.byId(pick.account);
      if (!accountField.hidden && !chosen && accounts.forAgent(pick.harness).length) {
        return accounts.choosable(pick.harness).length ? 'Choose an account.' : 'Enable an account in Admin → Accounts first.';
      }
      if (chosen && !accounts.usable(chosen)) {
        return 'Sign in to ' + chosen.label + ' first, or pick another account.';
      }
      return '';
    },

    /**
     * notes is what stands between the person and a session: why a program
     * cannot be used, what is still missing, and whether this catalogue is
     * even current. What a program is for is the dashboard's sentence, not
     * the form's - by the time this is open, the choice is being made.
     */
    notes() {
      const parts = [];
      if (!entries.length) {
        // A first ever visit that is already offline has nothing to show.
        // Saying so is the only honest answer; there is no id to guess at.
        parts.push('Socrates has not been able to ask this machine which programs are installed yet. '
          + 'Open this page once with a connection and the form will work offline after that.');
      }
      const entry = harness(pick.harness, pick.folder);
      if (entry) {
        // The program's own error is detail (details() below); the line
        // says what it means here.
        if (entry.error) {
          const why = waitsForSignIn(entry.id) ? signInWords(entry) + ' Until then, type'
            : entry.label + ' could not list its models. Type';
          parts.push(entry.installed
            ? why + ' a model’s id, or leave it empty for its own default.'
            : entry.label + ' is not installed on this machine.');
        }
        if (entry.installed && !entry.static && !defaultModelFor(entry.id, pick.folder) && !pick.model && !modelField.hidden && !unlisted(entry)) {
          parts.push('Pick a model - ' + entry.label + ' does not name a default.');
        }
      }
      if (stale()) parts.push('Showing the programs from your last visit.');
      return parts;
    },

    /** details is the technical side of notes(): what goes behind its "i". */
    details() {
      const entry = harness(pick.harness, pick.folder);
      return entry && entry.error ? [entry.error] : [];
    },

    /**
     * selectDefault starts the form where a new session starts: on Dynamic,
     * and on the dashboard's default program or the first usable one - the
     * common case is two taps.
     */
    selectDefault() {
      const space = workspace();
      const first = entries.find((h) => h.id === space.default_harness && h.enabled && h.installed)
        || entries.find((h) => h.enabled && h.installed);
      selectRepo(repos.lastChoice(adminFolders().map((one) => one.path)));
      if (first) selectHarness(first.id);
    },

    /**
     * selectRepo starts the form in a repository, or in one of Admin's
     * Folders by its path: the sidebar's + on its group.
     */
    selectRepo(fullName) {
      if (!fullName) return;
      pick.repoChosen = true;
      selectRepo(fullName);
    },

    /**
     * refreshRepos asks GitHub's side again which repositories there are,
     * then draws them. A repository the person has not picked follows the
     * answer: the one used last.
     */
    async refreshRepos() {
      await repos.load();
      if (!node.isConnected) return;
      if (!pick.repoChosen) selectRepo(repos.lastChoice(adminFolders().map((one) => one.path)));
      else renderRepo();
    },

    /**
     * remember keeps the repository or folder chosen as this device's last
     * choice, once the chat is made from it.
     */
    remember() {
      // No repository is a choice only where there was a repository or a
      // folder to choose: without either it is all there is.
      if (!isChat(pick.harness)) return;
      if (inRepo() || inPlace()) repos.rememberRepo(pick.repo);
      else if (repos.snapshot().repos.length || adminFolders().length) repos.rememberRepo(NO_REPO);
    },

    /** refreshAccounts reads the accounts and their usage again, then draws them. */
    async refreshAccounts() {
      await accounts.load().catch(() => { /* the copy this browser kept */ });
      if (node.isConnected && pick.harness) renderAccount();
    },
  };
}

/**
 * openNewSessionSheet asks the questions a session is bound by; `repo`
 * opens it on that repository - or on one of Admin's Folders, by its path -
 * instead of the one used last (the sidebar's + on its group). It resolves
 * with {harness, model, effort, ultracode, repo, base, branch, workdir_mode,
 * workdir, account, auto_switch, mcp, skills, chat} or null if the person backed
 * out: `repo` empty and `workdir_mode` dynamic for a fresh folder, preset
 * with `workdir` its path for an Admin folder. `chat` says the agent is a chat: agent,
 * repository, model and account are what it asks; a Shell gets a fresh
 * folder and nothing else.
 *
 * The catalogue is loaded first, but a failure is not fatal: the stored copy
 * is used and the hint says where it came from. The repositories come
 * meanwhile: the sheet opens on this device's copy and follows the answer.
 */
export async function openNewSessionSheet({ repo = '' } = {}) {
  const github = repos.load();
  try {
    await load();
  } catch { /* the hint below says what happened */ }

  const sheet = document.getElementById('newSessionSheet');
  if (!sheet) return null;
  const host = document.getElementById('nsForm');
  const hint = document.getElementById('nsHint');
  const hintText = document.getElementById('nsHintText');
  const start = document.getElementById('nsStart');

  const form = settingsForm({
    prefix: 'ns',
    onChange: () => render(),
  });
  // The form is built again on every opening, from the catalogue as it is
  // now; what the last opening drew goes with it.
  host.replaceChildren(form.node);

  // render is the part of the sheet around the form: what stands in the way.
  function render() {
    const harnessId = form.harness();
    const snap = snapshot();
    const parts = [];
    // What the machine can lack is a usable tmux, and only a terminal runs in
    // one: a chat runs in an agent host of its own, so the reason is the
    // Shell's alone.
    const blocked = !isChat(harnessId) && snap.sessions_available === false;
    if (blocked && snap.sessions_error) parts.push(snap.sessions_error);
    parts.push(...form.notes());
    const words = parts.join(' ');
    const detail = form.details();
    if (hintText) hintText.replaceChildren(words, ...(words && detail.length ? [infoTip(detail, { label: 'Details' })] : []));
    hint.hidden = !words;
    start.disabled = !!form.missing() || blocked;
  }

  form.selectDefault();
  if (repo) form.selectRepo(repo);
  render();
  form.refreshAccounts().then(() => { if (sheet.open) render(); });
  github.then(() => form.refreshRepos()).then(() => { if (sheet.open) render(); });

  // The sheet is one element that is opened again and again, so every handler
  // this call adds is taken off with it. Without that, the second opening
  // would resolve the first opening's promise as well. Closing - the close
  // button, Cancel, Escape, a tap on the backdrop - is DS.overlay's, through
  // their data-ds-close; whichever way it closes, a sheet that closed without
  // Start is a no.
  return new Promise((resolve) => {
    const off = new AbortController();
    const on = { signal: off.signal };
    let settled = false;
    const finish = (value) => {
      if (settled) return;
      settled = true;
      off.abort();
      resolve(value);
      if (sheet.open) hideOverlay(sheet);
    };
    start.addEventListener('click', async () => {
      // A folder still being asked about can move the model.
      start.setAttribute('aria-busy', 'true');
      await form.settled();
      start.removeAttribute('aria-busy');
      if (settled) return;
      const missing = form.missing();
      if (missing) {
        toast(missing);
        return;
      }
      const chosen = form.value();
      rememberModel(chosen.harness, chosen.model);
      form.remember();
      finish({ ...chosen, chat: isChat(form.harness()) });
    }, on);
    sheet.addEventListener('close', () => finish(null), on);
    // It opens on the program chosen, not on its Close: the first focusable
    // control, Close took the focus with a ring after a key had been
    // pressed (the Escape that put the sheet away last time), its tooltip
    // came with it, and the first Escape only put the tooltip away.
    for (const one of sheet.querySelectorAll('[autofocus]')) one.removeAttribute('autofocus');
    const chosen = sheet.querySelector('#nsForm input[type="radio"]:checked');
    if (chosen) chosen.setAttribute('autofocus', '');
    showOverlay(sheet);
    // The form is drawn anew on every opening, but the sheet is one element
    // and kept where its body was scrolled to: a sheet put away near its
    // bottom opened again with the programs out of sight. Set once it is
    // open: a closed sheet is not rendered on a phone, and a scroll set on
    // it then is lost.
    const body = sheet.querySelector('.ds-sheet__body');
    if (body) body.scrollTop = 0;
  });
}

