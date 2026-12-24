// Starts matterbox in the browser: loads the session, builds the shell, routes addresses to views, and holds the keys
// that work everywhere.
import { h, $, openURL } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd, keyOf } from './lib/keys.js';
import * as ui from './lib/ui.js';
import theme from './lib/theme.js';
import look from './lib/look.js';
import bus from './lib/bus.js';
import api from './lib/api.js';
import * as keybar from './lib/keybar.js';
import * as notifier from './lib/notify.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { local } from './lib/local.js';
import { store, prefs, listen } from './store.js';
import { app } from './ctx.js';
import { nav } from './nav.js';
import { panel } from './panel.js';
import { commands, forgetChannel, registerCommands } from './commands.js';
import { openPalette } from './palette.js';
import { openHelp } from './help.js';
import { openTour, greet } from './tour.js';
import { initContent } from './content.js';
import { STATUSES, channelTitle, channelPath, channelURL, emoji, openPostID, openPost, personAvatar, personName, statusDot, avatarURL } from './channels.js';
import { pickEmoji } from './emojis.js';
import { react } from './actions.js';
import { snippet } from './message.js';
import { filePane, openMoment } from './preview.js';
import { interactiveDialog } from './dialogs.js';
import { thread, threadViews, threadInUse } from './thread.js';
import { registerPanels } from './panels.js';
import { registerRefs } from './refs.js';
import { layouts } from './layouts.js';
import { PHONE, layoutURL, mountStage } from './stage.js';
import { mountFeed } from './view_feed.js';
import { mountSaved, mountStats } from './view_lists.js';
import { mountSearch, mountAsk } from './view_search.js';
import { mountSQL } from './view_sql.js';
import { mountDiff } from './view_diff.js';
import { mountSettings } from './view_settings.js';

const LAST = 'mb:last', NOTE_CHARS = 200;

const VIEWS = {
  channel: ({ id, ...at }, host) => mountStage(layouts.desk(id), host, at), layout: ({ id }, host) => mountStage(layouts.get(id), host),
  feed: mountFeed, saved: mountSaved, stats: mountStats, search: mountSearch, ask: mountAsk, sql: mountSQL, diff: mountDiff, settings: mountSettings,
};
let view = null;

// parse reads an address: {name, params, key}; the same key keeps the view and only moves within it.
function parse(url) {
  const u = new URL(url, location.origin), parts = u.pathname.split('/').filter(Boolean).map(decodeURIComponent), q = u.searchParams;
  const link = /^\/(?:[^/]+\/)?pl\/([a-z0-9]{26})$/.exec(u.pathname);
  if (link) return { name: 'permalink', params: { id: link[1] }, key: u.pathname };
  if (parts[0] === 'c' && parts[1]) return { name: 'channel', params: { id: parts[1], thread: parts[2] === 't' ? parts[3] : '', post: q.get('p') || '', reply: q.get('r') || '' }, key: 'c/' + parts[1] };
  if (parts[0] === 'l' && parts[1]) return { name: 'layout', params: { id: parts[1] }, key: 'l/' + parts[1] };
  if (parts[0] === 'diff' && parts[2]) return { name: 'diff', params: { forge: parts[1], number: parts[2], repo: q.get('repo') || '' }, key: u.pathname + u.search };
  if (parts[0] === 'settings') return { name: 'settings', params: { page: parts[1] || '', item: parts[2] || '' }, key: u.pathname };
  if (parts.length === 1 && VIEWS[parts[0]] && !['channel', 'layout', 'diff'].includes(parts[0])) return { name: parts[0], params: { q: q.get('q') || '' }, key: u.pathname + u.search };
  return { name: '', params: {}, key: '' };
}
function home() {
  const last = app.lastPlace();
  if (last) return last;
  const first = [...store.teamTabs(), ...store.tabs].flatMap(t => t.channels).find(id => store.channel(id) && store.channel(id).type !== 'localdm');
  return first ? channelURL(first) : '/feed';
}

// lastPlace is the address of the conversation or layout last open, '' when it is gone.
app.lastPlace = () => {
  const last = local.get(LAST), { name, params } = parse(last.startsWith('/') ? last : channelURL(last));
  if (name === 'channel' && store.channel(params.id)) return channelURL(params.id);
  return name === 'layout' && layouts.get(params.id) ? layoutURL(params.id) : '';
};
const isStage = r => r.name === 'channel' || r.name === 'layout';
function remember(r) { if (isStage(r)) local.set(LAST, r.name === 'layout' ? layoutURL(r.params.id) : channelURL(r.params.id)); }
let isPassing = false; // the address is only a way to another one, which takes its place in the history
function setAddress(url, replace) {
  const next = new URL(url, location.origin);
  if (next.pathname + next.search !== location.pathname + location.search) window.history[replace || isPassing ? 'replaceState' : 'pushState']({}, '', next);
}

// go opens an address; isFresh starts its view again when it is already open. A conversation of the layout on screen gets
// the focus there, unless it is to be opened alone.
app.go = (url, { replace = false, isFresh = false, alone = false } = {}) => {
  const r = parse(url);
  if (!alone && app.route.name === 'layout' && r.name === 'channel' && app.stage && app.stage.has('channel:' + r.params.id)) { within(r); return; }
  setAddress(url, replace);
  route(isFresh);
};
// moveTo changes the address for what is on screen already: a conversation that became a layout, or the way back.
app.moveTo = (url, { replace = false } = {}) => {
  setAddress(url, replace);
  app.route = parse(url);
  remember(app.route);
  $('#view').className = 'v-' + app.route.name;
  bus.emit('route', app.route);
};

async function route(isFresh = false) {
  const r = parse(location.href);
  if (!r.name) { app.go(home(), { replace: true }); return; }
  if (r.name === 'permalink') {
    const { hash } = location;
    isPassing = true;
    try { openMoment(await openPostID(r.params.id), hash); } catch (e) { ui.errToast(e); app.go(home(), { replace: true }); } finally { isPassing = false; }
    return;
  }
  if (r.name === 'layout' && !layouts.get(r.params.id)) { ui.toast('That layout is closed'); app.go(home(), { replace: true }); return; }
  const isSame = !isFresh && view && app.route.key === r.key;
  app.route = r;
  if (PHONE.matches) document.body.classList.add('no-side');
  if (isSame) { within(r); return; }
  if (view && view.dispose) view.dispose();
  const keepsPanel = ['jira', 'change', 'profile', 'summary'].includes(panel.kind);
  if (panel.kind && (!keepsPanel || r.name === 'diff')) panel.drop();
  $('#view').scrollTop = 0;
  $('#view').className = 'v-' + r.name;
  $('#viewbar').hidden = isStage(r);
  delete document.documentElement.dataset.starts;
  remember(r);
  if (r.name === 'channel') app.channel = r.params.id;
  view = VIEWS[r.name](r.params, $('#view'), $('#viewbar'));
  if (r.name === 'channel') nav.reveal(r.params.id);
  paintTitle();
  bus.emit('route', r);
  if (!r.params.thread && view.focus) view.focus();
}
function paintTitle() { notifier.setTitle(view.title); $('#vtitle').textContent = view.title; }

// within follows an address inside the conversation already open: another thread, a post to show.
function within({ name, params }) {
  if (name !== 'channel') return;
  const { id, thread: root, post, reply } = params, key = 'channel:' + id;
  if (!app.stage.has(key)) app.stage.show(layouts.desk(id)); // it was closed, and something under it stayed
  app.stage.reveal(key);
  if (root) showThread(root, { focusPost: reply });
  else if (panel.kind === 'thread' && app.route.name === 'channel') panel.drop();
  if (post && app.transcript) app.transcript.show(post).catch(ui.errToast);
}

// ---- threads and answering
// showThread brings a thread up where it is on screen, else in the side panel.
function showThread(root, { channel, focusPost = '', reply = null } = {}) {
  const key = 'thread:' + root;
  if (app.stage && app.stage.has(key)) app.stage.reveal(key); // also one that is minimised or behind another
  const open = threadViews().find(t => t.list.rootId === root);
  if (!open) {
    const p = app.transcript && app.transcript.list.find(root);
    panel.open('thread', { channel: channel || (p ? p.channel_id : app.channel), root, focusPost, reply });
    return;
  }
  if (!app.stage || !app.stage.has(key)) panel.focus();
  if (focusPost && focusPost !== root) open.tr.show(focusPost).catch(ui.errToast);
  if (reply) open.composer.replyTo(reply);
}
// A conversation by itself has its thread in the address, so a reload shows it again.
function addressThread(root) {
  if (app.route.name !== 'channel' || (app.stage && root && app.stage.has('thread:' + root))) return;
  setAddress(channelURL(app.route.params.id, root));
  app.route = parse(location.href);
}
app.openThread = (p, reply) => {
  const root = p.root_id || p.id, target = reply || (p.root_id ? p : null);
  if (!app.stage) { openPost(p, { thread: true }); return; }
  addressThread(root);
  showThread(root, { channel: p.channel_id, focusPost: target ? target.id : '' });
};
app.reply = p => {
  const open = threadViews().find(t => t.list.holdsPost(p));
  if (open) { if (p.root_id) open.composer.replyTo(p); else { open.composer.cancel(); open.composer.focus(); } return; }
  if (!app.stage) { openPost(p, { thread: true }); return; }
  addressThread(p.root_id || p.id);
  showThread(p.root_id || p.id, { channel: p.channel_id, reply: p.root_id ? p : null });
};
app.edit = p => {
  const inUse = threadInUse(), open = [inUse, ...(app.composer ? [] : threadViews())].find(t => t && t.list.holdsPost(p));
  const composer = open ? open.composer : app.composer;
  if (composer) composer.edit(p); else openPost(p);
};
// listOf is the list of messages above a composer.
function listOf(composer) {
  if (composer.list) return composer.list; // in a card of the feed
  const t = threadViews().find(x => x.composer === composer);
  if (t) return t.list;
  const pane = app.stage && app.stage.panes.find(x => x.view.composer === composer);
  return pane && pane.view.transcript ? pane.view.transcript.list : null;
}
// editLast edits my newest message, for the up arrow in an empty field.
app.editLast = composer => {
  const list = listOf(composer);
  const mine = list && [...list.posts].reverse().find(p => p.user_id === store.me && !p.delete_at && !p.kind && !p.pending);
  if (mine) composer.edit(mine);
  return !!mine;
};
app.updatePost = p => { for (const l of store.lists.values()) l.replace(p); };
app.markUnreadFrom = p => {
  for (const { view: v } of app.stage ? app.stage.panes : []) if (v.markUnread && v.transcript.list.holds(p.channel_id)) v.markUnread(p);
};
app.answer = (composer, html) => {
  const p = { id: 'answer:' + Date.now(), channel_id: composer.channel, root_id: composer.root, user: 'Mattermost', user_id: '', create_at: Date.now(), kind: 'ephemeral', text: '', html };
  const list = listOf(composer);
  if (list) list.merge([p]);
};
// post is the one the keys work on: under the cursor of the panel or view that has the focus.
app.post = () => {
  const t = threadInUse();
  if (t) return t.tr.current;
  return app.transcript ? app.transcript.current : view && view.post ? view.post() : null;
};
app.postElement = () => { const t = threadInUse(); return t ? t.tr.element() : app.transcript && app.transcript.element(); };
app.pickReaction = async (p, at) => {
  const el = at && at.isConnected ? at : app.postElement(), name = await pickEmoji(el);
  if (name) await react(p, name, !(p.reactions || []).some(r => r.emoji === name && r.mine));
};
app.quickReaction = (p, name) => {
  const known = glyphs.get(name);
  return h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: ':' + name + ':', onclick: () => react(p, name, !(p.reactions || []).some(r => r.emoji === name && r.mine)) }, emoji(name, known));
};
const glyphs = new Map();

app.focusMain = () => { if (view && view.focus) view.focus(); };
app.palette = openPalette;
// pickPlace asks for the conversation of a new panel.
app.pickPlace = onPick => openPalette('goto', '', { onPick });
app.help = openHelp;
app.tour = openTour;
Object.assign(app, { ui, bus, keys, prefs, panel, commands, openURL, channel: '', route: { name: '', params: {}, key: '' }, transcript: null, composer: null, stage: null, showMuted: false });

// ---- the shell
function shell() {
  $('#search-btn').onclick = () => openPalette('goto');
  const paintSearch = () => { const key = keys.first('switcher'); $('#search-btn kbd').textContent = key && kbd(key); $('#search-btn kbd').hidden = !key; };
  paintSearch();
  bus.on('config', () => { paintSearch(); globalKeys(); });
  $('#side-btn').onclick = () => nav.toggle();
  $('#me').onclick = meMenu;
  $('.brand').onclick = e => { e.preventDefault(); app.go('/feed'); };
  if (store.demo) $('.brand').after(h('span.demo-badge', { title: 'A made-up company; nothing here is real' }, 'demo'));
  paintMe();
  for (const ev of ['sidebar', 'statuses', 'person']) bus.on(ev, paintMe);
  bus.on('totals', t => notifier.setCount(t.mentions, t.unread));
  bus.on('index', paintIndex);
  const splitter = $('#splitter');
  splitter.onpointerdown = e => {
    e.preventDefault();
    splitter.setPointerCapture(e.pointerId);
    const side = $('#side'), left = side.getBoundingClientRect().left;
    splitter.onpointermove = m => side.style.setProperty('--side-w', Math.max(170, Math.min(480, m.clientX - left)) + 'px');
    splitter.onpointerup = () => { splitter.onpointermove = null; prefs.set('side.w', parseInt(side.style.getPropertyValue('--side-w'), 10) || ''); };
  };
}
function paintMe() {
  const me = store.self();
  $('#me').replaceChildren(personAvatar(me, 26), statusDot(me.status));
  $('#me').title = personName(me);
}
function meMenu(e) {
  const me = store.self(), r = e.currentTarget.getBoundingClientRect(), custom = me.custom && me.custom.text;
  ctxMenu([
    ...STATUSES.map(([id, name]) => ({ label: name, current: me.status === id, run: () => commands.run('status.' + id) })), '-',
    ...(store.settings.custom_status ? [{ label: custom ? 'Change your status…' : 'Set a custom status…', run: () => commands.run('status.custom') }, ...(custom ? [{ label: 'Clear “' + custom + '”', run: () => commands.run('status.clear') }] : []), '-'] : []),
    { label: 'Your profile', run: () => commands.run('profile') }, { label: 'Saved messages', run: () => app.go('/saved') }, '-',
    { label: 'Theme…', run: () => commands.run('theme.pick') }, { label: 'Settings', hint: kbd('mod+,'), run: () => app.go('/settings') }, { label: 'Keys and commands', hint: kbd(keys.first('help')), run: openHelp },
  ], r.right, r.bottom + 6, { head: h('div.ctx-head', personAvatar(me, 32), h('div.ctx-who', h('div.ctx-name', personName(me)), h('div.dim', '@' + me.username))) });
}
function paintIndex(d) {
  const el = $('#tray');
  if (d.done || d.error) {
    el.replaceChildren();
    ui.toast(d.error ? 'Indexing stopped: ' + d.error : channelTitle(store.channel(d.channel_id)) + ' is indexed: ' + d.count + ' messages', { kind: d.error ? 'err' : 'ok' });
    return;
  }
  el.replaceChildren(h('span.ind', { title: 'Indexing ' + channelTitle(store.channel(d.channel_id)) }, icon('database'), String(d.count)));
}

let globals = null;
function globalKeys() {
  if (globals) globals.dispose();
  const k = globals = keys.scope('global'), g = { input: true, group: 'Everywhere' };
  k.act('switcher', () => openPalette('goto'), { ...g, bar: 'go to' }).act('command_picker', () => openPalette('command'), { ...g, bar: 'commands' }).act('search_all', () => openPalette('search'), { ...g, bar: 'search' });
  if (keys.first('switcher') !== 'meta+k') k.bind('meta+k', () => openPalette('goto'), '', { ...g, hidden: true });
  k.act('help', openHelp, { group: 'Everywhere', bar: 'help' });
  k.act('goto_feed', () => app.go('/feed'), g).act('goto_dm', () => nav.setTab('dm'), g);
  k.act('goto_team', e => { const t = store.teamTabs()[Number(keyOf(e).slice(-1)) - 1]; if (t) nav.setTab(t.id); }, g);
  // ctrl+arrows always move between channels; ctrl+h/j/k/l follow the config's vim_nav.
  const isArrow = s => s.includes('Arrow'), mode = String(store.settings.vim_nav || '').toLowerCase();
  const isOff = ['off', 'none', 'false', 'no', 'disabled'].includes(mode), isReading = ['reading', 'read'].includes(mode);
  for (const [id, run] of [['channel_next', () => nav.step(1)], ['channel_prev', () => nav.step(-1)], ['team_next', () => nav.stepTab(1)], ['team_prev', () => nav.stepTab(-1)]]) {
    k.act(id, run, { ...g, only: isArrow });
    if (!isOff) k.act(id, run, { ...g, only: s => !isArrow(s), input: !isReading, hidden: true });
  }
  k.act('filter', nav.focusFilter, { group: 'Everywhere' }).act('move_team_left', () => nav.moveTab(-1).catch(ui.errToast), { group: 'Everywhere' }).act('move_team_right', () => nav.moveTab(1).catch(ui.errToast), { group: 'Everywhere' });
  k.bind('ctrl+b', () => nav.toggle(), 'show or hide the sidebar', { group: 'Everywhere' }).bind('mod+,', () => app.go('/settings'), 'settings', { ...g });
  k.act('focus_next', () => cycleFocus(1), { group: 'Everywhere' }).act('focus_prev', () => cycleFocus(-1), { group: 'Everywhere' });
}
// mainStops are the places tab stops at between the sidebar and the side panel: every panel on screen.
function mainStops() {
  if (!app.stage) return [[() => $('#main').contains(document.activeElement), app.focusMain]];
  return app.stage.panes.map(p => [() => p.el.contains(document.activeElement), () => { app.stage.focusPane(p.key, false); if (p.view.transcript) p.view.transcript.el.focus(); else if (p.view.focus) p.view.focus(); }]);
}
function cycleFocus(d) {
  const stops = [...(nav.isOpen() ? [[() => $('#side').contains(document.activeElement), nav.focus]] : []), ...mainStops(), ...(panel.kind ? [[panel.hasFocus, () => panel.focus()]] : [])];
  const at = Math.max(0, stops.findIndex(([has]) => has()));
  stops[(at + d + stops.length) % stops.length][1]();
}

// ---- news while the window is in the background
// Tabs tell each other which one has the focus: another one is silent about what its reader sees come in.
const tabs = 'BroadcastChannel' in window ? new BroadcastChannel('mb:tabs') : null;
let isReadElsewhere = false;
function watchTabs() {
  if (!tabs) return;
  const tell = on => tabs.postMessage(on ? 'read' : 'left');
  tabs.onmessage = ({ data }) => { if (data !== 'who') isReadElsewhere = data === 'read'; else if (document.hasFocus()) tell(true); };
  window.addEventListener('focus', () => { isReadElsewhere = false; tell(true); });
  for (const ev of ['blur', 'pagehide']) window.addEventListener(ev, () => tell(false));
  tabs.postMessage('who');
}
// The day in a line over the messages is a word: at midnight today is yesterday.
function watchDay() {
  const now = new Date(), next = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
  setTimeout(() => { for (const l of store.lists.values()) if (l.watched) l.watched(); watchDay(); }, next - now + 1000);
}
function onPost({ post, mentioned }) {
  const c = store.channel(post.channel_id);
  if (post.user_id === store.me || !c || isReadElsewhere || (document.visibilityState === 'visible' && document.hasFocus())) return;
  if (!mentioned && (c.type !== 'D' || c.muted)) return;
  notifier.notify('@' + post.user + (c.type === 'D' ? '' : ' in ' + channelPath(c.id)), snippet(post).slice(0, NOTE_CHARS), { tag: post.id, icon: avatarURL(store.person(post.user_id)), onclick: () => openPost(post) });
}

// Files dropped anywhere on a conversation go to its composer.
function dropZone() {
  let depth = 0;
  const hasFiles = e => e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  const target = e => {
    const at = e.target.closest ? e.target : null, pane = at && at.closest('.pane');
    if (at && at.closest('#panel') && panel.kind === 'thread') return panel.view.composer;
    const card = at && app.cardComposer && at.closest('.feed-card');
    return card ? app.cardComposer(card.dataset.channel, true) : (pane && app.stage && app.stage.pane(pane.dataset.key).view.composer) || app.composer;
  };
  document.addEventListener('dragenter', e => { if (hasFiles(e) && (app.composer || app.cardComposer)) { depth++; document.body.classList.add('dropping'); } });
  document.addEventListener('dragleave', e => { if (hasFiles(e) && --depth <= 0) { depth = 0; document.body.classList.remove('dropping'); } });
  document.addEventListener('dragover', e => { if (hasFiles(e)) e.preventDefault(); });
  document.addEventListener('drop', e => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    depth = 0;
    document.body.classList.remove('dropping');
    const c = target(e);
    if (c) { c.addFiles([...e.dataTransfer.files]); c.focus(); }
  });
}

async function start() {
  let session;
  try { session = await store.load(); } catch (e) {
    $('#view').replaceChildren(h('div.empty', h('h2', 'matterbox could not start'), h('p', e.message), h('button.btn.primary', { type: 'button', onclick: () => location.reload() }, 'Try again')));
    return;
  }
  keys.configure(session.keys);
  keys.setSingle(prefs.get('charkeys') !== 'off');
  theme.attach(prefs);
  theme.fonts.attach(prefs);
  look.attach(prefs);
  const paintHints = () => { document.documentElement.dataset.btnKeys = prefs.get('btnkeys', 'show'); };
  paintHints();
  bus.on('prefs', paintHints);
  layouts.init(session.layouts);
  panel.init();
  panel.register('thread', thread);
  panel.register('file', filePane);
  registerPanels();
  registerRefs();
  registerCommands();
  initContent();
  shell();
  globalKeys();
  nav.init();
  keybar.install(app);
  dropZone();
  watchTabs();
  watchDay();
  bus.on('post', onPost);
  bus.on('dialog', interactiveDialog);
  bus.on('panel:closed', () => {
    if (app.route.name === 'channel' && app.route.params.thread) addressThread('');
    app.focusMain();
  });
  let had = store.channels;
  bus.on('sidebar', () => {
    // A channel left or archived elsewhere goes out of the layouts too. A whole team that is missing may be back in a moment.
    const teams = new Set(Object.values(store.channels).map(c => c.team_id)), left = Object.values(had).filter(c => c.team_id && !store.channel(c.id) && teams.has(c.team_id));
    had = store.channels;
    for (const c of left) forgetChannel(c.id);
    if (app.route.name === 'channel' && !store.channel(app.route.params.id)) app.go('/feed');
    else if (view) paintTitle();
  });
  bus.on('layout-refused', why => ui.toast(why, { kind: 'err' }));
  bus.on('stages', () => queueMicrotask(() => { if (app.stage) paintTitle(); }));
  window.addEventListener('popstate', () => route());
  window.addEventListener('pagehide', prefs.flush);
  document.addEventListener('focusin', () => document.body.classList.toggle('panel-focus', panel.hasFocus()));
  listen();
  api.get('/emoji').then(list => { for (const e of list) glyphs.set(e.name, e.glyph); }).catch(e => console.warn('emoji', e));
  await route();
  $('#top').classList.remove('boot');
  greet();
}
start();
