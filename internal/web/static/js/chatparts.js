// The parts of a chat, as markup: what an agent's message is made of (text,
// reasoning, tool calls, diffs, task lists, plans, subagents and workflows),
// the user's messages, the questions, and the lines between them.
//
// Every function here is a pure function of the chat state and the view's
// open/closed choices, and answers html`` markup whose list items are keyed
// (data-ds-key): the view morphs it into the page, so a part that did not
// change keeps its element, and a spinner that is turning keeps turning.
//
// The content of a part is the adapter's. The shapes read here are Claude's
// and Codex's (AGENT-HOST.md §5.1, §5.2) and the scripted agent's, which uses
// Claude's: whatever a shape lacks is simply not drawn.

import { html, raw, icon, faces, tone } from './ui.js';
import { markdown, codeBlock } from './md.js';
import { thumbHtml } from './thumb.js';
import { fmtTokens } from './api.js';
import { agentMarkHtml } from './logos.js';

/* ------------------------------------------------------------- the basics */

const STATE_WORDS = {
  running: 'Running', streaming: 'Writing', done: 'Done', error: 'Failed', interrupted: 'Stopped',
};

/** statusMark is a part's state as an icon (or the turning arc) and a word. */
export function statusMark(state) {
  const word = STATE_WORDS[state] || '';
  if (state === 'running' || state === 'streaming') {
    return html`<span class="so-status-mark" data-state="${state}" role="img" aria-label="${word}" data-tip="${word}"><span class="ds-spinner" aria-hidden="true"></span></span>`;
  }
  const glyph = state === 'error' ? 'alertCircle' : state === 'interrupted' ? 'ban' : 'check';
  if (!word) return '';
  return html`<span class="so-status-mark" data-state="${state}" role="img" aria-label="${word}" data-tip="${word}">${raw(icon(glyph, 16))}</span>`;
}

/**
 * seconds is a duration the way the rows say it: 0.4 s, 12 s, 3 min 5 s,
 * each number held to its unit by a no-break space.
 */
export function seconds(ms) {
  const value = Number(ms) || 0;
  // Less than a tenth of a second is not worth a number.
  if (value < 100) return '';
  if (value < 10000) return (value / 1000).toFixed(1).replace(/\.0$/, '') + '\u00a0s';
  const s = Math.round(value / 1000);
  if (s < 60) return s + '\u00a0s';
  return Math.floor(s / 60) + '\u00a0min' + (s % 60 ? ' ' + (s % 60) + '\u00a0s' : '');
}

/**
 * stopwatch is how long something has run so far, as a watch shows it:
 * "0:42", "12:05", "1:02:03".
 */
export function stopwatch(ms) {
  const s = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
  const two = (n) => String(n).padStart(2, '0');
  const h = Math.floor(s / 3600);
  const m = Math.floor(s / 60) % 60;
  return h ? h + ':' + two(m) + ':' + two(s % 60) : m + ':' + two(s % 60);
}

/**
 * clock is a moment as the time of day, "14:03", or with its seconds,
 * "14:03:12": when something started is always said in the clock's words.
 */
export function clock(at, withSeconds = false) {
  if (!at) return '';
  const date = new Date(at);
  const time = date.toLocaleTimeString([], withSeconds
    ? { hour: '2-digit', minute: '2-digit', second: '2-digit' } : { hour: '2-digit', minute: '2-digit' });
  const day = dayOf(date);
  return day ? day + ' ' + time : time;
}

/**
 * dayOf is the day of a moment in words, when it is not today: "yesterday",
 * "tomorrow", the weekday within the week ("Mon"), else the date ("12 Oct",
 * with the year when it is another one). A time of day alone is today's.
 */
export function dayOf(date, now = new Date()) {
  const start = (d) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((start(now) - start(date)) / 86400000);
  if (days === 0) return '';
  if (days === 1) return 'yesterday';
  if (days === -1) return 'tomorrow';
  if (days > 1 && days < 7) return date.toLocaleDateString([], { weekday: 'short' });
  return date.toLocaleDateString([], {
    day: 'numeric', month: 'short', ...(date.getFullYear() !== now.getFullYear() ? { year: 'numeric' } : {}),
  });
}

/**
 * span is a stretch of time by the clock, "14:03–14:20": the day is said
 * once when both ends are on it, at the start.
 */
export function span(from, to) {
  if (!from) return '';
  const start = clock(from);
  if (!to || clock(to) === start) return start;
  const end = clock(to);
  const day = dayOf(new Date(to));
  return start + '–' + (day && day === dayOf(new Date(from)) ? end.slice(day.length + 1) : end);
}

/**
 * about is how long something has run, in round words: "<1 minute",
 * "~3 minutes", "~1 hour 20 minutes".
 */
export function about(ms) {
  const minutes = Math.round((Number(ms) || 0) / 60000);
  if (minutes < 1) return '<1 minute';
  const words = (n, one) => n + ' ' + one + (n === 1 ? '' : 's');
  if (minutes < 60) return '~' + words(minutes, 'minute');
  const h = Math.floor(minutes / 60);
  return '~' + words(h, 'hour') + (minutes % 60 ? ' ' + words(minutes % 60, 'minute') : '');
}

/** infoButton is the "i" of infoTip() as markup; the view opens it on a tap. */
export function infoButton(lines, label = 'Details') {
  const shown = lines.filter((line) => line !== null && line !== undefined && line !== ''
    && !(Array.isArray(line) && (line[1] === null || line[1] === undefined || line[1] === '')));
  if (!shown.length) return '';
  // A fact with a name ([label, value]) is a row of the dialog the "i"
  // opens, as Info's are (chatview.js), and "Label: value" in its tip.
  const named = shown.some((line) => Array.isArray(line));
  return html`<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm so-info" type="button" data-action="info" aria-label="${label}" data-tip="${shown.map(factLine).join('\n')}"${named ? html` data-facts="${JSON.stringify(shown)}"` : ''}>${raw(icon('info', 18))}</button>`;
}

/** factLine is one fact as a line of text: "Label: value", or the line itself. */
function factLine(fact) {
  if (!Array.isArray(fact)) return String(fact);
  // A question as the label ends in its own mark: "Which database? Postgres".
  const label = String(fact[0]).trim();
  return /[?？]$/.test(label) ? label + ' ' + fact[1] : label.replace(/\s*[:：]$/, '') + ': ' + fact[1];
}

function chevron() {
  return raw(icon('chevronDown', 20, 'ds-chevron'));
}

function pretty(value) {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  try { return JSON.stringify(value, null, 2); } catch { return String(value); }
}

/**
 * outboxState is where an item of the Outbox is, in the words the page uses
 * for it: refused for good ("failed"), written but not out of this device
 * yet ("local": offline, or tried and not through), or on its way.
 */
export function outboxState(item) {
  if (item.state === 'failed') return 'failed';
  if (navigator.onLine === false || (item.attempts > 0 && item.error)) return 'local';
  return 'sending';
}

/* ----------------------------------------------------------- tool content */

/**
 * toolOf reads a tool part's content into what a row shows: the tool's name,
 * one line about the call, what it was called with, how long it took, and
 * whether it failed.
 */
export function toolOf(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  const input = c.input || c.arguments || null;
  const field = (key) => (input && typeof input === 'object' && typeof input[key] === 'string' ? input[key] : '');
  let name = c.tool || c.name || 'Tool';
  // Codex names its items by their type; the row says what they are.
  if (c.tool === 'command') name = 'Command';
  else if (c.tool === 'mcp' || c.tool === 'dynamic') name = c.name || c.tool;
  else if (c.tool === 'subagent') name = 'Subagent';
  else if (c.tool === 'collab') name = 'Agents';
  else if (c.tool === 'file_change') name = 'Edit';
  // A background terminal a turn waits on or writes to, and a pause.
  else if (c.tool === 'terminal') name = 'Terminal';
  else if (c.tool === 'sleep') name = 'Sleep';
  else if (c.tool === 'turn_diff') name = 'Changes';
  // OpenCode's: what a step changed that no edit call showed (a shell
  // command's changes), its files in its title.
  else if (c.tool === 'changes') name = 'Changes';
  // A workflow's agent is one of its agents, under its label.
  else if (c.tool === 'WorkflowAgent') name = 'Agent';
  // The chat tools say what they did with the other chats.
  const chatTool = chatToolOf(part);
  if (chatTool === 'list_chats') name = 'Other chats';
  else if (chatTool === 'read_chat') name = 'Read chat';
  const agent = c.agent && typeof c.agent === 'object' ? c.agent : null;
  // Codex keeps a web search's query in its item, OpenCode names a file
  // filePath and says what a call does in its title.
  const item = c.item && typeof c.item === 'object' ? c.item : {};
  const action = item.action && typeof item.action === 'object' ? item.action : {};
  const searched = typeof item.query === 'string' && item.query ? item.query : String(action.query || action.url || '');
  let summary = chatTool === 'list_chats' ? 'Looked at the chats that work in this repository'
    : chatTool === 'read_chat' ? ((NAMED.exec(toolText(part)) || [])[1] || field('chat') || field('chat_id')) : '';
  summary = summary || c.summary || c.command || field('command') || c.path || field('file_path') || field('filePath') || field('pattern')
    || field('description') || field('url') || field('query') || searched || (typeof c.title === 'string' ? c.title : '')
    || (agent && (agent.label || agent.description))
    || (c.workflow && (c.workflow.description || c.workflow.name)) || c.name || '';
  // A wakeup or a cron job the agent scheduled says when it runs, as its
  // result said it.
  const result = c.result && typeof c.result === 'object' ? c.result : {};
  if (name === 'ScheduleWakeup' && Number(result.scheduledFor)) {
    summary = 'at ' + clock(Number(result.scheduledFor)) + (summary ? ' · ' + summary : '');
  } else if (name === 'CronCreate' && result.humanSchedule) {
    summary = result.humanSchedule + (field('prompt') ? ' · ' + field('prompt') : '');
  }
  // The file a call is about, when it is the call's summary: a Read, an
  // Edit, a Write, a NotebookEdit.
  const path = c.path || field('file_path') || field('filePath') || field('notebook_path') || '';
  let duration = Number(c.duration_ms) || 0;
  if (!duration && part.state !== 'running' && part.state !== 'streaming' && part.updatedAt > part.at) {
    duration = part.updatedAt - part.at;
  }
  const exit = c.exit_code;
  const failed = part.state === 'error' || c.is_error === true || (typeof exit === 'number' && exit !== 0);
  return { name, summary: String(summary).split('\n')[0], path: path && summary === path ? String(path).split('\n')[0] : '',
    input, duration, failed, agent, workflow: c.workflow || null, command: c.command || field('command'), content: c };
}

// isAskTool says whether a tool part is a call of Socrates' own question
// tool, ask_user, as each agent names it (mcp__socrates__ask_user,
// socrates_ask_user, ask_user): its question waits in the questions dialog
// (the top bar's Questions) and its answer is a line of the chat
// (answerLine), so the call draws no row of its own.
export function isAskTool(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  return [c.tool, c.name].some((name) => /(^|[_.:/])ask_user$/.test(String(name || '')));
}

// The glyph a tool is drawn with, by what it does.
export function toolGlyph(name) {
  const n = String(name).toLowerCase();
  if (/wakeup|^cron|^sleep$/.test(n)) return 'clock';
  if (n === 'terminal') return 'terminal';
  if (/bash|command|shell|monitor/.test(n)) return 'monitor';
  if (/^read|notebookread/.test(n)) return 'fileText';
  if (/edit|write|change|patch/.test(n)) return 'pencil';
  if (/grep|glob|search|find/.test(n)) return 'search';
  if (/web|fetch|url/.test(n)) return 'globe';
  if (/workflow/.test(n)) return 'apps';
  if (/agent|task|subagent|collab/.test(n)) return 'users';
  if (/todo/.test(n)) return 'list';
  if (/plan/.test(n)) return 'flag';
  return 'wrench';
}

/**
 * agentKind says whether a tool part is an agent of the agent's own rather
 * than a plain call: 'workflow' for a workflow (Claude Code's Workflow),
 * 'agent' for a subagent (Claude's Task/Agent call, Codex's sub-thread,
 * OpenCode's task), '' for anything else. A workflow's own agents are
 * 'agent' too.
 */
export function agentKind(part, tool = toolOf(part)) {
  // A Workflow call is a workflow from its start, before the CLI has said
  // anything about the run (while the model still writes its script).
  if (tool.workflow || (tool.content.tool || tool.name) === 'Workflow') return 'workflow';
  if (tool.agent || tool.content.tool === 'subagent' || tool.content.session_id) return 'agent';
  return ['Task', 'Agent', 'WorkflowAgent'].includes(tool.content.tool || tool.name) ? 'agent' : '';
}

function isGroup(part, tool) {
  if (part.children.length || part.held) return true;
  if (tool.workflow) return true;
  return ['Task', 'Agent', 'Subagent', 'Workflow'].includes(tool.name) || !!tool.agent;
}

/* -------------------------------------------------------------- the diffs */

/**
 * parseDiff reads unified diff text into files of hunks of lines. A diff with
 * no file headers (Codex's per-change diff) is one file named `path`.
 */
export function parseDiff(text, path = '') {
  const files = [];
  let file = null;
  let hunk = null;
  let oldNo = 0;
  let newNo = 0;
  const newFile = (name) => {
    file = { path: name, hunks: [], added: 0, removed: 0 };
    files.push(file);
    hunk = null;
  };
  const strip = (name) => name.replace(/^[ab]\//, '').replace(/\t.*$/, '');
  const lines = String(text || '').replace(/\n$/, '').split('\n');
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (line.startsWith('diff --git ')) {
      const m = /^diff --git a\/(.*) b\/(.*)$/.exec(line);
      newFile(m ? m[2] : line.slice(11));
      continue;
    }
    if (line.startsWith('--- ') && i + 1 < lines.length && lines[i + 1].startsWith('+++ ')) {
      const from = strip(line.slice(4));
      const to = strip(lines[i + 1].slice(4));
      const name = to === '/dev/null' ? from : to;
      if (!file || file.hunks.length) newFile(name);
      else file.path = name;
      if (from === '/dev/null') file.status = 'added';
      if (to === '/dev/null') file.status = 'deleted';
      i += 1;
      continue;
    }
    const head = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/.exec(line);
    if (head) {
      if (!file) newFile(path);
      oldNo = Number(head[1]);
      newNo = Number(head[2]);
      hunk = { header: line, lines: [] };
      file.hunks.push(hunk);
      continue;
    }
    if (!hunk) continue;
    if (line.startsWith('+')) {
      hunk.lines.push({ type: 'add', text: line.slice(1), newNo: newNo++ });
      file.added += 1;
    } else if (line.startsWith('-')) {
      hunk.lines.push({ type: 'del', text: line.slice(1), oldNo: oldNo++ });
      file.removed += 1;
    } else if (line.startsWith('\\')) {
      hunk.lines.push({ type: 'meta', text: line });
    } else {
      hunk.lines.push({ type: 'ctx', text: line.slice(1), oldNo: oldNo++, newNo: newNo++ });
    }
  }
  return files.filter((one) => one.hunks.length);
}

// withPath gives the files of a diff the path the tool named back where the
// diff's own header lost it: a diff of an absolute path names it git's way,
// "a/srv/x.go", which reads as "srv/x.go" once the a/ is taken off.
function withPath(files, path) {
  const bare = String(path || '').replace(/^\/+/, '');
  for (const one of files) if (bare && bare !== path && one.path === bare) one.path = path;
  return files;
}

/** diffFiles is every file a diff part changes, from whichever shape it has. */
export function diffFiles(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  if (Array.isArray(c.changes)) {
    return c.changes.flatMap((change) => {
      const files = withPath(parseDiff(change.diff || '', change.move_path || change.path || ''), change.move_path || change.path);
      for (const one of files) {
        if (!one.path) one.path = change.path || '';
        if (change.kind === 'add') one.status = 'added';
        if (change.kind === 'delete') one.status = 'deleted';
      }
      return files;
    });
  }
  if (Array.isArray(c.files)) {
    // OpenCode's files carry their diff as `patch`; a file it could only
    // name (its step changed it, and no diff came) is a file with no lines.
    return c.files.flatMap((one) => {
      const files = withPath(parseDiff(one.diff || one.patch || '', one.path || ''), one.path);
      if (!files.length && one.path) {
        files.push({ path: one.path, hunks: [], added: Number(one.additions) || 0, removed: Number(one.deletions) || 0 });
      }
      for (const file of files) if (one.status && !file.status) file.status = one.status;
      return files;
    });
  }
  if (typeof c.diff === 'string' && c.diff) return withPath(parseDiff(c.diff, c.path || ''), c.path);
  if (/^(---|diff --git|@@ )/m.test(part.text || '')) return withPath(parseDiff(part.text, c.path || ''), c.path);
  return [];
}

const SIGN = { add: '+', del: '−', ctx: ' ', meta: '' };
const LINE_WORDS = { add: 'Added', del: 'Removed' };

// pathBreaks is a path that wraps after a slash before it wraps inside a
// name: "server/" over "handler_test.go", not "server/handler_tes" over
// "t.go". A single name too long for the line still breaks (.so-break).
function pathBreaks(path) {
  const bits = String(path).split('/');
  return bits.map((bit, i) => (i < bits.length - 1 ? html`${bit}/<wbr>` : bit));
}

function diffFileHtml(file, key, open, view) {
  const name = view.where(file.path) || 'the file';
  const status = file.status === 'added' ? 'New file' : file.status === 'deleted' ? 'Deleted' : '';
  return html`<details class="so-diff__file" data-ds-key="${key}" data-open-key="${key}"${open ? html` open` : ''}><summary class="ds-pressable so-diff__head"><span class="so-diff__path so-break">${pathBreaks(name)}</span>${status ? html`<span class="so-diff__status">${status}</span>` : ''}<span class="so-diff__count"><span class="so-diff__added" aria-label="${file.added + ' added'}">+${file.added}</span><span class="so-diff__removed" aria-label="${file.removed + ' removed'}">−${file.removed}</span></span>${chevron()}</summary>${open ? diffBodyHtml(file, name) : ''}</details>`;
}

function diffBodyHtml(file, name) {
  return html`<div class="so-diff__body" role="table" aria-label="${'Changes to ' + name}">${file.hunks.map((hunk) => html`<div class="so-diff__hunk" role="row"><span class="so-diff__hunk-head" role="cell">${hunk.header}</span></div>${
    hunk.lines.map((line) => html`<div class="so-diff__line" data-type="${line.type}" role="row"><span class="so-diff__no" role="cell" aria-hidden="true">${line.oldNo ?? ''}</span><span class="so-diff__no" role="cell" aria-hidden="true">${line.newNo ?? ''}</span><span class="so-diff__sign" role="cell"${LINE_WORDS[line.type] ? html` aria-label="${LINE_WORDS[line.type]}"` : ''}>${SIGN[line.type]}</span><span class="so-diff__code" role="cell">${line.text}</span></div>`)
  }`)}</div>`;
}

// singleFileHtml is the one file of a diff: its lines under its name, open
// with the card - a second collapsible inside it would be a second tap.
// The head holds the call's "i" (`info`), which would cost the lines a
// column of their own beside them.
function singleFileHtml(file, key, info, view) {
  const name = view.where(file.path) || 'the file';
  const status = file.status === 'added' ? 'New file' : file.status === 'deleted' ? 'Deleted' : '';
  return html`<div class="so-diff__file" data-ds-key="${key}" data-single><div class="so-diff__head"><span class="so-diff__path so-break">${pathBreaks(name)}</span>${status ? html`<span class="so-diff__status">${status}</span>` : ''}${info || ''}</div>${diffBodyHtml(file, name)}</div>`;
}

/**
 * diffViewer is every file of a diff: one is shown as it is (with `info`,
 * the call's "i", in its head), several each collapsible.
 */
export function diffViewer(part, view, info = '') {
  const files = diffFiles(part);
  if (!files.length) return part.text ? html`<pre class="so-mono">${part.text}</pre>` : '';
  if (files.length === 1) return html`<div class="so-diff">${singleFileHtml(files[0], 'f:' + part.id + ':0', info, view)}</div>`;
  return html`<div class="so-diff">${files.map((file, i) => {
    const key = 'f:' + part.id + ':' + i;
    return diffFileHtml(file, key, view.isOpen(key, files.length <= 3), view);
  })}</div>`;
}

/* ------------------------------------------------------------- the todos */

/**
 * todoItems reads a task list from Claude's, Codex's or a plain shape, with
 * the times the server stamped on each task (agent.TimeTodos): its estimate
 * in seconds and when it began and ended.
 */
export function todoItems(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  const list = c.items || c.todos || c.steps || [];
  return list.map((item) => {
    const status = String(item.status || 'pending').replace(/^inProgress$/, 'in_progress');
    return {
      text: item.subject || item.content || item.step || item.text || '',
      active: item.active_form || item.activeForm || '',
      status: status === 'completed' || status === 'done' ? 'completed' : status === 'in_progress' ? 'in_progress' : 'pending',
      estimate: Number(item.estimate_s) * 1000 || 0,
      startedAt: Number(item.started_at) || 0,
      doneAt: Number(item.done_at) || 0,
    };
  });
}

/**
 * todoTime is how long a task has taken against its estimate, "1:20 / 5:00":
 * a task at work counts on with the clock while `live`, else up to `until`;
 * one still to do says its estimate only. Over the estimate is said in words
 * too, not by the colour alone. `of` names whose time it is in the tip
 * ("All tasks", for the sum).
 */
function todoTime(item, { live = false, until = 0, of = '' } = {}) {
  const estimate = item.estimate ? stopwatch(item.estimate) : '';
  const whose = (words) => (of ? of + ': ' + words.toLowerCase() : words);
  if (item.status === 'pending' || !item.startedAt) {
    return estimate ? html`<span class="so-todo__time" data-tip="${whose('Estimate')}"><span class="ds-sr">${whose('Estimate') + ' '}</span>~${estimate}</span>` : '';
  }
  const end = item.status === 'completed' ? item.doneAt : live ? Date.now() : until || item.startedAt;
  const took = Math.max(0, end - item.startedAt);
  const over = !!item.estimate && took > item.estimate;
  const watch = item.status === 'in_progress' && live
    ? html`<span data-since="${item.startedAt}" data-format="watch">${stopwatch(took)}</span>`
    : html`<span>${stopwatch(took)}</span>`;
  const tip = whose((item.status === 'completed' ? 'Took' : 'Running for') + (estimate ? ' / estimate' : ''));
  return html`<span class="so-todo__time" data-tip="${tip}"${over ? html` data-over` : ''}>${watch}${
    estimate ? html`<span class="so-todo__estimate"> / ${estimate}</span>` : ''}${over ? html`<span class="ds-sr">, over the estimate</span>` : ''}</span>`;
}

/**
 * todoSum is the whole list as one task for todoTime: the time every task
 * has taken so far against all the estimates together. While a task is at
 * work it starts as far before that task as the others took, so its watch
 * counts the sum on with the clock.
 */
function todoSum(items) {
  const estimate = items.reduce((sum, item) => sum + item.estimate, 0);
  const done = items.filter((item) => item.status === 'completed' && item.startedAt);
  const took = done.reduce((sum, item) => sum + Math.max(0, item.doneAt - item.startedAt), 0);
  const current = items.find((item) => item.status === 'in_progress' && item.startedAt);
  if (current) return { status: 'in_progress', estimate, startedAt: current.startedAt - took };
  if (done.length) return { status: 'completed', estimate, startedAt: done[0].startedAt, doneAt: done[0].startedAt + took };
  return { status: 'pending', estimate };
}

// A task's state as DS's task list says it (.ds-tasks: the mark's shape
// and the text's weight, and a word for a reader).
const TODO_STATUS = { completed: 'done', in_progress: 'running', pending: 'pending' };
const TODO_WORDS = { completed: 'done', in_progress: 'in progress', pending: 'to do' };

/**
 * todoList is a task list, each task with its state as a mark and a word and
 * its time against its estimate (todoTime): `live` while the turn that keeps
 * it runs, else the times stop at `until`, when that turn ended.
 */
export function todoList(part, { pinned = false, open = false, live = false, until = 0 } = {}) {
  const items = todoItems(part);
  const done = items.filter((item) => item.status === 'completed').length;
  const list = html`<ol class="ds-tasks so-todo__list" aria-label="Tasks">${
    items.map((item, i) => html`<li class="ds-tasks__item so-todo__item" data-ds-key="${'t' + i}" data-status="${TODO_STATUS[item.status]}"><span class="ds-tasks__mark" aria-hidden="true">${
      item.status === 'in_progress' ? html`<span class="ds-spinner ds-spinner--ink ds-sm"></span>`
        : item.status === 'completed' ? raw(icon('checkCircle', 20)) : ''
    }</span><span class="ds-tasks__text">${item.status === 'in_progress' && item.active ? item.active : item.text}<span class="ds-sr">${': ' + TODO_WORDS[item.status]}</span></span>${todoTime(item, { live, until })}</li>`)
  }</ol>`;
  const count = done + ' of ' + items.length + ' done';
  if (!pinned) {
    return html`<div class="so-todo"><div class="ds-tasks__head so-todo__head">${raw(icon('list', 18))}<span>Tasks</span><span class="ds-meta so-todo__count">${count}</span></div>${list}</div>`;
  }
  // Pinned over the composer the list is folded into one line by default:
  // the task at work under the wave, rolling to the next one, the time all
  // tasks took together and how many are done; opened, the whole list under
  // it.
  const current = items.find((item) => item.status === 'in_progress');
  const next = items.find((item) => item.status !== 'completed');
  const words = current ? current.active || current.text : next ? next.text : 'All tasks done';
  return html`<details class="ds-collapsible so-foldbox so-todo" data-pinned data-open-key="foot:todo"${open ? html` open` : ''}><summary class="ds-pressable so-foldbox__head" aria-label="${'Tasks, ' + count + ': ' + words}"><span class="so-foldbox__icon" aria-hidden="true">${raw(icon('list', 16))}</span><span class="so-wheel so-foldbox__now">${liveWords(words, 'so-foldbox__words', !!current)}</span>${
    todoTime(todoSum(items), { live, until, of: 'All tasks' })}<span class="so-foldbox__meta so-todo__count">${count}</span>${chevron()}</summary>${
    open ? html`<div class="so-foldbox__body">${list}</div>` : ''
  }</details>`;
}

/**
 * todoClock is how a list's times run: on with the clock while the turn that
 * wrote it runs, else up to when that turn ended (or the list last changed).
 */
export function todoClock(part, view) {
  const chat = view && view.chat;
  const message = chat && chat.messages ? chat.messages.get(part.messageId) : null;
  const ended = message && message.turn ? message.turn.endedAt || 0 : 0;
  const running = !!chat && !!chat.turn && !!message && (!message.turnId || message.turnId === chat.turn.id);
  return { live: running && !ended, until: ended || part.updatedAt || 0 };
}

/* ------------------------------------------------------------- the parts */

/** partHtml is one part, wherever it is: in a message or inside a group. */
export function partHtml(part, view) {
  switch (part.kind) {
    // A text's images of files here are drawn once it is written: the
    // server serves one only once the chat's journal has the text naming it.
    case 'text':
      return html`<div class="so-part so-md" data-ds-key="${'p:' + part.id}" data-kind="text" data-state="${part.state}">${markdown(part.text, { keep: part.state !== 'streaming', images: part.state !== 'streaming' && view ? view.shownImages : null })}</div>`;
    case 'reasoning':
      return reasoningHtml(part, view);
    case 'tool':
      if (isAskTool(part)) return '';
      return chatToolOf(part) === 'send_to_chat' ? sentMessage(part, view) : toolHtml(part, view);
    case 'diff':
      return toolHtml(part, view, { diff: true });
    case 'todo':
      return html`<div class="so-part" data-ds-key="${'p:' + part.id}" data-kind="todo">${todoList(part, todoClock(part, view))}</div>`;
    case 'plan':
      return planHtml(part, view);
    case 'image':
      return imageHtml(part, view);
    case 'file':
      return fileHtml(part);
    case 'notice':
      return noticePart(part);
    default:
      return part.text ? html`<div class="so-part so-md" data-ds-key="${'p:' + part.id}">${markdown(part.text)}</div>` : '';
  }
}

// What a notice an answer opens with leads with, by what started the turn
// (the agent's own: a wakeup or a cron job it scheduled, a background task
// reporting back, a Monitor's event, a message from another agent, Codex
// going on toward its goal or by itself), and the name of all it said behind
// the "i". A goal set or ended, a hook's word, and a subagent's error and its
// retries (OpenCode's, inside its task) lead the same way.
const OPENER = {
  wakeup: ['clock', 'Prompt'], cron: ['clock', 'Prompt'], task: ['background', 'Result'],
  monitor: ['monitor', 'Event'], peer: ['chat', 'Message'], goal: ['flag', 'Goal'], self_started: ['sync', 'Details'],
  hook: ['wrench', 'Hook'], error: ['alert', 'Details'], retry: ['sync', 'Details'],
};

/**
 * noticePart is a notice in an answer: a line of the agent's, and - when an
 * answer opens with why the agent started it by itself - what it was told,
 * whole, behind an "i" when the line says only its first line.
 */
function noticePart(part) {
  const c = part.content && typeof part.content === 'object' ? part.content : {};
  const [glyph, label] = OPENER[c.code] || ['info', 'Details'];
  const text = String(part.text || '');
  const detail = typeof c.detail === 'string' ? c.detail.trim() : '';
  const more = detail && !text.endsWith(detail) ? infoButton([[label, detail]], label) : '';
  return html`<div class="so-part so-line" data-ds-key="${'p:' + part.id}" data-kind="notice"${c.code ? html` data-code="${c.code}"` : ''}>${raw(icon(glyph, 16))}<span class="so-line__text">${text}</span>${more}</div>`;
}

function reasoningHtml(part, view) {
  const key = 'p:' + part.id;
  const open = view.isOpen(key, false);
  const c = part.content || {};
  const took = seconds(c.duration_ms || (part.state === 'done' ? part.updatedAt - part.at : 0));
  const word = part.state === 'streaming' ? 'Thinking…' : 'Thought' + (took ? ' for ' + took : '');
  return html`<details class="ds-collapsible so-part so-reasoning" data-ds-key="${key}" data-open-key="${key}" data-kind="reasoning" data-state="${part.state}"${open ? html` open` : ''}><summary class="ds-pressable so-reasoning__head">${raw(icon('sparkles', 16))}<span>${word}</span>${chevron()}</summary>${
    open ? html`<div class="so-reasoning__body so-md">${markdown(part.text || (c.redacted ? 'The reasoning is not shown.' : ''), { keep: part.state !== 'streaming' })}</div>` : ''
  }</details>`;
}

// What an image the agent is making says while it has no file, by its state.
const IMAGE_WORDS = { running: 'Making an image…', streaming: 'Making an image…', error: 'The image could not be made' };

/**
 * imageHtml is an image the agent made, viewed or got back from a tool (a
 * screenshot), drawn small from its file on the server (GET
 * /api/chats/{id}/parts/{part}/image) and opened large in the lightbox, with
 * the prompt it was made from under it; one that has no file yet, or will
 * not, is a row.
 */
function imageHtml(part, view) {
  const c = part.content || {};
  const src = c.path && view && view.imageSrc ? view.imageSrc(part) : '';
  if (!src) return fileHtml(part);
  const prompt = typeof c.prompt === 'string' ? c.prompt.trim() : '';
  const name = String(c.path).split('/').pop();
  return html`<figure class="so-part so-image" data-ds-key="${'p:' + part.id}" data-kind="image">${thumbHtml(src, prompt || name)}${
    prompt ? html`<figcaption class="so-image__caption">${prompt}</figcaption>` : ''
  }</figure>`;
}

function fileHtml(part) {
  const c = part.content || {};
  // OpenCode names a file `filename` and points at it with a file:// URL.
  const path = c.path || fileURLPath(c.url);
  const name = c.name || c.filename || String(path).split('/').pop()
    || (c.tool === 'image_generation' ? IMAGE_WORDS[part.state] || 'An image' : 'file');
  return html`<div class="so-part so-attachment" data-ds-key="${'p:' + part.id}" data-kind="${part.kind}">${raw(icon(part.kind === 'image' ? 'image' : 'file', 18))}<span class="so-ellipsis">${name}</span>${infoButton([path, c.mime, c.prompt, c.failure && c.failure.type ? 'Failed: ' + c.failure.type : ''], 'File details')}</div>`;
}

// fileURLPath is the path of a file:// URL, '' for any other.
function fileURLPath(url) {
  const s = String(url || '');
  if (!s.startsWith('file://')) return '';
  try { return decodeURIComponent(s.slice(7)); } catch { return s.slice(7); }
}

// summaryHtml is the call's one line. A file the call worked on is named as
// the chat's folder sees it, file first and then its folder -
// "handler.go · server" - because the end of the line is what a narrow
// screen cuts, and it cut the file name: at 360 an edit read
// "/srv/app/server/handl…". The whole path is its tip.
function summaryHtml(tool, view) {
  const path = tool.path ? view.where(tool.path).replace(/\/+$/, '') : '';
  if (!path) return html`<span class="so-tool__summary so-ellipsis">${tool.summary}</span>`;
  const cut = path.lastIndexOf('/');
  const words = cut > 0 ? path.slice(cut + 1) + ' · ' + path.slice(0, cut) : path;
  return html`<span class="so-tool__summary so-ellipsis"${words !== tool.path ? html` data-tip="${tool.path}"` : ''}>${words}</span>`;
}

function toolHtml(part, view, { diff = false } = {}) {
  const tool = toolOf(part);
  const group = !diff && isGroup(part, tool);
  const key = 'p:' + part.id;
  const files = diff ? diffFiles(part) : [];
  // A workflow shows its phases, and an edit what it changed, so both start
  // open; an agent, wherever it stands (the chat, a workflow's phase, a
  // background job), is one line until it is asked for, as a plain call is.
  const open = view.isOpen(key, !!tool.workflow || (diff && files.length > 0));
  const state = part.state === 'running' && view && processGone(view.chat) ? 'interrupted'
    : tool.failed && part.state !== 'running' ? 'error' : part.state;
  const added = files.reduce((n, f) => n + f.added, 0);
  const removed = files.reduce((n, f) => n + f.removed, 0);
  let progress = '';
  if (tool.workflow && Number(tool.workflow.agents)) {
    progress = (Number(tool.workflow.agents_done) || 0) + ' of ' + tool.workflow.agents + ' agents';
  } else if (tool.agent && tool.agent.activity && part.state === 'running') {
    progress = tool.agent.activity;
  }
  const facts = [
    tool.name,
    tool.content.tool_use_id ? 'call ' + tool.content.tool_use_id : '',
    tool.agent && tool.agent.model ? 'model ' + tool.agent.model : '',
    tool.agent && tool.agent.tokens ? fmtTokens(tool.agent.tokens) + ' tokens' : '',
    typeof tool.content.exit_code === 'number' ? 'exit status ' + tool.content.exit_code : '',
    tool.content.cwd ? tool.content.cwd : '',
    tool.path && view.where(tool.path) !== tool.path ? tool.path : '',
    part.at ? 'started ' + clock(part.at, true) : '',
    part.at && part.state !== 'running' && part.updatedAt > part.at ? 'ended ' + clock(part.updatedAt, true) : '',
  ];
  // A call that runs says for how long, as the clock goes (the view draws a
  // running answer again every few seconds); a finished one how long it
  // took.
  const took = part.state === 'running' && part.at ? seconds(Math.max(0, Date.now() - part.at)) : seconds(tool.duration);
  return html`<details class="so-part so-tool" data-ds-key="${key}" data-open-key="${key}" data-kind="${part.kind}" data-state="${state}"${group ? html` data-group` : ''}${open ? html` open` : ''}><summary class="ds-pressable so-tool__head"><span class="so-tool__icon" aria-hidden="true">${raw(icon(toolGlyph(tool.name), 18))}</span><span class="so-tool__name">${tool.name}</span>${summaryHtml(tool, view)}${
    progress ? html`<span class="so-tool__progress so-ellipsis">${progress}</span>` : ''
  }${diff && files.length ? html`<span class="so-diff__count"><span class="so-diff__added">+${added}</span><span class="so-diff__removed">−${removed}</span></span>` : ''}${
    statusMark(state)
  }<span class="so-tool__time"${part.at ? html` data-tip="${'Started ' + clock(part.at, true)}"` : ''}>${took}</span>${chevron()}</summary>${
    open ? html`<div class="so-tool__body">${
      part.lite || part.held ? detailsHtml(part, view)
        : tool.content.drafting ? html`${draftHtml(part)}${infoButton(facts, 'Call details')}`
          : bodyWithInfo(part, tool, view, { diff, group, files, info: infoButton(facts, 'Call details') })
    }</div>` : ''
  }</details>`;
}

/* ------------------------------------------------------- a call's input */

// inputEntries is a call's input as its fields, [name, value], leaving out
// those the body draws already (a command in its block, an agent's prompt
// as prose); an input that is no object is one field.
function inputEntries(input, skip = []) {
  if (input === null || input === undefined || input === '') return [];
  if (typeof input !== 'object' || Array.isArray(input)) return [['input', input]];
  return Object.entries(input).filter(([key, value]) => !skip.includes(key) && value !== undefined);
}

// fieldsHtml is a call's input, every field whole under its name as the
// model wrote it: a file's content, a prompt, a script keep their lines.
function fieldsHtml(entries, label = 'Input') {
  if (!entries.length) return '';
  return html`<dl class="ds-facts ds-facts--stacked so-tool__input" aria-label="${label}">${entries.map(([key, value]) => html`<div><dt>${key}</dt><dd><pre class="so-mono so-tool__value">${pretty(value)}</pre></dd></div>`)}</dl>`;
}

// moreHtml is a part of a call's body that is shut until it is asked for:
// the input under a workflow's phases or an edit's diff, a tool's
// structured result.
function moreHtml(key, label, view, body) {
  const open = view.isOpen(key, false);
  return html`<details class="ds-collapsible so-tool__more" data-ds-key="${key}" data-open-key="${key}"${open ? html` open` : ''}><summary class="ds-pressable so-tool__more-head"><span>${label}</span>${chevron()}</summary>${
    open ? html`<div class="so-tool__more-body">${body()}</div>` : ''
  }</details>`;
}

/**
 * draftInput is the input of a call the model is still writing, read from
 * the JSON it has written so far (content.drafting, the part's text): the
 * open string, arrays and objects closed, a key without its value dropped.
 * null when the text cannot be read so.
 */
export function draftInput(text) {
  const src = String(text || '');
  const closers = [];
  let inString = false;
  let escaped = false;
  for (const ch of src) {
    if (inString) {
      if (escaped) escaped = false;
      else if (ch === '\\') escaped = true;
      else if (ch === '"') inString = false;
    } else if (ch === '"') inString = true;
    else if (ch === '{') closers.push('}');
    else if (ch === '[') closers.push(']');
    else if (ch === '}' || ch === ']') closers.pop();
  }
  let body = src;
  if (inString) body = body.replace(/\\u[0-9a-fA-F]{0,3}$/, '').replace(/(^|[^\\])((?:\\\\)*)\\$/, '$1$2') + '"';
  const tail = closers.reverse().join('');
  const tries = [
    body.replace(/\s+$/, '').replace(/,$/, '').replace(/:$/, ': null'),
    // A key that has no value yet, or a number or word cut short.
    body.replace(/,?\s*"[^"]*"\s*:?\s*$/, ''),
    body.replace(/,?\s*"[^"]*"\s*:\s*[^,{}\[\]"]*$/, ''),
  ];
  for (const t of tries) {
    try {
      const value = JSON.parse(t + tail);
      if (value && typeof value === 'object') return value;
    } catch { /* the next way */ }
  }
  return null;
}

// draftHtml is a call the model is still writing (or stopped writing): its
// input so far, field by field when it can be read, else as it came.
function draftHtml(part) {
  const running = part.state === 'running';
  const word = running ? 'Writing the call…' : 'The call as far as it was written';
  const text = String(part.text || '');
  const head = html`<p class="so-tool__wait ds-meta" data-draft>${word}</p>`;
  if (!text) return head;
  const entries = inputEntries(draftInput(text));
  return html`${head}${entries.length ? fieldsHtml(entries) : html`<pre class="so-mono so-tool__value">${text}</pre>`}`;
}

// detailsHtml stands for the body of a part sent light while it is asked
// for (chatfold.js fill): a quiet line, or, when the asking failed, what
// happened and a way to ask again.
function detailsHtml(part, view) {
  if (view.details && view.details(part) === 'failed') {
    return html`<div class="so-tool__wait so-details" data-ds-key="details"><span class="ds-meta">The details could not be loaded.</span><button class="ds-btn ds-btn--text ds-sm" type="button" data-action="details-retry" data-part="${part.id}">Try again</button></div>`;
  }
  return html`<div class="ds-loading so-tool__wait so-details" data-ds-key="details" role="status"><span class="ds-loader ds-sm" aria-hidden="true"></span><span>Loading the details…</span></div>`;
}

// bodyWithInfo places the call's "i" where it costs no row of its own: in a
// single file's head, in the bar of the command's block, beside the words an
// agent was told (prose, which wraps in what is left). Under a workflow's
// phases, several files, a call's input or an agent's nested work - blocks
// that want the whole width, and on a phone would lose a finger's width at
// every level - it closes the body in a line no taller than a line of meta.
function bodyWithInfo(part, tool, view, { diff, group, files, info }) {
  if (diff && files.length === 1) return html`${diffViewer(part, view, info)}${inputMore(part, tool, view)}`;
  if (!diff && !group && !tool.workflow && tool.command) return toolBody(part, tool, view, { diff, group, info });
  const body = toolBody(part, tool, view, { diff, group });
  if (diff || tool.workflow || !proseFirst(part, tool, group)) return html`${body}${info}`;
  return html`${info}${body}`;
}

// proseFirst says whether a call's body opens with words - an agent's prompt
// or its summary, or "Running, no output yet." - beside which its "i" can
// stand.
function proseFirst(part, tool, group) {
  if (group) {
    if (tool.agent && tool.agent.prompt) return true;
    // A workflow's agent says its words in a text part of its own.
    if (part.children.length) return part.children.every((child) => child.kind === 'text');
    return !!((tool.agent && tool.agent.summary) || (part.state !== 'running' ? part.text : ''));
  }
  if (inputEntries(tool.input).length) return false;
  return !part.text && part.state === 'running';
}

function toolBody(part, tool, view, { diff, group, info = '' }) {
  if (diff) return html`${diffViewer(part, view)}${inputMore(part, tool, view)}`;
  if (tool.workflow) return html`${workflowBody(part, tool, view)}${inputMore(part, tool, view)}`;
  const blocks = [];
  if (group) {
    const prompt = tool.agent && tool.agent.prompt;
    if (prompt) blocks.push(html`<div class="so-tool__prompt so-md">${markdown(prompt)}</div>`);
    // The rest of what the agent was started with: its type, its model,
    // whether it runs in the background.
    blocks.push(fieldsHtml(inputEntries(tool.input, prompt ? ['prompt'] : [])));
    if (part.children.length) blocks.push(html`<div class="so-group">${part.children.map((child) => partHtml(child, view))}</div>`);
    const summary = (tool.agent && tool.agent.summary) || (part.state !== 'running' ? part.text : '');
    if (summary) blocks.push(html`<div class="so-tool__result so-md">${markdown(summary)}</div>`);
    return html`${blocks}`;
  }
  // The call as the model wrote it, every field: a command in its block,
  // the rest (its description, its timeout ...) under it by name.
  if (tool.command) blocks.push(codeBlock(tool.command, 'shell', info));
  const entries = inputEntries(tool.input, tool.command ? ['command'] : []);
  blocks.push(fieldsHtml(entries));
  const labelled = !!(tool.command || entries.length);
  if (part.text) {
    blocks.push(html`${labelled ? html`<p class="ds-meta so-tool__label">Output</p>` : ''}<pre class="so-mono so-tool__out" data-state="${part.state}">${part.text}</pre>`);
  } else if (part.state === 'running') {
    blocks.push(html`<p class="so-tool__wait ds-meta">Running, no output yet.</p>`);
  } else if (!part.children.length) {
    blocks.push(html`<p class="so-tool__wait ds-meta">No output.</p>`);
  }
  const result = tool.content.result;
  if (result && typeof result === 'object' && Object.keys(result).length) {
    blocks.push(moreHtml('res:' + part.id, 'Structured result', view, () => html`<pre class="so-mono so-tool__value">${pretty(result)}</pre>`));
  }
  if (part.children.length) blocks.push(html`<div class="so-group">${part.children.map((child) => partHtml(child, view))}</div>`);
  return html`${blocks}`;
}

// inputMore is the input of a call whose body shows something else - an
// edit its diff, a workflow its phases - shut until it is asked for.
function inputMore(part, tool, view) {
  const entries = inputEntries(tool.input);
  if (!entries.length) return '';
  return moreHtml('in:' + part.id, 'Input', view, () => fieldsHtml(entries));
}

const PHASE_WORDS = { done: 'Done', running: 'Running', pending: 'Waiting', error: 'Failed', interrupted: 'Stopped' };

// workflowBody is a workflow's phases, each with its agents and their live
// state, the way /workflows shows them.
function workflowBody(part, tool, view) {
  const phases = Array.isArray(tool.workflow.phases) ? tool.workflow.phases : [];
  const agents = part.children;
  const phaseOf = (child) => {
    const a = child.content && child.content.agent;
    return a && a.phase ? String(a.phase) : '';
  };
  const titles = phases.map((phase) => String(phase.title || phase.name || phase.id || ''));
  const rows = titles.map((title, i) => {
    const members = agents.filter((child) => phaseOf(child) === title);
    let state = 'pending';
    if (members.some((child) => child.state === 'running')) state = 'running';
    else if (members.length && members.every((child) => child.state === 'done')) state = 'done';
    else if (members.some((child) => child.state === 'error')) state = 'error';
    // Its agents ended and some were stopped: the phase did not run through.
    else if (members.some((child) => child.state === 'interrupted')) state = 'interrupted';
    if (phases[i].state) state = phases[i].state;
    return html`<li class="so-phase" data-ds-key="${'ph' + i}" data-state="${state}"><div class="so-phase__head"><span class="so-phase__no">${i + 1}</span><span class="so-phase__title">${title}</span><span class="so-phase__state">${statusMark(state === 'pending' ? '' : state)}<span>${PHASE_WORDS[state] || ''}</span></span></div>${
      members.length ? html`<div class="so-group">${members.map((child) => partHtml(child, view))}</div>` : ''
    }</li>`;
  });
  const loose = agents.filter((child) => !titles.includes(phaseOf(child)));
  return html`<ol class="so-phases">${rows}</ol>${loose.length ? html`<div class="so-group">${loose.map((child) => partHtml(child, view))}</div>` : ''}${
    tool.workflow.summary ? html`<div class="so-tool__result so-md">${markdown(tool.workflow.summary)}</div>` : ''
  }`;
}

/* -------------------------------------------------------------- the plan */

// planAskOf is the ask a plan part waits on: the one its content names
// (Claude's and the scripted agent's plan.ask_id), else the plan ask that
// names the part.
function planAskOf(part, chat) {
  const c = part.content || {};
  const id = (c.plan && typeof c.plan === 'object' && c.plan.ask_id) || c.ask_id || '';
  if (id) return chat.asks.get(id) || null;
  for (const ask of chat.asks.values()) {
    if (ask.payload && ask.payload.kind === 'plan' && ask.payload.part_id === part.id) return ask;
  }
  return null;
}

const DECISION_WORDS = { approved: 'Approved', keep_planning: 'Sent back to planning', pending: 'Waiting for you' };
const DECISION_TONE = { approved: 'ds-status ds-tone-success', keep_planning: 'ds-status', pending: 'ds-status ds-tone-warning' };
const DECISION_GLYPH = { approved: 'check', keep_planning: 'pencil', pending: 'clock' };

// What an answer of this browser that the server does not have yet says on
// its card, by outboxState().
const ANSWER_ON_ITS_WAY = {
  local: { word: 'Not sent yet', glyph: 'wifiOff', tone: 'ds-status' },
  sending: { word: 'Sending', glyph: 'clock', tone: 'ds-status' },
  failed: { word: 'Not sent', glyph: 'alertCircle', tone: 'ds-status ds-tone-error' },
};

function onItsWayChip(state) {
  const chip = ANSWER_ON_ITS_WAY[state];
  return html`<span class="${chip.tone}" data-chip="${state}">${raw(icon(chip.glyph, 16))}<span>${chip.word}</span></span>`;
}

// refusedHtml is why the server would not take an answer, and what can be
// done about it: send it again as it is, or answer afresh.
function refusedHtml(item, again) {
  return html`<div class="ds-alert ds-tone-error so-refused" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${'Your answer was not taken: ' + (item.error || 'the server refused it.')}</span></div><div class="ds-form-actions"><button class="ds-btn ds-btn--tonal ds-btn--icon" type="button" data-action="outbox-retry" data-id="${item.id}" aria-label="Send the answer again" data-tip="Send again">${raw(icon('sync', 20))}</button>${again}</div>`;
}

function planHtml(part, view) {
  const c = part.content || {};
  const meta = c.plan && typeof c.plan === 'object' ? c.plan : {};
  const text = part.text || (typeof c.plan === 'string' ? c.plan : '');
  const ask = planAskOf(part, view.chat);
  let decision = meta.decision || '';
  if (ask && ask.answered && (!decision || decision === 'pending')) {
    const answer = ask.answer || {};
    decision = answer.decision === 'approve' || answer.approved === true ? 'approved' : 'keep_planning';
  }
  const waiting = !!ask && !ask.answered;
  // An answer this browser gave that the server does not have yet holds
  // the buttons - a second tap would be a second answer - until it lands,
  // and gives them back if it was refused.
  const pending = waiting ? view.pendingAnswer(ask) : null;
  const sending = pending ? outboxState(pending) : '';
  const asked = pending && pending.payload.answer ? pending.payload.answer : {};
  // A note written before is open again with its text (view.planNote).
  const noting = view.isOpen('note:' + part.id, !!ask && !!view.planNote(ask.id)) && !sending;
  let answer = '';
  if (waiting && sending && sending !== 'failed') {
    answer = html`<div class="so-plan__answer"><div class="ds-card__row">${onItsWayChip(sending)}<span class="ds-meta">${asked.decision === 'approve' ? 'Approve' : 'Keep planning' + (asked.note ? ': ' + asked.note : '')}</span></div></div>`;
  } else if (waiting) {
    answer = html`<div class="so-plan__answer">${sending === 'failed' ? refusedHtml(pending, '') : ''}${
      noting ? html`<div class="ds-field so-plan__field"><label class="ds-field__label" for="${'note-' + part.id}">What should change?</label><div class="ds-field__row ds-field__row--top"><textarea class="ds-input so-plan__input" id="${'note-' + part.id}" rows="3" enterkeyhint="send" data-plan-note="${ask.id}"></textarea><button class="ds-btn ds-btn--quiet ds-btn--icon so-mic" type="button" data-action="plan-dictate" data-target="${'note-' + part.id}" aria-label="Dictate what should change" data-tip="Dictate">${faces(raw(icon('mic', 20)), '')}</button></div></div>` : ''
    }<div class="ds-form-actions"><button class="ds-btn ds-btn--filled" type="button" data-action="plan-approve" data-ask="${ask.id}">Approve</button><button class="ds-btn ds-btn--tonal" type="button" data-action="${noting ? 'plan-send' : 'plan-note'}" data-ask="${ask.id}" data-part="${part.id}">${noting ? 'Send back' : 'Keep planning'}</button></div></div>`;
  }
  return html`<section class="ds-card so-part so-plan" data-ds-key="${'p:' + part.id}" data-kind="plan" data-decision="${decision || (waiting ? 'pending' : '')}"${sending ? html` data-sending="${sending}"` : ''}><div class="ds-card__row"><h3 class="ds-card__title so-plan__title">${raw(icon('flag', 18))}<span>Plan</span></h3>${
    decision && DECISION_WORDS[decision] ? html`<span class="${DECISION_TONE[decision]}">${raw(icon(DECISION_GLYPH[decision], 16))}<span>${DECISION_WORDS[decision]}</span></span>` : ''
  }</div><div class="so-md">${markdown(text, { images: view.shownImages })}</div>${
    meta.note ? html`<p class="ds-meta so-plan__note">${'Note: ' + meta.note}</p>` : ''
  }${answer}</section>`;
}

/* -------------------------------------------------------------- the asks */

/** askQuestions is an ask's questions, whatever shape its payload has. */
export function askQuestions(ask) {
  const payload = ask && ask.payload && typeof ask.payload === 'object' ? ask.payload : {};
  return Array.isArray(payload.questions) ? payload.questions : [];
}

/**
 * askBlocks is what an ask_user question says waits for its answer
 * (REBUILD.md §5.1 `blocks`), one sentence, or ''.
 */
export function askBlocks(ask) {
  const payload = ask && ask.payload && typeof ask.payload === 'object' ? ask.payload : {};
  const first = askQuestions(ask)[0];
  const said = typeof payload.blocks === 'string' ? payload.blocks
    : first && typeof first.blocks === 'string' ? first.blocks : '';
  return said.trim();
}

/**
 * askCard is what the chat draws of a question: a plan the plan part does
 * not draw itself. Every other question waits in the questions dialog (the
 * top bar's Questions), not in the conversation, and is drawn here only by
 * its answer (answerLine).
 */
export function askCard(ask, view) {
  const payload = ask.payload || {};
  if (payload.kind !== 'plan') return '';
  // The plan card answers it, when the plan part is there; on its own it
  // is a plan card of its own.
  for (const part of view.chat.parts.values()) {
    if (part.kind === 'plan' && planAskOf(part, view.chat) === ask) return '';
  }
  return planHtml({ id: 'ask-' + ask.id, kind: 'plan', text: payload.plan || '', content: { plan: { ask_id: ask.id } } }, view);
}

/**
 * answerLine is the answer to a question as the chat shows it: one quiet
 * line - what was chosen or said - with the questions and their answers
 * behind its "i", never a message of the person's. `ask` is the question
 * (null when the chat does not have it), `answer` the answer when the ask
 * does not carry it yet (one this browser has on its way). An answer on its
 * way says where it is (`state`, an outbox state), and one the server
 * refused (`pending`, its outbox item) says why behind its "i".
 */
export function answerLine({ key, ask, answer = null, state = '', pending = null }) {
  const shown = ask ? { ...ask, answer: answer || ask.answer } : null;
  const summary = shown ? answerSummary(shown) : '';
  const title = ask ? String((ask.payload && ask.payload.title) || '').trim() : '';
  const chip = state && state !== 'delivered' ? USER_STATE[state] : null;
  // An answer on its way is not given yet: it says so, and its glyph is
  // its chip's, not the check of an answer the agent has.
  const lead = chip ? 'Your answer' : 'Answered';
  const words = summary ? lead + ' \u00b7 ' + summary : title ? lead + ' \u00b7 ' + title : chip ? 'Your answer' : 'Answered a question';
  // A refused answer says why behind its "i"; answering again is the
  // questions' line above the composer, which counts it again, and the
  // dialog there says why too.
  const failed = state === 'failed' && pending;
  const facts = shown ? answerFacts(shown) : [];
  if (failed) facts.unshift(['Not taken', pending.error || 'The server refused it.']);
  return html`<div class="${chip ? 'so-line so-line--row so-answer' : 'ds-divider ds-divider--label so-line so-answer'}" data-ds-key="${key}" data-kind="answer"${chip ? html` data-state="${state}"` : ''}>${raw(icon(chip ? chip.glyph : 'check', 16))}<span class="so-line__text">${words}</span>${
    chip ? html`<span class="${failed ? 'ds-status ds-tone-error' : 'ds-status'}" data-chip="${state}"><span>${chip.word}</span></span>` : ''
  }${infoButton(facts, failed ? 'Why your answer was not taken' : 'The question and the answer')}</div>`;
}

// fileNames is the names of the files an answer carries, or ''.
function fileNames(list) {
  return Array.isArray(list) ? list.map((f) => String((f && f.name) || '')).filter(Boolean).join(', ') : '';
}

// answerFacts is an answered ask as the rows behind its line's "i": each
// question with what was answered to it and its files, the note, a question
// back and the answer's own files.
function answerFacts(ask) {
  const answer = ask.answer && typeof ask.answer === 'object' ? ask.answer : {};
  const answers = answer.answers || {};
  const facts = askQuestions(ask).map((q) => {
    const a = answers[q.id];
    let said = '';
    if (a && a.delegated) said = 'You decide';
    else if (a && a.skipped) said = 'Skipped';
    else if (a) {
      const labels = (a.selected || []).map((id) => {
        const option = (q.options || []).find((o) => String(o.id) === String(id));
        return option ? option.label : String(id);
      });
      if (a.other) labels.push(a.other);
      if (a.value !== undefined && a.value !== null && a.value !== '') labels.push(String(a.value));
      said = labels.join(', ');
      if (a.note) said += (said ? ' · ' : '') + 'Note: ' + a.note;
      if (fileNames(a.attachments)) said += (said ? ' · ' : '') + 'Files: ' + fileNames(a.attachments);
    }
    return [String(q.question || q.header || q.id), said || 'No answer'];
  });
  if (typeof ask.answer === 'string' && ask.answer) facts.push(['Answer', ask.answer]);
  if (answer.general_note) facts.push(['Note', answer.general_note]);
  if (answer.follow_up) facts.push(['Asked back', answer.follow_up]);
  if (fileNames(answer.attachments)) facts.push(['Files', fileNames(answer.attachments)]);
  return facts;
}

// answerSummary is an answered ask in one line: what was chosen or said.
function answerSummary(ask) {
  const answer = ask.answer;
  if (typeof answer === 'string') return answer;
  if (!answer || typeof answer !== 'object') return '';
  if (answer.follow_up) return 'Asked back: ' + answer.follow_up;
  const answers = answer.answers || {};
  const questions = askQuestions(ask);
  // A header that is the question itself ("What is it called?") loses its
  // own mark before the colon: "What is it called: Atlas", not "?: Atlas".
  // A header cut short ("Cache for the produ…") names nothing: the answer
  // goes alone, and its question is behind the line's "i".
  const named = (q) => {
    const header = String(q.header || '').trim();
    return header && !/(\u2026|\.\.\.)$/.test(header) ? header.replace(/\s*[?:？：]+$/, '') : '';
  };
  const words = questions.map((q) => {
    const a = answers[q.id];
    if (!a) return '';
    const label = (words) => (named(q) ? named(q) + ': ' + words : words);
    if (a.delegated) return label('you decide');
    if (a.skipped) return '';
    const labels = (a.selected || []).map((id) => {
      const option = (q.options || []).find((o) => String(o.id) === String(id));
      return option ? option.label : String(id);
    });
    if (a.other) labels.push(a.other);
    const files = Array.isArray(a.attachments) ? a.attachments.length : 0;
    if (files) labels.push(files === 1 ? '1 file' : files + ' files');
    return labels.length ? label(labels.join(', ')) : '';
  }).filter(Boolean);
  const own = Array.isArray(answer.attachments) ? answer.attachments.length : 0;
  if (own) words.push(own === 1 ? '1 file' : own + ' files');
  return words.join(' · ');
}

/* ------------------------------------------------------------ the messages */

const USER_STATE = {
  local: { word: 'Not sent yet', glyph: 'wifiOff' },
  sending: { word: 'Sending', glyph: 'clock' },
  pending: { word: 'Sent', glyph: 'clock' },
  queued: { word: 'Queued', glyph: 'clock' },
  failed: { word: 'Not sent', glyph: 'alertCircle' },
  // The agent dropped it unread (a turn that ended before taking it up).
  cancelled: { word: 'Not taken up', glyph: 'ban' },
  // The person took it back before the agent took it up.
  withdrawn: { word: 'Withdrawn', glyph: 'undo' },
};

// withdrawButton offers to take a waiting message back before the agent
// reads it: `withdraw` is { message } for one the chat's journal has, and
// { outbox } for one still in this browser's Outbox.
function withdrawButton(withdraw) {
  if (!withdraw) return '';
  const target = withdraw.outbox
    ? html`data-action="outbox-drop" data-id="${withdraw.outbox}"`
    : html`data-action="withdraw" data-message="${withdraw.message}"`;
  return html`<button class="ds-btn ds-btn--quiet ds-sm so-msg__withdraw" type="button" ${target} data-tip="Take this message back: the agent never reads it">${raw(icon('undo', 16))}<span>Withdraw</span></button>`;
}

// attachmentsHtml is the files a message carries: an image the server can
// draw (fileSrc) small, to open in the lightbox, any other file by its name.
function attachmentsHtml(list, fileSrc) {
  if (!list || !list.length) return '';
  return html`<ul class="so-msg__files">${list.map((file, i) => {
    const image = String(file.mime || '').startsWith('image/');
    const src = image && fileSrc ? fileSrc(file) : '';
    if (src) return html`<li class="so-msg__file" data-ds-key="${'f' + i}">${thumbHtml(src, file.name, { small: true })}</li>`;
    return html`<li class="so-attachment" data-ds-key="${'f' + i}">${raw(icon(image ? 'image' : 'file', 16))}<span class="so-break">${file.name}</span></li>`;
  })}</ul>`;
}

// A message from another chat's agent in a journal from before the agent's
// note was kept apart (agent.Message.Note), and the results of a run of
// test mode (gone since chat tests, in a journal from before), open with a
// line for the agent: who sent it and how to answer. The card
// (peerMessage) or the line over the message (notice test_results) says
// the first to the person, so the message shows alone.
const FROM_CHAT = /^\[(?:A message from the chat|From Socrates Tests:) [^\n]*\]\n\n/;

/**
 * userMessage is what the person sent: the text as written, the files, and -
 * while it is not the agent's yet - where it is. `sendNow` offers, for a
 * message that waits behind a running turn, to stop that turn so this one
 * goes at once, and `withdraw` to take it back (withdrawButton). `fileSrc`
 * is where an attached image is drawn from.
 */
export function userMessage({ key, text, attachments, state, error, sendNow = false, withdraw = null, fileSrc = null }) {
  const chip = USER_STATE[state];
  text = String(text || '').replace(FROM_CHAT, '');
  return html`<article class="so-msg" data-ds-key="${key}" data-role="user" data-state="${state || 'delivered'}"><div class="so-msg__bubble">${text ? html`<p class="so-msg__text">${text}</p>` : ''}${attachmentsHtml(attachments, fileSrc)}</div>${
    chip || sendNow || withdraw ? html`<div class="so-msg__queue">${
      chip ? html`<span class="${state === 'failed' ? 'ds-status ds-tone-error so-msg__chip' : 'ds-status so-msg__chip'}" data-chip="${state}">${raw(icon(chip.glyph, 16))}<span>${chip.word}</span></span>` : ''
    }${withdrawButton(withdraw)}${
      sendNow ? html`<button class="ds-btn ds-btn--tonal ds-sm so-msg__now" type="button" data-action="send-now" data-tip="Stop what the agent is doing and send this message now">${raw(icon('arrowUp', 16))}<span>Send now</span></button>` : ''
    }</div>` : ''
  }${error ? html`<p class="so-msg__error ds-meta">${error}</p>` : ''}</article>`;
}

/* ------------------------------------------------------- the other chats */

// The chat tools (chattools.go): list_chats, read_chat and send_to_chat, as
// each agent names them (mcp__socrates__send_to_chat, socrates_send_to_chat,
// send_to_chat).
const CHAT_TOOL = /(?:^|[_.:/])(list_chats|read_chat|send_to_chat)$/;

/** chatToolOf is which chat tool a tool part calls, '' for none. */
export function chatToolOf(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  for (const name of [c.tool, c.name]) {
    const m = CHAT_TOOL.exec(String(name || ''));
    if (m) return m[1];
  }
  return '';
}

// toolText is what a call answered: Claude's and OpenCode's in the part's
// text, Codex's in its content items.
function toolText(part) {
  if (part.text) return String(part.text);
  const items = part.content && Array.isArray(part.content.content_items) ? part.content.content_items : [];
  return items.map((item) => (item && typeof item.text === 'string' ? item.text : '')).join('\n');
}

// arg is the first of the named arguments a call has: an agent that calls
// a tool before it has loaded it guesses the names (the server takes the
// same ones, chattools.go toolArg).
function arg(input, names) {
  if (!input || typeof input !== 'object') return '';
  for (const name of names) if (typeof input[name] === 'string' && input[name].trim()) return input[name];
  return '';
}

const CHAT_ARG = ['chat', 'chat_id', 'chatId', 'id', 'to', 'target', 'session_id'];
const TEXT_ARG = ['text', 'message', 'body', 'content', 'msg'];

// The chat a tool answer names: “Notes” (Claude Code).
const NAMED = /“([^”]*)” \(([^)]*)\)/;

/**
 * sentOf reads a send_to_chat call: the chat it went to, what it said, and
 * how it went - 'sending' while it runs, 'sent' once Socrates took it,
 * 'failed' with the reason when it did not.
 */
export function sentOf(part) {
  const c = (part.content && typeof part.content === 'object') ? part.content : {};
  const input = c.input || c.arguments || null;
  const answer = toolText(part).trim();
  const named = NAMED.exec(answer) || [];
  let state = 'sent';
  if (part.state === 'running' || part.state === 'streaming') state = 'sending';
  else if (part.state === 'error' || c.is_error === true || c.success === false
    || (answer && !/^(Delivered|Sent) to /.test(answer))) state = 'failed';
  return {
    chat: arg(input, CHAT_ARG), text: arg(input, TEXT_ARG) || c.summary || '', state,
    title: named[1] || '', harnessLabel: named[2] || '', error: state === 'failed' ? answer : '',
  };
}

// The chip a message to another chat carries while it is not delivered;
// a delivered one is a quiet line without one.
const SENT_CHIP = {
  sending: html`<span class="ds-status ds-status--running so-peer__chip">${raw(icon('clock', 16))}<span>Sending</span></span>`,
  failed: html`<span class="ds-status ds-tone-error so-peer__chip">${raw(icon('alertCircle', 16))}<span>Not delivered</span></span>`,
};

/**
 * peerLine is a message that is neither the person's nor the agent's answer
 * - between the agents of two chats, an update of a recurring task, the
 * start of a task's run - as the chat shows it: not a card but a quiet line
 * that says who (`glyph`, `who`, a chip of how it went), and under it the
 * words as Markdown, shut to their first lines until opened (DS's
 * expandable text, `fold` the key its open state is kept under). The whole
 * message, who and words, stands behind one rule at its start, a quote of
 * someone else's; never a divider across the chat.
 */
function peerLine({ key, dir, glyph, who, chip = '', text = '', error = '', fold, view }) {
  // The expandable's toggle and its state are the system's, which a morph
  // would strip: chatview.js makes it once the entry is drawn and lets it
  // go before the entry is drawn anew (foldTexts), and it starts as the
  // person left it (kept on ds:change). Without that (a job's dialog) the
  // whole text shows.
  const open = !!(fold && view && view.isOpen && view.isOpen(fold, false));
  return html`<section class="so-peer" data-ds-key="${key}" data-dir="${dir}"><div class="so-peer__head">${glyph}<span class="so-line__text so-peer__who">${who}</span>${chip}</div>${
    text ? html`<div class="ds-expandable so-peer__body" data-ds-key="body" data-ds-expandable="${open ? 'open' : ''}" data-peer-fold="${fold || ''}"><div class="ds-expandable__text so-md so-peer__text">${markdown(text)}</div></div>` : ''
  }${error ? html`<p class="so-peer__error ds-meta">${error}</p>` : ''}</section>`;
}

/**
 * peerCard is a message between the agents of two chats: who it is from or
 * to - the other chat, by its title, a link to it while it is there, and its
 * agent - and what it says. It is never a bubble of the person's: an agent
 * wrote it. `dir` is 'from' (it came to this chat) or 'to' (this chat's
 * agent sent it).
 */
function peerCard({ key, dir, chat, title, harness, harnessLabel, text, chip = '', error = '', view, fold }) {
  const other = chat && view && view.peerChat ? view.peerChat(chat) : null;
  const name = (other && other.title) || title || 'another chat';
  const agentId = (other && other.harness) || harness || '';
  const agentName = (agentId && view && view.harnessLabel ? view.harnessLabel(agentId) : '') || harnessLabel || '';
  const where = other
    ? html`<a class="so-peer__chat" href="${'#' + chat}" data-tip="Open this chat">${name}</a>`
    : html`<span class="so-peer__chat">${name}</span>`;
  const who = html`${dir === 'from' ? 'From the agent of ' : 'To the agent of '}${where}${agentName ? ' · ' + agentName : ''}`;
  return peerLine({
    key, dir, glyph: agentId ? raw(agentMarkHtml(agentId, 16)) : raw(icon('users', 16)), who, chip, text, error, fold, view,
  });
}

/**
 * peerMessage is a message another chat's agent sent this one
 * (send_to_chat), or an update of one of this chat's recurring tasks: a
 * line that says so (peerLine), never a bubble of the person's. While it
 * waits behind a running turn it says so, and offers Send now as the
 * person's own message does.
 */
export function peerMessage({ key, sender, text, state, view, sendNow = false, withdraw = null }) {
  const waiting = peerQueue(state, sendNow, withdraw);
  if (sender.task) {
    return html`<article class="so-msg" data-ds-key="${key}" data-role="peer" data-from="task" data-state="${state || 'delivered'}">${taskCard({
      key: key + ':card', sender, text, view, fold: 'peer:' + key,
    })}${waiting}</article>`;
  }
  if (sender.subagent) {
    // The job (or a follow-up) in the subagent's own chat, its report in
    // the chat that started it.
    const job = !!(view && view.subagentSelf && view.subagentSelf() === sender.subagent);
    return html`<article class="so-msg" data-ds-key="${key}" data-role="peer" data-from="subagent" data-sub="${job ? 'job' : 'report'}" data-state="${state || 'delivered'}">${
      (job ? subJobCard : subReportCard)({ key: key + ':card', sender, text, view, fold: 'peer:' + key })
    }${waiting}</article>`;
  }
  return html`<article class="so-msg" data-ds-key="${key}" data-role="peer" data-state="${state || 'delivered'}">${peerCard({
    key: key + ':card', dir: 'from', chat: sender.chat, title: sender.title, harness: sender.harness,
    harnessLabel: sender.harnessLabel, text: String(text || '').replace(FROM_CHAT, ''), view, fold: 'peer:' + key,
  })}${waiting}</article>`;
}

/**
 * taskCard is an update a run of one of this chat's recurring tasks posted
 * (post_task_update), or Socrates' word about the task: the task by its
 * title, which opens it, the run with a link to its chat while that is there,
 * and what it says.
 */
function taskCard({ key, sender, text, view, fold, quiet = false }) {
  const run = sender.chat && view && view.peerChat ? view.peerChat(sender.chat) : null;
  const task = html`<button class="ds-btn ds-btn--text ds-sm so-peer__task" type="button" data-action="task" data-task="${sender.task}" data-tip="Open the task">${sender.title || 'a task'}</button>`;
  const where = !sender.run ? ''
    : run ? html` · <a class="so-peer__chat" href="${'#' + sender.chat}" data-tip="Open this run">${'run ' + sender.run}</a>`
      : ' · run ' + sender.run;
  const who = sender.run ? html`Update from ${task}${where}` : html`Socrates about ${task}`;
  // A quiet update says so: it went to the person, not to the agent.
  const chip = quiet
    ? html`<span class="ds-status ds-sm so-peer__chip" data-chip="quiet" data-tip="For you alone: the chat’s agent was not woken, and reads it with its next message">${raw(icon('bell', 16))}<span>Not sent to the agent</span></span>`
    : '';
  return peerLine({ key, dir: 'from', glyph: raw(icon('repeat', 16)), who, chip, text, fold, view });
}

// Socrates' word that a subagent failed or was stopped (the server's
// subagents.go deliver): "The subagent “T” (Agent, model (effort e)) failed: why".
const SUB_END_SAID = /^The subagent “[^”\n]*” \((?:[^()\n]|\([^()\n]*\))*\) (failed|stopped): /;

// chatLink is another chat by its title: a link to it while it is there.
function chatLink(id, title, view, tip) {
  const there = id && view && view.peerChat ? view.peerChat(id) : null;
  const name = (there && there.title) || title || 'a chat';
  return there
    ? html`<a class="so-peer__chat" href="${'#' + id}" data-tip="${tip}">${name}</a>`
    : html`<span class="so-peer__chat">${name}</span>`;
}

/**
 * subReportCard is a subagent's report (the server's subagents.go), in the
 * chat whose agent started it: the subagent by its title, a link to its chat
 * while that is there, its agent and model, and what it reported - or
 * Socrates' word that it failed or was stopped.
 */
function subReportCard({ key, sender, text, view, fold }) {
  const words = String(text || '');
  const ended = SUB_END_SAID.exec(words);
  const agent = (sender.harness && view && view.harnessLabel ? view.harnessLabel(sender.harness) : '') || sender.harness || '';
  const model = sender.model ? (view && view.modelName ? view.modelName(sender.harness, sender.model) : sender.model) : '';
  const about = [agent, model].filter(Boolean).join(' · ');
  const sub = chatLink(sender.chat, sender.title || 'a subagent', view, 'Open the subagent’s chat');
  const who = ended
    ? html`Subagent ${sub} ${ended[1]}${about ? ' · ' + about : ''}`
    : html`Report from subagent ${sub}${about ? ' · ' + about : ''}`;
  return peerLine({ key, dir: 'from', glyph: raw(icon('bot', 16)), who, text: ended ? words.slice(ended[0].length) : words, fold, view });
}

/**
 * subJobCard is the job a subagent was given (or a follow-up to it, a job
 * after the first), in the subagent's own chat: whose agent gave it, a link to
 * that chat while it is there, and the job in that agent's words (Socrates'
 * brief goes to the agent alone, as the message's note).
 */
function subJobCard({ key, sender, text, view, fold }) {
  const parent = chatLink(sender.chat, sender.title, view, 'Open the chat that started this subagent');
  const who = html`${(sender.job || 1) > 1 ? 'Follow-up from the agent of ' : 'Job from the agent of '}${parent}`;
  return peerLine({ key, dir: 'from', glyph: raw(icon('bot', 16)), who, text: String(text || ''), fold, view });
}

// peerQueue is where a line's message is while it is not the agent's yet,
// and Send now and Withdraw while it waits behind a running turn.
function peerQueue(state, sendNow, withdraw) {
  const chip = USER_STATE[state];
  return chip || sendNow || withdraw ? html`<div class="so-msg__queue so-peer__queue">${
    chip ? html`<span class="${state === 'failed' ? 'ds-status ds-tone-error so-msg__chip' : 'ds-status so-msg__chip'}" data-chip="${state}">${raw(icon(chip.glyph, 16))}<span>${chip.word}</span></span>` : ''
  }${withdrawButton(withdraw)}${
    sendNow ? html`<button class="ds-btn ds-btn--tonal ds-sm so-msg__now" type="button" data-action="send-now" data-tip="Stop what the agent is doing and give it this message now">${raw(icon('arrowUp', 16))}<span>Send now</span></button>` : ''
  }</div>` : '';
}

// What a Continue Socrates sends by itself says while it waits
// (chatfold.js fromSocrates). Once the agent has it, the line before it
// says it all: the switch's line, the limit's alert, the failed turn's.
const SOCRATES_WHY = {
  switch: 'Socrates goes on after the account switch',
  limit: 'Socrates goes on after the limit renewed',
  retry: 'Socrates tries the failed turn again',
};

// The first line of a run's instructions (chattools.RunPrompt).
const RUN_HEAD = /^Run (\d+) of the recurring task “([^”\n]*)”[^\n]*\n+/;

/**
 * socratesMessage is a message Socrates sent the agent itself, shown only
 * as far as it tells the person something: a run's start as a line with its
 * instructions shut under it, the question to a run that said nothing as a
 * line with the question behind its "i", and a Continue (after an account
 * switch, a renewed limit or a failed turn) not at all once the agent has
 * it - only while it waits, as a line with where it is.
 */
export function socratesMessage({ key, why, text, state, view = null, sendNow = false, withdraw = null }) {
  const waiting = peerQueue(state, sendNow, withdraw);
  const article = (inner) => html`<article class="so-msg" data-ds-key="${key}" data-role="peer" data-from="socrates" data-why="${why}" data-state="${state || 'delivered'}">${inner}${waiting}</article>`;
  if (why === 'task') {
    const words = String(text || '');
    const head = RUN_HEAD.exec(words);
    const who = head ? 'Run ' + head[1] + ' of “' + head[2] + '” started' : 'This run of a recurring task started';
    return article(peerLine({
      key: key + ':card', dir: 'from', glyph: raw(icon('repeat', 16)), who, text: head ? words.slice(head[0].length) : words,
      fold: 'peer:' + key, view,
    }));
  }
  if (why === 'ask') {
    return article(html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key + ':line'}">${raw(icon('repeat', 16))}<span class="so-line__text">Socrates asked the run for its news</span>${infoButton([text], 'What Socrates asked')}</div>`);
  }
  if (!waiting) return '';
  return article(html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key + ':line'}">${raw(icon('sync', 16))}<span class="so-line__text">${SOCRATES_WHY[why] || 'Socrates goes on'}</span></div>`);
}

// sentMessage is a send_to_chat call in the answer: the message it carried,
// as the line the other chat shows it in, with how it went.
function sentMessage(part, view) {
  const sent = sentOf(part);
  return html`<div class="so-part" data-ds-key="${'p:' + part.id}" data-kind="sent">${peerCard({
    key: 'card', dir: 'to', chat: sent.chat, title: sent.title, harnessLabel: sent.harnessLabel,
    text: sent.text, chip: SENT_CHIP[sent.state] || '', error: sent.error, view, fold: 'sent:' + part.id,
  })}</div>`;
}

// How a turn that did not complete ended, for its facts.
const ENDED_WORDS = {
  interrupted: 'Interrupted', failed: 'Failed', limited: 'At a usage limit', refused: 'Refused',
};

/**
 * turnFacts is what a turn cost, for the "i" under the answer, as named
 * facts ([label, value], the rows Info has): the model by the name the
 * composer gives it (view.modelLabel), not the id the journal holds; the
 * tokens; the context; the cost; how long it took, when that is worth a
 * number. `outcome` false leaves out how it ended, for the line that says so.
 */
export function turnFacts(message, view = null, { outcome = true } = {}) {
  const turn = message.turn;
  if (!turn) return [];
  const u = turn.usage || {};
  const facts = [];
  if (message.model) facts.push(['Model', view && view.modelLabel ? view.modelLabel(message.model) : message.model]);
  if (u.input || u.output) facts.push(['Tokens', fmtTokens(u.input || 0) + ' in · ' + fmtTokens(u.output || 0) + ' out']);
  if (u.cache_read || u.cache_write) facts.push(['Cache', fmtTokens(u.cache_read || 0) + ' read · ' + fmtTokens(u.cache_write || 0) + ' written']);
  if (u.reasoning) facts.push(['Reasoning', fmtTokens(u.reasoning) + ' tokens']);
  if (u.context && u.window) facts.push(['Context', fmtTokens(u.context) + ' of ' + fmtTokens(u.window)]);
  if (turn.cost) facts.push(['Cost', '$' + turn.cost.toFixed(4)]);
  if (turn.endedAt && turn.startedAt) facts.push(['Time', seconds(turn.endedAt - turn.startedAt)]);
  if (outcome && turn.outcome && turn.outcome !== 'completed') facts.push(['Ended', ENDED_WORDS[turn.outcome] || turn.outcome]);
  return facts;
}

// shownParts is what an answer shows (of `list`, a piece of its parts): its
// parts, less a text that has no words (an agent opens one before it knows
// whether it will say anything), the ask_user call (its question waits in
// the questions dialog), and the agent's own notice of a limit or failure that the line after
// it says (lineHtml).
function shownParts(message, list = message.parts) {
  const ended = message.turn && (message.turn.outcome === 'limited' || message.turn.outcome === 'failed')
    ? String(message.turn.error || '').trim() : '';
  return list.filter((part) => !(part.kind === 'text' && !String(part.text || '').trim())
    && !(part.kind === 'tool' && isAskTool(part))
    && !(ended && part.kind === 'notice' && String(part.text || '').trim() === ended));
}

// silentTurn is a turn whose answer showed nothing - a limit, a refusal, a
// Stop before a word - so that the line saying how it ended carries what it
// cost behind its own "i", rather than a row of its own with only an "i".
function silentTurnFacts(turn, view) {
  if (!turn || !view || !view.chat) return [];
  for (const message of view.chat.messages.values()) {
    if (message.role !== 'assistant' || !(message.turn === turn || (turn.id && message.turnId === turn.id))) continue;
    return shownParts(message).length ? [] : turnFacts(message, view, { outcome: false });
  }
  return [];
}

// laterInTurn is whether another answer of the same turn comes after this
// one in the chat.
function laterInTurn(message, view) {
  if (!view || !view.chat || !message.turnId) return false;
  let after = false;
  for (const one of view.chat.messages.values()) {
    if (one === message) { after = true; continue; }
    if (after && one.role === 'assistant' && one.turnId === message.turnId) return true;
  }
  return false;
}

// pieces is an answer cut where questions were asked (chatfold.js cutAtAsk):
// for each piece, its parts and those it shows. A question is never drawn
// in the chat: it waits in the questions dialog (the top bar's Questions).
function pieces(message) {
  const cuts = message.cuts || [];
  const out = [];
  let from = 0;
  for (let i = 0; i <= cuts.length; i += 1) {
    const to = i < cuts.length ? Math.max(from, cuts[i]) : message.parts.length;
    const list = message.parts.slice(from, to);
    const shown = new Set(shownParts(message, list));
    out.push({ list, shown, said: shown.size });
    from = to;
  }
  return out;
}

/* ------------------------------------------------------ background jobs */

// processGone is whether the chat's agent process is parked, stopped or
// dead. Background work is the process's own: with it gone nothing runs,
// whatever a journal written before the host closed what it left says (the
// next host closes it, agenthost recover), so a part still running is
// shown stopped.
export function processGone(chat) {
  return !!chat && (chat.process === 'parked' || chat.process === 'exited' || chat.process === 'failed');
}

/**
 * backgroundJobs is what the chat has running beside its turn: the agents
 * and workflows still at work, and the calls left running in the
 * background - each as { id, name, summary, since, kind }, kind being its
 * agentKind ('' for a plain call) - plus how many more
 * the agent counts that have no part to show (`others`: Codex's background
 * terminals, say).
 */
export function backgroundJobs(chat) {
  const jobs = [];
  if (processGone(chat)) return { jobs, others: 0 };
  const turnMessage = chat.turn && chat.turn.messageId ? chat.turn.messageId : '';
  const inTurn = (part) => !!chat.turn && !!part.messageId && (part.messageId === turnMessage
    || [...chat.messages.values()].some((m) => m.id === part.messageId && m.turnId && m.turnId === chat.turn.id));
  for (const part of chat.parts.values()) {
    if (part.kind !== 'tool' || part.state !== 'running' || isAskTool(part)) continue;
    const tool = toolOf(part);
    const input = tool.input && typeof tool.input === 'object' ? tool.input : {};
    // A workflow always runs beside the turn that started it: its call
    // answers at once.
    const background = input.run_in_background === true || tool.content.background === true
      || (tool.agent && tool.agent.background === true) || agentKind(part, tool) === 'workflow';
    // Inside a turn, only what was sent to the background is a job of its
    // own; the rest is the turn's work, which its fold shows.
    if (inTurn(part) && !background) continue;
    // An agent's own calls are its agent's job.
    if (part.parentId && chat.parts.get(part.parentId)?.state === 'running') continue;
    jobs.push({ id: part.id, name: tool.name, summary: tool.summary, since: part.at, kind: agentKind(part, tool) });
  }
  // A call sent to the background answers at once (Claude Code's Bash with
  // run_in_background): its part is done while the task it started runs on.
  // The agent counts those (`tasks`); the newest such calls are named for
  // them.
  let others = Math.max(0, (Number(chat.tasks) || 0) - jobs.length);
  if (others) {
    const started = [...chat.parts.values()].filter((part) => {
      if (part.kind !== 'tool' || part.state === 'running' || jobs.some((job) => job.id === part.id)) return false;
      // An agent whose call ended is no shell left running: its card in
      // the subagents' fold says how it stands.
      if (agentKind(part)) return false;
      const c = (part.content && typeof part.content === 'object') ? part.content : {};
      const input = c.input && typeof c.input === 'object' ? c.input : {};
      return input.run_in_background === true;
    }).sort((a, b) => b.at - a.at).slice(0, others);
    for (const part of started) {
      const tool = toolOf(part);
      jobs.push({ id: part.id, name: tool.name, summary: tool.summary, since: part.at, kind: '' });
    }
    others -= started.length;
  }
  return { jobs, others };
}

/**
 * jobsList is the background jobs dialog's body: the subagents - the
 * agent's own and those it started through Socrates, and the workflows -
 * first, each a card of its own (agentCard, from subagentItems), then a row
 * a job - its tool's mark, its name, what it runs, and how long it has run -
 * each a button that opens the job (jobDetail), and a quiet row for what the
 * agent counts without a part to show. `stopping` is the ids asked to stop.
 */
export function jobsList({ jobs, others }, { items = [], stopping = null, now = Date.now() } = {}) {
  const rest = jobs.filter((job) => !job.kind);
  if (!rest.length && !others && !items.length) {
    return html`<div class="ds-empty so-jobs__empty"><span class="ds-empty__disc" aria-hidden="true">${raw(icon('background', 24))}</span><p class="ds-empty__title">Nothing in the background</p><p class="ds-empty__text">What the agent sends to the background shows here while it runs.</p></div>`;
  }
  const cards = items.length
    ? html`<section class="so-jobs__group" data-ds-key="agents"><h3 class="so-jobs__heading">${subagentsCounted(items)}</h3><div class="so-agentcards so-agentcards--list">${
      items.map((item) => agentCard(item, { full: true, stopping, now }))
    }</div></section>`
    : '';
  if (!rest.length && !others) return html`<div class="so-jobs__body-in">${cards}</div>`;
  const heading = items.length ? html`<h3 class="so-jobs__heading">${count(rest.length + others, 'background job', 'background jobs')}</h3>` : '';
  return html`<div class="so-jobs__body-in">${cards}<section class="so-jobs__group" data-ds-key="jobs">${heading}${jobsRows(rest, others, now)}</section></div>`;
}

// jobsRows is a row a job - its tool's mark, its name, what it runs, since
// when, and how long it has run (a watch tickLive moves) - each a button
// that opens the job (at the chat's foot also data-action "job", which
// opens the dialog on it), and a quiet row for what the agent counts
// without a part to show.
function jobsRows(jobs, others, now, { foot = false } = {}) {
  return html`<ul class="so-jobs">${jobs.map((job) => {
    const started = job.since ? 'since ' + clock(job.since) : '';
    return html`<li class="so-job" data-ds-key="${job.id}"><button class="ds-pressable ds-pressable--inset so-job__open" type="button" data-job="${job.id}"${foot ? html` data-action="job"` : ''} aria-label="${'Show ' + job.name + (job.summary ? ': ' + job.summary : '')}"><span class="so-job__icon" aria-hidden="true">${raw(icon(toolGlyph(job.name), 18))}</span><span class="so-job__main"><span class="so-job__name">${job.name}</span>${
      job.summary ? html`<span class="so-job__summary">${job.summary}</span>` : ''
    }${started ? html`<span class="so-job__note">${started}</span>` : ''}</span><span class="so-job__state"${job.since ? html` data-since="${job.since}" data-format="seconds"` : ''}>${job.since ? ticking(Math.max(0, now - job.since), 'seconds') : ''}</span>${raw(icon('chevronRight', 18, 'so-job__go'))}</button></li>`;
  })}${
    others ? html`<li class="so-job so-job--others" data-ds-key="others"><span class="so-job__icon" aria-hidden="true">${raw(icon('background', 18))}</span><span class="so-job__main"><span class="so-job__name">${others + (others === 1 ? ' more task' : ' more tasks')}</span><span class="so-job__note">${'The agent counts ' + (others === 1 ? 'it' : 'them') + ' without saying what ' + (others === 1 ? 'it runs.' : 'they run.')}</span></span></li>` : ''
  }</ul>`;
}

// agentFacts is what a subagent's or a workflow's card and its opened job
// say about it beside its call: its title (what it was sent to do), what it
// is doing now, how far a workflow has come, and what it has used.
function agentFacts(part, tool = toolOf(part)) {
  const c = tool.content;
  const a = tool.agent;
  const wf = tool.workflow;
  const kind = agentKind(part, tool);
  const input = tool.input && typeof tool.input === 'object' ? tool.input : {};
  const line = (value) => String(value || '').split('\n')[0].trim();
  const title = line((a && (a.description || a.label)) || (wf && (wf.description || wf.name)) || input.description || c.title
    || tool.summary || c.name) || tool.name;
  const out = {
    kind, title,
    doing: '', last: line(a && a.last_tool), calls: Number(a && a.tool_uses) || 0,
    tokens: Number((a && a.tokens) || (wf && wf.tokens)) || 0,
    share: -1, done: 0, total: 0, phase: '', running: [],
  };
  if (a && a.activity) out.doing = line(a.activity);
  // A workflow the CLI has not launched yet: its script is still being
  // written, or checked and started.
  if (kind === 'workflow' && !(wf && wf.task_id) && !part.children.length && part.state === 'running') {
    out.doing = Object.keys(input).length ? 'Starting the workflow' : 'Writing the workflow script';
  }
  if (wf) {
    out.total = Number(wf.agents) || 0;
    out.done = Number(wf.agents_done) || 0;
    if (out.total) out.share = Math.min(1, out.done / out.total);
    // The phase it is in: the first one an agent of which runs, else the
    // last one any agent of which has started.
    const phases = (Array.isArray(wf.phases) ? wf.phases : []).map((ph) => String(ph.title || ph.name || ph.id || ''));
    const agents = part.children.filter((child) => child.kind === 'tool');
    const phaseOf = (child) => String((child.content && child.content.agent && child.content.agent.phase) || '');
    out.running = agents.filter((child) => child.state === 'running').map((child) => {
      const ct = toolOf(child);
      return { id: child.id, label: line((ct.agent && ct.agent.label) || ct.summary) || 'Agent', doing: line(ct.agent && ct.agent.activity) };
    });
    let at = phases.findIndex((title) => agents.some((child) => child.state === 'running' && phaseOf(child) === title));
    if (at < 0) for (let i = phases.length - 1; i >= 0 && at < 0; i--) if (agents.some((child) => phaseOf(child) === phases[i])) at = i;
    if (at >= 0) out.phase = 'Phase ' + (at + 1) + ' of ' + phases.length + ' · ' + phases[at];
  }
  return out;
}

// agentStats is what an agent has used so far, for its card's quiet line:
// its calls and tokens, and - in the dialog - its last tool and when it
// started.
function agentStats(facts, part, { full = false } = {}) {
  return [
    facts.calls ? facts.calls + (facts.calls === 1 ? ' tool call' : ' tool calls') : '',
    facts.tokens ? fmtTokens(facts.tokens) + ' tokens' : '',
    full && facts.last ? 'last ' + facts.last : '',
    full && part.at ? 'since ' + clock(part.at) : '',
  ].filter(Boolean).join(' · ');
}

// agentProgress is a workflow's bar: a thin flat line of how many of its
// agents are done, over the words for it and the phase it is in.
function agentProgress(facts) {
  if (facts.share < 0) return '';
  const now = Math.round(facts.share * 100);
  const done = facts.done + ' of ' + facts.total + ' agents done';
  return html`<div class="ds-progress ds-progress--flat so-agentcard__bar" style="${'--ds-progress: ' + facts.share.toFixed(4)}"><div class="ds-progress__track" role="progressbar" aria-label="Agents done" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${now}" aria-valuetext="${done}"><div class="ds-progress__bar"></div></div><p class="ds-progress__label">${done}${
    facts.phase ? html`<span class="so-agentcard__phase">${' · ' + facts.phase}</span>` : ''
  }</p></div>`;
}

// liveWords is a line at work: its words under the white wave (unless
// nothing is at work), on a wheel line keyed by them, so that the next
// thing it does rolls in (wheel.js).
function liveWords(words, className, shimmer = true) {
  return html`<span class="so-wheel__line" data-ds-key="${words}">${shimmer
    ? html`<span class="so-shimmer ${className}" data-shimmer="${words}">${words}</span>`
    : html`<span class="${className}">${words}</span>`}</span>`;
}

/**
 * agentCard is a subagent or a workflow of the chat (an item of
 * subagentItems, whichever started it): a quiet card of its own. Its head
 * says what it was sent to do, with a small mark of its kind, and how long
 * it has run (a watch tickLive moves) or, once it ended, how it ended; under
 * it, what it is doing right now, rolling to the next thing it does under
 * the white wave (as the answer's live line does), or why it ended; a
 * workflow's agents done of all, on a thin bar with the phase it is in; and
 * one quiet line of what it is (its agent, model, type) and what it has
 * used, with Stop while it runs. The whole card opens it: the agent's own
 * opens its job (data-job; at the chat's foot also data-action "job"), one
 * started through Socrates its chat. `full` is the dialog's: a workflow's
 * running agents by name with what each does, the last tool and when it
 * started.
 */
export function agentCard(item, { full = false, foot = false, stopping = null, now = Date.now() } = {}) {
  const live = item.state === 'running';
  const facts = item.facts;
  // A workflow's one agent at work is what it does now - unless the card
  // names its agents at work anyway (full): then it says how many.
  const many = facts ? facts.running.length : 0;
  const doing = item.doing || (full && many ? many + (many === 1 ? ' agent at work' : ' agents at work') : '')
    || (many === 1 ? facts.running[0].label : '') || 'Working';
  const stats = item.part ? agentStats(facts, item.part, { full }) : '';
  const shown = full && live && facts ? facts.running.slice(0, 4) : [];
  const what = item.kind === 'workflow' ? 'the workflow ' : 'the subagent ';
  const busy = !!(stopping && stopping.has(item.stopId));
  const [endWords, endTone] = SUB_END[item.state] || [String(item.state || ''), ''];
  const action = item.source === 'socrates'
    ? (item.child
      ? html`<a class="ds-card__action" href="${'#' + item.child}" data-sub-open aria-label="${'Open the subagent ' + item.title}" data-tip="${item.title}">${item.title}</a>`
      : html`<span>${item.title}</span>`)
    : html`<button class="ds-card__action" type="button" data-job="${item.id}"${foot ? html` data-action="job"` : ''} aria-label="${'Show ' + what + item.title}" data-tip="${item.title}">${item.title}</button>`;
  const state = live
    ? html`<span class="so-agentcard__state" role="timer" aria-label="Running for"${item.since ? html` data-since="${item.since}" data-format="watch"` : ''}>${item.since ? stopwatch(Math.max(0, now - item.since)) : ''}</span>`
    : html`<span class="${'ds-status ds-sm so-agentcard__end' + tone(endTone)}">${endWords}</span>`;
  const stop = !live || !item.stopId ? ''
    : item.source === 'socrates'
      ? html`<button class="ds-btn ds-btn--text ds-sm so-agentcard__stop" type="button" data-action="subagent-stop" data-subagent="${item.stopId}" aria-label="${'Stop the subagent ' + item.title}"${busy ? html` aria-busy="true"` : ''}>${raw(icon('stop', 16))}<span>Stop</span></button>`
      : html`<button class="ds-btn ds-btn--text ds-sm so-agentcard__stop" type="button" data-job-stop="${item.stopId}"${foot ? html` data-action="job-stop"` : ''} aria-label="${'Stop ' + what + item.title}"${busy ? html` aria-busy="true"` : ''}>${raw(icon('stop', 16))}<span>Stop</span></button>`;
  const interactive = item.source !== 'socrates' || !!item.child;
  return html`<div class="${'ds-card so-agentcard' + (interactive ? ' ds-card--interactive' : '')}" data-ds-key="${item.key}" data-kind="${item.kind}" data-source="${item.source}" data-state="${item.state}"${
    item.source === 'socrates' ? html` data-sub="${item.id}"` : ''
  }><div class="so-agentcard__head"><span class="so-agentcard__icon" aria-hidden="true">${raw(icon(item.glyph, 16))}</span><h3 class="ds-card__title so-agentcard__title">${action}</h3>${state}</div>${
    live ? html`<span class="so-wheel so-agentcard__now">${liveWords(doing, 'so-agentcard__what')}</span>`
      : item.note ? html`<p class="so-agentcard__note">${item.note}</p>` : ''
  }${
    live && facts ? agentProgress(facts) : ''
  }${
    shown.length ? html`<ul class="so-agentcard__runs">${shown.map((run) => html`<li data-ds-key="${run.id}"><span class="so-agentcard__run">${run.label}</span>${
      run.doing ? html`<span class="so-agentcard__run-doing">${run.doing}</span>` : ''
    }</li>`)}${facts.running.length > shown.length ? html`<li class="so-agentcard__more" data-ds-key="more">${'and ' + (facts.running.length - shown.length) + ' more'}</li>` : ''}</ul>` : ''
  }<div class="so-agentcard__foot"><p class="so-agentcard__meta"><span class="so-agentcard__kind">${item.label.join(' · ')}</span>${
    stats ? html`<span class="so-agentcard__stats">${stats}</span>` : ''
  }</p>${stop}</div></div>`;
}

// count is "1 agent at work", "3 background jobs": a number and its noun.
function count(n, one, many, tail = '') {
  return n + ' ' + (n === 1 ? one : many) + tail;
}

/**
 * footFold is one of the folds over the composer for what runs beside the
 * chat (the workflows, the agents, the background jobs), all built alike:
 * shut by default, one quiet line - the kind's mark, what is at work on a
 * wheel under the wave, the watch of the first of them, the chevron.
 * Opened, the line only counts them ("5 agents at work") and what it holds
 * stands under it. `words` is the shut line, `counted` the open one.
 */
function footFold({ kind, glyph, words, counted, since, open, now, body }) {
  const said = open ? counted : words;
  return html`<details class="ds-collapsible so-foldbox so-footfold" data-ds-key="${kind}" data-kind="${kind}" data-open-key="${'foot:' + kind}"${open ? html` open` : ''}><summary class="ds-pressable so-foldbox__head" aria-label="${said}"><span class="so-foldbox__icon" aria-hidden="true">${raw(icon(glyph, 16))}</span><span class="so-wheel so-foldbox__now">${liveWords(said, 'so-foldbox__words')}</span>${
    since ? html`<span class="so-foldbox__meta" data-since="${since}" data-format="watch">${stopwatch(Math.max(0, now - since))}</span>` : ''
  }${chevron()}</summary>${open ? body() : ''}</details>`;
}

// How the agent's own subagent or workflow that no longer runs ended, by
// the state its agent (or workflow, or task) says, else its part's: the
// words of a subagent started through Socrates (SUB_END).
const NATIVE_END = {
  completed: 'done', done: 'done', failed: 'failed', error: 'failed',
  killed: 'stopped', stopped: 'stopped', interrupted: 'stopped',
};

/**
 * subagentItems is every subagent of the chat, whichever started it, as
 * the fold over the composer and the jobs dialog show it - one list, one
 * card each (agentCard): the agent's own (Claude Code's Agent, Codex's
 * sub-threads, OpenCode's task; its workflows too, each a subagent at the
 * top with its agents inside) from the chat's parts, and those it started
 * on any agent through Socrates (start_subagent, the row's `subagents`).
 * Each while it runs, and for `shownFor` after it ended. An item is
 * { key, source ('native' | 'socrates'), kind ('agent' | 'workflow'), id,
 * title, glyph, label (its agent, model, type), state ('running', 'done',
 * 'failed', 'stopped'), since, ended, doing, note, stopId, child, part,
 * facts }: the ones at work first. `harness` is the chat's own agent; `digestOf(id)`
 * a chat's digest, whose line says what a subagent's chat does now;
 * `harnessLabel` and `modelName` name an agent and a model.
 */
export function subagentItems(chat, subs, {
  now = Date.now(), shownFor = 3600 * 1000, harness = '', digestOf = null, harnessLabel = null, modelName = null,
} = {}) {
  const items = [];
  const agentName = (id) => (id ? (harnessLabel ? harnessLabel(id) : id) : '');
  const modelWords = (id, model) => (model ? (modelName ? modelName(id, model) : model) : '');
  const line = (value) => String(value || '').split('\n')[0].trim();
  // A running part is the agent process's own: with the process parked,
  // stopped or dead nothing runs, whatever its part still says - it was
  // stopped with its process (processGone).
  const gone = processGone(chat);
  const byAgent = new Map();
  for (const part of chat ? chat.parts.values() : []) {
    if (part.kind !== 'tool') continue;
    // The cheap tests first: a long chat has thousands of calls.
    const cut = part.state === 'running' && gone;
    const running = part.state === 'running' && !gone;
    const ended = running ? 0 : Number(part.updatedAt || part.at) || 0;
    if (!running && (!ended || now - ended > shownFor)) continue;
    const tool = toolOf(part);
    const kind = agentKind(part, tool);
    if (!kind) continue;
    // One inside another agent or a workflow is that one's work.
    let inside = false;
    for (let up = part.parentId ? chat.parts.get(part.parentId) : null; up && !inside; up = up.parentId ? chat.parts.get(up.parentId) : null) {
      inside = up.kind === 'tool' && !!agentKind(up);
    }
    if (inside) continue;
    const facts = agentFacts(part, tool);
    const c = tool.content;
    const a = tool.agent;
    const wf = tool.workflow;
    const task = c.task && typeof c.task === 'object' ? c.task : null;
    const said = (wf && wf.status) || (a && a.status) || (task && task.status) || '';
    const state = running ? 'running' : cut ? 'stopped' : NATIVE_END[said] || NATIVE_END[part.state] || 'done';
    const input = tool.input && typeof tool.input === 'object' ? tool.input : {};
    const type = line(kind === 'workflow' ? wf && wf.name : (a && a.type) || input.subagent_type || (typeof c.agent === 'string' ? c.agent : '') || c.name);
    const label = kind === 'workflow'
      ? ['Workflow', type !== facts.title ? type : '']
      : [agentName(harness), modelWords(harness, line((a && a.model) || c.model || input.model)), type !== facts.title ? type : '', line(c.effort)];
    const item = {
      key: 'agent:' + part.id, source: 'native', kind, id: part.id, title: facts.title, glyph: kind === 'workflow' ? 'apps' : 'bot',
      label: label.filter(Boolean), state, since: part.at || 0, ended, doing: facts.doing,
      note: state === 'failed' ? line(c.error || (a && a.error)) : '',
      stopId: running ? (wf && wf.task_id) || (a && a.id) || (task && task.id) || '' : '', child: '', part, facts,
    };
    // An agent resumed (Claude Code's SendMessage to one that had ended)
    // is the same subagent: one card, how its latest run stands, under the
    // name its first run had.
    const earlier = a && a.id ? byAgent.get(a.id) : null;
    if (earlier && (earlier.part.at || 0) <= (part.at || 0)) {
      if (!a.description && !a.label) item.title = earlier.title;
      items[items.indexOf(earlier)] = item;
    } else if (!earlier) items.push(item);
    if (a && a.id && (!earlier || items.includes(item))) byAgent.set(a.id, item);
  }
  for (const sub of subs || []) {
    const running = sub.state === 'running';
    const ended = Number(sub.ended_at) || 0;
    if (!running && ended && now - ended > shownFor) continue;
    const digest = running && digestOf && sub.child ? digestOf(sub.child) : null;
    items.push({
      key: 'sub:' + sub.id, source: 'socrates', kind: 'agent', id: sub.id, title: sub.title || 'Subagent', glyph: 'bot',
      label: [agentName(sub.harness) || sub.agent, modelWords(sub.harness, sub.model) || 'its default model', sub.jobs > 1 ? sub.jobs + ' jobs' : ''].filter(Boolean),
      state: sub.state, since: Number(sub.turn_at) || Number(sub.created_at) || 0, ended,
      doing: digest ? line(digest.summary) : '',
      note: !running && sub.error ? sub.error : sub.child_gone ? 'Its chat was deleted.' : '',
      stopId: running ? sub.id : '', child: sub.child_gone ? '' : sub.child, part: null, facts: null,
    });
  }
  // The ones at work first, oldest first, where the fold opens; then the
  // ones that ended, the latest first.
  const live = items.filter((item) => item.state === 'running').sort((x, y) => x.since - y.since);
  const ended = items.filter((item) => item.state !== 'running').sort((x, y) => (y.ended || y.since) - (x.ended || x.since));
  return [...live, ...ended];
}

// subagentsCounted is how many subagents (and workflows) a list holds: "1
// subagent", "2 subagents, 1 workflow".
function subagentsCounted(items) {
  const flows = items.filter((item) => item.kind === 'workflow').length;
  const agents = items.length - flows;
  return [agents ? count(agents, 'subagent', 'subagents') : '', flows ? count(flows, 'workflow', 'workflows') : ''].filter(Boolean).join(', ');
}

/**
 * subagentsFold is every subagent of the chat (subagentItems), whichever
 * started it, folded over the composer like the rest of what runs beside
 * the chat: shut, the one subagent and what it does or how it ended, or how
 * many and how they stand; opened, how many, over their cards one under the
 * other (agentCard), each with Stop while it runs. `stopping` is the ids
 * asked to stop.
 */
export function subagentsFold(items, { open = false, now = Date.now(), stopping = null } = {}) {
  const counted = subagentsCounted(items);
  const running = items.filter((item) => item.state === 'running');
  const standing = (item) => (item.state === 'running'
    ? item.doing || (item.facts && item.facts.running.length === 1 ? item.facts.running[0].label : '') || 'Running'
    : (SUB_END[item.state] || [item.state])[0]);
  const tally = ['running', 'done', 'failed', 'stopped'].map((state) => {
    const n = items.filter((item) => item.state === state).length;
    return n ? n + ' ' + state : '';
  }).filter(Boolean).join(', ');
  const words = items.length === 1 ? items[0].title + ' · ' + standing(items[0]) : counted + (tally ? ' · ' + tally : '');
  const since = running.map((item) => item.since).filter(Boolean);
  return footFold({
    kind: 'subagents', glyph: items.every((item) => item.kind === 'workflow') ? 'apps' : 'bot', words, counted, open, now,
    since: since.length ? Math.min(...since) : 0,
    body: () => html`<div class="so-foldbox__body so-agentcards so-agentcards--foot" role="group" aria-label="${counted}"${items.length > 1 ? html` data-many` : ''}>${
      items.map((item) => agentCard(item, { foot: true, now, stopping }))
    }</div>`,
  });
}

/**
 * jobsFold is the background jobs that are no agent (a shell, a monitor)
 * and those the agent only counts, folded: shut, what the newest runs;
 * opened, how many, over a row a job that opens it (jobsRows).
 */
export function jobsFold(jobs, others, { open = false, now = Date.now() } = {}) {
  const n = jobs.length + others;
  const counted = count(n, 'background job', 'background jobs');
  const latest = jobs.length ? jobs[jobs.length - 1] : null;
  const what = latest ? [latest.name, latest.summary].filter(Boolean).join(' · ') : '';
  const words = n === 1 && what ? what : counted + (what ? ' · ' + (latest.summary || latest.name) : '');
  const times = jobs.map((job) => job.since).filter(Boolean);
  return footFold({
    kind: 'jobs', glyph: 'background', words, counted, open, now, since: times.length ? Math.min(...times) : 0,
    body: () => html`<div class="so-foldbox__body so-jobs-foot">${jobsRows(jobs, others, now, { foot: true })}</div>`,
  });
}

/**
 * taskStanding is how a recurring task (the server's tasks.go) stands, in a
 * few words and a tone: running now, its next run in so long, paused, done
 * or stopped.
 */
export function taskStanding(task, now = Date.now()) {
  if (task.run && (task.state === 'active' || task.state === 'paused' || task.state === 'done')) {
    return { words: 'Running now', tone: 'running' };
  }
  switch (task.state) {
    case 'active': {
      const at = Number(task.next_run_at) || 0;
      return { words: at > now ? 'Next in ' + renewsIn(at / 1000, now) : 'Starting', tone: '' };
    }
    case 'paused': return { words: 'Paused', tone: 'warning' };
    case 'done': return { words: 'Done', tone: 'success' };
    case 'stopped': return { words: 'Stopped', tone: '' };
    case 'expired': return { words: 'Ended', tone: '' };
  }
  return { words: String(task.state || ''), tone: '' };
}

// endDay is the day a task ends: "Dec 30", with the year when it is not
// this one's.
export function endDay(at, now = Date.now()) {
  const d = new Date(at);
  const sameYear = d.getFullYear() === new Date(now).getFullYear();
  return d.toLocaleDateString(undefined, sameYear ? { day: 'numeric', month: 'short' } : { day: 'numeric', month: 'short', year: 'numeric' });
}

/**
 * scheduledFold is everything that will start work by itself later, folded
 * over the composer in one list, whichever keeps it: what the agent itself
 * scheduled (a wakeup at a time, a cron job - its process's own, so they go
 * with the process) and the recurring tasks it handed to Socrates (the
 * row's `recurring`, tasks.go). Shut, the one and how it stands, or how many
 * and which comes next; opened, a row each alike - what it is about, how
 * often and when, and how it stands - where a recurring task's row opens the
 * task (data-action="task").
 */
export function scheduledFold(schedules, tasks, { open = false, now = Date.now() } = {}) {
  const line = (value) => String(value || '').split('\n')[0].trim();
  const rows = [];
  for (const sc of schedules || []) {
    const at = Number(sc.at) || 0;
    const prompt = line(sc.prompt);
    const reason = line(sc.reason);
    const when = sc.kind === 'wakeup'
      ? (at ? 'Wakes up at ' + clock(at) : 'Wakes up later')
      : sc.recurring ? 'Cron ' + (sc.cron || 'job') + (at ? ' · next at ' + clock(at) : '')
        : (at ? 'Once at ' + clock(at) : 'Once · ' + (sc.cron || 'later'));
    rows.push({
      key: 'sc:' + sc.id, glyph: sc.recurring ? 'repeat' : 'clock', recurring: !!sc.recurring,
      name: prompt || reason || when, summary: when, note: reason && reason !== prompt ? reason : '',
      // A cron job between its runs has no next time of its own to say.
      words: at > now ? 'In ' + renewsIn(at / 1000, now) : at ? 'Due' : 'Later', tone: '', due: at || Number.MAX_SAFE_INTEGER, task: '',
      prompt: sc.prompt || '',
    });
  }
  for (const t of tasks || []) {
    const standing = taskStanding(t, now);
    const live = t.state === 'active' || t.state === 'paused';
    const summary = [t.every ? t.every.charAt(0).toUpperCase() + t.every.slice(1) : '', count(t.runs || 0, 'run', 'runs'),
      count(t.posted || 0, 'update', 'updates'), live && t.ends_at ? 'until ' + endDay(t.ends_at, now) : ''].filter(Boolean).join(' · ');
    const going = t.run || t.state === 'active';
    rows.push({
      key: 'task:' + t.id, glyph: 'repeat', recurring: true, name: t.title, summary,
      note: t.end_reason && t.state !== 'active' ? t.end_reason : '', words: standing.words, tone: standing.tone,
      due: !going ? Number.MAX_SAFE_INTEGER : t.run ? 0 : Number(t.next_run_at) || Number.MAX_SAFE_INTEGER, task: t.id, prompt: '',
    });
  }
  rows.sort((a, b) => a.due - b.due);
  const counted = count(rows.length, 'scheduled job', 'scheduled jobs');
  const next = rows[0];
  const words = rows.length === 1 ? next.name + ' · ' + next.words
    : counted + (next && next.due < Number.MAX_SAFE_INTEGER ? ' · next: ' + next.name + ', ' + next.words.toLowerCase() : '');
  const since = (tasks || []).map((t) => (t.run ? t.run.started_at : 0)).filter(Boolean);
  return footFold({
    kind: 'scheduled', glyph: rows.some((row) => row.recurring) ? 'repeat' : 'clock', words, counted, open, now,
    since: since.length ? Math.min(...since) : 0,
    body: () => html`<div class="so-foldbox__body so-jobs-foot"><ul class="so-jobs">${rows.map((row) => {
      const main = html`<span class="so-job__icon" aria-hidden="true">${raw(icon(row.glyph, 18))}</span><span class="so-job__main"><span class="so-job__name"${row.prompt ? html` data-tip="${row.prompt}"` : ''}>${row.name}</span><span class="so-job__summary">${row.summary}</span>${
        row.note ? html`<span class="so-job__note">${row.note}</span>` : ''
      }</span><span class="so-job__state"><span class="${'ds-status ds-sm' + tone(row.tone)}">${row.words}</span></span>`;
      return html`<li class="so-job" data-ds-key="${row.key}">${
        row.task
          ? html`<button class="ds-pressable ds-pressable--inset so-job__open" type="button" data-action="task" data-task="${row.task}" aria-label="${'Show the recurring task ' + row.name}">${main}${raw(icon('chevronRight', 18, 'so-job__go'))}</button>`
          : main
      }</li>`;
    })}</ul></div>`,
  });
}

/**
 * subagentsOf is the work a chat's subagents (the row's `subagents`) still
 * do for it in the background: the ones that run, and the ones whose report
 * has not reached its agent yet - null when there is none. The sidebar and
 * Home wear it instead of the done check while the chat is at rest.
 */
export function subagentsOf(session) {
  const subs = ((session && session.subagents) || []).filter((a) => a.state === 'running' || !a.delivered);
  if (!subs.length) return null;
  const running = subs.filter((a) => a.state === 'running');
  const since = running.map((a) => Number(a.turn_at) || 0).filter(Boolean);
  return { subs, running, since: since.length ? Math.min(...since) : 0 };
}

/**
 * subagentLine is that in one line: "Subagent “Plan the API” running ·
 * 3 min", "2 subagents running", "Subagent “Plan the API” done · report on
 * its way".
 */
export function subagentLine(s, now = Date.now()) {
  if (!s) return '';
  if (s.subs.length === 1) {
    const a = s.subs[0];
    const what = 'Subagent “' + a.title + '”';
    if (a.state !== 'running') return what + ' ' + ((SUB_END[a.state] || [a.state])[0] || '').toLowerCase() + ' · report on its way';
    const minutes = s.since ? Math.floor((now - s.since) / 60000) : 0;
    if (minutes < 1) return what + ' running';
    const h = Math.floor(minutes / 60);
    const m = minutes % 60;
    return what + ' running · ' + (h ? h + ' h' + (m ? ' ' + m + ' min' : '') : m + ' min');
  }
  if (!s.running.length) return s.subs.length + ' subagent reports on their way';
  const waiting = s.subs.length - s.running.length;
  return count(s.running.length, 'subagent', 'subagents') + ' running' + (waiting ? ' · ' + count(waiting, 'report', 'reports') + ' on the way' : '');
}

// How a subagent (the server's subagents.go) that no longer runs ended, in
// words and a tone.
// A stop is asked for (the person's, the agent's): no warning.
const SUB_END = { done: ['Done', 'success'], failed: ['Failed', 'error'], stopped: ['Stopped', ''] };

// What a job that no longer runs ended as, by the state its task (or its
// agent, or its workflow) says, else its part's.
const JOB_END = {
  completed: ['done', 'Done'], done: ['done', 'Done'], failed: ['error', 'Failed'], error: ['error', 'Failed'],
  killed: ['interrupted', 'Stopped'], stopped: ['interrupted', 'Stopped'], interrupted: ['interrupted', 'Stopped'],
};

/**
 * jobDetail is one background job, opened from its row of the dialog: what
 * kind of work it is and since when it runs, the facts the agent reports
 * about it (its task, its model, what it is doing now, its tokens), and the
 * call itself as the chat shows it - the command or what the agent was
 * told, and what has come back so far - live while the dialog is open.
 * `running` is whether it still counts as a background job.
 */
export function jobDetail(part, view, { running = false, stopping = null, now = Date.now() } = {}) {
  const tool = toolOf(part);
  const c = tool.content;
  const agent = tool.agent;
  const wf = tool.workflow;
  const task = c.task && typeof c.task === 'object' ? c.task : null;
  const input = tool.input && typeof tool.input === 'object' ? tool.input : {};
  const said = (wf && wf.status) || (agent && agent.status) || (task && task.status) || part.state;
  const [endState, endWord] = JOB_END[said] || JOB_END[part.state] || ['done', 'Done'];
  const ran = Math.max(0, (running ? now : (part.updatedAt || now)) - (part.at || now));
  const kind = wf ? 'Workflow' : agentKind(part, tool) ? 'Agent' : tool.command ? 'Command' : 'Call';
  const time = (at) => clock(at, true);
  const description = String(input.description || (agent && agent.description) || (wf && wf.description) || '');
  const tokens = (agent && agent.tokens) || (wf && wf.tokens) || 0;
  const facts = [
    ['Kind', kind + (agent && agent.type ? ' · ' + agent.type : wf && wf.name ? ' · ' + wf.name : '')],
    description && description !== tool.summary ? ['What for', description] : null,
    part.at ? ['Started', time(part.at)] : null,
    [running ? 'Running for' : 'Ran for', seconds(ran) || 'a moment'],
    agent && agent.activity && running ? ['Doing now', agent.activity] : null,
    agent && agent.last_tool ? ['Last tool', agent.last_tool] : null,
    agent && agent.tool_uses ? ['Tool calls', String(agent.tool_uses)] : null,
    wf && Number(wf.agents) ? ['Agents', (Number(wf.agents_done) || 0) + ' of ' + wf.agents + ' done'] : null,
    tokens ? ['Tokens', fmtTokens(tokens)] : null,
    agent && agent.model ? ['Model', agent.model] : null,
    c.cwd ? ['Folder', String(c.cwd)] : null,
    !running && part.updatedAt && part.at ? ['Ended', time(part.updatedAt)] : null,
    (task && task.id) || (agent && agent.id) || (wf && wf.task_id) ? ['Task', (task && task.id) || (agent && agent.id) || wf.task_id] : null,
  ].filter(Boolean);
  // A job that runs can be stopped by itself, by the id the agent gave it
  // (Claude Code's stop_task); the rest of the chat goes on.
  const taskId = running ? (task && task.id) || (wf && wf.task_id) || (agent && agent.id) || '' : '';
  const state = running
    ? html`<span class="ds-status ds-status--running so-jobd__state"><span class="ds-spinner ds-status__spinner" aria-hidden="true"></span><span>${seconds(ran) || 'Running'}</span></span>`
    : html`<span class="${'ds-status so-jobd__state' + (endState === 'done' ? ' ds-tone-success' : endState === 'error' ? ' ds-tone-error' : '')}">${raw(icon(endState === 'error' ? 'alertCircle' : endState === 'interrupted' ? 'ban' : 'checkCircle', 16))}<span>${endWord}</span></span>`;
  // A job sent light is asked for, as an opened call is (detailsHtml).
  const body = part.lite || part.held ? detailsHtml(part, view) : toolBody(part, tool, view, { diff: false, group: isGroup(part, tool) });
  return html`<div class="so-jobd" data-ds-key="${'job:' + part.id}" data-state="${running ? 'running' : endState}"><div class="so-jobd__nav"><button class="ds-btn ds-btn--text ds-sm so-jobd__back" type="button" data-job-back>${raw(icon('chevronLeft', 18))}<span>All jobs</span></button><button class="ds-btn ds-btn--text ds-sm so-jobd__reveal" type="button" data-job-reveal="${part.id}"><span>Show in chat</span>${raw(icon('chevronRight', 18))}</button></div><div class="so-jobd__head"><span class="so-job__icon" aria-hidden="true">${raw(icon(toolGlyph(tool.name), 18))}</span><div class="so-jobd__title"><h3 class="so-jobd__name" tabindex="-1">${tool.name}</h3>${
    tool.summary ? html`<p class="so-jobd__summary">${tool.summary}</p>` : ''
  }</div>${state}</div>${
    taskId ? html`<div class="so-jobd__actions"><button class="ds-btn ds-btn--tonal ds-sm" type="button" data-job-stop="${taskId}"${stopping && stopping.has(taskId) ? html` aria-busy="true"` : ''}>${raw(icon('stop', 16))}<span>Stop this job</span></button></div>` : ''
  }${wf && running ? agentProgress(agentFacts(part, tool)) : ''}<dl class="ds-facts so-facts so-jobd__facts">${facts.map(([label, value]) => html`<div><dt>${label}</dt><dd class="so-fact">${value}</dd></div>`)}</dl>${
    body ? html`<div class="so-tool__body so-jobd__body">${body}</div>` : ''
  }</div>`;
}

/* ---------------------------------------------------------- the work fold */

// The parts that are never work: a plan to approve, the agent's notice, a
// file it made, a message it sent another chat. They stand where they are,
// folded or not.
const STANDS = new Set(['plan', 'notice', 'image', 'file']);

function stands(part) {
  return STANDS.has(part.kind) || (part.kind === 'tool' && chatToolOf(part) === 'send_to_chat');
}

/**
 * runsOf cuts a piece's parts after each shown part that stands (STANDS: a
 * plan to approve, a notice): each run is folded on its own, so that the
 * work done after a plan comes under it, in the order it happened.
 */
function runsOf(piece) {
  const runs = [];
  let run = [];
  for (const part of piece.list) {
    run.push(part);
    if (piece.shown.has(part) && stands(part)) {
      runs.push(run);
      run = [];
    }
  }
  if (run.length || !runs.length) runs.push(run);
  return runs;
}

/**
 * workOf is what of a piece is the work - the thinking, the calls, the
 * agents, and what the agent said on the way - as a set of its shown parts.
 * What comes after the last of it is the answer, and stands: the final
 * words, and the parts that are never work (STANDS).
 */
function workOf(piece) {
  const shown = piece.list.filter((part) => piece.shown.has(part));
  let end = 0;
  shown.forEach((part, i) => {
    if (part.kind !== 'text' && !stands(part)) end = i + 1;
  });
  return new Set(shown.slice(0, end).filter((part) => !stands(part)));
}

// What a call did, in the words of the fold's line: [singular, plural]
// sentences around the count.
const DID = [
  ['read', (n) => 'read ' + n + (n === 1 ? ' file' : ' files')],
  ['edit', (n) => 'edited ' + n + (n === 1 ? ' file' : ' files')],
  ['command', (n) => 'ran ' + n + (n === 1 ? ' command' : ' commands')],
  ['search', (n) => 'searched ' + (n === 1 ? 'once' : n + ' times')],
  ['web', (n) => 'opened ' + n + (n === 1 ? ' web page' : ' web pages')],
  ['agent', (n) => 'ran ' + n + (n === 1 ? ' agent' : ' agents')],
  ['todo', () => 'kept a task list'],
  ['other', (n) => 'used ' + n + (n === 1 ? ' tool' : ' tools')],
];

// didOf sorts a call into what it did.
function didOf(part) {
  if (part.kind === 'diff') return 'edit';
  if (part.kind === 'todo') return 'todo';
  const tool = toolOf(part);
  if (isGroup(part, tool)) return 'agent';
  const n = String(tool.name).toLowerCase();
  if (tool.command || /bash|command|shell|monitor/.test(n)) return 'command';
  if (/^read|notebookread|^view/.test(n)) return 'read';
  if (/edit|write|change|patch/.test(n)) return 'edit';
  if (/web|fetch|url|browse/.test(n)) return 'web';
  if (/grep|glob|search|find|^ls$|list/.test(n)) return 'search';
  if (/todo/.test(n)) return 'todo';
  return 'other';
}

/**
 * workSummary is the fold's line: how long the work took, how many steps
 * it was, what they did, and - under the turn's last piece - its tokens
 * and cost. What the work is doing right now is the running answer's live
 * line (liveHtml).
 */
export function workSummary(parts, message, { whole = false, usage = false } = {}) {
  const counts = new Map();
  let steps = 0;
  let thought = false;
  let from = 0;
  let to = 0;
  let running = null;
  for (const part of parts) {
    if (part.at && (!from || part.at < from)) from = part.at;
    to = Math.max(to, part.updatedAt || part.at || 0);
    if (part.state === 'running' || part.state === 'streaming') running = part;
    if (part.kind === 'reasoning') { thought = true; continue; }
    if (part.kind === 'text') continue;
    steps += 1;
    const did = didOf(part);
    counts.set(did, (counts.get(did) || 0) + 1);
  }
  const did = DID.filter(([key]) => counts.has(key)).map(([key, words]) => words(counts.get(key)));
  if (!did.length && thought) did.push('thought it through');
  const turn = message.turn;
  let took = 0;
  if (whole && turn && turn.endedAt && turn.startedAt) took = turn.endedAt - turn.startedAt;
  else if (from && to > from) took = to - from;
  const u = (usage && turn && turn.usage) || {};
  const tokens = (Number(u.input) || 0) + (Number(u.output) || 0);
  const meta = [
    steps ? steps + (steps === 1 ? ' step' : ' steps') : '',
    tokens ? fmtTokens(tokens) + ' tokens' : '',
    usage && turn && turn.cost ? (turn.cost < 0.01 ? 'under $0.01' : '$' + turn.cost.toFixed(2)) : '',
  ].filter(Boolean);
  // When the work began and when it ended, by the clock.
  if (from && !running) meta.push(span(from, to));
  return { did: did.join(', '), took: seconds(took), meta, live: !!running, steps };
}

// workHtml is the fold: one line that says what the work was, and the work
// itself, part by part, once it is opened. While it goes on, the line says
// what it did so far; what it is doing now, for how long and with how many
// tokens is the live line under the answer (liveHtml), said once.
function workHtml(key, parts, message, view, { live = false, ...options } = {}) {
  const open = view.isOpen(key, false);
  const sum = workSummary(parts, message, options);
  const failed = parts.some((part) => part.state === 'error' || (part.kind === 'tool' && part.state !== 'running' && toolOf(part).failed));
  const did = sum.did ? sum.did.charAt(0).toUpperCase() + sum.did.slice(1) : '';
  // What the turn left at work beside it (a subagent, a workflow sent to
  // the background) still runs: the fold says so rather than done.
  const going = live || processGone(view && view.chat) ? []
    : parts.filter((part) => part.kind === 'tool' && part.state === 'running');
  const agents = going.filter((part) => agentKind(part)).length;
  const still = !going.length ? ''
    : agents === going.length ? count(agents, 'subagent', 'subagents') + ' still at work'
      : count(going.length, 'call', 'calls') + ' still running';
  let title;
  if (live) title = 'Working' + (did ? ' · ' + did : '');
  else title = (sum.took ? 'Worked for ' + sum.took : 'Worked') + (did ? ' · ' + did : '');
  const meta = live ? [] : still ? [still, ...sum.meta] : sum.meta;
  const state = live || still ? 'running' : failed ? 'error' : 'done';
  const label = [title, ...meta].join(' · ');
  return html`<details class="ds-collapsible so-part so-work" data-ds-key="${key}" data-open-key="${key}" data-kind="work" data-state="${state}"${open ? html` open` : ''}><summary class="ds-pressable so-work__head" aria-label="${label}"><span class="so-work__icon" aria-hidden="true">${
    raw(icon(state === 'running' ? 'activity' : failed ? 'alertCircle' : 'checkCircle', 16))
  }</span><span class="so-work__title so-ellipsis">${title}</span>${
    meta.length ? html`<span class="so-work__meta">${meta.join(' · ')}</span>` : ''
  }${chevron()}</summary>${
    open ? html`<div class="so-work__body">${parts.map((part) => partHtml(part, view))}</div>` : ''
  }</details>`;
}

// What a running call is doing, in the live line's words (by didOf).
const DOING = {
  read: 'Reading', edit: 'Editing', command: 'Running', search: 'Searching', web: 'Browsing',
  agent: 'Delegating', todo: 'Planning', other: 'Using',
};

/**
 * liveHtml is the running answer's live line, the whole width of the
 * column: what the agent is doing right now under a travelling white wave
 * (.so-shimmer), rolling quietly to the next thing it does (.so-wheel,
 * wheel.js), with how long the current call runs; its steps so far and the
 * tokens in the context; and when the turn began with about how long ago,
 * whose minutes roll on too. The call's seconds move with the clock
 * (tickLive), the rest with the answer.
 */
function liveHtml(message, chat) {
  const turn = chat.turn && (!message.turnId || !chat.turn.id || chat.turn.id === message.turnId) ? chat.turn : null;
  let running = null;
  let first = 0;
  let steps = 0;
  for (const part of message.parts) {
    if (part.at && (!first || part.at < first)) first = part.at;
    if (part.state === 'running' || part.state === 'streaming') running = part;
    if (part.kind !== 'text' && part.kind !== 'reasoning' && !stands(part)) steps += 1;
  }
  let doing = 'Working';
  let what = '';
  let since = 0;
  if (running && running.kind === 'reasoning') doing = 'Thinking';
  else if (running && running.kind === 'text') doing = 'Writing';
  else if (running) {
    const tool = toolOf(running);
    const did = didOf(running);
    doing = DOING[did];
    // A task list is said by the list itself, over the composer: no
    // "Planning Tool".
    if (did !== 'todo') what = did === 'other' ? [tool.name, tool.summary].filter(Boolean).join(' ') : tool.summary || tool.name;
    since = running.at || 0;
  }
  const started = (turn && turn.startedAt) || first;
  const now = Date.now();
  const u = chat.usage || {};
  const meta = [
    steps ? steps + (steps === 1 ? ' step' : ' steps') : '',
    u.context ? fmtTokens(u.context) + (u.window ? ' / ' + fmtTokens(u.window) : '') + ' tokens' : '',
  ].filter(Boolean);
  const words = doing + (what ? ' ' + what : '');
  const ago = started ? about(now - started) : '';
  // A line of a wheel is keyed by what it says: another text is another
  // line, and it rolls in.
  const line = (key, body) => html`<span class="so-wheel__line" data-ds-key="${key}">${body}</span>`;
  return html`<div class="so-live" data-ds-key="live"><span class="so-wheel so-live__now">${line(words, html`<span class="so-shimmer so-live__words" data-shimmer="${words}"><span class="so-live__doing">${doing}</span>${what ? ' ' + what : ''}</span>${
    since ? html`<span class="so-live__step" data-since="${since}" data-format="seconds">${ticking(now - since, 'seconds')}</span>` : ''
  }`)}</span>${meta.length ? html`<span class="so-live__meta">${meta.join(' · ')}</span>` : ''}${
    started ? html`<span class="so-live__time" data-tip="${'Started ' + clock(started, true)}"><span>${clock(started)}</span><span class="so-wheel">${line(ago, ago)}</span></span>` : ''
  }</div>`;
}

// ticking is a live line's watch at `ms`: the turn's as a stopwatch, a
// call's in whole seconds until it has run a minute.
function ticking(ms, format) {
  if (format === 'watch') return stopwatch(ms);
  const s = Math.max(0, Math.floor(ms / 1000));
  return s < 60 ? s + '\u00a0s' : stopwatch(ms);
}

/**
 * tickLive moves the watches of the live lines and the agent cards under
 * `root` on to now: they are drawn with the answer, and between two
 * drawings only their figures change.
 */
export function tickLive(root) {
  const now = Date.now();
  for (const node of root.querySelectorAll('.so-live [data-since], .so-agentcard [data-since], .so-foldbox [data-since], .so-jobs [data-since], .so-todo [data-since]')) {
    const text = ticking(now - Number(node.dataset.since), node.dataset.format);
    if (node.textContent !== text) node.textContent = text;
  }
}

/**
 * assistantMessage is an answer - or the piece of it after a question, the
 * segment-th (chatfold.js cutAtAsk): its parts in order, Copy for its text, and what it cost behind the "i",
 * under the last piece that says anything. How a turn ended other than done
 * is the line after it (lineHtml), said once: not again on the answer, and
 * not by the agent's own notice of the same words (Claude's "usage limit
 * reached").
 */
export function assistantMessage(message, view, segment = 0) {
  const all = pieces(message);
  const piece = all[segment];
  if (!piece) return '';
  const last = all.length - 1;
  // The foot goes under the last piece that says anything, else the last.
  let foot = last;
  for (let i = last; i >= 0; i -= 1) {
    if (all[i].said) {
      foot = i;
      break;
    }
  }
  // An answer that showed nothing of its own - a limit, a refusal, a Stop
  // before a word - leaves what it cost to the line of how its turn ended
  // (silentTurnFacts).
  const ended = message.turn && message.turn.outcome && message.turn.outcome !== 'completed';
  const silent = ended && !all.some((one) => one.shown.size);
  // What a turn cost is the turn's, so it is said once, under its last
  // answer: OpenCode answers a step at a time, and a tool-only step drew a
  // row of its own with an "i" that said the next one's usage again.
  const facts = segment === foot && !silent && !laterInTurn(message, view) ? turnFacts(message, view) : [];
  // A running answer ends in its live line - unless it waits for the
  // person, which the state line and the top bar's Questions say.
  // An ask_user question (answered as a message, deliver 'message') holds
  // nothing up: the turn goes on working after it.
  const asking = [...view.chat.asks.values()].some((ask) => !ask.answered && !ask.closed && ask.deliver !== 'message'
    && ask.turnId && ask.turnId === message.turnId);
  const working = segment === last && message.state === 'streaming' && !asking;
  if (!piece.said && !working && !facts.length) return '';
  const copyable = segment === foot && message.state !== 'streaming'
    && message.parts.some((part) => part.kind === 'text' && String(part.text || '').trim());
  const key = 'm:' + message.id + (segment ? '#' + (segment + 1) : '');
  // The work is folded behind one line where it began (workHtml); the
  // answer after it stands. A part that stands (a plan) ends a run of work:
  // what the agent does after it goes on under it, in a fold of its own,
  // never in the fold above it.
  const runs = runsOf(piece);
  const works = runs.map((run) => workOf({ list: run, shown: piece.shown }));
  let lastWork = -1;
  works.forEach((work, i) => { if (work.size) lastWork = i; });
  const workKey = 'w:' + message.id + (segment ? '#' + (segment + 1) : '');
  const runHtml = (run, i) => {
    const work = works[i];
    // The work goes on while the answer runs and nothing has been said
    // after it yet - unless the agent waits for the person, which its card
    // says.
    const end = Math.max(...[...work].map((one) => run.indexOf(one)));
    const after = run.some((part, at) => at > end && !work.has(part) && piece.shown.has(part) && part.kind === 'text');
    const live = i === runs.length - 1 && segment === last && message.state === 'streaming' && !asking && !after;
    let folded = false;
    const partAt = (part) => {
      if (!work.has(part)) return piece.shown.has(part) ? partHtml(part, view) : '';
      if (folded) return '';
      folded = true;
      return workHtml(workKey + (i ? '.' + i : ''), [...work], message, view, {
        live, whole: all.length === 1 && runs.length === 1,
        usage: i === lastWork && segment === foot && !laterInTurn(message, view),
      });
    };
    return run.map((part) => partAt(part));
  };
  return html`<article class="so-msg" data-ds-key="${key}" data-role="assistant" data-state="${message.state}">${
    runs.map(runHtml)
  }${working ? liveHtml(message, view.chat) : ''}${
    copyable || facts.length ? html`<div class="so-msg__foot">${
      copyable ? html`<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm so-msg__copy" type="button" data-action="copy-answer" data-message="${message.id}" aria-label="Copy the answer" data-tip="Copy">${raw(icon('copy', 18))}</button><button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm so-msg__speak" type="button" data-action="speak-answer" data-message="${message.id}" aria-label="Read the answer out loud" data-tip="Read aloud (again to stop)">${faces(raw(icon('volume', 18)), '')}</button>` : ''
    }${infoButton(facts, 'Usage of this answer')}</div>` : ''
  }</article>`;
}

/* --------------------------------------------------------------- the lines */

// What a notice says when the event brings no words of its own, by its code
// (AGENT-HOST.md §2 and §5: the host's, every adapter's rebuild, the
// adapters' own). A code nobody wrote words for is said in general terms,
// the code itself behind the "i".
const NOTICE_WORDS = {
  resumed: 'Resumed after a restart.',
  compacted: 'The conversation was compacted.',
  conversation_lost: 'The agent could not resume the conversation. It starts fresh; the history here is kept.',
  answer_as_message: 'The answer went to the agent as a message.',
  rebuilt: 'The history was rebuilt from the agent’s own record.',
  history_unavailable: 'The agent’s own record of this conversation could not be read.',
  api_retry: 'The agent’s service did not answer; it tries again.',
  retrying: 'The agent’s service did not answer; it tries again.',
  retry: 'The agent’s service did not answer; it tries again.',
  plan_mode: 'Plan mode changed.',
  review_started: 'A review started.',
  codex_reasoning_dropped: 'The agent’s earlier reasoning was left behind to go on with another account.',
  codex_handoff: 'The conversation went on in a new thread, with the transcript handed over.',
  auto_continued: 'Continued after the limit renewed.',
  auto_retried: 'Tried again after the turn failed.',
  scheduled_start: 'Sent at the time it was scheduled for.',
  elicitation_declined: 'A request of a tool was declined.',
  question_declined: 'A question the agent asked its own way was declined.',
  question_rejected: 'A question the agent asked its own way was declined.',
  permission_allowed: 'A permission the agent asked for was allowed.',
  reverted: 'The conversation was rewound.',
  unreverted: 'The rewind was undone.',
  forked: 'The conversation was forked.',
  agent: 'The agent’s mode changed.',
  mcp_servers: 'Not every MCP server of this folder could be given to the agent.',
  skills: 'Not every skill of this chat could be given to the agent.',
};

// The glyph a line between messages leads with, by its notice code.
const NOTICE_GLYPH = {
  compacted: 'archive', resumed: 'history', rebuilt: 'history', conversation_lost: 'alert', history_unavailable: 'alert',
  mcp_servers: 'alert', skills: 'alert', toast: 'alert', chat_message: 'chat', test_results: 'checkCircle', warning: 'alert', deprecation: 'alert', goal: 'flag', hook: 'wrench',
  self_started: 'sync', api_retry: 'sync', retrying: 'sync', retry: 'sync',
};

/**
 * renewsIn is a reset moment as "2 h 10 min", from now, each number held to
 * its unit by a no-break space.
 */
export function renewsIn(resetsAt, now = Date.now()) {
  const ms = Number(resetsAt) * 1000 - now;
  if (!(ms > 0)) return '';
  const minutes = Math.ceil(ms / 60000);
  if (minutes < 60) return minutes + '\u00a0min';
  const h = Math.floor(minutes / 60);
  const m = minutes % 60;
  return h + '\u00a0h' + (m ? ' ' + m + '\u00a0min' : '');
}

/** lineHtml is one line between messages. */
export function lineHtml(entry, view) {
  const l = entry.line;
  const key = entry.key;
  switch (l.kind) {
    case 'post':
      // A recurring task's update for the person alone: the task's line,
      // as one that came as a message to the agent is (peerMessage), with
      // a word that the agent was not woken for it.
      return html`<article class="so-msg" data-ds-key="${key}" data-role="peer" data-from="task" data-quiet data-state="delivered">${taskCard({
        key: key + ':card', sender: l.sender || {}, text: l.text, view, fold: 'peer:' + key, quiet: true,
      })}</article>`;
    case 'notice': {
      const words = l.text || NOTICE_WORDS[l.code] || 'A notice from the agent.';
      return html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key}" data-kind="notice" data-code="${l.code}">${raw(icon(NOTICE_GLYPH[l.code] || 'info', 16))}<span class="so-line__text">${words}</span>${
        !l.text && !NOTICE_WORDS[l.code] && l.code ? infoButton(['code ' + l.code], 'Notice details') : ''
      }</div>`;
    }
    case 'command': {
      // The journal has the command, and the agent refused it after: the
      // line says it did not run, to the browser that sent it. Refused, it
      // carries a chip and two buttons and is a row of its own rather than
      // a divider (.so-line--row: no hairlines, and on a phone it wraps).
      const refused = view.failedItem(l.clientId);
      return html`<div class="${refused ? 'so-line so-line--row' : 'ds-divider ds-divider--label so-line'}" data-ds-key="${key}" data-kind="command"${refused ? html` data-state="failed"` : ''}>${raw(icon('chevronRight', 16))}<span class="so-line__text so-line__command">${l.text}</span>${
        refused ? html`<span class="ds-status ds-tone-error" data-chip="failed">${raw(icon('alertCircle', 16))}<span>Not run</span></span>${infoButton([refused.error], 'Why it did not run')}<button class="ds-btn ds-btn--quiet ds-btn--icon ds-sm" type="button" data-action="outbox-drop" data-id="${refused.id}" aria-label="Dismiss" data-tip="Dismiss">${raw(icon('close', 18))}</button>` : ''
      }</div>`;
    }
    case 'account': {
      // The journal names accounts by id; the line says what they are
      // called now.
      const from = view.accountLabel ? view.accountLabel(l.from) : '';
      const to = view.accountLabel ? view.accountLabel(l.to) : '';
      const words = from ? 'Switched from ' + from + ' to ' + (to || 'another account') : 'Now on ' + (to || 'another account');
      // Behind the "i": why, who the new account is signed in as, what the
      // agent set aside for it, and that its first reply builds the cache
      // again (research/08).
      const about = [l.reason, ...(view.accountWho ? view.accountWho(l.to) : []), l.hint,
        l.from ? 'The next reply may take longer: the new account starts without the cached conversation.' : ''];
      return html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key}" data-kind="account" data-from="${l.from}" data-to="${l.to}">${raw(icon('user', 16))}<span class="so-line__text">${words}</span>${infoButton(about, 'About the switch')}</div>`;
    }
    case 'model': {
      // Only a change is a line: the same model by its name (an alias and
      // its full id read the same) at the same effort says nothing. The
      // chat's first event is measured against what it was started on.
      const before = l.was ? { model: l.was, effort: l.wasEffort || '' } : (view.started ? view.started() : null);
      const sameModel = !!before && !!before.model && view.modelLabel(before.model) === view.modelLabel(l.model);
      // A chat started on its CLI's default effort is not changed by the
      // CLI naming it.
      const sameEffort = l.was ? (l.wasEffort || '') === (l.effort || '') : (!before || !before.effort || before.effort === l.effort);
      if (sameModel && sameEffort) return '';
      return html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key}" data-kind="model">${raw(icon('cpu', 16))}<span class="so-line__text">${'Model: ' + view.modelLabel(l.model) + (l.effort ? ' · ' + view.effortLabel(l.effort) : '')}</span></div>`;
    }
    case 'error':
      return html`<div class="ds-alert ds-tone-error so-line-alert" data-ds-key="${key}" data-kind="error" role="alert">${raw(icon('alertCircle', 20))}<span class="ds-alert__text">${l.text || 'Something went wrong.'}</span>${infoButton([l.code ? 'code ' + l.code : ''], 'Error details')}</div>`;
    case 'turn': {
      if (l.outcome === 'limited') {
        const renew = view.renewal(l.turn);
        // Under the newest limit, the accounts the chat could go on with, in
        // a menu (chatview chooseAccount): one choice switches and has the
        // turn carried on there.
        const offer = view.continueWith ? view.continueWith(entry) : false;
        // The words and the buttons stack in the alert's text column, each
        // on a line of its own.
        // Under the newest limit, whether the chat goes on by itself then.
        const goesOn = !!renew && !!view.autoContinue && view.autoContinue() && (!view.lastLimit || view.lastLimit(entry));
        return html`<div class="ds-alert ds-tone-warning so-line-alert" data-ds-key="${key}" data-kind="limit" role="status">${raw(icon('clock', 20))}<span class="ds-alert__text so-line-alert__stack"><span>${'Limit reached' + (renew ? ' — renews in ' + renew : '') + (goesOn ? '. The chat goes on by itself then.' : '')}</span>${
          offer ? html`<span class="so-line-alert__actions"><button class="ds-btn ds-sm" type="button" data-action="continue-with" aria-haspopup="menu" aria-expanded="false" data-tip="Go on with another account">${raw(icon('user', 16))}<span>Continue with…</span>${raw(icon('chevronDown', 16))}</button></span>` : ''
        }</span>${infoButton([l.text, ...silentTurnFacts(l.turn, view)], 'About the limit')}</div>`;
      }
      if (l.outcome === 'failed') {
        // An agent that died mid-turn is said in plain words; how it died
        // (the CLI's exit, a signal) is the "i"'s (agenthost cliExited).
        const died = /^The agent exited during the turn: ([\s\S]+)$/.exec(String(l.text || ''));
        // Socrates tried it again by itself (server retry.go): the alert
        // says so, and the retry's Continue is not shown (socratesMessage).
        const words = died
          ? (l.retried ? 'The agent stopped during the turn. Socrates started it again by itself.' : 'The agent stopped during the turn. The next message starts it again.')
          : 'The turn failed.' + (l.text ? ' ' + l.text : '') + (l.retried ? ' Socrates tried again by itself.' : '');
        // Google refusing the account until it is verified there: the page
        // it named, under the words.
        const verify = view.verifyAt ? view.verifyAt(l) : '';
        const text = verify
          ? html`<span class="ds-alert__text so-line-alert__stack"><span>${words}</span><span class="so-line-alert__actions"><a class="ds-btn ds-sm" href="${verify}" target="_blank" rel="noopener noreferrer" data-action="verify">${raw(icon('external', 16))}<span>Verify at Google</span></a></span></span>`
          : html`<span class="ds-alert__text">${words}</span>`;
        return html`<div class="ds-alert ds-tone-error so-line-alert" data-ds-key="${key}" data-kind="failed" role="alert">${raw(icon('alertCircle', 20))}${text}${infoButton([died ? died[1] : '', l.code ? 'code ' + l.code : '', ...silentTurnFacts(l.turn, view)], 'Error details')}</div>`;
      }
      return html`<div class="ds-divider ds-divider--label so-line" data-ds-key="${key}" data-kind="interrupted">${raw(icon('ban', 16))}<span class="so-line__text">Interrupted</span>${infoButton(silentTurnFacts(l.turn, view), 'Usage of this answer')}</div>`;
    }
    default:
      return '';
  }
}
