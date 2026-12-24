// Starts matterbox in the browser: loads the session, builds the shell, routes addresses to views, and holds the keys
// that work everywhere.
import { h, $, openURL } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import * as ui from './lib/ui.js';
import theme from './lib/theme.js';
import look from './lib/look.js';
import bus from './lib/bus.js';
import api from './lib/api.js';
import * as keybar from './lib/keybar.js';
import * as notifier from './lib/notify.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { store, prefs, listen } from './store.js';
import { app } from './ctx.js';
import { nav } from './nav.js';
import { panel } from './panel.js';
import { commands, registerCommands } from './commands.js';
import { openPalette } from './palette.js';
import { openHelp } from './help.js';
import { initContent } from './content.js';
import { STATUSES, channelTitle, channelPath, channelURL, emoji, openPostID, openPost, personAvatar, personName, statusDot, avatarURL } from './channels.js';
import { pickEmoji } from './emojis.js';
import { react } from './actions.js';
import { snippet } from './message.js';
import { interactiveDialog } from './dialogs.js';
import { thread, threadView } from './thread.js';
import { registerPanels } from './panels.js';
import { registerRefs } from './refs.js';
import { mountChannel } from './view_channel.js';
import { mountFeed, mountSaved, mountStats } from './view_lists.js';
import { mountSearch, mountAsk } from './view_search.js';
import { mountSQL } from './view_sql.js';
import { mountDiff } from './view_diff.js';
import { mountSettings } from './view_settings.js';

const LAST = 'mb:last', NOTE_CHARS = 200;
const PHONE = matchMedia('(max-width: 700px)');

const VIEWS = { channel: mountChannel, feed: mountFeed, saved: mountSaved, stats: mountStats, search: mountSearch, ask: mountAsk, sql: mountSQL, diff: mountDiff, settings: mountSettings };
let view = null;

// parse reads an address: {name, params, key}; the same key keeps the view and only moves within it.
function parse(url) {
  const u = new URL(url, location.origin), parts = u.pathname.split('/').filter(Boolean).map(decodeURIComponent), q = u.searchParams;
  const link = /^\/(?:[^/]+\/)?pl\/([a-z0-9]{26})$/.exec(u.pathname);
  if (link) return { name: 'permalink', params: { id: link[1] }, key: u.pathname };
  if (parts[0] === 'c' && parts[1]) return { name: 'channel', params: { id: parts[1], thread: parts[2] === 't' ? parts[3] : '', post: q.get('p') || '', reply: q.get('r') || '' }, key: 'c/' + parts[1] };
  if (parts[0] === 'diff' && parts[2]) return { name: 'diff', params: { forge: parts[1], number: parts[2], repo: q.get('repo') || '' }, key: u.pathname + u.search };
  if (parts.length === 1 && VIEWS[parts[0]] && !['channel', 'diff'].includes(parts[0])) return { name: parts[0], params: { q: q.get('q') || '' }, key: u.pathname + u.search };
  return { name: '', params: {}, key: '' };
}
function home() {
  const last = localStorage.getItem(LAST);
  if (last && store.channel(last)) return channelURL(last);
  const first = [...store.teamTabs(), ...store.tabs].flatMap(t => t.channels).find(id => store.channel(id) && store.channel(id).type !== 'localdm');
  return first ? channelURL(first) : '/feed';
}

// go opens an address; isFresh starts its view again when it is already open.
app.go = (url, { replace = false, isFresh = false } = {}) => {
  const next = new URL(url, location.origin);
  if (next.pathname + next.search !== location.pathname + location.search) window.history[replace ? 'replaceState' : 'pushState']({}, '', next);
  route(isFresh);
};

async function route(isFresh = false) {
  const r = parse(location.href);
  if (!r.name) { app.go(home(), { replace: true }); return; }
  if (r.name === 'permalink') {
    try { await openPostID(r.params.id); } catch (e) { ui.errToast(e); app.go(home(), { replace: true }); }
    return;
  }
  const isSame = !isFresh && view && app.route.key === r.key;
  app.route = r;
  if (isSame) { within(r); return; }
  if (view && view.dispose) view.dispose();
  const keepsPanel = ['jira', 'change', 'profile', 'summary'].includes(panel.kind);
  if (panel.kind && (!keepsPanel || r.name === 'diff')) panel.drop();
  $('#view').scrollTop = 0;
  $('#view').className = 'v-' + r.name;
  if (r.name === 'channel') { localStorage.setItem(LAST, r.params.id); app.channel = r.params.id; }
  if (PHONE.matches) document.body.classList.add('no-side');
  view = VIEWS[r.name](r.params, $('#view'), $('#viewbar'));
  notifier.setTitle(view.title);
  $('#vtitle').textContent = view.title;
  bus.emit('route', r);
  if (!r.params.thread && view.focus) view.focus();
}
// within follows an address inside the channel already open: another thread, a post to show.
function within({ params }) {
  const { thread: root, post, reply } = params;
  if (root && !(panel.kind === 'thread' && panel.params.root === root)) openThreadPanel(root, { focusPost: reply });
  else if (root && reply) panel.view.tr.show(reply).catch(ui.errToast);
  else if (!root && panel.kind === 'thread') panel.drop();
  if (post && app.transcript) app.transcript.show(post).catch(ui.errToast);
}
function openThreadPanel(root, opts = {}) {
  const p = app.transcript && app.transcript.list.find(root);
  panel.open('thread', { channel: p ? p.channel_id : app.channel, root, ...opts });
}

// ---- threads and answering
app.openThread = (p, reply) => {
  const root = p.root_id || p.id;
  if (app.route.name !== 'channel') { openPost(p, { thread: true }); return; }
  const target = reply || (p.root_id ? p : null);
  window.history.pushState({}, '', channelURL(app.channel, root));
  app.route = parse(location.href);
  panel.open('thread', { channel: p.channel_id, root, focusPost: target ? target.id : '' });
};
app.reply = p => {
  const open = threadView();
  if (open && open.list.holdsPost(p)) { if (p.root_id) open.composer.replyTo(p); else { open.composer.cancel(); open.composer.focus(); } return; }
  if (app.route.name !== 'channel') { openPost(p, { thread: true }); return; }
  window.history.pushState({}, '', channelURL(app.channel, p.root_id || p.id));
  app.route = parse(location.href);
  panel.open('thread', { channel: p.channel_id, root: p.root_id || p.id, reply: p.root_id ? p : null });
};
app.edit = p => {
  const open = threadView(), composer = open && (panel.hasFocus() || !app.composer) && open.list.holdsPost(p) ? open.composer : app.composer;
  if (composer) composer.edit(p); else openPost(p);
};
// editLast edits my newest message, for the up arrow in an empty field.
app.editLast = composer => {
  const list = composer.root ? app.threadList : app.transcript && app.transcript.list;
  const mine = list && [...list.posts].reverse().find(p => p.user_id === store.me && !p.delete_at && !p.kind && !p.pending);
  if (mine) composer.edit(mine);
  return !!mine;
};
app.updatePost = p => { for (const l of store.lists.values()) l.replace(p); };
app.markUnreadFrom = p => { if (view && view.markUnread && app.transcript && app.transcript.list.holds(p.channel_id)) view.markUnread(p); };
app.answer = (composer, html) => {
  const p = { id: 'answer:' + Date.now(), channel_id: composer.channel, root_id: composer.root, user: 'Mattermost', user_id: '', create_at: Date.now(), kind: 'ephemeral', text: '', html };
  const list = composer.root ? app.threadList : app.transcript && app.transcript.list;
  if (list) list.merge([p]);
};
// post is the one the keys work on: under the cursor of the panel or view that has the focus.
app.post = () => {
  const t = threadView();
  if (t && panel.hasFocus()) return t.tr.current;
  return app.transcript ? app.transcript.current : view && view.post ? view.post() : null;
};
app.postElement = () => { const t = threadView(); return t && panel.hasFocus() ? t.tr.element() : app.transcript && app.transcript.element(); };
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
app.help = openHelp;
Object.assign(app, { ui, bus, keys, prefs, panel, commands, openURL, channel: '', route: { name: '', params: {}, key: '' }, transcript: null, composer: null, threadList: null, showMuted: false });

// ---- the shell
function shell() {
  $('#search-btn').onclick = () => openPalette('goto');
  $('#search-btn kbd').textContent = kbd(keys.first('switcher'));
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

function globalKeys() {
  const k = keys.scope('global'), g = { input: true, group: 'Everywhere' };
  k.act('switcher', () => openPalette('goto'), { ...g, bar: 'go to' }).act('command_picker', () => openPalette('command'), { ...g, bar: 'commands' }).act('search_all', () => openPalette('search'), { ...g, bar: 'search' });
  if (keys.first('switcher') !== 'meta+k') k.bind('meta+k', () => openPalette('goto'), '', { ...g, hidden: true });
  k.act('help', openHelp, { group: 'Everywhere', bar: 'help' });
  k.act('goto_feed', () => app.go('/feed'), g).act('goto_dm', () => nav.setTab('dm'), g);
  k.act('goto_team', e => { const t = store.teamTabs()[Number(e.key.slice(-1)) - 1]; if (t) nav.setTab(t.id); }, g);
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
function cycleFocus(d) {
  const stops = [...(nav.isOpen() ? [[() => $('#side').contains(document.activeElement), nav.focus]] : []), [() => $('#main').contains(document.activeElement), () => (app.transcript ? app.transcript.el.focus() : app.focusMain())], ...(panel.kind ? [[panel.hasFocus, () => panel.focus()]] : [])];
  const at = Math.max(0, stops.findIndex(([has]) => has()));
  stops[(at + d + stops.length) % stops.length][1]();
}

// ---- news while the window is in the background
function onPost({ post, mentioned }) {
  const c = store.channel(post.channel_id);
  if (post.user_id === store.me || !c || (document.visibilityState === 'visible' && document.hasFocus())) return;
  if (!mentioned && (c.type !== 'D' || c.muted)) return;
  notifier.notify('@' + post.user + (c.type === 'D' ? '' : ' in ' + channelPath(c.id)), snippet(post).slice(0, NOTE_CHARS), { tag: post.id, icon: avatarURL(store.person(post.user_id)), onclick: () => openPost(post) });
}

// Files dropped anywhere on a conversation go to its composer.
function dropZone() {
  let depth = 0;
  const hasFiles = e => e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  const target = e => { const t = threadView(); return t && e.target.closest && e.target.closest('#panel') ? t.composer : app.composer; };
  document.addEventListener('dragenter', e => { if (hasFiles(e) && app.composer) { depth++; document.body.classList.add('dropping'); } });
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
  panel.init();
  panel.register('thread', thread);
  registerPanels();
  registerRefs();
  registerCommands();
  initContent();
  shell();
  globalKeys();
  nav.init();
  keybar.install(app);
  dropZone();
  bus.on('post', onPost);
  bus.on('dialog', interactiveDialog);
  bus.on('panel:closed', () => {
    if (app.route.name === 'channel' && app.route.params.thread) { window.history.pushState({}, '', channelURL(app.channel)); app.route = parse(location.href); }
    app.focusMain();
  });
  bus.on('sidebar', () => { if (app.route.name === 'channel' && !store.channel(app.channel)) app.go('/feed'); });
  window.addEventListener('popstate', () => route());
  window.addEventListener('pagehide', prefs.flush);
  document.addEventListener('focusin', () => document.body.classList.toggle('panel-focus', panel.hasFocus()));
  listen();
  api.get('/emoji').then(list => { for (const e of list) glyphs.set(e.name, e.glyph); }).catch(e => console.warn('emoji', e));
  await route();
  $('#top').classList.remove('boot');
}
start();
