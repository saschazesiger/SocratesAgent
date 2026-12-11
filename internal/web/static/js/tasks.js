// A recurring task, opened (docs/design/TASKS.md): what its runs do, how it
// stands, what it posted and every run it remembers, with its buttons - Run
// now, Pause or Resume, Stop, Delete. A run whose chat is still there opens
// it. The task is read again while the dialog is open, so a run that starts
// or ends meanwhile shows.

import { api, el, openDialog, confirmDialog, toast, errorMessage } from './api.js';
import { combobox } from './combobox.js';
import { modelItems, modelName, modelByWords, modelOf, effortsFor, effortLabel } from './harnesses.js';
import { DS, html, morph, raw, icon, tone } from './ui.js';
import { markdown } from './md.js';
import { clock, taskStanding, renewsIn, endDay } from './chatparts.js';

/**
 * recurringOf is what a chat's recurring tasks still do in the background,
 * from its row: the tasks that are active (or have a run going on), whether
 * one runs now, and when the next is due - null when none does. A paused
 * task waits for the person and is no work going on.
 */
export function recurringOf(session) {
  const tasks = ((session && session.recurring) || []).filter((t) => t.state === 'active' || t.run);
  if (!tasks.length) return null;
  const running = tasks.some((t) => t.run);
  const next = Math.min(...tasks.map((t) => Number(t.next_run_at) || Infinity));
  return { tasks, running, next: Number.isFinite(next) ? next : 0 };
}

/**
 * recurringLine is that in one line: "Recurring task “Qwen watch” · next in
 * 5 h", "2 recurring tasks · one running now".
 */
export function recurringLine(r, now = Date.now()) {
  if (!r) return '';
  const what = r.tasks.length === 1 ? 'Recurring task “' + r.tasks[0].title + '”' : r.tasks.length + ' recurring tasks';
  if (r.running) return what + (r.tasks.length === 1 ? ' · running now' : ' · one running now');
  return r.next > now ? what + ' · next in ' + renewsIn(r.next / 1000, now) : what + ' · starting';
}

// How a run ended, in words and a tone.
const RUN_END = {
  completed: ['Completed', ''], finished: ['Finished the task', 'success'], failed: ['Failed', 'error'],
  timed_out: ['Timed out', 'error'], not_started: ['Did not start', 'error'], stopped: ['Stopped', ''],
};

// day is a moment as a date and a time.
function day(at) {
  const d = new Date(at);
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' }) + ', ' + clock(at);
}

function runRow(run, now, going = false) {
  const [words, kind] = going ? ['Running', 'running'] : (RUN_END[run.outcome] || [run.outcome || '', '']);
  const facts = [day(run.started_at), run.posted ? run.posted + (run.posted === 1 ? ' update' : ' updates') : ''].filter(Boolean).join(' · ');
  const said = run.error || run.summary || '';
  const main = html`<span class="so-job__icon" aria-hidden="true">${raw(icon('repeat', 18))}</span><span class="so-job__main"><span class="so-job__name">${'Run ' + run.n}</span><span class="so-job__summary">${facts}</span>${
    said ? html`<span class="so-job__note so-task__said">${said}</span>` : ''
  }</span><span class="so-job__state"><span class="${'ds-status ds-sm' + tone(kind)}">${words}</span></span>`;
  return html`<li class="so-job" data-ds-key="${'run:' + run.n}">${
    run.open
      ? html`<a class="ds-pressable ds-pressable--inset so-job__open" href="${'#' + run.chat}" data-run-open aria-label="${'Open run ' + run.n}">${main}${raw(icon('chevronRight', 18, 'so-job__go'))}</a>`
      : main
  }</li>`;
}

function body(task, now) {
  const standing = taskStanding(task, now);
  const facts = [
    ['State', standing.words],
    ['How often', task.every ? task.every.charAt(0).toUpperCase() + task.every.slice(1) : ''],
    ['Model', (task.model ? modelName(task.harness, task.model) : 'The agent’s default') + (task.effort ? ' · ' + effortLabel(task.effort) : '')],
    ['Updates', UPDATE_WORDS[task.quiet ? 'notify' : 'wake']],
    ['So far', task.runs + (task.runs === 1 ? ' run, ' : ' runs, ') + task.posted + (task.posted === 1 ? ' update' : ' updates')],
    ['Made', day(task.created_at)],
    (task.state === 'active' || task.state === 'paused') && task.ends_at
      ? ['Ends', endDay(task.ends_at, now) + ' · ' + untilWords(task.ends_at, now)] : null,
    task.end_reason ? [task.state === 'paused' ? 'Paused' : 'Ended', task.end_reason] : null,
    ['Folder', task.workdir || ''],
  ].filter((f) => f && f[1]);
  const runs = [...(task.run ? [{ ...task.run, open: task.run.open }] : []), ...(task.history || [])];
  const posts = [...(task.posts || [])].reverse();
  return html`<div class="so-task">
    <dl class="ds-facts">${facts.map(([label, value]) => html`<div><dt>${label}</dt><dd class="so-break">${value}</dd></div>`)}</dl>
    <section class="so-task__group"><h3 class="ds-card__subtitle">Description</h3><div class="so-md so-task__text">${markdown(task.instructions || '')}</div></section>
    ${notesHtml(task)}
    ${posts.length ? html`<section class="so-task__group"><h3 class="ds-card__subtitle">Last updates</h3><ul class="so-jobs">${posts.map((post) => html`<li class="so-job" data-ds-key="${'post:' + post.at}"><span class="so-job__icon" aria-hidden="true">${raw(icon('chat', 18))}</span><span class="so-job__main"><span class="so-job__summary">${day(post.at) + ' · run ' + post.run}</span><div class="so-md so-task__text">${markdown(post.text)}</div></span></li>`)}</ul></section>` : ''}
    <section class="so-task__group"><h3 class="ds-card__subtitle">Runs</h3>${
      runs.length
        ? html`<ul class="so-jobs">${runs.map((run, i) => runRow(run, now, i === 0 && !!task.run))}</ul>`
        : html`<p class="ds-meta">No run yet.</p>`
    }</section>
  </div>`;
}

// notesHtml is the task's notes (the server's tasknotes.go): what its runs
// keep for the next one, who changed them last, and the versions kept
// before, folded under them, each with who left it.
function notesHtml(task) {
  const versions = task.notes_versions || [];
  const last = versions[0];
  const about = last ? 'Changed by ' + last.by + ', ' + day(last.at) : '';
  const earlier = versions.slice(1);
  return html`<section class="so-task__group so-task__notes"><h3 class="ds-card__subtitle">Notes</h3>${
    task.notes && task.notes.trim()
      ? html`${about ? html`<p class="ds-meta">${about}</p>` : ''}<div class="so-md so-task__text">${markdown(task.notes)}</div>`
      : html`<p class="ds-meta">None yet. Every run reads them first and writes down what the next one needs to know: what it watches, what it last saw, what was already reported, what is open.</p>`
  }${
    earlier.length ? html`<details class="ds-collapsible so-task__versions"><summary class="ds-pressable so-task__versions-head"><span>${'Earlier versions (' + earlier.length + ')'}</span>${raw(icon('chevronDown', 20, 'ds-chevron'))}</summary><ul class="so-jobs">${earlier.map((v) => html`<li class="so-job" data-ds-key="${'notes:' + v.at}"><span class="so-job__main"><span class="so-job__summary">${day(v.at) + ' · ' + v.by}</span><div class="so-md so-task__text">${v.text.trim() ? markdown(v.text) : html`<p class="ds-meta">Empty</p>`}</div></span></li>`)}</ul></details>` : ''
  }</section>`;
}

// What an update of a task does (the server's store.Task.Quiet): it goes
// to the person alone, or it starts a turn of the chat's agent.
const UPDATE_WORDS = {
  notify: 'Notify you, without waking the chat’s agent',
  wake: 'Wake the chat’s agent, which answers each one',
};
const UPDATE_CHOICES = [['notify', 'Notify me'], ['wake', 'Wake the agent']];

// editForm is the task's settings as fields: its title, its description
// (what every run does), how often it runs, what its updates do, and the
// model and effort its runs use, from the models of the task's agent.
function editForm(task) {
  const pick = { model: task.model || '', effort: task.effort || '', updates: task.quiet ? 'notify' : 'wake' };
  const updatesRow = el('div', { class: 'ds-chips', id: 'taskUpdates' });
  morph(updatesRow, html`${UPDATE_CHOICES.map(([value, label]) => html`<label class="ds-chip" data-value="${value}" data-ds-key="${'updates-' + value}"><input class="ds-chip__input" type="radio" name="taskUpdatesChoice" value="${value}"><span class="ds-chip__body">${raw(icon('check', 18, 'ds-chip__check'))}<span>${label}</span></span></label>`)}`);
  for (const input of updatesRow.querySelectorAll('input')) input.checked = input.value === pick.updates;
  updatesRow.addEventListener('change', (event) => { pick.updates = event.target.value; });
  const updatesField = el('fieldset', { class: 'ds-field' }, el('legend', { class: 'ds-field__label', text: 'Updates' }), updatesRow,
    el('small', { class: 'ds-field__hint', text: 'Notify me: an update goes straight to you, in the chat and as a notification. Wake the agent: every update starts a turn of the chat’s agent, for a task it has to act on.' }));
  const field = (label, control, hint = '') => {
    const small = hint ? el('small', { class: 'ds-field__hint', id: control.id + '-hint', text: hint }) : null;
    if (small) control.setAttribute('aria-describedby', small.id);
    return el('div', { class: 'ds-field' }, el('label', { class: 'ds-field__label', for: control.id, text: label }), control, small);
  };
  const title = el('input', { class: 'ds-input', id: 'taskTitle', type: 'text', value: task.title, autocomplete: 'off', maxlength: 80 });
  const description = el('textarea', { class: 'ds-input so-task__description', id: 'taskDescription', rows: 8, spellcheck: 'true' });
  description.value = task.instructions || '';
  const notes = el('textarea', { class: 'ds-input so-task__description', id: 'taskNotes', rows: 6, spellcheck: 'true' });
  notes.value = task.notes || '';
  const every = el('input', {
    class: 'ds-input', id: 'taskEvery', type: 'text', value: everyText(task.every_s), autocomplete: 'off', spellcheck: 'false',
  });
  // The day it ends: required to run an ended task again.
  const expired = task.state === 'expired';
  const ends = el('input', {
    class: 'ds-input', id: 'taskEnds', type: 'date', value: expired ? '' : isoDay(task.ends_at),
    min: isoDay(Date.now() + 24 * 3600 * 1000), max: isoDay(Date.now() + 364 * 24 * 3600 * 1000),
  });
  const effortRow = el('div', { class: 'ds-chips', id: 'taskEffort' });
  const effortField = el('fieldset', { class: 'ds-field', hidden: true }, el('legend', { class: 'ds-field__label', text: 'Effort' }), effortRow);
  const renderEffort = () => {
    const efforts = effortsFor(task.harness, pick.model);
    effortField.hidden = !efforts.length;
    if (pick.effort && !efforts.includes(pick.effort)) pick.effort = '';
    morph(effortRow, html`${['', ...efforts].map((value) => html`<label class="ds-chip" data-value="${value}" data-ds-key="${'effort-' + value}"><input class="ds-chip__input" type="radio" name="taskEffortChoice" value="${value}"><span class="ds-chip__body">${raw(icon('check', 18, 'ds-chip__check'))}<span>${effortLabel(value)}</span></span></label>`)}`);
    for (const input of effortRow.querySelectorAll('input')) input.checked = input.value === pick.effort;
  };
  effortRow.addEventListener('change', (event) => { pick.effort = event.target.value; });
  const picker = combobox({
    value: pick.model,
    items: () => modelItems(task.harness),
    placeholder: 'Pick a model, or type its id',
    display: (value) => modelName(task.harness, value),
    onChange: (value) => {
      const named = modelByWords(task.harness, value);
      pick.model = named ? named.id : value.trim();
      const model = modelOf(task.harness, pick.model);
      pick.effort = model ? model.default_effort || '' : '';
      renderEffort();
    },
  });
  picker.input.id = 'taskModel';
  renderEffort();
  const node = el('div', { class: 'so-task so-task--edit' },
    field('Title', title),
    field('Description', description, 'What every run does, complete on its own: a run knows nothing of the chat.'),
    field('Notes', notes, 'What the runs keep for the next one. Correct them here - “it already told me about 3.13.1” - and the next run starts from that. Empty clears them.'),
    field('How often', every, 'A number and a unit: 30m, 6h, 1d, 1h30m. At least 5 minutes, at most 30 days.'),
    field('Ends on', ends, expired ? 'It ended on its end date: a new day runs it again.' : 'It stops by itself at the end of this day, at most a year ahead.'),
    updatesField,
    el('div', { class: 'ds-field' }, el('label', { class: 'ds-field__label', for: 'taskModel', text: 'Model' }), picker.node),
    effortField);
  return {
    node,
    focus: () => title.focus(),
    value: () => ({
      title: title.value, instructions: description.value, every: every.value, model: pick.model, effort: pick.effort,
      quiet: pick.updates === 'notify',
      // Only notes that changed are sent: a run may have rewritten them
      // while the form was open.
      ...(notes.value !== (task.notes || '') ? { notes: notes.value } : {}),
      // Only a day that changed is sent, as the end of that day here: the
      // server's clock may be in another time zone.
      ends: ends.value && ends.value !== (expired ? '' : isoDay(task.ends_at)) ? endOfDay(ends.value) : '',
    }),
  };
}

// untilWords is how long until a moment, for a span of days: "in 29 days",
// "in 5 h" on its last day.
function untilWords(at, now) {
  const left = at - now;
  if (left <= 0) return 'now';
  const days = Math.floor(left / (24 * 3600 * 1000));
  return days >= 2 ? 'in ' + days + ' days' : 'in ' + renewsIn(at / 1000, now);
}

// endOfDay is the last second of a day a date field holds, here, as the
// server reads a moment.
function endOfDay(value) {
  const [y, m, d] = value.split('-').map(Number);
  return new Date(y, m - 1, d, 23, 59, 59).toISOString();
}

// isoDay is a moment's day as a date field holds it, "2026-12-30", here.
function isoDay(at) {
  if (!at) return '';
  const d = new Date(at);
  const pad = (n) => String(n).padStart(2, '0');
  return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate());
}

// everyText is an interval as the field takes it: "6h", "1d", "1h30m".
function everyText(seconds) {
  let left = Math.round(Number(seconds) / 60) || 0;
  const days = Math.floor(left / 1440); left -= days * 1440;
  const hours = Math.floor(left / 60); left -= hours * 60;
  return (days ? days + 'd' : '') + (hours ? hours + 'h' : '') + (left ? left + 'm' : '') || '1h';
}

/**
 * taskDialog opens the recurring task with that id. `opener` gets the focus
 * back.
 */
export async function taskDialog(id, opener) {
  let task;
  try {
    task = (await api('/api/tasks/' + encodeURIComponent(id))).task;
  } catch (err) {
    toast(errorMessage(err), 'error');
    return;
  }
  const field = document.createElement('div');
  field.className = 'so-task__body';
  const buttons = document.createElement('div');
  buttons.className = 'so-task__actions';
  let busy = '';
  // form is the edit form while the task is being edited.
  let form = null;
  const draw = () => {
    const now = Date.now();
    const live = task.state === 'active' || task.state === 'paused';
    if (form) {
      if (!field.contains(form.node)) { field.replaceChildren(form.node); form.focus(); }
      morph(buttons, html`<button class="ds-btn ds-btn--filled" type="button" data-task-act="save"${busy === 'save' ? html` aria-busy="true"` : ''}>${raw(icon('check', 18))}<span>Save</span></button><button class="ds-btn ds-btn--text" type="button" data-task-act="cancel">Cancel</button>`);
      return;
    }
    if (!field.querySelector(':scope > .so-task:not(.so-task--edit)')) field.replaceChildren();
    morph(field, body(task, now));
    morph(buttons, html`${live ? html`<button class="ds-btn ds-btn--text" type="button" data-task-act="edit">${raw(icon('pencil', 18))}<span>Edit</span></button>` : ''}${
      task.state === 'expired' ? html`<button class="ds-btn ds-btn--tonal" type="button" data-task-act="edit">${raw(icon('calendarPlus', 18))}<span>Extend</span></button>` : ''
    }${
      task.state === 'active' && !task.run ? html`<button class="ds-btn ds-btn--tonal" type="button" data-task-act="run"${busy === 'run' ? html` aria-busy="true"` : ''}>${raw(icon('play', 18))}<span>Run now</span></button>` : ''
    }${
      task.state === 'active' ? html`<button class="ds-btn ds-btn--text" type="button" data-task-act="pause"${busy === 'pause' ? html` aria-busy="true"` : ''}>${raw(icon('pause', 18))}<span>Pause</span></button>` : ''
    }${
      task.state === 'paused' ? html`<button class="ds-btn ds-btn--tonal" type="button" data-task-act="resume"${busy === 'resume' ? html` aria-busy="true"` : ''}>${raw(icon('play', 18))}<span>Resume</span></button>` : ''
    }${
      live ? html`<button class="ds-btn ds-btn--text" type="button" data-task-act="stop"${busy === 'stop' ? html` aria-busy="true"` : ''}>${raw(icon('stopCircle', 18))}<span>Stop</span></button>` : ''
    }<button class="ds-btn ds-btn--text" type="button" data-task-act="delete"${busy === 'delete' ? html` aria-busy="true"` : ''}>${raw(icon('trash', 18))}<span>Delete</span></button>`);
  };
  // seq numbers the readings: an older one that answers after an action's
  // newer one is dropped.
  let seq = 0;
  const reload = async () => {
    if (busy || form) return;
    const mine = ++seq;
    try {
      const fresh = (await api('/api/tasks/' + encodeURIComponent(id))).task;
      if (mine === seq) { task = fresh; draw(); }
    } catch { /* gone or offline: the dialog keeps what it showed */ }
  };
  const close = document.createElement('button');
  close.className = 'ds-btn ds-btn--text';
  close.type = 'button';
  close.dataset.dsClose = '';
  close.autofocus = true;
  close.textContent = 'Close';
  draw();
  const { dialog, shown } = openDialog({ title: task.title, field, actions: [buttons, close], opener });
  dialog.classList.add('so-task-dialog');
  const act = async (action, button) => {
    if (busy) return;
    if (action === 'edit') { form = editForm(task); draw(); return; }
    if (action === 'cancel') { form = null; draw(); return; }
    if (action === 'save') {
      busy = 'save';
      seq += 1;
      draw();
      try {
        task = (await api('/api/tasks/' + encodeURIComponent(id), { method: 'PATCH', body: form.value() })).task;
        form = null;
        dialog.querySelector('.ds-dialog__title').textContent = task.title;
        toast('The task was saved.');
      } catch (err) {
        toast(errorMessage(err), 'error');
      } finally {
        busy = '';
        draw();
      }
      return;
    }
    if (action === 'stop' && !await confirmDialog({
      title: 'Stop this task?', body: 'No run follows, and a run going on is stopped. It cannot be resumed.', confirmLabel: 'Stop the task', opener: button,
    })) return;
    if (action === 'delete' && !await confirmDialog({
      title: 'Delete this task?', body: 'The task, the chats of its runs and its folder are deleted.', confirmLabel: 'Delete the task', danger: true, opener: button,
    })) return;
    busy = action;
    seq += 1;
    draw();
    try {
      if (action === 'delete') {
        await api('/api/tasks/' + encodeURIComponent(id), { method: 'DELETE' });
        DS.overlay.close(dialog);
        toast('The task was deleted.');
        return;
      }
      task = (await api('/api/tasks/' + encodeURIComponent(id) + '/' + action, { method: 'POST', body: {} })).task;
    } catch (err) {
      toast(errorMessage(err), 'error');
    } finally {
      busy = '';
      draw();
    }
  };
  buttons.addEventListener('click', (event) => {
    const button = event.target.closest('[data-task-act]');
    if (button) act(button.dataset.taskAct, button);
  });
  // A run opened leaves the dialog for its chat.
  field.addEventListener('click', (event) => {
    if (event.target.closest('[data-run-open]')) DS.overlay.close(dialog);
  });
  const timer = setInterval(reload, 5000);
  shown.then(() => clearInterval(timer));
}
