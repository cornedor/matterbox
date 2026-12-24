// Every command: what the palette lists, the menus run by id, and the slash commands the browser answers itself.
import { conversationsOf, layouts } from './layouts.js';
import { closeLayout, keepAsLayout, newLayout, renameLayout, undoLayouts } from './stage.js';
import { h } from './lib/dom.js';
import { keys } from './lib/keys.js';
import theme from './lib/theme.js';
import { look, LOOKS } from './lib/look.js';
import { plural } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store, prefs } from './store.js';
import { app } from './ctx.js';
import { STATUSES, channelTitle, channelURL, directMessage, isDirect, joinChannel, openChannel, personAvatar } from './channels.js';
import { nav } from './nav.js';
import { copyText } from './content.js';
import { ACTIONS, allowed, labelOf, run as runAction } from './actions.js';
import { PAGES } from './settings/pages.js';
import { channelForm, statusForm, pickPeople } from './dialogs.js';

const list = [];
export const commands = {
  // register({id, title, group, key (an action id) or spec, when, hidden, run(arg)}); title may be a function.
  register: c => { list.push(c); return c; },
  all: () => list.filter(c => !c.hidden && (!c.when || c.when())).map(c => ({ ...c, title: typeof c.title === 'function' ? c.title() : c.title, spec: c.spec || keys.first(c.key) })),
  run(id, arg) {
    const c = list.find(x => x.id === id);
    if (!c) { console.error('no such command', id); return; }
    Promise.resolve().then(() => c.run(arg)).catch(app.ui.errToast);
  },
  // forPost are the open post's own actions, for the palette.
  forPost: () => { const p = app.post(); return p ? ACTIONS.filter(a => allowed(a, p)).map(a => ({ id: a.id || a.name, title: labelOf(a, p), group: 'Message', spec: a.id ? keys.first(a.id) : '', run: () => runAction(a, p, app.postElement()) })) : []; },
};

const here = () => store.channel(app.channel);
const isReal = () => { const c = here(); return !!c && c.type !== 'combined' && c.type !== 'localdm'; };
const isTeam = () => { const c = here(); return !!c && (c.type === 'O' || c.type === 'P'); };
const onChannel = () => !!here() && !!app.stage && !!app.stage.main;
const onLayout = () => !!app.stage && !app.stage.stage.conversation;
const hasThings = id => layouts.things(id || app.channel).length > 0;
const canWrite = () => onChannel() && !!app.composer; // a combined channel has no field
const reg = commands.register;
const teamID = arg => arg || (store.tabs.find(t => t.id === nav.tab && t.kind === 'team') || store.tabs.find(t => t.kind === 'team') || {}).id;

export function registerCommands() {
  // ---- going places
  reg({ id: 'switcher', title: 'Go to a channel or person…', group: 'Go to', key: 'switcher', run: () => app.palette('goto') });
  reg({ id: 'feed', title: 'Feed: every unread message', group: 'Go to', key: 'goto_feed', run: () => app.go('/feed') });
  reg({ id: 'saved', title: 'Saved messages', group: 'Go to', run: () => app.go('/saved') });
  reg({ id: 'search', title: 'Search every message…', group: 'Go to', key: 'search_all', run: () => app.palette('search') });
  reg({ id: 'search.here', title: 'Search in this channel…', group: 'Go to', key: 'search_here', when: onChannel, run: searchHere });
  reg({ id: 'ask', title: 'Ask a question about your messages…', group: 'Go to', when: () => store.settings.ask, run: () => app.go('/ask') });
  reg({ id: 'sql', title: 'SQL on the message cache', group: 'Go to', when: () => store.settings.sql, run: () => app.go('/sql') });
  reg({ id: 'stats', title: 'Message statistics', group: 'Go to', when: () => store.settings.cache, run: () => app.go('/stats') });
  reg({ id: 'settings', title: 'Settings', group: 'Go to', spec: 'mod+,', run: () => app.go('/settings') });
  for (const p of PAGES) reg({ id: 'settings.' + p.id, title: 'Settings: ' + p.name.toLowerCase(), group: 'Settings', run: () => app.go('/settings/' + p.id) });
  reg({ id: 'keys', title: 'Keys and commands', group: 'Go to', key: 'help', run: () => app.help() });
  reg({ id: 'tour', title: 'Welcome tour', group: 'Go to', run: () => app.tour() });

  // ---- channels
  reg({ id: 'dm', title: 'New direct or group message…', group: 'Channel', run: newDM });
  reg({ id: 'channel.create', title: 'Create a channel…', group: 'Channel', run: arg => channelForm({ team: teamID(arg) }) });
  reg({ id: 'channel.join', title: 'Join a channel…', group: 'Channel', run: join });
  reg({ id: 'channel.info', title: 'Channel info', group: 'Channel', key: 'channel_info', when: onChannel, run: id => { if (id && id !== app.channel) openChannel(id); app.panel.open('info', { channel: id || app.channel }); } });
  reg({ id: 'channel.edit', title: 'Edit this channel…', group: 'Channel', when: isTeam, run: id => channelForm({ channel: store.channel(id || app.channel) }) });
  reg({ id: 'channel.invite', title: 'Add people to this channel…', group: 'Channel', when: isTeam, run: invite });
  reg({ id: 'channel.mute', title: () => (here().muted ? 'Unmute this channel' : 'Mute this channel'), group: 'Channel', when: isReal, run: mute });
  reg({ id: 'channel.read', title: 'Mark this channel as read', group: 'Channel', key: 'mark_read', when: onChannel, run: id => api.post('/channels/' + encodeURIComponent(id || app.channel) + '/view') });
  reg({ id: 'channels.read', title: 'Mark everything as read', group: 'Channel', run: readAll });
  reg({ id: 'channel.link', title: 'Copy link to this channel', group: 'Channel', when: onChannel, run: id => copyText(linkTo(store.channel(id || app.channel)), 'Link copied') });
  reg({ id: 'channel.id', title: 'Copy the ID of this channel', group: 'Channel', when: isReal, run: () => copyText(app.channel, 'ID copied') });
  reg({ id: 'channel.index', title: 'Index this channel’s history for search…', group: 'Channel', when: () => isReal() && store.settings.cache, run: index });
  reg({ id: 'summarize', title: 'Summarize this channel…', group: 'Channel', when: () => onChannel() && store.settings.summary, run: summarize });
  reg({ id: 'summarize.feed', title: 'Summarize everything unread', group: 'Channel', when: () => store.settings.summary, run: () => app.panel.open('summary', { channel: '', minutes: 0 }) });
  reg({ id: 'channel.leave', title: 'Leave this channel', group: 'Channel', when: () => isTeam() && !here().default, run: leave });
  reg({ id: 'channel.archive', title: 'Archive this channel…', group: 'Channel', when: () => isTeam() && !here().default, run: archive });

  reg({ id: 'channel.name', title: 'Your own name for this group…', group: 'Channel', when: () => onChannel() && here().type === 'G', run: nameGroup });

  // ---- panels and layouts
  const panelCommand = (id, title, spec, when, args) => reg({ id: 'panel.' + id, title, group: 'Panels', spec, when: () => !!app.stage && when(), run: () => app.stage.act(...args) });
  const isWide = () => app.stage.isWide(), always = () => true;
  panelCommand('right', 'Split to the right…', 'alt+\\', always, ['split', false]);
  panelCommand('below', 'Split below…', 'alt+-', always, ['split', true]);
  panelCommand('zoom', 'Zoom this panel, or put it back', 'alt+z', isWide, ['zoom']);
  panelCommand('turn', 'Turn the split', 'alt+o', isWide, ['turn']);
  panelCommand('minimize', 'Minimise this panel', 'alt+m', isWide, ['minimize']);
  panelCommand('close', 'Close this panel', 'alt+x', () => !app.stage.isAlone(), ['close']);
  panelCommand('rest', 'Close the other panels', '', () => !app.stage.isAlone(), ['rest']);
  reg({ id: 'layout.new', title: 'New layout…', group: 'Panels', run: newLayout });
  reg({ id: 'layout.keep', title: 'Keep these panels as a layout…', group: 'Panels', when: () => onChannel() && !onLayout() && hasThings(), run: id => keepAsLayout(id || app.channel) });
  reg({ id: 'layout.rename', title: 'Rename this layout…', group: 'Panels', when: onLayout, run: () => renameLayout(app.stage.stage) });
  reg({ id: 'layout.close', title: 'Close this layout', group: 'Panels', when: onLayout, run: () => closeLayout(app.stage.stage) });
  reg({ id: 'layout.undo', title: () => 'Undo layout change: ' + layouts.lastChange.toLowerCase(), group: 'Panels', when: () => !!layouts.lastChange, run: undoLayouts });

  // ---- writing
  reg({ id: 'compose', title: 'Write a message', group: 'Writing', key: 'compose', when: canWrite, run: () => app.composer.focus() });
  reg({ id: 'template.insert', title: 'Insert a template…', group: 'Writing', when: canWrite, run: insertTemplate });
  reg({ id: 'template.save', title: 'Save the message as a template…', group: 'Writing', when: () => canWrite() && !!app.composer.text.trim(), run: saveTemplate });
  reg({ id: 'template.delete', title: 'Delete a template…', group: 'Writing', run: deleteTemplate });
  reg({ id: 'kaomoji', title: 'Insert a kaomoji…', group: 'Writing', when: canWrite, run: insertKaomoji });
  reg({ id: 'effect', title: 'Insert a text effect…', group: 'Writing', when: canWrite, run: insertEffect });

  // ---- me
  for (const [id, name] of STATUSES) reg({ id: 'status.' + id, title: 'Status: ' + name.toLowerCase(), group: 'You', run: () => setStatus(id) });
  reg({ id: 'status.custom', title: 'Set a custom status…', group: 'You', when: () => store.settings.custom_status, run: () => statusForm() });
  reg({ id: 'status.clear', title: 'Clear the custom status', group: 'You', when: () => !!store.self().custom, run: () => api.put('/custom-status', { emoji: '', text: '', minutes: 0 }) });
  reg({ id: 'profile', title: 'Your profile', group: 'You', run: () => app.panel.open('profile', { user: store.me }) });

  // ---- the window
  reg({ id: 'side', title: () => (nav.isOpen() ? 'Hide the sidebar' : 'Show the sidebar'), group: 'View', spec: 'ctrl+b', run: () => nav.toggle() });
  reg({ id: 'side.unread', title: () => (prefs.get('side.unread') === 'on' ? 'Sidebar: show all channels' : 'Sidebar: only unread channels'), group: 'View', run: nav.toggleUnread });
  reg({ id: 'theme.next', title: 'Next theme', group: 'View', run: () => { theme.next(); app.ui.toast('Theme: ' + theme.presets.find(p => p.id === theme.current).name); } });
  reg({ id: 'theme.pick', title: 'Theme…', group: 'View', run: pickTheme });
  reg({ id: 'look.pick', title: 'Look…', group: 'View', run: pickLook });
  reg({ id: 'format.bar', title: () => (prefs.get('format.bar') === 'hide' ? 'Show the formatting buttons' : 'Hide the formatting buttons'), group: 'View', run: () => prefs.set('format.bar', prefs.get('format.bar') === 'hide' ? '' : 'hide') });
}

function linkTo(c) {
  const tabs = store.tabs.filter(t => t.kind === 'team'), team = tabs.find(t => t.id === c.team_id);
  if (!store.serverURL || !(team || tabs[0])) return location.origin + channelURL(c.id);
  if (team) return store.serverURL + '/' + team.slug + '/channels/' + c.name;
  return store.serverURL + '/' + tabs[0].slug + '/messages/' + (isDirect(c) ? '@' + (store.person(c.partner) || { username: c.label }).username : c.name);
}
export async function searchHere(id = app.channel) {
  const { prefix } = await api.get('/search-prefix?channel=' + encodeURIComponent(id));
  app.palette('search', prefix);
}
async function newDM() {
  const names = await pickPeople({ title: 'New message to…' });
  if (names && names.length) await directMessage(names.map(n => '@' + n).join(','));
}
async function join(arg) {
  const team = teamID(arg), t = store.tabs.find(x => x.id === team);
  const c = await app.ui.pick({ title: 'Join a channel in ' + (t ? t.name : 'this team'), items: api.get('/teams/' + team + '/joinable'), label: x => x.label, detail: x => x.purpose || '', empty: 'You are in every channel here' });
  if (c) await joinChannel(c.id);
}
async function invite(id = app.channel) {
  const names = await pickPeople({ title: 'Add to ' + channelTitle(store.channel(id)) });
  if (!names || !names.length) return;
  await api.post('/channels/' + id + '/members', { users: names });
  app.ui.toast('Added ' + names.map(n => '@' + n).join(', '), { kind: 'ok' });
  bus.emit('members', id);
}
async function mute(id = app.channel) {
  const on = !store.channel(id).muted;
  await api.post('/channels/' + id + '/mute', { on });
  app.ui.toast(channelTitle(store.channel(id)) + (on ? ' is muted' : ' is no longer muted'), { kind: 'ok' });
}
export async function readAll() {
  const { count } = await api.post('/channels/view-all', { muted: app.showMuted });
  app.ui.toast(count ? plural(count, 'channel') + ' marked as read' : 'Nothing was unread', { kind: 'ok' });
}
const PERIODS = [['30 days', 30], ['90 days', 90], ['1 year', 365], ['Everything', 0]];
async function index(id = app.channel) {
  const p = await app.ui.pick({ title: 'How far back?', items: PERIODS, label: ([name]) => name, create: q => [q, Number(q)], placeholder: 'Pick, or type a number of days' });
  if (!p || Number.isNaN(p[1])) return;
  await api.post('/channels/' + id + '/index', { days: p[1] });
}
const WINDOWS = [['The last hour', 60], ['The last 4 hours', 240], ['The last 24 hours', 1440], ['The last 3 days', 4320], ['The last week', 10080], ['The last 30 days', 43200]];
// windowMinutes reads "2d 4h 30m"; NaN when it is no period.
export function windowMinutes(s) {
  const parts = [...s.matchAll(/(\d+)\s*([dhm])/gi)];
  return parts.length ? parts.reduce((n, [, v, u]) => n + v * { d: 1440, h: 60, m: 1 }[u.toLowerCase()], 0) : NaN;
}
async function summarize(id = app.channel) {
  const w = await app.ui.pick({ title: 'Summarize ' + channelTitle(store.channel(id)), items: WINDOWS, label: ([name]) => name, create: q => [q, windowMinutes(q)], placeholder: 'Pick, or type a period: 2d 4h' });
  if (!w) return;
  if (Number.isNaN(w[1])) { app.ui.toast('Type a period like 2d 4h 30m', { kind: 'err' }); return; }
  app.panel.open('summary', { channel: id, minutes: w[1], period: w[0] });
}
async function leave(id = app.channel) {
  const c = store.channel(id);
  if (c.type === 'P' && !await app.ui.confirm({ title: 'Leave ' + channelTitle(c) + '?', text: 'It is private: someone has to add you to get back in.', ok: 'Leave', danger: true })) return;
  await api.post('/channels/' + id + '/leave');
  forgetChannel(id);
}
async function archive(id = app.channel) {
  const c = store.channel(id);
  if (!await app.ui.confirm({ title: 'Archive ' + channelTitle(c) + '?', text: 'Nobody can write in it any more. An administrator can bring it back.', ok: 'Archive', danger: true })) return;
  await api.del('/channels/' + id);
  forgetChannel(id);
}
// forgetChannel takes a channel that is gone off the screen and out of the layouts.
export function forgetChannel(id) {
  if (app.route.name === 'channel' && app.route.params.id === id) app.go('/feed');
  const s = app.route.name === 'layout' && layouts.get(app.route.params.id);
  layouts.forget(id);
  if (!s || layouts.get(s.id)) return;
  // The layout folded; the page stays with a conversation that is left.
  const next = conversationsOf(s).find(p => p.id !== id);
  app.go(next ? channelURL(next.id) : '/feed', { replace: true, alone: true });
}
// nameGroup gives a group conversation a name only I see, here and in the terminal.
async function nameGroup(id = app.channel) {
  const c = store.channel(id), name = await app.ui.prompt({ title: 'Your own name for this group', value: c.own_name || '', placeholder: 'Empty: the names of who is in it', ok: 'Save' });
  if (name !== null) await api.put('/channels/' + id + '/own-name', { name: name.trim() });
}

// ---- templates
export const templates = async () => Object.entries(await api.get('/templates')).map(([name, body]) => ({ name, body })).sort((a, b) => a.name.localeCompare(b.name));
async function pickTemplate(title) {
  const all = await templates();
  if (!all.length) { app.ui.toast('No templates yet: write a message and save it as one'); return null; }
  return app.ui.pick({ title, items: all, label: t => t.name, detail: t => t.body.split('\n')[0].slice(0, 60) });
}
async function insertTemplate() { const t = await pickTemplate('Insert a template'); if (t) app.composer.insertAtCaret(t.body); }
async function deleteTemplate() {
  const t = await pickTemplate('Delete a template');
  if (!t) return;
  await api.put('/templates', { name: t.name, body: '' });
  app.ui.toast('Template “' + t.name + '” deleted', { kind: 'ok' });
}
async function saveTemplate() {
  const name = await app.ui.prompt({ title: 'Save as a template', placeholder: 'Name, for /tmpl', ok: 'Save' });
  if (!name || !name.trim()) return;
  await api.put('/templates', { name: name.trim(), body: app.composer.text });
  app.ui.toast('Saved: /tmpl ' + name.trim(), { kind: 'ok' });
}
async function insertKaomoji() {
  const k = await app.ui.pick({ title: 'Kaomoji', items: store.kaomoji, label: x => x.name, detail: x => x.text });
  if (k) app.composer.insertAtCaret(k.text);
}
async function insertEffect() {
  const e = await app.ui.pick({ title: 'Text effect', items: store.effects, label: x => x.name + ' ' + x.desc, render: x => h('span.pick-label', h('span.fx.fx-' + x.name, x.name), h('span.pick-detail', ' ' + x.desc)) });
  if (e) app.composer.effect(e.name);
}
async function setStatus(status) {
  await api.put('/status', { status });
  if (store.people[store.me]) store.people[store.me].status = status;
  bus.emit('statuses', { [store.me]: status });
}
async function pickTheme() {
  const before = theme.current, preview = p => theme.set(p.id);
  const picked = await app.ui.pick({ title: 'Theme', items: theme.presets, current: theme.presets.find(p => p.id === before), label: p => p.name, detail: p => p.group, onMove: preview });
  theme.set(picked ? picked.id : before);
}
async function pickLook() {
  const before = look.state();
  const picked = await app.ui.pick({ title: 'Look', items: LOOKS, current: LOOKS.find(l => l.id === look.current.id), label: l => l.name, detail: l => l.desc, onMove: l => look.apply(l.id) });
  if (picked) look.apply(picked.id); else look.restore(before);
}
export const personRow = p => [personAvatar(p, 22), h('span.pick-label', h('b', '@' + p.username), ' ', h('span.dim', p.name || ''))];

// slash answers the commands that need the page; true when it did.
export async function slash(text, composer) {
  const m = /^\/(\S+)\s*([\s\S]*)$/.exec(text), args = m ? m[2].trim() : '';
  switch (m && m[1].toLowerCase()) {
    case 'dm': case 'msg': return slashDM(args, composer);
    case 'search': case 'find': composer.reset(); app.go('/search?q=' + encodeURIComponent(args)); return true;
    case 'help': case 'commands': composer.reset(); app.help(); return true;
    case 'tmpl': case 'template': return slashTemplate(args, composer);
    case 'kaomoji': if (args) return false; composer.reset(); await insertKaomoji(); return true;
    default: return false;
  }
}
async function slashDM(args, composer) {
  const [users, ...rest] = args.split(/\s+/), message = args.slice(users.length).trim();
  if (!users) { composer.reset(); await newDM(); return true; }
  const { id } = await api.post('/dm', { users });
  if (rest.length && message) await api.post('/channels/' + id + '/posts', { message });
  composer.reset();
  await directMessage(users);
  return true;
}
async function slashTemplate(name, composer) {
  const t = name ? (await templates()).find(x => x.name === name) : await pickTemplate('Insert a template');
  if (name && !t) throw new Error('No template named ' + name);
  if (t) composer.setText(t.body);
  composer.focus();
  return true;
}
