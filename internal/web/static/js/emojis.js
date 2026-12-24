// The emoji known to the server, Unicode and custom, and the picker that hangs from a button or a message.
import { h } from './lib/dom.js';
import { keys } from './lib/keys.js';
import api from './lib/api.js';
import { store } from './store.js';
import { emoji } from './channels.js';

const RECENT_KEY = 'mb:emoji', RECENTS = 24, MATCHES = 160, GAP = 6, MARGIN = 8;
// Blocks in the order people look for them: faces, gestures, the rest by code point.
const ORDER = [[0x1F600, 0x1F64F], [0x1F910, 0x1F9FF], [0x1F440, 0x1F4AF], [0x2600, 0x27BF], [0x1F300, 0x1F43F], [0x1F680, 0x1F6FF]];
let loading = null;

export function load() {
  if (!loading) loading = api.get('/emoji').then(list => list.filter(e => !/_skin_tone$/.test(e.name))).catch(e => { loading = null; throw e; });
  return loading;
}
const recent = () => { try { return JSON.parse(localStorage.getItem(RECENT_KEY)) || []; } catch (e) { return []; } };
export function used(name) { localStorage.setItem(RECENT_KEY, JSON.stringify([name, ...recent().filter(n => n !== name)].slice(0, RECENTS))); }
export const glyphOf = async name => { const e = (await load()).find(x => x.name === name); return e ? e.glyph || '' : ''; };

const rank = e => { const c = e.glyph.codePointAt(0), i = ORDER.findIndex(([a, b]) => c >= a && c <= b); return (i < 0 ? ORDER.length : i) * 0x200000 + c; };
// search ranks a name that starts with q above one that holds it.
export function search(list, q) {
  const s = q.toLowerCase().replace(/^:|:$/g, ''), score = n => (n === s ? 3 : n.startsWith(s) ? 2 : n.includes('_' + s) ? 1.5 : n.includes(s) ? 1 : 0);
  return list.map(e => [score(e.name), e]).filter(([v]) => v).sort((a, b) => b[0] - a[0] || a[1].name.length - b[1].name.length).map(([, e]) => e);
}
// The whole grid once per page: custom ones first, then Unicode, one name per glyph.
let grid = null;
function ordered(list) {
  if (grid) return grid;
  const seen = new Set();
  const unicode = list.filter(e => e.glyph).sort((a, b) => rank(a) - rank(b) || a.name.length - b.name.length).filter(e => !seen.has(e.glyph) && seen.add(e.glyph));
  grid = [...list.filter(e => !e.glyph), ...unicode];
  return grid;
}

// pickEmoji resolves to a name, or null. at is the element it opens by.
export function pickEmoji(at) {
  return new Promise(resolve => {
    let shown = [], sel = 0, all = [];
    const input = h('input.input', { type: 'search', placeholder: 'Search emoji', 'aria-label': 'Search emoji', autocomplete: 'off', spellcheck: false, oninput: () => { sel = 0; draw(); } });
    const cells = h('div.em-grid', { role: 'listbox' }), name = h('div.em-name');
    const box = h('div.em-pop', { role: 'dialog', 'aria-label': 'Emoji' }, input, cells, name);
    const returnTo = document.activeElement;
    let done = false;
    const finish = v => {
      if (done) return;
      done = true;
      k.dispose();
      document.removeEventListener('pointerdown', outside, true);
      box.remove();
      if (v) used(v);
      if (returnTo && returnTo.isConnected) returnTo.focus({ preventScroll: true });
      resolve(v);
    };
    const outside = e => { if (!box.contains(e.target)) finish(null); };
    const mark = () => {
      [...cells.querySelectorAll('button')].forEach((b, i) => b.classList.toggle('sel', i === sel));
      const b = cells.querySelector('.sel');
      if (b) b.scrollIntoView({ block: 'nearest' });
      name.textContent = shown[sel] ? ':' + shown[sel].name + ':' : 'No emoji matches';
    };
    const cell = (e, i) => h('button', { type: 'button', role: 'option', tabindex: -1, onclick: () => finish(e.name), onpointermove: () => { if (sel !== i) { sel = i; mark(); } } }, emoji(e.name, e.glyph));
    const draw = () => {
      const q = input.value.trim(), byName = new Map(all.map(e => [e.name, e]));
      const first = [...new Set([...recent(), ...(store.settings.reactions || [])])].map(n => byName.get(n)).filter(Boolean);
      shown = q ? search(all, q).slice(0, MATCHES) : [...first, ...ordered(all)];
      const nodes = shown.map(cell);
      if (!q) nodes.splice(first.length, 0, h('hr'));
      cells.replaceChildren(...nodes);
      mark();
    };
    const columns = () => { const b = cells.querySelectorAll('button'); if (b.length < 2) return 1; const top = b[0].offsetTop; const n = [...b].findIndex(x => x.offsetTop !== top); return n < 1 ? b.length : n; };
    const move = d => { if (shown.length) { sel = Math.max(0, Math.min(shown.length - 1, sel + d)); mark(); } };
    const k = keys.scope('emoji', { modal: true, layer: 4 }), opt = { input: true, hidden: true };
    k.bind('Escape', () => finish(null), '', opt).bind('Enter', () => shown[sel] && finish(shown[sel].name), '', opt);
    k.bind(['ArrowRight', 'Tab'], () => move(1), '', opt).bind(['ArrowLeft', 'shift+Tab'], () => move(-1), '', opt).bind(['ArrowDown', 'ctrl+n'], () => move(columns()), '', opt).bind(['ArrowUp', 'ctrl+p'], () => move(-columns()), '', opt);
    document.body.append(box);
    place(box, at);
    document.addEventListener('pointerdown', outside, true);
    input.focus();
    cells.replaceChildren(h('div.empty', 'Loading…'));
    load().then(l => { all = l; if (!done) draw(); }, e => { cells.replaceChildren(h('div.empty', e.message)); });
  });
}
// place puts a popup by an element, on the side with room.
export function place(box, at) {
  const r = at && at.isConnected ? at.getBoundingClientRect() : { left: innerWidth / 2, right: innerWidth / 2, top: innerHeight / 2, bottom: innerHeight / 2 };
  const b = box.getBoundingClientRect(), below = r.bottom + GAP + b.height < innerHeight;
  box.style.left = Math.max(MARGIN, Math.min(r.right - b.width, innerWidth - b.width - MARGIN)) + 'px';
  box.style.top = Math.max(MARGIN, Math.min(below ? r.bottom + GAP : r.top - b.height - GAP, innerHeight - b.height - MARGIN)) + 'px';
}
