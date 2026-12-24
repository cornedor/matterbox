// The top bar's tabs (feed, teams, direct messages) and the sidebar with the channels of the one picked.
import { h, $, frame } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { fuzzy } from './lib/fuzzy.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store, prefs } from './store.js';
import { app, inSide } from './ctx.js';
import { channelIcon, channelLabel, statusDot, customStatus, openChannel, isDirect, personAvatar } from './channels.js';

const PHONE = matchMedia('(max-width: 700px)');
let tab = localStorage.getItem('mb:tab') || '', cursor = '', filter = '', filterInput = null, list = null;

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
      if (e.key === 'Enter') { const id = cursor || visible()[0]; if (id) { clearFilter(); openChannel(id).catch(app.ui.errToast); } }
      else if (e.key === 'Escape') { clearFilter(); focus(); }
      else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') moveCursor(e.key === 'ArrowDown' ? 1 : -1);
      else return;
      e.preventDefault();
    },
  });
  list = h('nav.side-list', { 'aria-label': 'Channels', tabindex: -1, onclick: onRow, oncontextmenu: onRowMenu });
  side.replaceChildren(h('div.side-head'), h('div.side-search', filterInput), list, h('div.side-foot'));
  if (prefs.get('side') === 'hide' || (PHONE.matches && app.route && app.route.name === 'channel')) document.body.classList.add('no-side');
  const w = Number(prefs.get('side.w'));
  if (w) side.style.setProperty('--side-w', w + 'px');
  const repaint = frame(() => { paintTabs(); paintSide(); });
  for (const ev of ['sidebar', 'channel', 'statuses', 'person', 'drafts', 'route']) bus.on(ev, repaint);
  bus.on('prefs', p => { if (p.key === 'side.unread') repaint(); });
  if (!store.tabs.some(t => t.id === tab)) tab = (store.teamTabs()[0] || store.tabs[0] || { id: '' }).id;
  const k = keys.scope('side');
  const opt = { when: inSide, group: 'Channels' };
  k.act('down', () => moveCursor(1), opt).act('up', () => moveCursor(-1), opt);
  k.act('open_channel', () => { if (cursor) openChannel(cursor).then(() => app.focusMain()).catch(app.ui.errToast); }, opt);
  k.act('clear_filter', () => { if (filter) clearFilter(); else app.focusMain(); }, { ...opt, hidden: true });
  k.act('right', () => app.focusMain(), { ...opt, hidden: true });
  paintTabs();
  paintSide();
}

function clearFilter() { filter = ''; filterInput.value = ''; paintSide(); }
function current() { return store.tabs.find(t => t.id === tab) || store.tabs[0]; }

function setTab(id, { open = true } = {}) {
  tab = id;
  localStorage.setItem('mb:tab', id);
  if (filter) clearFilter();
  paintTabs();
  paintSide();
  if (PHONE.matches) { document.body.classList.remove('no-side'); return; }
  if (!open) return;
  const last = localStorage.getItem('mb:last:' + id), t = current();
  const target = t.channels.includes(last) ? last : t.channels.find(c => store.channel(c) && store.channel(c).type !== 'localdm');
  if (target) openChannel(target).catch(app.ui.errToast);
}
// reveal makes the tab of a channel the one shown, unless the shown one has it as well.
function reveal(id) {
  const t = current();
  if (!t || !t.channels.includes(id)) { const o = store.tabOf(id); if (o) tab = o.id; }
  localStorage.setItem('mb:tab', tab);
  localStorage.setItem('mb:last:' + tab, id);
  cursor = id;
  paintTabs();
  paintSide();
}

function visible() {
  const t = current();
  if (!t) return [];
  const known = t.channels.filter(id => store.channel(id));
  if (filter) return known.map(id => [id, fuzzy(filter, store.channel(id).label)]).filter(([, m]) => m).sort((a, b) => b[1].score - a[1].score).map(([id]) => id);
  if (prefs.get('side.unread') !== 'on') return known;
  return known.filter(id => { const c = store.channel(id); return (c.unread && !c.muted) || c.mentions || id === app.channel; });
}

function step(d) {
  const ids = visible(), i = ids.indexOf(app.channel);
  if (!ids.length) return;
  openChannel(ids[i < 0 ? 0 : (i + d + ids.length) % ids.length]).catch(app.ui.errToast);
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
  const ids = visible();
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

function paintTabs() {
  const route = app.route ? app.route.name : '', onChannel = route === 'channel';
  const feed = store.unreadTotals(Object.keys(store.channels));
  const teams = store.teamTabs();
  const link = (o, ...kids) => h('a' + (o.first ? '.first' : '') + (o.sys ? '.sys' : '') + (o.on ? '.on' : ''), { href: o.href, title: o.title, onclick: e => { e.preventDefault(); o.run(); }, oncontextmenu: o.menu }, kids);
  $('#nav').replaceChildren(
    link({ href: '/feed', sys: true, first: !store.tabs.some(t => t.kind === 'dm'), on: route === 'feed', title: 'Every unread message (' + kbd(keys.first('goto_feed')) + ')', run: () => app.go('/feed') }, icon('inbox'), h('span.tab-name', 'Feed'), feed.mentions ? badge(feed) : null),
    ...store.tabs.map(t => link({
      href: '#', sys: t.kind === 'dm', first: t.kind === 'dm', on: onChannel && t.id === tab, title: t.kind === 'dm' ? 'Direct messages (' + kbd(keys.first('goto_dm')) + ')' : t.name + ' (alt ' + (teams.indexOf(t) + 1) + ')',
      run: () => setTab(t.id), menu: t.kind === 'dm' ? null : e => tabMenu(e, t),
    }, t.kind === 'dm' ? icon('messages-square') : t.kind === 'local' ? icon('layers') : null, h('span.tab-name', t.kind === 'dm' ? 'Messages' : t.name), badge(store.unreadTotals(t.channels)))));
  const totals = store.unreadTotals(Object.keys(store.channels));
  bus.emit('totals', totals);
}
function tabMenu(e, t) {
  e.preventDefault();
  ctxMenu([
    { label: 'Move left', hint: kbd(keys.first('move_team_left')), run: () => moveTab(-1, t.id).catch(app.ui.errToast) },
    { label: 'Move right', hint: kbd(keys.first('move_team_right')), run: () => moveTab(1, t.id).catch(app.ui.errToast) },
    ...(t.kind === 'team' ? ['-', { label: 'Join a channel…', run: () => app.commands.run('channel.join', t.id) }, { label: 'Create a channel…', run: () => app.commands.run('channel.create', t.id) }] : []),
  ], e.clientX, e.clientY);
}

function row(id) {
  const c = store.channel(id), on = id === app.channel && app.route.name === 'channel', person = c.partner && store.person(c.partner);
  const loud = (c.unread && !c.muted) || c.mentions;
  return h('a.side-row' + (on ? '.on' : '') + (id === cursor ? '.cur' : '') + (loud ? '.unread' : '') + (c.muted ? '.muted' : ''),
    { href: '/c/' + encodeURIComponent(id), dataset: { id }, title: c.purpose || c.header_text || (person && person.name) || c.label, tabindex: -1 },
    person ? h('span.side-ava', personAvatar(person, 18), statusDot(person.status)) : channelIcon(c),
    channelLabel(c), person && customStatus(person),
    h('span.spacer'),
    store.draft(id) && !on && h('span.side-draft', { title: 'A message you did not send yet' }, icon('pencil')),
    c.muted && icon('bell-off'),
    c.mentions ? h('span.nav-badge.hot', String(c.mentions)) : c.unread ? h('span.nav-badge', c.unread > 99 ? '99+' : String(c.unread)) : null);
}

// paintRow answers the row already on screen, changed where needed: a picture that is made again, or
// only taken out and put back, flashes.
const painted = new Map(); // id → { el, html, picture }, as they were before the picture loaded
function paintRow(id) {
  const el = row(id), avatar = el.querySelector('.avatar'), old = painted.get(id);
  const now = { el, html: el.outerHTML, picture: avatar && avatar.outerHTML };
  const kept = old && old.el.querySelector('.avatar');
  const isLost = kept && avatar.querySelector('img') && !kept.querySelector('img'); // it failed to load: try again
  if (old && old.html === now.html && !isLost) return old.el;
  if (kept && old.picture === now.picture && !isLost) {
    now.el = old.el;
    now.el.className = el.className;
    now.el.title = el.title;
    replaceBeside(kept, avatar);
    replaceBeside(kept.parentNode, avatar.parentNode);
  }
  painted.set(id, now);
  return now.el;
}
// replaceBeside gives el, a first child, the siblings of another.
function replaceBeside(el, other) {
  while (el.nextSibling) el.nextSibling.remove();
  while (other.nextSibling) el.parentNode.append(other.nextSibling);
}

function paintSide() {
  const t = current(), side = $('#side');
  if (!t || !list) return;
  const only = prefs.get('side.unread') === 'on', ids = visible();
  const top = list.scrollTop;
  side.firstChild.replaceChildren(
    h('span.side-title', t.name), h('span.spacer'),
    h('button.btn.ghost.sq' + (only ? '.on' : ''), { title: only ? 'Show all channels' : 'Only show unread channels', 'aria-pressed': String(only), onclick: toggleUnread }, icon('circle-dot')),
    h('button.btn.ghost.sq', { title: t.kind === 'dm' ? 'New message' : 'Add a channel', onclick: e => addMenu(e, t) }, icon(t.kind === 'dm' ? 'message-square-plus' : 'plus')));
  const rows = ids.length ? ids.map(paintRow) : [h('div.side-empty', filter ? 'No channel matches' : only ? 'Nothing unread' : 'No channels yet')];
  for (const el of [...list.children]) if (!rows.includes(el)) el.remove(); // first, or the rows after it all move
  rows.forEach((el, i) => { if (list.children[i] !== el) list.insertBefore(el, list.children[i] || null); });
  list.scrollTop = top;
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

function onRow(e) {
  const a = e.target.closest('a.side-row');
  if (!a || e.ctrlKey || e.metaKey || e.button) return;
  e.preventDefault();
  cursor = a.dataset.id;
  if (PHONE.matches) document.body.classList.add('no-side');
  openChannel(cursor).catch(app.ui.errToast);
}
function onRowMenu(e) {
  const a = e.target.closest('a.side-row');
  if (!a) return;
  e.preventDefault();
  ctxMenu(channelMenu(a.dataset.id), e.clientX, e.clientY);
}
// channelMenu is what can be done with a channel, for its row and its title.
export function channelMenu(id) {
  const c = store.channel(id), run = name => () => app.commands.run(name, id);
  if (!c || c.type === 'localdm') return [{ label: 'Open', run: () => openChannel(id).catch(app.ui.errToast) }];
  if (c.type === 'combined') return [{ label: 'Open', run: () => openChannel(id) }, { label: 'Mark as read', run: run('channel.read') }, { label: 'Summarize…', run: run('summarize') }];
  return [
    { label: 'Mark as read', disabled: !c.unread && !c.mentions, run: run('channel.read') },
    { label: c.muted ? 'Unmute' : 'Mute', run: run('channel.mute') }, '-',
    { label: isDirect(c) ? 'Details' : 'Channel info', hint: kbd(keys.first('channel_info')), run: run('channel.info') },
    store.settings.summary && { label: 'Summarize…', run: run('summarize') },
    { label: 'Copy link', run: run('channel.link') },
    !isDirect(c) && { label: 'Add people…', run: run('channel.invite') },
    !isDirect(c) && c.type !== 'G' && { label: 'Edit…', run: run('channel.edit') },
    store.settings.cache && { label: 'Index history…', run: run('channel.index') },
    ...(c.default || isDirect(c) || c.type === 'G' ? [] : ['-', { label: 'Leave channel', run: run('channel.leave') }, { label: 'Archive channel…', run: run('channel.archive') }]),
  ].filter(Boolean);
}
