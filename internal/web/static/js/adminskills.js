// adminskills.js: Admin's card "Skills".
//
// A skill (the Agent Skills format: a folder with its SKILL.md) teaches every
// chat's agent a kind of work. Admin's library keeps them on the server
// (internal/skills): one comes in from a folder on GitHub (POST
// /api/skills/library/import) or from a ZIP file (POST .../upload), and each
// is on or off in every chat (POST /api/skills/library/{name}). Unlike the
// MCP servers, nothing here waits for Save: every action counts at once, and
// a chat takes it up with its next message (⋮ → Skills switches one for a
// chat alone).

import { api, el, toast, errorMessage, confirmDialog, openDialog } from './api.js';
import { CSRF_HEADER } from './net.js';
import { DS, M, html, raw, icon, morph, flipMorph, faces, tone } from './ui.js';
import * as V from './mcpview.js';

const $ = (id) => document.getElementById(id);

// SUGGESTIONS is what "Add from GitHub" offers to start from: skills of
// Anthropic's public collection, by the address of their folder.
const SUGGESTIONS = [
  { name: 'frontend-design', what: 'Distinctive, production-grade web interfaces' },
  { name: 'webapp-testing', what: 'Testing a web app in a real browser with Playwright' },
  { name: 'skill-creator', what: 'Writing and improving skills of your own' },
  { name: 'mcp-builder', what: 'Building good MCP servers' },
  { name: 'pdf', what: 'Reading, filling and making PDF files' },
  { name: 'docx', what: 'Reading and writing Word documents' },
].map((one) => ({ ...one, url: 'https://github.com/anthropics/skills/tree/main/skills/' + one.name }));

const PLACEHOLDER = 'https://github.com/anthropics/skills/tree/main/skills/frontend-design';
const GITHUB = /^https:\/\/github\.com\//i;
// How long an upload of a ZIP file may take.
const ZIP_TIMEOUT = 120000;

let library = [];
let problems = [];
let loaded = false;
let loadError = '';
const busy = new Set();
let picker = null;

const byName = (a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0);
const path = (name) => '/api/skills/library/' + encodeURIComponent(name);

/** mountSkills wires the card once and asks for the library. */
export function mountSkills() {
  const rows = $('skillRows');
  if (!rows) return;
  rows.addEventListener('change', onSwitch);
  rows.addEventListener('click', onAction);
  $('skillAdd').addEventListener('click', (event) => addFromGitHub(event.currentTarget));
  // The file picker is the page's own and never shown: Upload a ZIP opens it.
  picker = el('input', { type: 'file', accept: '.zip,application/zip', hidden: true, 'aria-hidden': 'true', tabindex: '-1', id: 'skillZip' });
  $('skillsCard').append(picker);
  picker.addEventListener('change', () => {
    const file = picker.files && picker.files[0];
    picker.value = '';
    if (file) upload(file, $('skillUpload'));
  });
  $('skillUpload').addEventListener('click', () => picker.click());
  refresh();
}

/** refresh asks the server for the library again. */
export async function refresh() {
  try {
    take(await api('/api/skills/library'));
    loadError = '';
  } catch (err) {
    loadError = errorMessage(err);
  }
  loaded = true;
  render();
}

// take is a library answer of the server's: {skills, problems}.
function take(data) {
  if (!data) return;
  library = (data.skills || []).slice().sort(byName);
  problems = data.problems || [];
}

/* ------------------------------------------------------------- render */

function sourceWords(skill) {
  if (GITHUB.test(skill.source || '')) return skill.source.replace(/^https:\/\/github\.com\//i, 'github.com/');
  return 'Uploaded as a ZIP file';
}

function sizeText(n) {
  const b = Number(n) || 0;
  if (b < 1024) return b + ' B';
  if (b < 1024 * 1024) return Math.round(b / 1024) + ' KB';
  return (b / 1024 / 1024).toFixed(1).replace(/\.0$/, '') + ' MB';
}

function switchHtml(skill) {
  return html`<label class="ds-switch"><input type="checkbox" role="switch" data-action="default"${skill.default ? raw(' checked') : ''} aria-label="${skill.name + ' in every chat'}"><span class="ds-switch__track" aria-hidden="true"></span><span class="ds-switch__label">In every chat</span><span class="ds-switch__state" aria-hidden="true"><span class="ds-switch__on">On</span><span class="ds-switch__off">Off</span></span></label>`;
}

function render() {
  const host = $('skillRows');
  if (!host) return;
  if (!loaded) {
    morph(host, html`<div class="ds-loading" role="status"><span class="ds-loader ds-sm" aria-hidden="true"></span>Asking which skills Socrates has</div>`);
    return;
  }
  const alerts = [
    loadError ? html`<div class="ds-alert ds-tone-error" role="alert" data-ds-key="error">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${loadError}</span></div>` : '',
    problems.length ? html`<div class="ds-alert ds-tone-warning" role="alert" data-ds-key="problems">${raw(icon('alert', 20))}<span class="ds-alert__text">${problems.join(' ')}</span></div>` : '',
  ];
  const rows = library.map((skill) => {
    const fromGitHub = GITHUB.test(skill.source || '');
    return html`<div class="so-mcp" data-ds-key="${'skill-' + skill.name}" data-name="${skill.name}">
      <div class="so-mcp__main">
        <p class="so-mcp__name">${skill.name}<span class="ds-tag ds-tone-neutral">${fromGitHub ? 'GitHub' : 'ZIP'}</span></p>
        ${skill.description ? html`<p class="ds-meta so-mcp__desc">${V.brief(skill.description, 220)}</p>` : ''}
        <p class="ds-meta so-mcp__what">${sourceWords(skill)}</p>
        <div class="so-mcp__state"><span class="ds-meta">${V.parts([
          skill.files ? skill.files + (skill.files === 1 ? ' file' : ' files') : '',
          skill.bytes ? sizeText(skill.bytes) : '',
          skill.updated ? 'added ' + V.agoText(skill.updated) : '',
        ])}</span></div>
      </div>
      ${switchHtml(skill)}
      <div class="so-mcp__actions">
        <button class="ds-btn ds-sm" type="button" data-action="view" aria-haspopup="dialog">${faces('View', 'Opening')}</button>
        ${fromGitHub ? html`<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="update" aria-label="${'Update ' + skill.name + ' from GitHub'}" data-tip="Update from GitHub">${raw(icon('sync', 18))}</button>` : ''}
        <button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="delete" aria-label="${'Remove ' + skill.name}" data-tip="Remove">${raw(icon('trash', 18))}</button>
      </div>
    </div>`;
  });
  flipMorph(host, html`${alerts}${library.length ? rows
    : html`<p class="ds-meta" data-ds-key="none">None yet. Add one below: from a folder on GitHub, or a ZIP file of a skill’s folder.</p>`}`);
  // morph keeps an input's checked as the page left it; the library says.
  for (const input of host.querySelectorAll('input[data-action="default"]')) {
    const skill = skillOf(input);
    if (skill) input.checked = !!skill.default;
  }
}

function skillOf(node) {
  const row = node.closest('[data-name]');
  return row ? library.find((one) => one.name === row.dataset.name) || null : null;
}

/* ------------------------------------------------------- row actions */

async function onSwitch(event) {
  const input = event.target;
  if (!input.matches('input[data-action="default"]')) return;
  const skill = skillOf(input);
  if (!skill) return;
  const on = input.checked;
  input.setAttribute('aria-busy', 'true');
  try {
    take(await api(path(skill.name), { method: 'POST', attempts: 2, body: { default: on } }));
    render();
    toast(skill.name + (on ? ' is on' : ' is off') + ' in every chat, from each chat’s next message. A chat that switched it itself keeps its choice.');
  } catch (err) {
    input.checked = !on;
    toast(errorMessage(err), 'error');
  } finally {
    input.removeAttribute('aria-busy');
  }
}

function onAction(event) {
  const button = event.target.closest('button[data-action]');
  const skill = button && skillOf(button);
  if (!skill) return;
  const action = button.dataset.action;
  if (action === 'view') view(skill, button);
  else if (action === 'update') update(skill, button);
  else if (action === 'delete') remove(skill, button);
}

// view shows a skill's SKILL.md, as the agents read it.
async function view(skill, button) {
  let data;
  try {
    data = await M.busy(button, api(path(skill.name)), { done: false });
  } catch (err) {
    toast(errorMessage(err), 'error');
    return;
  }
  const one = (data && data.skill) || skill;
  const facts = [
    ['From', sourceWords(one)],
    ['Files', [one.files ? String(one.files) : '', one.bytes ? sizeText(one.bytes) : ''].filter(Boolean).join(' · ')],
    ['Added', one.updated ? new Date(one.updated).toLocaleString() : ''],
    ['In every chat', one.default ? 'On' : 'Off'],
  ].filter(([, value]) => value);
  const body = el('div', { class: 'ds-dialog__body', tabindex: '0', role: 'region', 'aria-label': 'SKILL.md of ' + one.name });
  morph(body, html`<div class="so-mcp-sheet">
    ${one.description ? html`<p class="ds-muted">${one.description}</p>` : ''}
    <dl class="ds-facts">${facts.map(([label, value]) => html`<div><dt>${label}</dt><dd class="so-break">${value}</dd></div>`)}</dl>
    <section class="so-mcp-sheet__part" aria-label="SKILL.md">
      <h3 class="ds-card__subtitle">SKILL.md</h3>
      <pre class="ds-code-block ds-code-block--wrap"><code>${String((data && data.body) || '').replace(/\s+$/, '')}</code></pre>
    </section>
  </div>`);
  const close = el('button', { class: 'ds-btn ds-btn--text', type: 'button', 'data-ds-close': true, autofocus: true, text: 'Close' });
  const { dialog } = openDialog({ title: one.name, field: body, actions: [close], opener: button });
  dialog.classList.add('ds-dialog--lg');
}

// update brings a skill in again from its folder on GitHub.
async function update(skill, button) {
  if (busy.has(skill.name)) return;
  busy.add(skill.name);
  try {
    const data = await M.busy(button, api(path(skill.name) + '/update', { method: 'POST', timeout: 120000, attempts: 1 }), { done: false });
    take(data);
    render();
    toast(skill.name + ' is up to date with GitHub. A chat takes it up with its next message.', 'success');
  } catch (err) {
    toast(errorMessage(err), 'error');
  } finally {
    busy.delete(skill.name);
  }
}

async function remove(skill, button) {
  const yes = await confirmDialog({
    title: 'Remove ' + skill.name + '?',
    body: 'Socrates deletes the skill and its files. Chats no longer have it from their next message.'
      + (GITHUB.test(skill.source || '') ? ' It can be added from GitHub again later.' : ''),
    confirmLabel: 'Remove the skill', danger: true, opener: button,
  });
  if (!yes) return;
  try {
    take(await api(path(skill.name), { method: 'DELETE' }));
    render();
    toast(skill.name + ' is removed.');
  } catch (err) {
    toast(errorMessage(err), 'error');
  }
}

/* ---------------------------------------------------------- adding */

function showProblem(slot, text) {
  morph(slot, html`<div class="${'ds-alert' + tone('error')}" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text so-break">${text}</span></div>`);
  slot.hidden = false;
}

// added says that a skill came in and draws the library it came with.
function added(data) {
  take(data);
  render();
  const name = data && data.skill && data.skill.name;
  if (name) {
    const on = data.skill.default;
    toast(name + ' is added, ' + (on ? 'on in every chat.' : 'off until a chat switches it on (⋮ → Skills).'), 'success');
  }
}

// addFromGitHub asks for the address of a skill's folder on GitHub; a
// suggestion fills it in.
async function addFromGitHub(opener) {
  const url = el('input', {
    class: 'ds-input', id: 'skillUrl', type: 'url', inputmode: 'url', placeholder: PLACEHOLDER, autofocus: true,
    spellcheck: 'false', autocomplete: 'off', autocapitalize: 'off', 'aria-describedby': 'skillUrlHint',
  });
  const urlField = el('div', { class: 'ds-field' },
    el('label', { class: 'ds-field__label', for: 'skillUrl', text: 'Folder on GitHub' }),
    url,
    el('small', { class: 'ds-field__hint', id: 'skillUrlHint', text: 'The folder with the skill’s SKILL.md, as GitHub shows it in the address bar. A skill of the same name is replaced.' }));
  const list = el('ul', { class: 'ds-list ds-list--interactive', 'aria-label': 'Suggestions' });
  morph(list, html`${SUGGESTIONS.map((one) => html`<li class="ds-list__item" data-ds-key="${one.name}">${raw(icon('sparkles', 20, 'ds-list__icon'))}
    <span class="ds-list__text"><span class="ds-list__title"><button class="ds-list__action" type="button" data-url="${one.url}">${one.name}</button></span><span class="ds-list__meta">${one.what + ' · Anthropic'}</span></span>
    ${raw(icon('chevronRight', 20, 'ds-list__chevron'))}</li>`)}`);
  const suggestions = el('section', { class: 'so-mcp-sheet__part', 'aria-labelledby': 'skillSuggestTitle' },
    el('h3', { class: 'ds-card__subtitle', id: 'skillSuggestTitle', text: 'Suggestions' }), list);
  const problem = el('div', { class: 'so-admin-notice' });
  problem.hidden = true;
  const cancel = el('button', { class: 'ds-btn ds-btn--text', type: 'button', 'data-ds-close': true, text: 'Cancel' });
  const accept = el('button', { class: 'ds-btn ds-btn--filled', type: 'button', id: 'skillImport' });
  morph(accept, faces('Add the skill', 'Adding'));
  const { dialog, shown } = openDialog({
    title: 'Add a skill from GitHub',
    body: 'Socrates copies the skill’s folder from GitHub; Update on its row copies it again.',
    field: el('div', { class: 'ds-dialog__body' }, el('div', { class: 'ds-form' }, problem, urlField, suggestions)),
    actions: [cancel, accept], opener,
  });
  dialog.classList.add('ds-dialog--lg');
  const run = async () => {
    if (dialog.hasAttribute('data-ds-busy')) return;
    const address = url.value.trim();
    url.removeAttribute('aria-invalid');
    if (!GITHUB.test(address)) {
      url.setAttribute('aria-invalid', 'true');
      showProblem(problem, address ? 'The address starts with https://github.com/.' : 'Type the address of the skill’s folder, or pick a suggestion.');
      url.focus();
      return;
    }
    dialog.setAttribute('data-ds-busy', '');
    cancel.setAttribute('aria-disabled', 'true');
    try {
      const data = await M.busy(accept, api('/api/skills/library/import', { method: 'POST', body: { url: address }, timeout: 120000, attempts: 1 }), { done: false });
      dialog.answer(data);
      dialog.removeAttribute('data-ds-busy');
      DS.overlay.close(dialog);
    } catch (err) {
      showProblem(problem, errorMessage(err));
    } finally {
      dialog.removeAttribute('data-ds-busy');
      cancel.removeAttribute('aria-disabled');
    }
  };
  accept.addEventListener('click', run);
  url.addEventListener('input', () => url.removeAttribute('aria-invalid'));
  url.addEventListener('keydown', (event) => { if (event.key === 'Enter' && !event.isComposing) run(); });
  list.addEventListener('click', (event) => {
    const pick = event.target.closest('button[data-url]');
    if (!pick) return;
    url.value = pick.dataset.url;
    url.removeAttribute('aria-invalid');
    problem.hidden = true;
    url.focus();
  });
  const data = await shown;
  if (data) added(data);
}

// upload sends a ZIP file of a skill's folder as the request's body. api()
// sends JSON only, so this is a bare fetch with the CSRF header.
async function upload(file, button) {
  const work = (async () => {
    let res;
    try {
      res = await fetch('/api/skills/library/upload', {
        method: 'POST', body: file, credentials: 'same-origin', cache: 'no-store',
        headers: { ...CSRF_HEADER, 'Content-Type': 'application/zip' }, signal: AbortSignal.timeout(ZIP_TIMEOUT),
      });
    } catch (err) {
      throw new Error(err && err.name === 'TimeoutError' ? 'The upload took too long.' : 'Could not reach Socrates.');
    }
    if (res.status === 401) { location.href = '/login'; throw new Error('Signed out.'); }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error((data && data.error) || 'The file could not be uploaded (HTTP ' + res.status + ').');
    return data;
  })();
  try {
    added(button && button.isConnected ? await M.busy(button, work, { done: false }) : await work);
  } catch (err) {
    toast((file.name ? file.name + ': ' : '') + errorMessage(err), 'error');
  }
}
