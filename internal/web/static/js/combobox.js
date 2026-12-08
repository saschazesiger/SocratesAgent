// A searchable list for picking a model or a working directory, and a closed
// one for picking a profile (dropdown).
//
// The model catalogue has several hundred entries, so a plain <select> is
// unusable and a datalist gives no control over what is shown. This is the
// Z-Dash combobox: type to filter, arrow keys to move, enter to take
// the highlighted entry, escape to go back to what was there before. DS opens,
// places and closes the list (DS.overlay), so it is never cut off by the
// dialog or sheet it sits in and follows its field while anything moves; this
// file filters and chooses.
//
// The microphone beside a field is the caller's (keyboard.js dictated()).

import { el } from './api.js';
import { guard } from './keyboard.js';
import { DS, html, icon, iconEl, morph, raw } from './ui.js';

let comboCount = 0;

// The most a list shows at once; a filter finds the rest.
const LIST_MAX = 200;

// keepFocus leaves the focus where it is through a press on part (a list,
// a chevron), so the field's blur only ever means "somewhere else". Both
// events: a press that sends mouse events without pointer events first -
// WebDriver's tap in iOS Safari, which the device tests use - would
// otherwise move the focus on mousedown, and the blur would close the list
// before its click chose anything.
function keepFocus(part) {
  for (const type of ['pointerdown', 'mousedown']) part.addEventListener(type, (event) => event.preventDefault());
}

/**
 * combobox builds the control.
 *
 * options.value        current value
 * options.onChange     called with the new value
 * options.items        () => [{value, label, hint, group, tag}]
 * options.placeholder  shown while empty
 * options.strict       only a listed entry is a value; what is typed filters
 *                      the list and nothing else. A model catalogue is open -
 *                      a model the CLI has not reported still saves - but a
 *                      working directory is not: the server keeps a list of
 *                      the places a session may work, and a typed half-path is
 *                      not one of them.
 * options.display      how a value reads in the field: a model by its name, an
 *                      id the list does not have by a readable part of it.
 *                      Without it the value is its own label. An open field
 *                      edits what it holds: while it has the focus, a value
 *                      that is not on the list is shown as it is, so what is
 *                      typed runs on from the value and not from its label.
 * options.emptyText    what the list says when nothing matches.
 * options.clear        { value, label }: the field is clearable (DS's
 *                      .ds-combo__clear, an X before the arrow) back to
 *                      `value` - the repositories' No repository -, shown
 *                      while the field holds anything else; `label` names
 *                      it ("Clear the repository").
 *
 * An item may carry an `icon` (a glyph's name, ui.js icon()), drawn before
 * its name: the folders among the repositories.
 *
 * An item may carry a `section`: while nothing is typed, the entries are
 * drawn under a heading per section, in the order they come (DS's
 * .ds-combo__group) - the repositories used last above all the others. A
 * filter ranks across them, without headings.
 *
 * With nothing to list at all - a program that could not list its models -
 * the field is a plain one: no arrow, and no list that only says nothing
 * matches. items() is asked again whenever the field is opened or given a
 * value, and by refresh() when the caller knows the list changed.
 *
 * Returns { node, input, setValue(value, notify), value(), isOpen(), focus(), refresh() }.
 */
export function combobox(options = {}) {
  const {
    value = '',
    onChange = () => {},
    items = () => [],
    placeholder = '',
    strict = false,
    display = null,
    emptyText = 'No model matches',
    clear = null,
  } = options;

  // shown is the text the field wears for a value. listed says whether a
  // value is on the list; text is what the field says now: while it has the
  // focus, a value off the list is itself, so typing edits the value rather
  // than the part of it the display shows.
  const shown = (one) => (display ? display(one ?? '') : (one ?? ''));
  const listed = (one) => (items() || []).some((item) => item.value === one);
  const text = () => (display && !strict && document.activeElement === input && !listed(current)
    ? current : shown(current));

  const id = 'combo' + (++comboCount);
  let current = value ?? '';
  let filtered = [];
  let total = 0;
  let active = -1;
  // What the list was last filtered by: the headings are for the whole list.
  let query = '';

  const input = el('input', {
    class: 'ds-input ds-combo__input',
    type: 'text',
    value: shown(current),
    placeholder,
    spellcheck: 'false',
    autocomplete: 'off',
    role: 'combobox',
    'aria-expanded': 'false',
    'aria-autocomplete': 'list',
    'aria-controls': id + '-list',
  });
  const toggle = el('button', {
    class: 'ds-combo__toggle', type: 'button', tabindex: '-1', 'aria-label': 'Show all', 'data-tip': 'Show all',
  }, iconEl('chevronDown', 20));
  const list = el('ul', { class: 'ds-combo__list', id: id + '-list', role: 'listbox' });
  const status = el('p', { class: 'ds-combo__status', role: 'status' });
  const popup = el('div', { class: 'ds-combo__popup', hidden: true }, list, status);
  const node = el('div', { class: 'ds-combo' }, input, toggle, popup);
  // The X that takes the field back to its empty choice: before the arrow,
  // hidden while there is nothing to clear (DS keeps its room only while it
  // shows).
  const clearButton = clear ? el('button', {
    class: 'ds-combo__clear', type: 'button', 'aria-label': clear.label, 'data-tip': clear.label, hidden: true,
  }, iconEl('close', 20)) : null;
  if (clearButton) {
    input.after(clearButton);
    keepFocus(clearButton);
    clearButton.addEventListener('click', () => {
      close();
      setValue(clear.value);
    });
  }
  const showClear = () => {
    if (clearButton) clearButton.hidden = (current ?? '') === (clear.value ?? '');
  };
  // The keyboard switch mutes the field like every other one (keyboard.js).
  guard(input);

  // An option's id stays the same for its value across renders, so
  // aria-activedescendant and DS's keyed patching both follow the entry
  // rather than its place in the list.
  const optionIds = new Map();
  const optionId = (one) => {
    if (!optionIds.has(one)) optionIds.set(one, id + '-' + optionIds.size);
    return optionIds.get(one);
  };

  const isOpen = () => input.getAttribute('aria-expanded') === 'true';

  // refresh takes the arrow out while there is nothing to list - DS keeps
  // no room for a toggle that is not there - (and closes a list that has
  // emptied), and answers whether there is anything.
  function refresh() {
    const none = !(items() || []).length;
    if (none) toggle.remove();
    else if (!toggle.isConnected) (clearButton || input).after(toggle);
    showClear();
    if (none && isOpen()) close();
    return !none;
  }

  function setValue(next, notify = true) {
    current = next ?? '';
    input.value = text();
    refresh();
    if (notify) onChange(current);
  }

  // matches ranks entries: an id that starts with the query beats a name
  // that does, which beats one that merely contains it, so typing "claude"
  // puts the Claude models on top. Every word has to be somewhere in the
  // id, the name, the group or the hint: "openrouter free", "gpt 1M".
  function matches(query) {
    const all = items() || [];
    total = all.length;
    const q = query.trim().toLowerCase();
    if (!q) return all.slice(0, LIST_MAX);
    const words = q.split(/\s+/);
    const scored = [];
    for (const item of all) {
      const haystack = [item.value, item.label, item.group, item.hint, item.tag].join(' ').toLowerCase();
      if (!words.every((word) => haystack.includes(word))) continue;
      const value = (item.value || '').toLowerCase();
      const name = (item.label || '').toLowerCase();
      let score = 4;
      if (value === q || name === q) score = 0;
      else if (value.startsWith(q) || value.split('/').pop().startsWith(q)) score = 1;
      else if (name.startsWith(q)) score = 2;
      else if (name.includes(q)) score = 3;
      scored.push({ item, score });
    }
    scored.sort((a, b) => a.score - b.score);
    return scored.slice(0, LIST_MAX).map((entry) => entry.item);
  }

  // render draws the filtered entries. The group an entry belongs to is said
  // in its meta line ("Anthropic · 200k"), after what marks it out
  // ("Favourite"): DS has no group heading in a listbox, and an uppercase
  // eyebrow is not its style.
  function render() {
    // Nothing matches: the list hides and the popup stays with its status line.
    list.hidden = !filtered.length;
    const rows = filtered.map((item, index) => {
      const meta = [item.tag, item.group, item.hint].filter(Boolean).join(' · ');
      const glyph = item.icon ? raw(icon(item.icon, 16, 'so-combo__icon')) : '';
      return html`<li class="ds-combo__option" id="${optionId(item.value)}" role="option" data-value="${item.value}" data-ds-key="${item.value}" aria-selected="${item.value === current ? 'true' : 'false'}"${index === active ? html` data-active` : ''}><span class="ds-combo__name">${glyph}${item.label || item.value}</span>${meta ? html`<span class="ds-combo__meta">${meta}</span>` : ''}</li>`;
    });
    // The options stay in the order of `filtered` inside their groups, so
    // the keyboard's place (an index into it) is the same either way.
    const sections = [];
    if (!query.trim() && filtered.some((item) => item.section)) {
      filtered.forEach((item, index) => {
        const name = item.section || '';
        const last = sections[sections.length - 1];
        if (last && last.name === name) last.rows.push(rows[index]);
        else sections.push({ name, rows: [rows[index]] });
      });
    }
    morph(list, sections.length
      ? sections.map((one, at) => html`<ul class="ds-combo__group" role="group" aria-labelledby="${id}-group-${at}" data-ds-key="${'group:' + one.name}"><li class="ds-combo__heading" id="${id}-group-${at}" role="presentation">${one.name}</li>${one.rows}</ul>`).join('')
      : rows.join(''));
    status.textContent = filtered.length
      ? filtered.length + ' of ' + total
      : emptyText;
    markActive(true);
  }

  // markActive moves the keyboard's place without drawing the list again.
  function markActive(scroll) {
    const nodes = list.querySelectorAll('.ds-combo__option');
    nodes.forEach((option, i) => option.toggleAttribute('data-active', i === active));
    if (active >= 0 && active < nodes.length) {
      input.setAttribute('aria-activedescendant', nodes[active].id);
      if (scroll) nodes[active].scrollIntoView({ block: 'nearest' });
    } else {
      input.removeAttribute('aria-activedescendant');
    }
  }

  function open(typed) {
    if (!refresh()) return;
    query = typed ?? '';
    filtered = matches(query);
    // Start on the entry that is already chosen, so enter is a no-op.
    active = filtered.findIndex((item) => item.value === current);
    // In a strict field what is typed only finds: the best match is the
    // one Enter takes.
    if (strict && active < 0 && query.trim() && filtered.length) active = 0;
    render();
    if (!isOpen()) DS.overlay.open(popup, { opener: input });
  }

  function close() {
    // A strict field shows the entry it is on, never the half-typed filter
    // that was used to find one; a field with a display shows its value's
    // name again once it is left.
    if (strict || display) input.value = text();
    input.removeAttribute('aria-activedescendant');
    if (isOpen()) DS.overlay.close(popup);
  }

  function choose(index) {
    const item = filtered[index];
    if (!item) return;
    setValue(item.value);
    close();
  }

  input.addEventListener('focus', () => {
    // In a strict field the text is a label, so typing has to replace it
    // rather than run on from the end of it.
    if (strict) input.select();
    else if (display) input.value = text();
    open('');
  });
  // A click in the field that already has the focus - after a choice, say -
  // opens the list again; the first click's focus has opened it already.
  input.addEventListener('click', () => {
    if (isOpen()) return;
    if (strict) input.select();
    open('');
  });
  input.addEventListener('input', () => {
    if (!strict) {
      // The typed text is the value straight away, so a model that is not in
      // the catalogue still saves.
      current = input.value;
      onChange(current);
    }
    open(input.value);
  });

  input.addEventListener('keydown', (event) => {
    switch (event.key) {
      case 'ArrowDown':
        event.preventDefault();
        if (!isOpen()) return open(input.value);
        active = Math.min(active + 1, filtered.length - 1);
        markActive(true);
        break;
      case 'ArrowUp':
        event.preventDefault();
        if (!isOpen()) return open(input.value);
        active = Math.max(active - 1, 0);
        markActive(true);
        break;
      case 'Home':
        if (!isOpen()) return;
        event.preventDefault();
        active = 0;
        markActive(true);
        break;
      case 'End':
        if (!isOpen()) return;
        event.preventDefault();
        active = filtered.length - 1;
        markActive(true);
        break;
      case 'Enter':
        if (!isOpen()) return;
        event.preventDefault();
        if (active >= 0) choose(active);
        else close();
        break;
      case 'Escape':
        if (!isOpen()) return;
        // The Escape is the list's: the sheet around it stays open, and the
        // field goes back to what it was before the typing.
        event.preventDefault();
        input.value = text();
        close();
        break;
      case 'Tab':
        close();
        break;
    }
  });

  // A press on an option chooses on click, so the field must keep the focus
  // through the pointerdown; blur therefore only ever means "somewhere else".
  input.addEventListener('blur', () => close());

  // One listener for every option, ever: the list is patched in place, and an
  // option kept by the patch keeps the listeners it had.
  // The chevron too: a press on it that took the focus would close the list
  // on blur only for the click to open it again.
  for (const part of [list, toggle]) keepFocus(part);
  list.addEventListener('click', (event) => {
    const option = event.target.closest('.ds-combo__option');
    if (!option) return;
    choose(filtered.findIndex((item) => item.value === option.dataset.value));
  });
  list.addEventListener('pointermove', (event) => {
    const option = event.target.closest('.ds-combo__option');
    if (!option) return;
    const index = filtered.findIndex((item) => item.value === option.dataset.value);
    if (index !== active) {
      active = index;
      markActive(false);
    }
  });

  toggle.addEventListener('click', () => {
    if (isOpen()) {
      close();
      return;
    }
    input.focus();
    if (!isOpen()) open('');
  });

  refresh();

  return {
    node,
    input,
    setValue,
    value: () => current,
    isOpen,
    focus: () => input.focus(),
    refresh,
  };
}


/**
 * dropdown builds a closed choice that is not typed into: the DS combobox
 * with a button for its field, so the list is opened, placed and closed like
 * every other one (DS.overlay), and entries that say more than a name. It is
 * for a short list whose entries carry what the choice is made by - a profile
 * and how much of its account is left - where a row of buttons runs out of
 * width after three and a search box has nothing to search.
 *
 * options.value        current value
 * options.onChange     called with the new value when one is picked
 * options.items        () => [{value, ...}]
 * options.renderItem   (item, chosen) => html`` markup, the inside of an
 *                      entry in the open list (.ds-combo__name and
 *                      .ds-combo__meta, and whatever else it needs)
 * options.renderValue  (item) => html`` markup, what the closed field shows:
 *                      a .ds-combo__value and, when it has one, a
 *                      .ds-combo__meta; the entry's label when left out
 * options.label        the field's accessible name
 * options.id           the field's id, for a <label for>
 *
 * Returns { node, button, setValue(value, notify), value(), refresh(), isOpen(), focus() }.
 */
export function dropdown(options = {}) {
  const {
    value = '',
    onChange = () => {},
    items = () => [],
    renderItem = (item) => html`<span class="ds-combo__name">${item.label || item.value}</span>`,
    renderValue = (item) => html`<span class="ds-combo__value">${item.label || item.value}</span>`,
    label = '',
    id: fieldId = '',
  } = options;

  const id = 'combo' + (++comboCount);
  let current = value ?? '';
  let all = [];
  let active = -1;

  // DS's select-only combobox: the field is a button that holds the value
  // and its meta (.ds-combo__value, .ds-combo__meta) in one row.
  const button = el('button', {
    class: 'ds-input ds-combo__input so-drop__field', type: 'button', id: fieldId || null,
    role: 'combobox', 'aria-haspopup': 'listbox', 'aria-expanded': 'false', 'aria-controls': id + '-list',
    'aria-label': label || null,
  });
  const toggle = el('button', {
    class: 'ds-combo__toggle', type: 'button', tabindex: '-1', 'aria-label': 'Show all', 'data-tip': 'Show all',
  }, iconEl('chevronDown', 20));
  const list = el('ul', { class: 'ds-combo__list', id: id + '-list', role: 'listbox', 'aria-label': label || null });
  const popup = el('div', { class: 'ds-combo__popup', hidden: true }, list);
  const node = el('div', { class: 'ds-combo ds-combo--select so-drop' }, button, toggle, popup);

  const isOpen = () => button.getAttribute('aria-expanded') === 'true';
  const chosenItem = () => (items() || []).find((item) => item.value === current) || null;
  // An option's id is its place in the list, which is drawn whole on every
  // opening.
  const optionId = (index) => id + '-opt-' + index;

  function drawFace() {
    const item = chosenItem();
    morph(button, item ? renderValue(item) : '');
  }

  function setValue(next, notify = true) {
    current = next ?? '';
    drawFace();
    if (notify) onChange(current);
  }

  function render() {
    morph(list, all.map((item, index) => {
      const chosen = item.value === current;
      return html`<li class="ds-combo__option" id="${optionId(index)}" role="option" data-value="${item.value}" data-ds-key="${item.value}" aria-selected="${chosen ? 'true' : 'false'}"${index === active ? html` data-active` : ''}>${renderItem(item, chosen)}</li>`;
    }).join(''));
    markActive(true);
  }

  function markActive(scroll) {
    const nodes = list.querySelectorAll('.ds-combo__option');
    nodes.forEach((option, i) => option.toggleAttribute('data-active', i === active));
    if (active >= 0 && active < nodes.length) {
      button.setAttribute('aria-activedescendant', nodes[active].id);
      if (scroll) nodes[active].scrollIntoView({ block: 'nearest' });
    } else {
      button.removeAttribute('aria-activedescendant');
    }
  }

  function open() {
    all = items() || [];
    active = all.findIndex((item) => item.value === current);
    render();
    if (!isOpen()) DS.overlay.open(popup, { opener: button });
  }

  function close() {
    button.removeAttribute('aria-activedescendant');
    if (isOpen()) DS.overlay.close(popup);
  }

  function choose(index) {
    const item = all[index];
    if (!item) return;
    close();
    setValue(item.value);
  }

  button.addEventListener('click', () => {
    if (isOpen()) close();
    else open();
  });

  button.addEventListener('keydown', (event) => {
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowUp': {
        event.preventDefault();
        if (!isOpen()) return open();
        const step = event.key === 'ArrowDown' ? 1 : -1;
        active = Math.max(0, Math.min(all.length - 1, active + step));
        markActive(true);
        break;
      }
      case 'Home':
      case 'End':
        if (!isOpen()) return;
        event.preventDefault();
        active = event.key === 'Home' ? 0 : all.length - 1;
        markActive(true);
        break;
      case 'Enter':
      case ' ':
        if (!isOpen()) return;
        event.preventDefault();
        if (active >= 0) choose(active);
        else close();
        break;
      case 'Escape':
        if (!isOpen()) return;
        // The Escape is the list's: the sheet around it stays open.
        event.preventDefault();
        close();
        break;
      case 'Tab':
        close();
        break;
    }
  });

  // The field keeps the focus through a press on the list or the chevron, so
  // blur only ever means "somewhere else".
  button.addEventListener('blur', () => close());
  for (const part of [list, toggle]) keepFocus(part);
  toggle.addEventListener('click', () => {
    button.focus();
    if (isOpen()) close();
    else open();
  });
  list.addEventListener('click', (event) => {
    const option = event.target.closest('.ds-combo__option');
    if (!option) return;
    choose(all.findIndex((item) => item.value === option.dataset.value));
  });
  list.addEventListener('pointermove', (event) => {
    const option = event.target.closest('.ds-combo__option');
    if (!option) return;
    const index = all.findIndex((item) => item.value === option.dataset.value);
    if (index !== active) {
      active = index;
      markActive(false);
    }
  });

  drawFace();
  return {
    node,
    button,
    setValue,
    value: () => current,
    refresh: drawFace,
    isOpen,
    focus: () => button.focus(),
  };
}
