// What stands beside what. A stage is an arrangement of panels (internal/layouts keeps them): one with a `conversation`
// holds what hangs under that conversation, any other is a layout. The rule: a thing opened beside a conversation (a
// thread, a ticket, a file) hangs under it; a second conversation beside it makes it a layout. A layout without a name
// that has one conversation left hangs under that one again.
//
// Nothing here draws. Every change goes through change(), which saves it, keeps it for undo and emits 'stages'.
import api from './lib/api.js';
import bus from './lib/bus.js';
import { onLeave } from './lib/dom.js';

const SAVE_MS = 300, UNDOS = 10;
const ME = Math.random().toString(36).slice(2);

export const keyOf = p => p.kind + ':' + p.id;
export const isConversation = p => p.kind === 'channel';
export const conversation = id => ({ kind: 'channel', id });
const under = id => 'under:' + id;

// ---- trees: a node is {panel} or {a, b, down, ratio}. They are never changed in place.
export function panelsIn(n) { return !n ? [] : n.panel ? [n.panel] : [...panelsIn(n.a), ...panelsIn(n.b)]; }
const keysIn = n => panelsIn(n).map(keyOf);
const isLeaf = (n, key) => !!n && !!n.panel && keyOf(n.panel) === key;

export function without(n, key) {
  if (!n || n.panel) return isLeaf(n, key) ? null : n;
  const a = without(n.a, key), b = without(n.b, key);
  return a && b ? { ...n, a, b } : a || b;
}
// placeOf is where a panel stands: beside which others, for insert to put it back.
export function placeOf(n, key) {
  if (!n || n.panel) return null;
  if (isLeaf(n.a, key)) return { beside: keysIn(n.b), down: !!n.down, before: true, ratio: n.ratio };
  if (isLeaf(n.b, key)) return { beside: keysIn(n.a), down: !!n.down, before: false, ratio: n.ratio };
  return placeOf(n.a, key) || placeOf(n.b, key);
}
// insert splits the smallest part that holds every panel of `beside`; ratio is what the first side gets.
export function insert(n, panel, { beside = [], down = false, before = false, ratio = 0.5 } = {}) {
  if (!n) return { panel };
  const there = beside.filter(k => keysIn(n).includes(k));
  const go = x => {
    const side = !x.panel && ['a', 'b'].find(s => { const keys = keysIn(x[s]); return there.every(k => keys.includes(k)); });
    if (there.length && side) return { ...x, [side]: go(x[side]) };
    return before ? { a: { panel }, b: x, down, ratio } : { a: x, b: { panel }, down, ratio };
  };
  return go(n);
}
// tile puts panels in halves, beside and under each other by turns.
export function tile(panels, down = false) {
  if (panels.length === 1) return { panel: panels[0] };
  const half = Math.ceil(panels.length / 2);
  return { a: tile(panels.slice(0, half), !down), b: tile(panels.slice(half), !down), down, ratio: half / panels.length };
}
// at and withAt read and replace the node at a path: '' is the root, 'ab' the b of its a.
export const at = (n, path) => [...path].reduce((x, side) => x && x[side], n);
export const withAt = (n, path, fn) => (path ? { ...n, [path[0]]: withAt(n[path[0]], path.slice(1), fn) } : fn(n));
export function pathOf(n, key, path = '') {
  if (!n) return null;
  if (n.panel) return isLeaf(n, key) ? path : null;
  return pathOf(n.a, key, path + 'a') ?? pathOf(n.b, key, path + 'b');
}

// ---- stages
let stages = {};
const undos = [];
const dirty = new Set();
let timer = 0;

export const allPanels = s => [...panelsIn(s && s.tree), ...((s && s.strip) || []).map(t => t.panel)];
export const conversationsOf = s => allPanels(s).filter(isConversation).sort((a, b) => (a.at || 0) - (b.at || 0));
export const thingsOf = s => allPanels(s).filter(p => !isConversation(p)).sort((a, b) => (a.at || 0) - (b.at || 0));
const has = (s, key) => allPanels(s).some(p => keyOf(p) === key);
const alone = id => ({ id: under(id), conversation: id, tree: { panel: conversation(id) }, strip: [] });
const stamp = p => ({ ...p, at: p.at || Date.now() });

// Draft collects the changes of one action.
class Draft {
  constructor() { this.changed = {}; }
  get(id) { return id in this.changed ? this.changed[id] : stages[id]; }
  // desk is the stage under a conversation, a bare one when nothing hangs there.
  desk(id) { return this.get(under(id)) || alone(id); }
  put(s) {
    if (!s.tree && s.strip.length) { const [first, ...rest] = s.strip; s = { ...s, tree: { panel: first.panel }, strip: rest }; }
    const isBare = !s.tree || (s.conversation && allPanels(s).every(p => keyOf(p) === 'channel:' + s.conversation));
    this.changed[s.id] = isBare ? null : s;
    return s;
  }
  drop(id) { this.changed[id] = null; }
  // settle folds a layout that is none any more; it answers the stage that shows its panels now.
  settle(s) {
    const rooms = conversationsOf(s);
    if (s.conversation || s.name || rooms.length !== 1 || !allPanels(s).length) return this.put(s);
    this.drop(s.id);
    return this.merge(s, rooms[0].id);
  }
  // merge hangs a stage's panels under a conversation; what was there already joins minimised.
  merge(s, id) {
    const old = this.desk(id), keys = allPanels(s).map(keyOf);
    const joining = allPanels(old).filter(p => !keys.includes(keyOf(p))).map(panel => ({ panel }));
    return this.put({ ...s, id: under(id), conversation: id, name: '', at: 0, strip: [...(s.strip || []), ...joining] });
  }
}

// change runs fn on a draft and stores the result. With a label it can be undone; `url` is the page to go back to then.
function change(label, fn, url = location.pathname) {
  const d = new Draft(), out = fn(d), ids = Object.keys(d.changed).filter(id => d.changed[id] !== (stages[id] || null));
  if (label && ids.length) {
    undos.push({ label, url, before: Object.fromEntries(ids.map(id => [id, stages[id] || null])) });
    if (undos.length > UNDOS) undos.shift();
  }
  store(Object.fromEntries(ids.map(id => [id, d.changed[id]])));
  return out;
}
function store(changes) {
  if (!Object.keys(changes).length) return;
  for (const [id, s] of Object.entries(changes)) { if (s) stages[id] = s; else delete stages[id]; dirty.add(id); }
  clearTimeout(timer);
  timer = setTimeout(save, SAVE_MS);
  bus.emit('stages');
}
function save() {
  clearTimeout(timer);
  if (!dirty.size) return;
  const ids = [...dirty];
  dirty.clear();
  send(ids);
}
// send stores stages. One the server refuses must not keep the others from being saved, now or later.
async function send(ids) {
  try {
    await api.put('/layouts', { from: ME, stages: Object.fromEntries(ids.map(id => [id, stages[id] || null])) }, { keepalive: true });
  } catch (e) {
    if (e.status !== 400) { console.error('save the layouts', e); for (const id of ids) dirty.add(id); }
    else if (ids.length > 1) for (const id of ids) await send([id]);
    else bus.emit('layout-refused', e.message);
  }
}

export const layouts = {
  init(saved) {
    stages = saved || {};
    onLeave(save);
    bus.on('session', s => layouts.reload(s.layouts));
    bus.on('layouts', d => {
      if (d.from === ME) return;
      for (const [id, s] of Object.entries(d.stages)) { if (dirty.has(id)) continue; if (s) stages[id] = s; else delete stages[id]; }
      bus.emit('stages');
    });
  },
  // reload takes over what the server has after a gap, except what was changed here meanwhile.
  reload(saved) {
    const mine = Object.fromEntries([...dirty].map(id => [id, stages[id]]));
    stages = { ...(saved || {}), ...mine };
    for (const id of dirty) if (!mine[id]) delete stages[id];
    bus.emit('stages');
  },
  get: id => stages[id],
  all: () => Object.values(stages).filter(s => !s.conversation).sort((a, b) => (a.at || 0) - (b.at || 0)),
  // desk is what shows for a conversation. A conversation that was closed there comes back in front.
  desk(id) {
    const s = stages[under(id)] || alone(id), key = 'channel:' + id;
    if (has(s, key)) return s;
    return change('', d => d.put({ ...s, tree: insert(s.tree, conversation(id), { beside: keysIn(s.tree), before: true }) }));
  },
  things: id => (stages[under(id)] ? thingsOf(stages[under(id)]) : []),
  layoutsWith: id => layouts.all().filter(s => has(s, 'channel:' + id)),
  has,

  // Each of these answers the stage that shows the panels after it, which can be another one than before.
  add(s, panel, place) {
    const p = stamp(panel);
    return change('Open ' + (p.title || 'a panel') + ' beside it', d => {
      const next = { ...s, tree: insert(s.tree, p, place) };
      if (!s.conversation || !isConversation(p)) return d.put(next);
      d.drop(s.id);
      return d.put({ ...next, id: 'l' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6), conversation: '', name: '', at: Date.now() });
    });
  },
  remove(s, key) {
    return change('Close a panel', d => {
      const next = { ...s, tree: without(s.tree, key), strip: (s.strip || []).filter(t => keyOf(t.panel) !== key) };
      const isLast = !allPanels(next).length;
      if (isLast) { d.drop(s.id); return null; }
      return d.settle(next);
    });
  },
  keepOnly(s, key) {
    return change('Close the rest', d => {
      const p = allPanels(s).find(x => keyOf(x) === key);
      if (!s.conversation && isConversation(p) && !s.name) { d.drop(s.id); return d.desk(p.id); }
      return d.settle({ ...s, tree: { panel: p }, strip: [] });
    });
  },
  minimize(s, key) {
    const place = placeOf(s.tree, key), panel = panelsIn(s.tree).find(p => keyOf(p) === key);
    if (!place) return s;
    return change('Minimise a panel', d => d.put({ ...s, tree: without(s.tree, key), strip: [...(s.strip || []), { panel, ...place }] }));
  },
  restore(s, key) {
    const tab = (s.strip || []).find(t => keyOf(t.panel) === key);
    if (!tab) return s;
    const place = tab.beside && tab.beside.length ? tab : { beside: keysIn(s.tree) };
    return change('Bring a panel back', d => d.put({ ...s, tree: insert(s.tree, tab.panel, { ...place, ratio: place.ratio || 0.5 }), strip: s.strip.filter(t => t !== tab) }));
  },
  move(s, key, place) {
    const panel = allPanels(s).find(p => keyOf(p) === key);
    if (!panel || (place.beside.length === 1 && place.beside[0] === key)) return s;
    return change('Move a panel', d => d.put({ ...s, tree: insert(without(s.tree, key), panel, place), strip: (s.strip || []).filter(t => t.panel !== panel) }));
  },
  // turn puts the two sides of the split a panel is in under each other, or beside each other again.
  turn(s, key) {
    const path = pathOf(s.tree, key);
    if (!path) return s;
    return change('Turn a split', d => d.put({ ...s, tree: withAt(s.tree, path.slice(0, -1), n => ({ ...n, down: !n.down })) }));
  },
  resize(s, path, ratio) { return change('', d => d.put({ ...s, tree: withAt(s.tree, path, n => ({ ...n, ratio })) })); },
  // send moves a panel to another stage, or opens one there when `from` is null. Conversations go to layouts only.
  send(from, panel, to) {
    return change('Move a panel', d => {
      const key = keyOf(panel);
      let left = null;
      if (from) left = allPanels(from).length > 1 ? d.settle({ ...from, tree: without(from.tree, key), strip: (from.strip || []).filter(t => keyOf(t.panel) !== key) }) : (d.drop(from.id), null);
      const target = (to.conversation ? d.desk(to.conversation) : d.get(to.id)) || to;
      if (!has(target, key)) d.put({ ...target, tree: insert(target.tree, stamp(panel), { beside: keysIn(target.tree) }) });
      return left;
    });
  },
  make(ids, name = '') {
    const now = Date.now(), panels = ids.map((id, i) => ({ ...conversation(id), at: now + i }));
    return change('New layout', d => d.put({ id: 'l' + now.toString(36), name, at: now, tree: tile(panels), strip: [] }));
  },
  // keep turns what hangs under a conversation into a layout with a name.
  keep(id, name) {
    const s = layouts.desk(id), now = Date.now();
    return change('Keep as a layout', d => { d.drop(s.id); return d.put({ ...s, id: 'l' + now.toString(36), conversation: '', name, at: now }); });
  },
  rename(s, name) { return change('Rename a layout', d => d.settle({ ...s, name })); },
  close(s) { change('Close a layout', d => d.drop(s.id)); },
  // clear closes what hangs under a conversation.
  clear(id) { change('Close the rest', d => d.drop(under(id))); },
  // forget takes a channel that is gone out of every stage; that can't be undone.
  forget(id) {
    change('', d => {
      d.drop(under(id));
      for (const s of layouts.all()) {
        if (!has(s, 'channel:' + id)) continue;
        const next = { ...s, tree: without(s.tree, 'channel:' + id), strip: (s.strip || []).filter(t => keyOf(t.panel) !== 'channel:' + id) };
        if (allPanels(next).length) d.settle(next); else d.drop(s.id);
      }
    });
  },
  get lastChange() { return undos.length ? undos[undos.length - 1].label : ''; },
  // undo takes the last change back and answers the page it was made on.
  undo() {
    const u = undos.pop();
    if (!u) return '';
    store(u.before);
    return u.url;
  },
};
