// The smaller panels: a channel's info, a person, the earlier versions of a message, a summary by the model.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { bytes, dateTime, full, plural, shortTime } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { content, copyText } from './content.js';
import { snippet } from './message.js';
import { FILE_ICONS, isVector, openFile } from './preview.js';
import { channelLabel, channelIcon, channelTitle, customStatus, directMessage, emoji, openPost, personAvatar, personName, statusDot, statusName } from './channels.js';
import { channelMenu } from './nav.js';
import { ctxMenu } from './lib/ctxmenu.js';

const loading = () => h('div.empty', 'Loading…');
const section = (title, ...kids) => h('section.pn-sec', h('h3', title), kids);
const facts = rows => h('dl.facts', rows.filter(([, v]) => v).flatMap(([k, v]) => [h('dt', k), h('dd', v)]));
// fill shows what load() gives in the panel's body, or why it could not.
function fill(el, load, draw) {
  load().then(d => { if (el.isConnected) el.replaceChildren(...[].concat(draw(d)).filter(Boolean)); }, e => el.replaceChildren(h('div.empty', e.message)));
}
const body = () => h('div.pn-body', { tabindex: -1 }, loading());

const MEMBERS_SHOWN = 60;
function info({ channel }) {
  const el = body(), c = store.channel(channel);
  const tile = f => (f.kind === 'image' ? h('button.media', { type: 'button', title: f.name, onclick: () => openFile(f, media, { channel }) }, h('img', { src: '/api/files/' + f.id + (f.preview ? '/preview' : isVector(f) ? '?image=1' : ''), alt: f.name, loading: 'lazy', onerror: e => e.target.replaceWith(icon('image')) }))
    : h('button.media.doc', { type: 'button', title: f.name + ' · ' + bytes(f.size), onclick: () => openFile(f, media, { channel }) }, icon(FILE_ICONS[f.kind] || 'file'), h('span', f.name)));
  let media = [];
  const load = () => fill(el, () => api.get('/channels/' + encodeURIComponent(channel) + '/info'), d => {
    media = d.files || [];
    const names = [...(d.members || [])].sort((a, b) => a.username.localeCompare(b.username)), more = names.length - MEMBERS_SHOWN;
    const list = h('div.people', names.slice(0, MEMBERS_SHOWN).map(personButton));
    return [
      c.header && section('Header', content(c.header, 'div.md.info-head')),
      c.purpose && section('Purpose', h('p', c.purpose)),
      d.pinned && d.pinned.length > 0 && section('Pinned', d.pinned.map(p => h('button.pinned', { type: 'button', onclick: () => openPost(p).catch(app.ui.errToast) }, icon('pin'), h('span', h('b', '@' + p.user + ' '), snippet(p)), h('time', shortTime(p.create_at))))),
      section(plural(names.length, 'member'), list, more > 0 && h('button.btn', { type: 'button', onclick: e => { e.currentTarget.remove(); list.append(...names.slice(MEMBERS_SHOWN).map(personButton)); } }, 'Show ' + more + ' more'),
        (c.type === 'O' || c.type === 'P') && h('button.btn', { type: 'button', onclick: () => app.commands.run('channel.invite', channel) }, icon('user-plus'), 'Add people')),
      media.length > 0 && section('Files', h('div.medias', media.map(tile))),
      section('Details', facts([['Created', c.create_at > 1 ? full(c.create_at) : ''], ['In links', c.team_id ? '~' + c.name : ''], ['ID', c.id]])),
    ];
  });
  load();
  const off = bus.on('members', id => { if (id === channel) load(); });
  return {
    title: h('span.row', channelIcon(c), channelLabel(c)), el, focus: () => el.focus(), dispose: off,
    actions: h('button.btn.ghost.sq', { title: 'What you can do here', onclick: e => { const r = e.currentTarget.getBoundingClientRect(); ctxMenu(channelMenu(channel), r.left, r.bottom + 4); } }, icon('ellipsis')),
  };
}
const personButton = p => h('button.person', { type: 'button', onclick: () => app.panel.open('profile', { user: p.id }, { stack: true }) },
  personAvatar(p, 26), statusDot(p.status), h('span.person-name', h('b', p.username), h('span.dim', p.name || '')), customStatus(p), p.bot && h('span.chip', 'bot'));

function profile({ user }) {
  const el = body();
  fill(el, () => api.get('/users/' + encodeURIComponent(user)), p => {
    store.people[p.id] = { ...store.people[p.id], ...p };
    const c = p.custom, isMe = p.id === store.me;
    return [
      h('div.pf-head', personAvatar(p, 88), h('div', h('h2', personName(p)), h('div.dim', '@' + p.username), h('div.pf-status', statusDot(p.status), statusName(p.status)))),
      c && h('div.pf-custom', emoji(c.emoji || 'speech_balloon', c.glyph), ' ', c.text, c.expires_at && !c.expires_at.startsWith('0001') ? h('span.dim', ' until ' + dateTime(c.expires_at)) : null),
      h('div.row.pf-acts',
        h('button.btn.primary', { type: 'button', onclick: () => directMessage('@' + p.username).catch(app.ui.errToast) }, icon('message-square'), isMe ? 'Notes to yourself' : 'Message'),
        h('button.btn', { type: 'button', onclick: () => app.go('/search?q=' + encodeURIComponent('from:' + p.username + ' ')) }, icon('search'), 'Messages'),
        isMe && h('button.btn', { type: 'button', onclick: () => app.commands.run('status.custom') }, icon('smile'), 'Status')),
      facts([['Role', p.position], ['Nickname', p.nickname], ['E-mail', p.email && h('a', { href: 'mailto:' + p.email }, p.email)], ['Local time', p.local_time && p.local_time + (p.timezone ? ' · ' + p.timezone : '')], ['Roles', p.roles],
        ['Account', p.bot ? 'A bot' : p.inactive ? 'Deactivated' : ''], ['Member since', p.create_at > 1 ? full(p.create_at).replace(/ at .*/, '') : ''], ['ID', p.id]]),
    ];
  });
  return { title: 'Profile', el, focus: () => el.focus() };
}

function history({ post }) {
  const el = body();
  fill(el, () => api.get('/posts/' + post.id + '/history'), list => (list && list.length ? list.reverse().map((v, i) => h('article.version', h('header', h('b', i ? 'Before' : 'Now'), h('time', { title: full(v.at) }, dateTime(v.at)), h('span.spacer'), h('button.btn.ghost.sq', { type: 'button', title: 'Copy', onclick: () => copyText(v.text) }, icon('copy'))), content(v.html))) : h('div.empty', 'No earlier versions are known')));
  return { title: 'Earlier versions', el, focus: () => el.focus() };
}

const THINKING_SHOWN = 600;
function summary({ channel, minutes, period }) {
  const el = body(), stop = new AbortController(), c = store.channel(channel);
  const state = h('div.ai-state', icon('sparkles'), h('span', 'Collecting messages…')), out = h('div.ai-out'), think = h('div.ai-think');
  let text = '';
  const copy = h('button.btn.ghost.sq', { type: 'button', title: 'Copy the summary', disabled: true, onclick: () => copyText(text, 'Summary copied') }, icon('copy'));
  const redo = h('button.btn.ghost.sq', { type: 'button', title: 'Again', onclick: () => app.panel.open('summary', { channel, minutes, period }) }, icon('refresh-cw'));
  el.replaceChildren(state, think, out);
  api.stream('/summary', { channel_id: channel, minutes, muted: app.showMuted }, m => {
    if (m.error) throw new Error(m.error);
    if (m.state === 'thinking') state.lastChild.textContent = 'Reading ' + plural(m.count, 'message') + '…';
    if (m.thinking) think.textContent = (think.textContent + m.thinking).slice(-THINKING_SHOWN);
    if (m.html) { think.textContent = ''; out.replaceChildren(content(m.html)); }
    if (!m.done) return;
    text = m.text || '';
    copy.disabled = !text;
    state.classList.add('done');
    state.lastChild.textContent = m.count ? 'From ' + plural(m.count, 'message') + (period ? ' · ' + period.toLowerCase() : '') : 'Nothing to summarize';
  }, stop.signal).catch(e => { if (e.name !== 'AbortError') { state.classList.add('err'); state.lastChild.textContent = e.message; } });
  return { title: h('span', 'Summary ', h('span.dim', c ? channelTitle(c) : 'everything unread')), actions: [copy, redo], el, focus: () => el.focus(), dispose: () => stop.abort() };
}

export function registerPanels() {
  app.panel.register('info', info);
  app.panel.register('profile', profile);
  app.panel.register('history', history);
  app.panel.register('summary', summary);
}
