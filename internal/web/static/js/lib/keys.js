// Keyboard manager. Scopes stack by layer (global 0, view 1, panel 2, modal 3, popup 4); the highest layer, then the
// newest scope wins, and a `modal` scope hides all below it. `covers` (a function) hides the view layer below a scope
// while it returns true: the side panel owns the keys while it has the focus.
//
//   const k = keys.scope('feed', { when });                       // k.dispose() when the view goes
//   k.act('open_thread', fn, {bar: 'thread'});          // the keys of a matterbox action, as the user's config sets them
//   k.bind(['j', 'ArrowDown'], fn, 'down');             // fixed keys
//
// Options: input (also fires inside fields, for keys that don't type), bar (label in the key bar), when, hidden, group.
import { h } from './dom.js';

export const MAC = /Mac|iPhone|iPad/.test((navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || '');
const LAYER = { global: 0, panel: 2, modal: 3, popup: 4 };
const NAMED = { enter: 'Enter', esc: 'Escape', space: 'Space', up: 'ArrowUp', down: 'ArrowDown', left: 'ArrowLeft', right: 'ArrowRight',
  tab: 'Tab', backspace: 'Backspace', delete: 'Delete', home: 'Home', end: 'End', pgup: 'PageUp', pgdown: 'PageDown' };
const GLYPHS = { ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→', Escape: 'esc', Enter: '⏎', Space: '␣', PageUp: 'pgup', PageDown: 'pgdn', Home: 'home', End: 'end' };

const plat = spec => spec.replace(/\bmod\+/g, MAC ? 'meta+' : 'ctrl+');

// fromConfig turns a key as the config spells it ("ctrl+shift+f", "pgdown") into the spelling keyOf gives.
export function fromConfig(spec) {
  const parts = spec.split('+');
  const last = spec.endsWith('+') ? '+' : parts[parts.length - 1];
  const mods = new Set(spec.endsWith('+') ? parts.slice(0, -2) : parts.slice(0, -1));
  let k = NAMED[last.toLowerCase()] || (/^f\d+$/.test(last) ? last.toUpperCase() : last);
  if (mods.has('shift')) k = k.length === 1 ? k.toUpperCase() : 'shift+' + k;
  return (mods.has('ctrl') ? 'ctrl+' : '') + (mods.has('alt') ? 'alt+' : '') + (mods.has('super') ? 'meta+' : '') + k;
}

const SPELLED = Object.fromEntries(Object.entries(NAMED).map(([name, key]) => [key, name]));
// toConfig is the way back: the spelling of keyOf as the config has it.
export function toConfig(spec) {
  const [, mods, last] = /^((?:(?:ctrl|alt|meta|shift)\+)*)(.+)$/.exec(spec), isUpper = mods && /^[A-Z]$/.test(last);
  return mods.replace('meta+', 'super+') + (isUpper ? 'shift+' : '') + (SPELLED[last] || (isUpper || /^F\d+$/.test(last) ? last.toLowerCase() : last));
}

const ALT_SIGNS = { Backslash: '\\', Minus: '-' };
export function keyOf(e) {
  let k = e.key === ' ' ? 'Space' : e.key;
  if (['Shift', 'Control', 'Alt', 'Meta'].includes(k)) return '';
  // Alt makes another sign on a mac (alt+d is ∂, alt+u waits for a letter): the physical key says what was meant. A letter
  // is what it is: on azerty and qwertz it has another place.
  if (e.altKey && (k === 'Dead' || k.length === 1 && !/[a-z\d]/i.test(k)) && /^(Key[A-Z]|Digit\d)$/.test(e.code)) k = e.code.slice(-1);
  if (k === 'Dead') return '';
  if (k.length === 1 && /[a-z]/i.test(k)) k = e.shiftKey ? k.toUpperCase() : k.toLowerCase();
  if (e.altKey && !e.shiftKey && k.length === 1 && ALT_SIGNS[e.code]) k = ALT_SIGNS[e.code];
  if (k.length > 1 && e.shiftKey && k !== 'Space') k = 'shift+' + k;
  return (e.ctrlKey ? 'ctrl+' : '') + (e.altKey ? 'alt+' : '') + (e.metaKey ? 'meta+' : '') + k;
}

// isMod: ⌘ held on a mac, ctrl elsewhere.
export const isMod = e => (MAC ? e.metaKey : e.ctrlKey);

const scopes = [], listeners = new Set();
let actions = new Map(), seq = 0, single = true;

const isPlain = k => k.length === 1 || k === 'Space';
const inField = t => !!t && (t.tagName === 'INPUT' && !['checkbox', 'radio', 'color', 'range', 'button', 'file'].includes(t.type) || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
const notify = () => { for (const fn of listeners) fn(); };
const byRank = () => [...scopes].sort((a, b) => b.layer - a.layer || b.seq - a.seq);

function visible() {
  const out = [], sorted = byRank(), cover = sorted.find(s => s.covers && s.covers());
  for (const s of sorted) {
    if (cover && s.layer > 0 && s.layer < cover.layer || s.when && !s.when()) continue;
    out.push(s);
    if (s.modal) break;
  }
  return out;
}

function scope(name, { modal = false, layer, covers, when } = {}) {
  const s = { name, modal, covers, when, layer: layer ?? LAYER[modal ? 'modal' : name] ?? 1, seq: ++seq, binds: [] };
  s.bind = (spec, fn, desc = '', opts = {}) => {
    s.binds.push({ ...opts, fn, desc, group: opts.group || name, scope: s, specs: [].concat(spec).map(plat) });
    notify();
    return s;
  };
  s.act = (id, fn, opts = {}) => {
    const a = actions.get(id);
    if (!a) { console.error('no such action', id); return s; }
    return s.bind(opts.only ? a.specs.filter(opts.only) : a.specs, fn, opts.desc || a.desc, { ...opts, id });
  };
  s.dispose = () => { const i = scopes.indexOf(s); if (i >= 0) scopes.splice(i, 1); notify(); };
  scopes.push(s);
  notify();
  return s;
}

function find(k, field) {
  for (const s of visible()) for (const b of s.binds) {
    if (!b.specs.includes(k)) continue;
    if (field && (!b.input || isPlain(k))) continue;
    if (!field && !single && k.length === 1) continue;
    if (b.when && !b.when()) continue;
    return b;
  }
  return null;
}

document.addEventListener('keydown', e => {
  if (e.isComposing) return;
  const k = keyOf(e);
  if (!k) return;
  // Tab walks the bars and the settings as usual; only the other pages give it a meaning.
  if (k.endsWith('Tab') && e.target.closest && e.target.closest('#top, #viewbar, .modal, #panel header, .pane-head, .st-frame')) { if (!scopes.some(s => s.layer > 2)) return; }
  const b = find(k, inField(e.target));
  if (!b) return;
  // Enter and space on a focused button or link press it.
  if ((k === 'Enter' || k === 'Space') && !b.scope.modal && b.scope.layer < 4 && e.target.closest && e.target.closest('button, a[href], summary') && !b.input) return;
  e.preventDefault();
  e.stopPropagation();
  b.fn(e);
}, true);

// WebKitGTK leaves undo in a field to the program around it, and not every program does it.
const ua = navigator.userAgent, isWebKitGTK = /AppleWebKit/.test(ua) && /Linux/.test(ua) && !/Chrome|Android/.test(ua);
if (isWebKitGTK) document.addEventListener('keydown', e => {
  const what = { 'ctrl+z': 'undo', 'ctrl+Z': 'redo', 'ctrl+y': 'redo' }[keyOf(e)];
  if (!what || e.defaultPrevented || !inField(e.target)) return;
  e.preventDefault();
  document.execCommand(what);
});

export const keys = {
  scope,
  onChange: fn => { listeners.add(fn); return () => listeners.delete(fn); },
  // configure takes the session's actions: [{id, desc, keys, changed}].
  // Binds that are there already follow.
  configure: list => {
    actions = new Map(list.map(a => [a.id, { ...a, specs: (a.keys || []).map(fromConfig) }]));
    for (const s of scopes) for (const b of s.binds) if (b.id && actions.has(b.id)) b.specs = actions.get(b.id).specs.filter(b.only || (() => true)).map(plat);
    notify();
  },
  setSingle: on => { single = on; notify(); },
  actions: () => [...actions.values()],
  // is reports whether a key event is one of an action's keys; first is its first key, for hints.
  is: (id, e) => !!actions.get(id) && actions.get(id).specs.includes(keyOf(e)),
  first: id => (actions.get(id) && actions.get(id).specs[0]) || '',
  // The binds a user can press now, the highest scope first: [{group, spec, specs, desc, bar, rank, run}]; rank 2 is global.
  active() {
    const out = [], seen = new Set();
    for (const s of visible()) for (const b of s.binds) {
      const spec = b.specs[0];
      if (b.hidden || !b.desc || !spec || seen.has(spec) || (b.when && !b.when())) continue;
      seen.add(spec);
      out.push({ group: b.group, spec, specs: b.specs, desc: b.desc, bar: typeof b.bar === 'function' ? b.bar() : b.bar, rank: s.layer ? 0 : 2, run: () => b.fn(new KeyboardEvent('keydown', { key: spec })) });
    }
    return out;
  },
};

// kbd is a key as shown: "ctrl+K" → "⌃⇧K".
export function kbd(spec) {
  const m = /^((?:(?:ctrl|alt|meta|shift)\+)*)(.+)$/.exec(plat(spec));
  const last = m[2], upper = m[1] && last.length === 1 && /[A-Z]/.test(last);
  return m[1].replace('ctrl+', '⌃').replace('alt+', MAC ? '⌥' : 'alt ').replace('meta+', '⌘').replace('shift+', '⇧') + (upper ? '⇧' : '') + (GLYPHS[last] || (m[1] && last.length === 1 ? last.toUpperCase() : last));
}
// keyHint is a button's shortcut, drawn in the button.
export const keyHint = spec => h('kbd.btn-key', { 'aria-hidden': 'true' }, kbd(spec));
export default keys;
