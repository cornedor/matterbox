// The top bar's tabs (feed, teams, direct messages) and the sidebar: the layouts, then the channels of the tab picked, each
// with what hangs under it on a second line.
import { h, $, frame } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { fuzzy, fuzzyConversation } from './lib/fuzzy.js';
import { local } from './lib/local.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store, prefs } from './store.js';
import { app, inSide } from './ctx.js';
import { channelIcon, channelLabel, channelTitle, channelURL, statusDot, customStatus, openChannel, isDirect, personAvatar } from './channels.js';
import { layouts, keyOf, conversation, conversationsOf } from './layouts.js';
import { closeLayout, keepAsLayout, layoutURL, newLayout, panelIcon, panelTitle, renameLayout, restOf, split, stageName } from './stage.js';
import { startDrag, isDragging } from './drag.js';

const PHONE = matchMedia('(max-width: 700px)'), THINGS = 2;
// The cursor is on a channel's id, or on a layout: this and its id.
const LAYOUT = 'layout ';
let tab = local.get('mb:tab'), cursor = '', held = null, filter = '', filterInput = null, list = null;

export const nav = {
  init,
  get tab() { return tab; },
  tabs: () => store.tabs,
  setTab, step, stepTab, moveTab, toggle, focus, focusFilter, reveal, channels: () => visible(), toggleUnread,
  isOpen: () => !document.body.classList.contains('no-side'),
};

function init() {
  const side = $('#side');
  filterInput = h('input.input.side-filter', {
    type: 'search', placeholder: 'Filter channels', 'aria-label': 'Filter channels', spellcheck: false, autocomplete: 'off', oninput: () => { filter = filterInput.value.trim(); cursor = ''; paintSide(); },
    onkeydown: e => {
      if (e.key === 'Enter') { const id = cursor || stops()[0]; if (id) { clearFilter(); openAt(id).catch(app.ui.errToast); } }
      else if (e.key === 'Escape') { clearFilter(); focus(); }
      else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') moveCursor(e.key === 'ArrowDown' ? 1 : -1);
      else return;
      e.preventDefault();
    },
  });
  list = h('nav.side-list', { 'aria-label': 'Channels', tabindex: -1, onclick: onRow, oncontextmenu: onRowMenu, ondblclick: onRowTwice, onpointerdown: onPress, onpointerenter: hold, onpointerleave: letGo });
  side.replaceChildren(h('div.side-head'), h('div.side-search', filterInput), list, h('div.side-foot'));
  if (prefs.get('side') === 'hide' || (PHONE.matches && app.route && app.route.name === 'channel')) document.body.classList.add('no-side');
  const w = Number(prefs.get('side.w'));
  if (w) side.style.setProperty('--side-w', w + 'px');
  for (const ev of ['sidebar', 'channel', 'statuses', 'person', 'drafts', 'route', 'stages']) bus.on(ev, repaint);
  // A tab in the background paints nothing, and that is when the count in its title matters.
  for (const ev of ['sidebar', 'channel']) bus.on(ev, () => { if (document.hidden) tellTotals(); });
  PHONE.addEventListener('change', () => document.body.classList.toggle('no-side', PHONE.matches || prefs.get('side') === 'hide'));
  bus.on('prefs', p => { if (p.key === 'side.unread') repaint(); });
  if (!store.tabs.some(t => t.id === tab)) tab = (store.teamTabs()[0] || store.tabs[0] || { id: '' }).id;
  const k = keys.scope('side');
  const opt = { when: inSide, group: 'Channels' };
  k.act('down', () => moveCursor(1), opt).act('up', () => moveCursor(-1), opt);
  k.act('open_channel', () => { if (cursor) openAt(cursor).then(() => app.focusMain()).catch(app.ui.errToast); }, opt);
  k.act('clear_filter', () => { if (filter) clearFilter(); else app.focusMain(); }, { ...opt, hidden: true });
  k.act('right', () => app.focusMain(), { ...opt, hidden: true });
  paintTabs();
  paintSide();
}

// repaint draws once before the next frame, however many things ask for it: a click on a tab changes the route as well.
const repaint = frame(() => { paintTabs(); paintSide(); });
function clearFilter() { filter = ''; filterInput.value = ''; paintSide(); }
function current() { return store.tabs.find(t => t.id === tab) || store.tabs[0]; }

function setTab(id, { open = true } = {}) {
  tab = id;
  local.set('mb:tab', id);
  if (filter) clearFilter();
  repaint();
  if (PHONE.matches) { document.body.classList.remove('no-side'); return; }
  // With a layout on screen a tab only changes the list, to drag something from.
  if (!open || app.route.name === 'layout') return;
  const last = local.get('mb:last:' + id), t = current();
  const target = t.channels.includes(last) ? last : t.channels.find(c => store.channel(c) && store.channel(c).type !== 'localdm');
  if (target) openChannel(target, { alone: true }).catch(app.ui.errToast);
}
// reveal makes the tab of a channel the one shown, unless the shown one has it as well.
function reveal(id) {
  const t = current();
  if (!t || !t.channels.includes(id)) { const o = store.tabOf(id); if (o) tab = o.id; }
  local.set('mb:tab', tab);
  local.set('mb:last:' + tab, id);
  cursor = id;
  repaint();
}

function visible() {
  const t = current();
  if (!t) return [];
  const known = inHeldOrder(t).filter(id => store.channel(id));
  if (filter) return known.map(id => [id, fuzzyConversation(filter, store.channel(id), store.person(store.channel(id).partner))]).filter(([, m]) => m).sort((a, b) => b[1].score - a[1].score).map(([id]) => id);
  if (prefs.get('side.unread') !== 'on') return known;
  return known.filter(id => { const c = store.channel(id); return (c.unread && !c.muted) || c.mentions || id === app.channel; });
}

// The order stands still while the pointer is over the list or something is dragged: a new message would move the row
// that is about to be clicked. What is new meanwhile comes last.
function hold(e) { if (e.pointerType !== 'touch') held = { tab, ids: [...((current() || {}).channels || [])] }; }
function letGo() {
  if (isDragging()) { window.addEventListener('pointerup', letGo, { once: true }); return; }
  held = null;
  paintSide();
}
function inHeldOrder(t) {
  if (!held || held.tab !== t.id) return t.channels;
  const now = new Set(t.channels), was = new Set(held.ids);
  return [...held.ids.filter(id => now.has(id)), ...t.channels.filter(id => !was.has(id))];
}
const shownLayouts = () => layouts.all().filter(s => !filter || fuzzy(filter, stageName(s)));
// stops are what the cursor walks over.
const stops = () => [...shownLayouts().map(s => LAYOUT + s.id), ...visible()];
async function openAt(at) {
  if (at.startsWith(LAYOUT)) app.go(layoutURL(at.slice(LAYOUT.length))); else await openChannel(at, { alone: true });
}

function step(d) {
  // A person of a local team one never wrote is skipped: going there starts a conversation.
  const ids = visible().filter(id => store.channel(id).type !== 'localdm'), i = ids.indexOf(app.channel);
  if (!ids.length) return;
  openChannel(ids[i < 0 ? 0 : (i + d + ids.length) % ids.length], { alone: true }).catch(app.ui.errToast);
}
function stepTab(d) {
  const i = store.tabs.findIndex(t => t.id === tab), n = store.tabs.length;
  if (n) setTab(store.tabs[(i + d + n) % n].id);
}
async function moveTab(d, id = tab) {
  const movable = store.teamTabs(), i = movable.findIndex(t => t.id === id), j = i + d;
  if (i < 0 || j < 0 || j >= movable.length) return;
  [movable[i], movable[j]] = [movable[j], movable[i]];
  store.tabs = [...store.tabs.filter(t => t.kind === 'dm'), ...movable];
  paintTabs();
  await api.put('/team-order', movable.map(t => t.slug));
}

function toggle(show = document.body.classList.contains('no-side')) {
  document.body.classList.toggle('no-side', !show);
  if (!PHONE.matches) prefs.set('side', show ? '' : 'hide');
  if (show) focus();
}
function focus() { document.body.classList.remove('no-side'); if (!cursor) cursor = app.channel || visible()[0] || ''; paintSide(); list.focus(); }
function focusFilter() { document.body.classList.remove('no-side'); filterInput.focus(); filterInput.select(); }
function toggleUnread() { prefs.set('side.unread', prefs.get('side.unread') === 'on' ? '' : 'on'); }

function moveCursor(d) {
  const ids = stops();
  if (!ids.length) return;
  const i = ids.indexOf(cursor);
  cursor = ids[Math.max(0, Math.min(ids.length - 1, i < 0 ? 0 : i + d))];
  paintSide();
  const row = list.querySelector('.cur');
  if (row) row.scrollIntoView({ block: 'nearest' });
}

function badge({ unread, mentions }) {
  if (mentions) return h('span.nav-badge.hot', String(mentions));
  return unread ? h('span.nav-badge', unread > 99 ? '99+' : String(unread)) : null;
}

const tellTotals = (feed = store.unreadTotals(Object.keys(store.channels))) => bus.emit('totals', feed);
function paintTabs() {
  const route = app.route ? app.route.name : '', onChannel = route === 'channel' || route === 'layout';
  const feed = store.unreadTotals(Object.keys(store.channels));
  const teams = store.teamTabs();
  const link = (o, ...kids) => h('a' + (o.first ? '.first' : '') + (o.sys ? '.sys' : '') + (o.on ? '.on' : ''), { href: o.href, title: o.title, onclick: e => { e.preventDefault(); o.run(); }, oncontextmenu: o.menu }, kids);
  $('#nav').replaceChildren(
    link({ href: '/feed', sys: true, first: !store.tabs.some(t => t.kind === 'dm'), on: route === 'feed', title: 'Every unread message (' + kbd(keys.first('goto_feed')) + ')', run: () => app.go('/feed') }, icon('inbox'), h('span.tab-name', 'Feed'), feed.mentions ? badge(feed) : null),
    ...store.tabs.map(t => link({
      href: '#', sys: t.kind === 'dm', first: t.kind === 'dm', on: onChannel && t.id === tab, title: t.kind === 'dm' ? 'Direct messages (' + kbd(keys.first('goto_dm')) + ')' : t.name + ' (alt ' + (teams.indexOf(t) + 1) + ')',
      run: () => setTab(t.id), menu: t.kind === 'dm' ? null : e => tabMenu(e, t),
    }, t.kind === 'dm' ? icon('messages-square') : t.kind === 'local' ? icon('layers') : null, h('span.tab-name', t.kind === 'dm' ? 'Messages' : t.name), badge(store.unreadTotals(t.channels)))));
  tellTotals(feed);
}
function tabMenu(e, t) {
  e.preventDefault();
  ctxMenu([
    { label: 'Move left', hint: kbd(keys.first('move_team_left')), run: () => moveTab(-1, t.id).catch(app.ui.errToast) },
    { label: 'Move right', hint: kbd(keys.first('move_team_right')), run: () => moveTab(1, t.id).catch(app.ui.errToast) },
    ...(t.kind === 'team' ? ['-', { label: 'Join a channel…', run: () => app.commands.run('channel.join', t.id) }, { label: 'Create a channel…', run: () => app.commands.run('channel.create', t.id) }] : []),
  ], e.clientX, e.clientY);
}

const isOn = id => app.route.name === 'channel' && id === app.route.params.id;
// rowSays is all that row reads, as text: a row is made again only when this changed. Presence comes in every minute, and
// most of hundreds of rows are as they were.
function rowSays(id) {
  const c = store.channel(id), p = c.partner && store.person(c.partner), custom = p && p.custom && !(p.custom.expires_at && new Date(p.custom.expires_at) < new Date()) && p.custom;
  return JSON.stringify([isOn(id), id === cursor, c.type, c.label, c.label_fx, c.purpose, c.header_text, c.unread, c.mentions, c.muted, !!store.draft(id),
    p && [p.id, p.username, p.name, p.picture_at, p.status, custom && [custom.emoji, custom.glyph, custom.text]]]);
}
function row(id) {
  const c = store.channel(id), on = isOn(id), person = c.partner && store.person(c.partner);
  const loud = (c.unread && !c.muted) || c.mentions;
  return h('a.side-row' + (on ? '.on' : '') + (id === cursor ? '.cur' : '') + (loud ? '.unread' : '') + (c.muted ? '.muted' : ''),
    { href: channelURL(id), dataset: { id }, title: c.purpose || c.header_text || (person && person.name) || c.label, tabindex: -1 },
    person ? h('span.side-ava', personAvatar(person, 18), statusDot(person.status)) : channelIcon(c),
    channelLabel(c), person && customStatus(person),
    h('span.spacer'),
    store.draft(id) && !on && h('span.side-draft', { title: 'A message you did not send yet' }, icon('pencil')),
    c.muted && icon('bell-off'),
    c.mentions ? h('span.nav-badge.hot', String(c.mentions)) : c.unread ? h('span.nav-badge', c.unread > 99 ? '99+' : String(c.unread)) : null);
}

const loudest = list => ({ isLoud: list.some(c => c.mentions || (c.unread && !c.muted)), isHot: list.some(c => c.mentions) });
// layoutRow says that there is news in a layout; how much is with its conversations.
function layoutRow(s) {
  const { isLoud, isHot } = loudest(conversationsOf(s).map(p => store.channel(p.id)).filter(Boolean)), rest = restOf(s).map(panelTitle).join(' · '), name = stageName(s);
  const on = app.route.name === 'layout' && app.route.params.id === s.id;
  return h('a.side-row.side-layout' + (on ? '.on' : '') + (cursor === LAYOUT + s.id ? '.cur' : '') + (isLoud ? '.unread' : ''), { href: layoutURL(s.id), dataset: { layout: s.id }, title: name + (rest ? '\n' + rest : ''), tabindex: -1 },
    icon('layout-panel-left'), h('span.side-two', h('span.ch-label', name), rest && h('span.side-rest', rest)), h('span.spacer'), isLoud && h('i.side-news' + (isHot ? '.hot' : ''), { title: 'Unread messages' }));
}
// thingsLine is the line under a conversation: what hangs there, always on one line.
function thingsLine(id, things) {
  const more = things.length - THINGS;
  return h('div.side-things', { dataset: { under: id } }, things.slice(0, THINGS).map(p => h('button.side-thing', { type: 'button', tabindex: -1, dataset: { key: keyOf(p) }, title: panelTitle(p) }, panelIcon(p), h('span', panelTitle(p)))),
    more > 0 && h('button.side-thing.more', { type: 'button', tabindex: -1, title: things.slice(THINGS).map(panelTitle).join('\n') }, '+' + more));
}

// paint answers the element already on screen for a key, changed where needed: a picture that is made again, or only
// taken out and put back, flashes.
const painted = new Map(); // key → { el, html, picture, says }, as they were before the picture loaded
// paintRow is paint for a channel, which is not even made when nothing it says changed.
function paintRow(id) {
  const old = painted.get(id), says = rowSays(id);
  if (old && old.says === says && (!old.picture || old.el.querySelector('.avatar img'))) return old.el;
  const el = paint(id, row(id));
  painted.get(id).says = says;
  return el;
}
function paint(key, el) {
  const avatar = el.querySelector('.avatar'), old = painted.get(key);
  const now = { el, html: el.outerHTML, picture: avatar && avatar.outerHTML };
  const kept = old && old.el.querySelector('.avatar');
  const isLost = kept && avatar && avatar.querySelector('img') && !kept.querySelector('img'); // it failed to load: try again
  if (old && old.html === now.html && !isLost) return old.el;
  if (kept && old.picture === now.picture && !isLost) {
    now.el = old.el;
    now.el.className = el.className;
    now.el.title = el.title;
    replaceBeside(kept, avatar);
    replaceBeside(kept.parentNode, avatar.parentNode);
  }
  painted.set(key, now);
  return now.el;
}
// replaceBeside gives el, a first child, the siblings of another.
function replaceBeside(el, other) {
  while (el.nextSibling) el.nextSibling.remove();
  while (other.nextSibling) el.parentNode.append(other.nextSibling);
}

const layoutsHead = h('div.side-sec', h('span', 'Layouts'), h('span.spacer'), h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: 'New layout: conversations side by side', 'aria-label': 'New layout', onclick: () => newLayout().catch(app.ui.errToast) }, icon('plus')));
const ruler = h('div.side-ruler');

function paintSide() {
  const t = current(), side = $('#side');
  if (!t || !list) return;
  const only = prefs.get('side.unread') === 'on', ids = visible();
  side.firstChild.replaceChildren(
    h('span.side-title', t.name), h('span.spacer'),
    h('button.btn.ghost.sq' + (only ? '.on' : ''), { title: only ? 'Show all channels' : 'Only show unread channels', 'aria-pressed': String(only), onclick: toggleUnread }, icon('circle-dot')),
    h('button.btn.ghost.sq', { title: t.kind === 'dm' ? 'New message' : 'Add a channel', onclick: e => addMenu(e, t) }, icon(t.kind === 'dm' ? 'message-square-plus' : 'plus')));
  const under = id => { const things = layouts.things(id); return things.length ? [paint('under ' + id, thingsLine(id, things))] : []; };
  const above = shownLayouts(), channels = ids.flatMap(id => [paintRow(id), ...under(id)]);
  const rows = [
    ...(filter && !above.length ? [] : [layoutsHead, ...above.map(s => paint(LAYOUT + s.id, layoutRow(s))), ruler]),
    ...(channels.length ? channels : [h('div.side-empty', filter ? 'No channel matches' : only ? 'Nothing unread' : 'No channels yet')]),
  ];
  // What is read stays where it is when something above it comes or goes.
  const shown = [...list.children];
  if (shown.length === rows.length && shown.every((el, i) => el === rows[i])) return;
  const kept = new Set(rows), top = list.scrollTop, mark = top > 0 && shown.find(el => kept.has(el) && el.offsetTop >= top), was = mark && mark.offsetTop - top;
  for (const el of shown) if (!kept.has(el)) el.remove(); // first, or the rows after it all move
  let at = list.firstChild;
  for (const el of rows) { if (el === at) at = at.nextSibling; else list.insertBefore(el, at); }
  if (mark) list.scrollTop = mark.offsetTop - was;
}
function addMenu(e, t) {
  if (t.kind !== 'team') { app.commands.run('dm'); return; }
  const r = e.currentTarget.getBoundingClientRect();
  ctxMenu([
    { label: 'Create a channel…', run: () => app.commands.run('channel.create', t.id) },
    { label: 'Join a channel…', run: () => app.commands.run('channel.join', t.id) },
    { label: 'New direct message…', run: () => app.commands.run('dm') },
  ], r.left, r.bottom + 4);
}

const stageAt = id => (id ? layouts.get(id) : null);
function onRow(e) {
  const thing = e.target.closest('.side-thing');
  if (thing) { openThing(thing.parentNode.dataset.under, thing.dataset.key); return; }
  const a = e.target.closest('a.side-row');
  if (!a || e.ctrlKey || e.metaKey || e.button) return;
  e.preventDefault();
  cursor = a.dataset.layout ? LAYOUT + a.dataset.layout : a.dataset.id;
  if (PHONE.matches) document.body.classList.add('no-side');
  openAt(cursor).catch(app.ui.errToast);
}
// openThing goes to a conversation, with the focus on something that hangs under it.
function openThing(id, key) {
  if (PHONE.matches) document.body.classList.add('no-side');
  app.go(channelURL(id), { alone: true });
  if (key && app.stage) app.stage.reveal(key);
}
function onRowTwice(e) {
  const a = e.target.closest('a.side-layout');
  if (a) renameLayout(stageAt(a.dataset.layout)).catch(app.ui.errToast);
}
function onPress(e) {
  const thing = e.target.closest('.side-thing[data-key]'), a = e.target.closest('a.side-row[data-id]');
  if (thing) {
    const from = layouts.desk(thing.parentNode.dataset.under), p = layouts.things(from.conversation).find(x => keyOf(x) === thing.dataset.key);
    if (p) startDrag(e, { panel: p, from, label: panelTitle(p) });
  } else if (a) startDrag(e, { panel: conversation(a.dataset.id), from: null, label: channelTitle(store.channel(a.dataset.id)) });
}
function onRowMenu(e) {
  const thing = e.target.closest('.side-thing[data-key]'), a = e.target.closest('a.side-row');
  if (!thing && !a) return;
  e.preventDefault();
  ctxMenu(thing ? thingMenu(thing.parentNode.dataset.under, thing.dataset.key) : a.dataset.layout ? layoutMenu(stageAt(a.dataset.layout)) : channelMenu(a.dataset.id), e.clientX, e.clientY);
}
const thingMenu = (id, key) => [{ label: 'Open', run: () => openThing(id, key) }, { label: 'Close', run: () => { const s = layouts.desk(id); if (app.stage && app.stage.id === s.id) app.stage.close(key); else layouts.remove(s, key); } }];
const layoutMenu = s => [
  { label: 'Open', run: () => app.go(layoutURL(s.id)) }, { label: 'Rename…', run: () => renameLayout(s).catch(app.ui.errToast) },
  { label: 'Mark as read', disabled: !loudest(conversationsOf(s).map(p => store.channel(p.id)).filter(Boolean)).isLoud, run: () => Promise.all(conversationsOf(s).map(p => app.commands.run('channel.read', p.id))) }, '-',
  { label: 'Close layout', run: () => closeLayout(s) },
];
// panelsMenu is the part of a channel's menu about panels and layouts.
function panelsMenu(id) {
  const things = layouts.things(id);
  return [
    { label: 'Open in split', run: () => split(conversation(id)).catch(app.ui.errToast) },
    ...layouts.layoutsWith(id).map(s => ({ label: 'In layout: ' + stageName(s), run: () => app.go(layoutURL(s.id)) })),
    ...(things.length ? [{ label: 'Keep as layout…', run: () => keepAsLayout(id).catch(app.ui.errToast) }, { label: 'Close the rest', run: () => closeThings(id) }] : []),
  ];
}
function closeThings(id) {
  const s = layouts.desk(id);
  if (app.stage && app.stage.id === s.id) app.stage.show(layouts.keepOnly(s, 'channel:' + id)); else layouts.clear(id);
}
// channelMenu is what can be done with a channel, for its row and its title.
export function channelMenu(id) {
  const c = store.channel(id), run = name => () => app.commands.run(name, id);
  if (!c || c.type === 'localdm') return [{ label: 'Open', run: () => openChannel(id).catch(app.ui.errToast) }, ...panelsMenu(id)];
  if (c.type === 'combined') return [{ label: 'Open', run: () => openChannel(id) }, ...panelsMenu(id), '-', { label: 'Mark as read', run: run('channel.read') }, { label: 'Summarize…', run: run('summarize') }];
  return [
    ...panelsMenu(id), '-',
    { label: 'Mark as read', disabled: !c.unread && !c.mentions, run: run('channel.read') },
    { label: c.muted ? 'Unmute' : 'Mute', run: run('channel.mute') }, '-',
    { label: isDirect(c) ? 'Details' : 'Channel info', hint: kbd(keys.first('channel_info')), run: run('channel.info') },
    { label: 'Search here…', hint: kbd(keys.first('search_here')), run: run('search.here') },
    store.settings.summary && { label: 'Summarize…', run: run('summarize') },
    { label: 'Copy link', run: run('channel.link') },
    !isDirect(c) && { label: 'Add people…', run: run('channel.invite') },
    c.type === 'G' && { label: c.own_name ? 'Change your name for this group…' : 'Your own name for this group…', run: run('channel.name') },
    !isDirect(c) && c.type !== 'G' && { label: 'Edit…', run: run('channel.edit') },
    store.settings.cache && { label: 'Index history…', run: run('channel.index') },
    ...(c.default || isDirect(c) || c.type === 'G' ? [] : ['-', { label: 'Leave channel', run: run('channel.leave') }, { label: 'Archive channel…', run: run('channel.archive') }]),
  ].filter(Boolean);
}
