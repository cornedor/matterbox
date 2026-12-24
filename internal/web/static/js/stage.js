// The stage draws an arrangement of layouts.js: its panels side by side, with dividers to drag, a header to move a panel by
// and a strip for the minimised ones. A panel's element stays where it is in the page and only gets another place on screen,
// so a video plays on and a half-typed message stays when the arrangement changes. On a phone the panels are tabs.
import { h, $, frame } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { ctxMenu } from './lib/ctxmenu.js';
import bus from './lib/bus.js';
import api from './lib/api.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { channelIcon, channelTitle, channelURL, isDirect, personAvatar } from './channels.js';
import { mountChannel } from './view_channel.js';
import { FILE_ICONS } from './preview.js';
import { layouts, keyOf, panelsIn, allPanels, conversationsOf, thingsOf, isConversation, conversation, at, pathOf } from './layouts.js';
import { startDrag } from './drag.js';

const GAP = 1, GRAB = 9, MIN_W = 240, MIN_H = 140, SPLIT_W = 720, STEP = 0.05, FOCUS_KEY = 'mb:focus';
export const PHONE = matchMedia('(max-width: 700px)');
const ICONS = { thread: 'message-circle', jira: 'ticket', change: 'git-pull-request' };
export const layoutURL = id => '/l/' + encodeURIComponent(id);
export const stageURL = s => (s.conversation ? channelURL(s.conversation) : layoutURL(s.id));

// ---- names
export const panelIcon = p => (isConversation(p) ? channelIcon(store.channel(p.id) || {}) : icon(p.kind === 'file' ? FILE_ICONS[(p.data || {}).kind] || 'file' : ICONS[p.kind]));
export const panelTitle = p => (isConversation(p) ? shortName(p.id) : p.title || p.id);
const shortName = id => { const c = store.channel(id); return !c ? 'a channel' : isDirect(c) ? c.label : channelTitle(c); };
// stageName is a layout's own name, else that of its conversations in the order they joined.
export function stageName(s) {
  if (s.conversation) return channelTitle(store.channel(s.conversation));
  return s.name || conversationsOf(s).map(p => shortName(p.id)).join(' + ') || thingsOf(s).map(panelTitle).join(' + ') || 'Layout';
}
// restOf are the panels its name does not say.
export const restOf = s => (s.name ? [...conversationsOf(s), ...thingsOf(s)] : thingsOf(s));

const lastFocus = () => { try { return JSON.parse(localStorage.getItem(FOCUS_KEY)) || {}; } catch (e) { return {}; } };
function rememberFocus(id, key) {
  const all = lastFocus();
  delete all[id];
  localStorage.setItem(FOCUS_KEY, JSON.stringify(Object.fromEntries([...Object.entries(all), [id, key]].slice(-40))));
}

// mountStage shows a stage in host; `opts` ({post, reply, thread}) go to the conversation it opens with.
export function mountStage(stage, host, opts = {}) {
  let focused = '', zoomed = '', main = null, isGone = false;
  const panes = new Map(), field = h('div.st-field'), strip = h('div.st-strip', { role: 'tablist', 'aria-label': 'Minimised panels' }), lines = h('div.st-lines');
  const root = h('div.stage', field, strip);
  field.append(lines);
  host.replaceChildren(root);
  const k = keys.scope('stage', { layer: 2 });
  const all = () => allPanels(stage), shown = () => panelsIn(stage.tree);
  const isAlone = () => all().length < 2;

  // ---- one panel
  function build(p, extra = {}) {
    const key = keyOf(p), body = h('div.pane-body'), bar = h('div.pane-bar'), el = h('section.pane.pane-' + p.kind, { dataset: { key }, 'aria-label': panelTitle(p) });
    const pane = { key, panel: p, el, view: {}, isFocused: () => !isGone && focused === key };
    // A thing has the keys while it is the panel in use, unless the sidebar or the side panel has the focus.
    pane.hasFocus = () => pane.isFocused() && !app.panel.hasFocus() && !$('#side').contains(document.activeElement);
    const tool = (cls, name, title, run) => h('button.btn.ghost.sq.' + cls, { type: 'button', tabindex: -1, title, 'aria-label': title, onclick: e => { e.stopPropagation(); run(e); } }, icon(name));
    const head = h('header.pane-head', { ondblclick: e => { if (!e.target.closest('button, a, input')) zoom(key); }, oncontextmenu: e => { if (e.target.closest('a[href], input')) return; e.preventDefault(); ctxMenu(paneMenu(key), e.clientX, e.clientY); }, onpointerdown: e => grab(e, pane) },
      h('span.pane-grip', { title: 'Drag to move this panel' }, icon('grip-vertical')), bar,
      h('span.pane-tools',
        tool('pane-split', 'columns-2', 'Split to the right (' + kbd('alt+\\') + ')', () => splitWith(key, false)),
        tool('pane-split', 'rows-2', 'Split below (' + kbd('alt+-') + ')', () => splitWith(key, true)),
        tool('pane-more', 'ellipsis', 'Panel menu', e => { const r = e.currentTarget.getBoundingClientRect(); ctxMenu(paneMenu(key), r.left, r.bottom + 4); }),
        tool('pane-many', 'minus', 'Minimise (' + kbd('alt+m') + ')', () => minimize(key)),
        tool('pane-many', 'x', 'Close this panel (' + kbd('alt+x') + ')', () => close(key))));
    el.append(head, body);
    el.addEventListener('focusin', () => focus(key, false));
    el.addEventListener('pointerdown', () => focus(key, false), true);
    // Its size comes first: a transcript measures its messages as it is filled.
    setBox(el, arrange().rects.get(key));
    field.append(el);
    panes.set(key, pane);
    if (isConversation(p)) {
      pane.view = mountChannel({ id: p.id, ...extra }, body, bar, pane);
      if (!pane.view.transcript) bar.replaceChildren(h('div.pn-title', channelTitle(store.channel(p.id))));
    } else {
      // What moves here from the side panel is not in both: a thread has one list of messages.
      const side = app.panel.view;
      if (side && side.keep && keyOf(side.keep()) === key) app.panel.close(true);
      pane.scope = keys.scope('panel', { covers: pane.hasFocus });
      pane.view = app.panel.make(p.kind, { ...paramsOf(p), ...extra, scope: pane.scope, hasFocus: pane.hasFocus });
      bar.replaceChildren(h('div.pn-title', pane.view.title), h('span.spacer'), ...[].concat(pane.view.actions || []));
      body.append(pane.view.el);
    }
    return pane;
  }
  function drop(pane) {
    if (pane.view.dispose) pane.view.dispose();
    if (pane.scope) pane.scope.dispose();
    pane.el.remove();
    panes.delete(pane.key);
    if (main === pane) setMain(null);
  }
  // setMain is the conversation that commands, answers and dropped files go to: the one last used.
  function setMain(pane) {
    main = pane;
    Object.assign(app, { transcript: pane ? pane.view.transcript || null : null, composer: pane ? pane.view.composer || null : null });
    if (!pane || app.channel === pane.panel.id) return;
    app.channel = pane.panel.id;
    bus.emit('main');
  }

  // ---- drawing
  function boxes(n, box, out, splits, path = '') {
    if (n.panel) { out.set(keyOf(n.panel), box); return; }
    const side = n.down ? 'h' : 'w', room = box[side] - GAP, a = Math.round(room * n.ratio), pos = n.down ? 'y' : 'x';
    splits.push({ path, down: n.down, box, ratio: n.ratio, [pos]: box[pos] + a });
    boxes(n.a, { ...box, [side]: a }, out, splits, path + 'a');
    boxes(n.b, { ...box, [side]: room - a, [pos]: box[pos] + a + GAP }, out, splits, path + 'b');
  }
  // arrange gives every panel its box, and the splits between them.
  function arrange() {
    const all = { x: 0, y: 0, w: field.clientWidth, h: field.clientHeight }, rects = new Map(), splits = [];
    if (stage.tree) boxes(stage.tree, all, rects, splits);
    if (PHONE.matches) for (const key of rects.keys()) rects.set(key, all);
    return { all, rects, splits };
  }
  const setBox = (el, r) => { if (r) Object.assign(el.style, { left: r.x + 'px', top: r.y + 'px', width: r.w + 'px', height: r.h + 'px' }); };
  function place() {
    if (isGone || !root.isConnected) return;
    const isTabs = PHONE.matches, { all: whole, rects, splits } = arrange();
    const top = isTabs ? focused : zoomed;
    root.classList.toggle('alone', isAlone());
    root.classList.toggle('tabs', isTabs);
    for (const pane of panes.values()) {
      const r = top === pane.key ? whole : rects.get(pane.key), isShown = !!r && (!top || top === pane.key);
      pane.el.classList.toggle('away', !isShown);
      pane.el.classList.toggle('on', pane.key === focused);
      pane.el.classList.toggle('zoomed', zoomed === pane.key);
      setBox(pane.el, r);
    }
    lines.replaceChildren(...(top ? [] : splits.map(divider)));
    paintStrip(isTabs);
  }
  const later = frame(place);
  function divider(s) {
    const pos = s.down ? { left: s.box.x + 'px', width: s.box.w + 'px', top: s.y - GRAB / 2 + 'px', height: GRAB + 'px' } : { top: s.box.y + 'px', height: s.box.h + 'px', left: s.x - GRAB / 2 + 'px', width: GRAB + 'px' };
    return h('div.st-line' + (s.down ? '.down' : ''), { style: pos, onpointerdown: e => dragLine(e, s), ondblclick: () => { stage = layouts.resize(stage, s.path, 0.5); } });
  }
  const clamp = (ratio, s) => { const room = s.down ? s.box.h : s.box.w, min = Math.min(0.45, (s.down ? MIN_H : MIN_W) / room); return Math.max(min, Math.min(1 - min, ratio)); };
  function dragLine(e, s) {
    if (e.button) return;
    e.preventDefault();
    const r = field.getBoundingClientRect();
    document.body.classList.add('sizing', s.down ? 'sizing-down' : 'sizing-side');
    const move = m => {
      const pos = s.down ? m.clientY - r.top - s.box.y : m.clientX - r.left - s.box.x;
      stage = layouts.resize(stage, s.path, clamp(pos / (s.down ? s.box.h : s.box.w), s));
    };
    const stop = () => { document.body.classList.remove('sizing', 'sizing-down', 'sizing-side'); window.removeEventListener('pointermove', move); window.removeEventListener('pointerup', stop); window.removeEventListener('pointercancel', stop); };
    window.addEventListener('pointermove', move);
    window.addEventListener('pointerup', stop);
    window.addEventListener('pointercancel', stop);
  }
  function paintStrip(isTabs) {
    const tabs = isTabs ? (isAlone() ? [] : all()) : (stage.strip || []).map(t => t.panel);
    strip.hidden = !tabs.length;
    strip.replaceChildren(...tabs.map(p => {
      const c = isConversation(p) && store.channel(p.id), person = c && c.partner && store.person(c.partner), n = c ? c.mentions || (c.muted ? 0 : c.unread) : 0, key = keyOf(p);
      return h('button.st-tab' + (key === focused ? '.on' : ''), { type: 'button', role: 'tab', 'aria-selected': String(key === focused), title: panelTitle(p), onclick: () => reveal(key), oncontextmenu: e => { e.preventDefault(); ctxMenu([{ label: 'Bring back', run: () => reveal(key) }, { label: 'Close', run: () => close(key) }], e.clientX, e.clientY); } },
        person ? personAvatar(person, 18) : panelIcon(p), h('span.st-tab-name', panelTitle(p)), n > 0 && h('span.nav-badge' + (c.mentions ? '.hot' : ''), String(n)));
    }));
  }

  // sync brings the page in line with the stage: panels that are gone leave, new ones are built.
  function sync(extra = {}) {
    const keep = new Set(all().map(keyOf));
    for (const pane of [...panes.values()]) if (!keep.has(pane.key)) drop(pane);
    for (const p of shown()) if (!panes.has(keyOf(p))) build(p, extra[keyOf(p)]);
    if (zoomed && !panes.has(zoomed)) zoomed = '';
    const visible = shown().map(keyOf);
    if (!visible.includes(focused)) { const next = visible.find(x => x === 'channel:' + stage.conversation) || visible[0]; focused = ''; if (next) focus(next, false); }
    if (!main) { const p = shown().find(isConversation); if (p) setMain(panes.get(keyOf(p))); }
    if (!main && stage.conversation) app.channel = stage.conversation;
    place();
  }

  // ---- the panel in use
  function focus(key, isMoving = true) {
    const pane = panes.get(key), before = panes.get(focused);
    if (!pane) return;
    if (focused !== key) {
      focused = key;
      if (zoomed && zoomed !== key) zoomed = '';
      if (isConversation(pane.panel)) setMain(pane);
      if (before && before.view.onAway) before.view.onAway();
      rememberFocus(stage.id, key);
      place();
      if (pane.view.onUse) pane.view.onUse();
      bus.emit('pane', key);
    }
    if (isMoving && pane.view.focus) pane.view.focus();
  }
  // reveal brings a panel up from the strip when it is there, and gives it the focus.
  function reveal(key, extra) {
    if ((stage.strip || []).some(t => keyOf(t.panel) === key)) show(layouts.restore(stage, key), { [key]: extra });
    focus(key);
  }
  const side = d => {
    const now = panes.get(focused), a = now && now.el.getBoundingClientRect(), mid = r => [r.left + r.width / 2, r.top + r.height / 2];
    if (!now) return '';
    const [x, y] = mid(a), fits = { left: r => r.right <= a.left + 2, right: r => r.left >= a.right - 2, up: r => r.bottom <= a.top + 2, down: r => r.top >= a.bottom - 2 }[d];
    const near = [...panes.values()].filter(p => p !== now && !p.el.classList.contains('away')).map(p => [p.key, p.el.getBoundingClientRect()]).filter(([, r]) => fits(r));
    return (near.sort(([, r], [, q]) => Math.hypot(mid(r)[0] - x, mid(r)[1] - y) - Math.hypot(mid(q)[0] - x, mid(q)[1] - y))[0] || [''])[0];
  };

  // ---- changes
  // show takes over what an action made of the stage; it can have become another one, with an address of its own.
  function show(next, extra) {
    if (!next) { app.go('/feed', { replace: true }); return; }
    const isOther = next.id !== stage.id, wasDesk = !!stage.conversation;
    stage = next;
    if (isOther) { rememberFocus(stage.id, focused); app.moveTo(stageURL(stage), { replace: !wasDesk }); }
    sync(extra);
  }
  function told(before, text) {
    if (!stage || stage.id === before) return;
    layoutToast(text, stage.conversation ? [] : [{ label: 'Name', run: () => renameLayout(stage) }]);
  }
  // add puts a panel beside the one in use, or at a place; one that is here already gets the focus.
  function add(p, to, extra = {}) {
    const key = keyOf(p), before = stage.id;
    if (layouts.has(stage, key)) {
      const wasBuilt = panes.has(key), at = extra.post || extra.focusPost;
      reveal(key, extra);
      const { transcript, tr } = panes.get(key).view;
      if (wasBuilt && at) (transcript || tr).show(at).catch(app.ui.errToast);
      return;
    }
    const el = (panes.get(focused) || {}).el, down = !!el && el.clientWidth < SPLIT_W && el.clientHeight > el.clientWidth;
    zoomed = '';
    show(layouts.add(stage, p, to || { beside: focused ? [focused] : [], down }), { [key]: extra });
    focus(key);
    told(before, 'Layout: ' + stageName(stage));
  }
  function close(key) {
    if (isAlone()) return;
    const before = stage.id;
    show(layouts.remove(stage, key));
    told(before, 'Back under ' + stageName(stage));
    app.focusMain();
  }
  function minimize(key) { if (shown().length > 1) { show(layouts.minimize(stage, key)); app.focusMain(); } }
  function zoom(key) { if (shown().length < 2) return; zoomed = zoomed === key ? '' : key; if (zoomed) focus(key); place(); }
  function turn(key) { show(layouts.turn(stage, key)); }
  function rest(key) { const before = stage.id; show(layouts.keepOnly(stage, key)); if (stage.id !== before) told(before, 'Back under ' + stageName(stage)); }
  function splitWith(key, down) { app.pickPlace(p => add(p, { beside: [key], down })); }
  // grow moves the nearest divider that way.
  function grow(d, down) {
    let path = pathOf(stage.tree, focused) || '';
    while (path) {
      const up = path.slice(0, -1), n = at(stage.tree, up);
      if (!!n.down === down) { stage = layouts.resize(stage, up, Math.max(0.1, Math.min(0.9, n.ratio + d * STEP))); return; }
      path = up;
    }
  }
  function paneMenu(key) {
    const p = all().find(x => keyOf(x) === key), many = !isAlone(), wide = shown().length > 1;
    return [
      { label: 'Split to the right…', hint: kbd('alt+\\'), run: () => splitWith(key, false) }, { label: 'Split below…', hint: kbd('alt+-'), run: () => splitWith(key, true) },
      ...(wide ? [{ label: 'Turn the split', hint: kbd('alt+o'), run: () => turn(key) }, { label: zoomed === key ? 'Back to its place' : 'Zoom', hint: kbd('alt+z'), run: () => zoom(key) }, { label: 'Minimise', hint: kbd('alt+m'), run: () => minimize(key) }] : []),
      '-', stage.conversation ? { label: 'Keep as layout…', run: () => keepAsLayout(stage.conversation) } : { label: 'Rename the layout…', run: () => renameLayout(stage) },
      ...(!stage.conversation && isConversation(p) ? [{ label: 'Open by itself', run: () => app.go(channelURL(p.id), { alone: true }) }] : []),
      ...(many ? ['-', { label: 'Close the rest', run: () => rest(key) }, { label: 'Close', hint: kbd('alt+x'), run: () => close(key) }] : []),
    ];
  }

  // ---- dragging a panel by its header
  function grab(e, pane) {
    if (isAlone() || PHONE.matches || e.target.closest('button, a, input, .pane-tools')) return;
    startDrag(e, { panel: pane.panel, from: stage, label: panelTitle(pane.panel) });
  }
  // dropAt is the place a point stands for: the nearest side of the panel under it.
  function dropAt(x, y, key) {
    const pane = [...panes.values()].find(p => { if (p.el.classList.contains('away')) return false; const r = p.el.getBoundingClientRect(); return x >= r.left && x < r.right && y >= r.top && y < r.bottom; });
    if (!pane || (pane.key === key && layouts.has(stage, key))) return null;
    const r = pane.el.getBoundingClientRect(), far = { left: (x - r.left) / r.width, right: (r.right - x) / r.width, above: (y - r.top) / r.height, below: (r.bottom - y) / r.height };
    const where = Object.keys(far).sort((a, b) => far[a] - far[b])[0], down = where === 'above' || where === 'below';
    const half = { left: r.left + (where === 'right' ? r.width / 2 : 0), top: r.top + (where === 'below' ? r.height / 2 : 0), width: down ? r.width : r.width / 2, height: down ? r.height / 2 : r.height };
    return { rect: half, text: { left: 'Left of ', right: 'Right of ', above: 'Above ', below: 'Below ' }[where] + panelTitle(pane.panel), place: { beside: [pane.key], down, before: where === 'left' || where === 'above' } };
  }
  function dropHere(p, from, to) {
    if (from && from.id === stage.id) { show(layouts.move(stage, keyOf(p), to)); focus(keyOf(p)); return; }
    if (from) layouts.send(from, p, stage);
    if (from && layouts.has(layouts.get(stage.id) || stage, keyOf(p))) { show(layouts.move(layouts.get(stage.id), keyOf(p), to)); focus(keyOf(p)); return; }
    add(p, to);
  }

  // ---- keys
  const o = { group: 'Panels', input: true }, many = () => !isAlone(), wide = () => shown().length > 1;
  k.bind('alt+\\', () => splitWith(focused, false), 'split to the right', o).bind('alt+-', () => splitWith(focused, true), 'split below', o);
  k.bind('alt+z', () => zoom(focused), 'zoom this panel', { ...o, when: wide, bar: 'zoom' }).bind('alt+m', () => minimize(focused), 'minimise', { ...o, when: wide }).bind('alt+x', () => close(focused), 'close this panel', { ...o, when: many, bar: 'close panel' }).bind('alt+o', () => turn(focused), 'turn the split', { ...o, when: wide });
  for (const [key, arrow, d] of [['h', 'left', 'left'], ['l', 'right', 'right'], ['k', 'up', 'up'], ['j', 'down', 'down']]) {
    k.bind('alt+' + key, () => { const next = side(d); if (next) focus(next); }, 'to the panel ' + (arrow === 'up' ? 'above' : arrow === 'down' ? 'below' : 'on the ' + arrow), { ...o, when: wide });
    k.bind('alt+' + key.toUpperCase(), () => grow(key === 'l' || key === 'j' ? 1 : -1, key === 'j' || key === 'k'), 'resize', { ...o, when: wide, hidden: true });
  }

  const size = new ResizeObserver(later);
  size.observe(field);
  const offs = [
    bus.on('stages', () => {
      const now = layouts.get(stage.id);
      if (now) stage = now;
      // An action of this page finishes first: show() takes over what it made. What is left is an undo, or another browser.
      queueMicrotask(() => {
        if (isGone) return;
        if (!layouts.get(stage.id)) {
          if (!stage.conversation) { app.go(main ? channelURL(main.panel.id) : '/feed', { replace: true, alone: true }); return; }
          if (!isAlone()) stage = layouts.desk(stage.conversation);
        }
        sync();
      });
    }),
    ...['channel', 'sidebar'].map(ev => bus.on(ev, later)),
  ];
  const onPhone = () => place();
  PHONE.addEventListener('change', onPhone);
  // A click in a PDF tells the page nothing but that the focus went to its frame.
  const onFrame = () => { const pane = document.activeElement.tagName === 'IFRAME' && [...panes.values()].find(p => p.el.contains(document.activeElement)); if (pane) focus(pane.key, false); };
  window.addEventListener('blur', onFrame);

  const self = {
    get title() { return stageName(stage); },
    get id() { return stage.id; },
    get stage() { return stage; },
    get main() { return main; },
    get focused() { return panes.get(focused) || null; },
    get panes() { return [...panes.values()].filter(p => !p.el.classList.contains('away')); },
    has: key => layouts.has(stage, key),
    pane: key => panes.get(key) || null,
    add, reveal, close, minimize, zoom, dropAt, dropHere, show, focusPane: focus,
    act: (name, ...a) => ({ split: down => splitWith(focused, down), zoom: () => zoom(focused), minimize: () => minimize(focused), close: () => close(focused), turn: () => turn(focused), rest: () => rest(focused) })[name](...a),
    isAlone, isWide: () => shown().length > 1,
    focus: () => { const p = panes.get(focused); if (p && p.view.focus) p.view.focus(); },
    post: () => (main && main.view.transcript ? main.view.transcript.current : null),
    markUnread: p => { if (main && main.view.markUnread) main.view.markUnread(p); },
    dispose() {
      isGone = true;
      size.disconnect();
      PHONE.removeEventListener('change', onPhone);
      window.removeEventListener('blur', onFrame);
      for (const off of offs) off();
      k.dispose();
      for (const pane of [...panes.values()]) drop(pane);
      setMain(null);
      if (app.stage === self) app.stage = null;
    },
  };
  app.stage = self;
  const isThreadHere = !!opts.thread && layouts.has(stage, 'thread:' + opts.thread);
  const wanted = isThreadHere ? 'thread:' + opts.thread : stage.conversation ? 'channel:' + stage.conversation : lastFocus()[stage.id];
  if (layouts.has(stage, wanted) && !shown().some(p => keyOf(p) === wanted)) stage = layouts.restore(stage, wanted);
  focused = '';
  const conv = 'channel:' + stage.conversation;
  for (const p of shown()) build(p, keyOf(p) === conv ? { post: opts.post, reply: opts.reply, thread: isThreadHere ? '' : opts.thread } : isThreadHere && p.id === opts.thread ? { focusPost: opts.reply } : undefined);
  if (panes.has(wanted)) focus(wanted, false);
  sync();
  return self;
}

// layoutToast tells what became of a layout. Undo takes back the last change only, so an earlier message goes.
let closeToast = () => {};
export function layoutToast(text, more = []) {
  closeToast();
  closeToast = app.ui.toast(text, { actions: [{ label: 'Undo', run: undoLayouts }, ...more] });
}

// ---- actions on layouts, from the sidebar, the menus and the palette
export async function renameLayout(s) {
  const name = await app.ui.prompt({ title: 'Name of the layout', value: s.name, placeholder: 'Empty: ' + stageName({ ...s, name: '' }), ok: 'Save' });
  if (name === null || !layouts.get(s.id)) return;
  const isOpen = app.stage && app.stage.id === s.id, next = layouts.rename(layouts.get(s.id), name.trim());
  if (isOpen) app.stage.show(next);
}
export async function keepAsLayout(id) {
  const name = await app.ui.prompt({ title: 'Keep as layout', placeholder: 'A name, for example Release', ok: 'Keep' });
  if (!name || !name.trim()) return;
  const isOpen = app.stage && app.stage.stage.conversation === id, next = layouts.keep(id, name.trim());
  if (isOpen) app.stage.show(next); else app.go(layoutURL(next.id));
}
export function closeLayout(s) {
  const isOpen = app.stage && app.stage.id === s.id, main = isOpen && app.stage.main, rooms = conversationsOf(s);
  layouts.close(s);
  if (isOpen) app.go(main || rooms.length ? channelURL(main ? main.panel.id : rooms[0].id) : '/feed', { alone: true });
  layoutToast('Closed ' + stageName(s));
}
export function undoLayouts() {
  const url = layouts.undo();
  if (!url) { app.ui.toast('No change of a layout to undo'); return; }
  if (url !== location.pathname) app.go(url, { alone: true });
}
export async function newLayout() {
  const list = Object.values(store.channels).filter(c => c.type !== 'localdm').sort((a, b) => (b.last_post_at || 0) - (a.last_post_at || 0));
  const picked = await app.ui.pick({ title: 'New layout: pick the conversations', items: list, multi: true, label: c => channelTitle(c), placeholder: 'Channels and people',
    render: c => { const p = c.partner && store.person(c.partner); return h('span.pick-person', p ? personAvatar(p, 20) : channelIcon(c), h('span.pick-label', c.label)); } });
  if (!picked || !picked.length) return;
  if (picked.length === 1) { app.go(channelURL(picked[0].id)); return; }
  app.go(layoutURL(layouts.make(picked.map(c => c.id)).id));
}
// conversationID is a channel's id; a person of a local team nobody wrote yet gets a conversation first.
export async function conversationID(id) {
  const c = store.channel(id);
  if (!c || c.type !== 'localdm') return id;
  const made = await api.post('/dm', { users: c.name });
  if (!store.channel(made.id)) store.adopt(await api.get('/session'));
  return made.id;
}
// split opens a panel beside what is on screen. On a page without panels it goes beside the conversation last open.
export async function split(panel, { place, extra } = {}) {
  if (isConversation(panel)) panel = conversation(await conversationID(panel.id));
  if (!app.stage) {
    const last = app.lastPlace(), id = isConversation(panel) ? panel.id : (panel.data || {}).channel;
    if (last && last !== channelURL(panel.id)) app.go(last); else if (id) app.go(channelURL(id) + (extra && extra.post ? '?p=' + extra.post : ''));
    if (!app.stage) return;
  }
  app.stage.add(panel, place, extra);
}

// splitPost shows a message found elsewhere beside what is on screen: its conversation there, or its thread.
export const splitPost = p => (p.root_id ? split(threadPanel(p.channel_id, p.root_id), { extra: { focusPost: p.id } }) : split(conversation(p.channel_id), { extra: { post: p.id } }));

// ---- things as panels
export function paramsOf(p) {
  const d = p.data || {};
  if (p.kind === 'thread') return { channel: d.channel, root: p.id };
  if (p.kind === 'jira') return { key: p.id };
  if (p.kind === 'change') return { ref: d };
  return { file: d };
}
export const threadPanel = (channel, root, title) => ({ kind: 'thread', id: root, title: title ? 'Thread: ' + title.slice(0, 60) : 'Thread', data: { channel } });
export const refPanel = r => (r.kind === 'jira' ? { kind: 'jira', id: r.key, title: r.key } : { kind: 'change', id: (r.forge || 0) + '/' + r.repo + '/' + r.number, title: r.label, data: { kind: r.kind, forge: r.forge, repo: r.repo, number: r.number, item: r.item, label: r.label, url: r.url } });
export const filePanel = (f, channel) => ({ kind: 'file', id: f.id, title: f.name.slice(0, 120), data: { id: f.id, post_id: f.post_id, name: f.name, size: f.size, kind: f.kind, mime: f.mime, width: f.width, height: f.height, channel } });
