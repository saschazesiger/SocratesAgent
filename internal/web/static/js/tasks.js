// A recurring task, opened (docs/design/TASKS.md): what its runs do, how it
// stands, what it posted and every run it remembers, with its buttons - Run
// now, Pause or Resume, Stop, Delete. A run whose chat is still there opens
// it. The task is read again while the dialog is open, so a run that starts
// or ends meanwhile shows.

import { api, openDialog, confirmDialog, toast, errorMessage } from './api.js';
import { DS, html, morph, raw, icon, tone } from './ui.js';
import { markdown } from './md.js';
import { clock, taskStanding } from './chatparts.js';

// How a run ended, in words and a tone.
const RUN_END = {
  completed: ['Completed', ''], finished: ['Finished the task', 'success'], failed: ['Failed', 'error'],
  timed_out: ['Timed out', 'error'], not_started: ['Did not start', 'error'], stopped: ['Stopped', 'warning'],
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
    ['Model', task.model || 'The agent’s default'],
    ['So far', task.runs + (task.runs === 1 ? ' run, ' : ' runs, ') + task.posted + (task.posted === 1 ? ' update' : ' updates')],
    ['Made', day(task.created_at)],
    task.end_reason ? [task.state === 'paused' ? 'Paused' : 'Ended', task.end_reason] : null,
    ['Folder', task.workdir || ''],
  ].filter((f) => f && f[1]);
  const runs = [...(task.run ? [{ ...task.run, open: task.run.open }] : []), ...(task.history || [])];
  const posts = [...(task.posts || [])].reverse();
  return html`<div class="so-task">
    <dl class="ds-facts">${facts.map(([label, value]) => html`<div><dt>${label}</dt><dd class="so-break">${value}</dd></div>`)}</dl>
    <section class="so-task__group"><h3 class="ds-card__subtitle">Instructions</h3><div class="so-md so-task__text">${markdown(task.instructions || '')}</div></section>
    ${posts.length ? html`<section class="so-task__group"><h3 class="ds-card__subtitle">Last updates</h3><ul class="so-jobs">${posts.map((post) => html`<li class="so-job" data-ds-key="${'post:' + post.at}"><span class="so-job__icon" aria-hidden="true">${raw(icon('chat', 18))}</span><span class="so-job__main"><span class="so-job__summary">${day(post.at) + ' · run ' + post.run}</span><div class="so-md so-task__text">${markdown(post.text)}</div></span></li>`)}</ul></section>` : ''}
    <section class="so-task__group"><h3 class="ds-card__subtitle">Runs</h3>${
      runs.length
        ? html`<ul class="so-jobs">${runs.map((run, i) => runRow(run, now, i === 0 && !!task.run))}</ul>`
        : html`<p class="ds-meta">No run yet.</p>`
    }</section>
  </div>`;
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
  const draw = () => {
    const now = Date.now();
    morph(field, body(task, now));
    const live = task.state === 'active' || task.state === 'paused';
    morph(buttons, html`${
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
    if (busy) return;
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
