// How channels and people are shown and opened: names, icons, links, the direct message with somebody.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { avatar as picture } from './lib/badge.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store } from './store.js';
import { app } from './ctx.js';

const ICONS = { O: 'hash', P: 'lock', G: 'users', combined: 'layers', localdm: 'at-sign', D: 'at-sign' };
export const channelIcon = c => icon(ICONS[c.type] || 'hash');
export const isDirect = c => !!c && (c.type === 'D' || c.type === 'localdm');
// label is a channel's name as HTML when it carries text effects, else as text.
export function channelLabel(c) {
  const el = h('span.ch-label', c.label);
  if (c.label_fx) el.innerHTML = c.label_fx;
  return el;
}
export const channelTitle = c => (!c ? 'Channel' : isDirect(c) ? '@' + c.label : c.type === 'O' || c.type === 'P' ? '#' + c.label : c.label);
// channelPath is where a channel lives: "Harbor / #incidents".
export function channelPath(id) {
  const c = store.channel(id), tab = store.tabs.find(t => t.kind === 'team' && c && t.id === c.team_id);
  return (tab ? tab.name + ' / ' : '') + channelTitle(c);
}

export const personName = p => (p ? p.name || p.nickname || p.username : 'Somebody');
export const avatarURL = p => (p && p.id ? '/api/avatar/' + p.id + (p.picture_at ? '?v=' + p.picture_at : '') : '');
export const personAvatar = (p, size) => picture(p ? p.username : '?', avatarURL(p), size);
export const STATUSES = [['online', 'Online'], ['away', 'Away'], ['dnd', 'Do not disturb'], ['offline', 'Offline']];
export const statusName = s => (STATUSES.find(([id]) => id === s) || STATUSES[3])[1];
export const statusDot = s => h('i.dot.' + (s || 'offline'), { title: statusName(s) });
// liveDot is a dot that follows somebody's presence for as long as it is on the page; without one known it is hidden.
export const liveDot = id => paintDot(h('i', { dataset: { who: id } }));
function paintDot(el) {
  const p = store.person(el.dataset.who), s = p && p.status;
  el.className = 'dot live ' + (s || 'unknown');
  el.title = s ? statusName(s) : '';
  return el;
}
for (const ev of ['statuses', 'person', 'people', 'sidebar']) bus.on(ev, () => document.querySelectorAll('.dot.live').forEach(paintDot));
export function customStatus(p) {
  const c = p && p.custom;
  if (!c || (c.expires_at && new Date(c.expires_at) < new Date())) return null;
  return h('span.cstatus', { title: c.text }, emoji(c.emoji || 'speech_balloon', c.glyph));
}
export function emoji(name, glyph) {
  return glyph ? h('span.emoji', { title: ':' + name + ':' }, glyph)
    : h('img.emoji', { src: '/api/emoji/' + encodeURIComponent(name), alt: ':' + name + ':', title: ':' + name + ':', loading: 'lazy' });
}

export const channelURL = (id, root) => '/c/' + encodeURIComponent(id) + (root ? '/t/' + root : '');

// openChannel goes to a channel, alone unless the layout on screen may show it; a direct message nobody started yet is made first.
export async function openChannel(id, opts = {}) {
  const c = store.channel(id);
  if (c && c.type === 'localdm') { await directMessage(c.name); return; }
  store.opens[id] = (store.opens[id] || 0) + 1;
  const isOpen = !!app.transcript && app.channel === id;
  app.go(channelURL(id) + (opts.post ? '?p=' + opts.post : ''), { alone: opts.alone });
  if (isOpen && !opts.post) await app.transcript.present(); // it keeps its view, so its place too
}
export async function directMessage(users) {
  const { id } = await api.post('/dm', { users });
  if (!store.channel(id)) store.adopt(await api.get('/session'));
  app.go(channelURL(id));
}
export async function openNamed(name, team) {
  const r = await api.get('/channel-by-name?team=' + encodeURIComponent(team || '') + '&name=' + encodeURIComponent(name));
  if (r.joined) { await openChannel(r.id); return; }
  if (!await app.ui.confirm({ title: 'Join ' + r.label + '?', text: 'You are not in this channel yet.', ok: 'Join' })) return;
  await joinChannel(r.id);
}
export async function joinChannel(id) {
  await api.post('/channels/' + id + '/join');
  if (!store.channel(id)) store.adopt(await api.get('/session'));
  app.go(channelURL(id));
}

// openPost shows a post where it was said: the channel around it, and its thread when it is a reply.
export async function openPost(p, { thread = false } = {}) {
  app.go(channelURL(p.channel_id, thread || p.root_id ? p.root_id || p.id : '') + '?p=' + (p.root_id || p.id) + (p.root_id ? '&r=' + p.id : ''));
}
export async function openPostID(id) {
  const p = await api.get('/posts/' + id);
  await openPost(p);
  return p;
}

// permalink is the link Mattermost itself uses, so colleagues on any client can open it.
export function permalink(p) {
  const c = store.channel(p.channel_id), teams = store.tabs.filter(t => t.kind === 'team');
  const team = teams.find(t => c && t.id === c.team_id) || teams[0];
  return (store.serverURL || location.origin) + '/' + (team ? team.slug : '_redirect') + '/pl/' + p.id;
}
