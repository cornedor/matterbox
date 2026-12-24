// The side panel: one of a thread, the channel's info, a person, a Jira issue, a merge request… A kind registers a
// function that builds it: panel.register('info', params => ({title, el, actions, focus, dispose, key})). Opening one from
// another keeps a way back.
import { h, $ } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { prefs } from './store.js';
import bus from './lib/bus.js';

const MIN_W = 320, STEP = 40;
const kinds = new Map();
let current = null, back = [], scope = null;

const host = () => $('#panel');
export const hasFocus = () => !!current && host().contains(document.activeElement);

function dispose() {
  if (!current) return;
  if (scope) scope.dispose();
  scope = null;
  if (current.view.dispose) current.view.dispose();
  current = null;
}

function show(kind, params) {
  dispose();
  const el = host();
  scope = keys.scope('panel', { covers: hasFocus });
  const view = kinds.get(kind)({ ...params, scope });
  current = { kind, params, view };
  scope.act('close_thread', () => panel.close(), { desc: 'close the panel', group: 'Panel', when: hasFocus });
  scope.bind(['ctrl+ArrowLeft'], () => resize(STEP), 'wider', { group: 'Panel', when: hasFocus, hidden: true });
  const head = h('header.pn-head',
    back.length > 0 && h('button.btn.ghost.sq', { title: 'Back', 'aria-label': 'Back', onclick: () => panel.back() }, icon('arrow-left')),
    h('div.pn-title', view.title), h('span.spacer'), view.actions,
    h('button.btn.ghost.sq', { title: 'Close (' + kbd(keys.first('close_thread')) + ')', 'aria-label': 'Close', onclick: () => panel.close() }, icon('x')));
  el.replaceChildren(h('div.pn-grip', { onpointerdown: drag, title: 'Drag to resize' }), head, view.el);
  el.hidden = false;
  document.body.classList.add('has-panel');
  bus.emit('panel', { kind, params });
}

function resize(d) { setWidth(host().getBoundingClientRect().width + d); }
function setWidth(px) {
  const w = Math.round(Math.max(MIN_W, Math.min(px, window.innerWidth * 0.75)));
  host().style.setProperty('--panel-w', w + 'px');
  prefs.set('panel.w', w);
}
function drag(e) {
  e.preventDefault();
  const grip = e.currentTarget, from = e.clientX, width = host().getBoundingClientRect().width;
  grip.setPointerCapture(e.pointerId);
  const move = x => setWidth(width + from - x.clientX);
  grip.addEventListener('pointermove', move);
  grip.addEventListener('pointerup', () => grip.removeEventListener('pointermove', move), { once: true });
}

export const panel = {
  register: (kind, build) => kinds.set(kind, build),
  get kind() { return current ? current.kind : ''; },
  get params() { return current ? current.params : null; },
  get view() { return current ? current.view : null; },
  hasFocus,
  init() {
    const w = Number(prefs.get('panel.w'));
    if (w) host().style.setProperty('--panel-w', w + 'px');
  },
  // open shows a panel; focus moves into it unless focus is false. With stack the one shown now is a step back.
  open(kind, params = {}, { focus = true, stack = false } = {}) {
    if (current && stack) back.push({ kind: current.kind, params: current.params }); else back = [];
    show(kind, params);
    if (focus) panel.focus();
  },
  back() {
    const p = back.pop();
    if (!p) { panel.close(); return; }
    show(p.kind, p.params);
    panel.focus();
  },
  focus() { if (current && current.view.focus) current.view.focus(); },
  close() {
    if (!current) return;
    if (back.length) { panel.back(); return; }
    panel.drop();
    bus.emit('panel:closed');
  },
  // drop closes without a word, for a page that has no panel.
  drop() {
    back = [];
    dispose();
    host().hidden = true;
    host().replaceChildren();
    document.body.classList.remove('has-panel');
    bus.emit('panel', null);
  },
};
