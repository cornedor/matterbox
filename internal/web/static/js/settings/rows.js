// The rows of the settings: a name, what it does, and a control. A row is {name, desc, section, render(), change?(d), reset?()};
// `change` steps to the next or previous value with the keys. The makers below are for a setting in config.yaml.
import { h } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import { app } from '../ctx.js';
import { config } from './config.js';

// keepFocus runs a draw of el and puts the focus back on the control in its place.
const CONTROLS = 'input, select, textarea, button, a[href]';
export function keepFocus(el, draw) {
  const at = el.contains(document.activeElement) ? document.activeElement : null, nth = at ? [...el.querySelectorAll(CONTROLS)].indexOf(at) : -1;
  draw();
  const next = nth >= 0 && (at.isConnected ? at : el.querySelectorAll(CONTROLS)[nth]);
  if (next) next.focus({ preventScroll: true });
}

export const cycle = (list, cur, d) => list[(Math.max(0, list.indexOf(cur)) + d + list.length) % list.length];

// segments is a choice drawn as buttons next to each other: options are [value, label].
export const segments = (name, options, cur, set) => h('div.seg', { role: 'radiogroup', 'aria-label': name }, options.map(([v, label]) =>
  h('button' + (v === cur ? '.on' : ''), { type: 'button', role: 'radio', 'aria-checked': String(v === cur), onclick: () => set(v) }, label)));
export const toggle = (name, isOn, set) => h('button.st-switch' + (isOn ? '.on' : ''), { type: 'button', role: 'switch', 'aria-checked': String(isOn), 'aria-label': name, onclick: () => set(!isOn) }, h('i'));

// chipList edits a list of words. Enter or a comma adds one; suggest(q) gives [{value, label, detail}] to pick from.
export function chipList({ name, values, placeholder = '', suggest, clean = x => x.trim(), mono = false, onChange }) {
  const input = h('input', { type: 'text', placeholder, 'aria-label': name, spellcheck: false, autocomplete: 'off' });
  const chips = h('span.chips-in'), box = h('div.input.chips' + (mono ? '.mono' : ''), { onmousedown: e => { if (e.target !== input) { e.preventDefault(); input.focus(); } } }, chips, input);
  const list = suggest && h('div.chips-list', { role: 'listbox', hidden: true, onmousedown: e => e.preventDefault() });
  let all = [...values], rows = [], sel = -1, turn = 0;
  const put = next => { all = next; paint(); onChange(all); };
  // What is picked goes in as it is: a channel's name can have a comma in it.
  function add(text, isPicked) {
    const more = (isPicked ? [text] : text.split(',').map(clean)).filter(v => v && !all.includes(v));
    input.value = '';
    hide();
    if (more.length) put([...all, ...more]);
  }
  function paint() { chips.replaceChildren(...all.map(v => h('span.chip', v, h('button', { type: 'button', tabindex: -1, 'aria-label': 'Remove ' + v, onclick: () => put(all.filter(x => x !== v)) }, icon('x'))))); }
  function hide() { turn++; if (list) list.hidden = true; rows = []; sel = -1; }
  async function look() {
    if (!suggest) return;
    const mine = ++turn, found = await Promise.resolve(suggest(input.value.trim())).catch(() => []);
    if (mine !== turn || document.activeElement !== input) return;
    rows = found.filter(r => !all.includes(r.value)).slice(0, 7);
    sel = input.value.trim() && rows.length ? 0 : -1;
    list.hidden = !rows.length;
    list.replaceChildren(...rows.map((r, i) => h('div' + (i === sel ? '.sel' : ''), { role: 'option', onclick: () => add(r.value, true) }, r.label || r.value, r.detail && h('small', r.detail))));
  }
  const mark = () => [...list.children].forEach((el, i) => el.classList.toggle('sel', i === sel));
  input.oninput = look;
  input.onfocus = look;
  input.onblur = () => { if (input.value.trim()) add(input.value); else hide(); };
  input.onkeydown = e => {
    if ((e.key === 'ArrowDown' || e.key === 'ArrowUp') && rows.length) { e.preventDefault(); sel = (sel + (e.key === 'ArrowDown' ? 1 : -1) + rows.length) % rows.length; mark(); }
    else if (e.key === 'Enter' || e.key === ',') { e.preventDefault(); if (sel >= 0 && e.key === 'Enter') add(rows[sel].value, true); else add(input.value); look(); }
    else if (e.key === 'Escape' && rows.length) { e.stopPropagation(); hide(); }
    else if (e.key === 'Backspace' && !input.value && all.length) put(all.slice(0, -1));
  };
  paint();
  return h('div.chips-box', box, list);
}

// put saves settings; what the server refuses is told and not kept. One goes after the other, and a function gets the
// value as it is by then: leaving a field saves, and the click that left it can save as well.
let queue = Promise.resolve(true);
export function put(values) {
  queue = queue.then(async () => {
    const now = Object.fromEntries(Object.entries(values).map(([path, v]) => [path, typeof v === 'function' ? v(config.get(path)) : v]));
    try { await config.save(now); return true; } catch (e) { app.ui.errToast(e); return false; }
  });
  return queue;
}

// settings makes the rows of config.yaml; redraw(path) draws one again.
export function settingRows(redraw) {
  const save = async (path, v) => { await put({ [path]: v }); redraw(path); };
  const row = (path, name, desc, section, more) => ({ path, name, desc, section, isChanged: () => config.isChanged(path), reset: () => save(path, null), ...more });
  const value = (path, fallback) => config.get(path) ?? config.usual(path) ?? fallback;
  return {
    save,
    onOff: (path, name, desc, section, fallback = true) => row(path, name, desc, section, {
      change: () => save(path, !value(path, fallback)), render: () => toggle(name, !!value(path, fallback), v => save(path, v)),
    }),
    choice: (path, name, desc, section, options) => row(path, name, desc, section, {
      change: d => save(path, cycle(options.map(([v]) => v), value(path), d)), render: () => segments(name, options, value(path), v => save(path, v)),
    }),
    select: (path, name, desc, section, options) => row(path, name, desc, section, {
      change: d => save(path, cycle(options.map(([v]) => v), value(path), d)),
      render: () => h('select.input.st-select', { 'aria-label': name, onchange: e => save(path, e.target.value) }, options.map(([v, label]) => h('option', { value: v, selected: v === value(path) }, label))),
    }),
    // number has a unit behind it, and a word for zero when that means something else.
    number: (path, name, desc, section, { min = 0, step = 1, unit = '', zero = '' } = {}) => {
      const set = v => { if (v >= min) save(path, v); };
      return row(path, name, desc, section, {
        change: d => set((value(path, 0) || 0) + d * step),
        render: () => h('span.st-val', h('input.input.st-number', { type: 'number', min, step: 'any', value: value(path, 0), 'aria-label': name, onchange: e => { const v = Number(e.target.value); if (e.target.value === '' || !(v >= min)) redraw(path); else save(path, v); } }),
          h('span.st-unit', value(path, 0) === 0 && zero ? zero : unit)),
      });
    },
    text: (path, name, desc, section, { placeholder = '', area = 0, mono = false } = {}) => {
      const props = { spellcheck: !!area && !mono, autocomplete: 'off', placeholder, 'aria-label': name, value: value(path, ''), onchange: e => save(path, e.target.value) };
      return row(path, name, desc, section, { wide: !!area, change: () => {}, render: () => (area ? h('textarea.input.st-area', { rows: area, ...props }) : h('input.input.st-text' + (mono ? '.mono' : ''), { type: 'text', ...props })) });
    },
    list: (path, name, desc, section, opts = {}) => row(path, name, desc, section, { wide: true, render: () => chipList({ name, values: value(path, []) || [], onChange: v => save(path, v), ...opts }) }),
  };
}
