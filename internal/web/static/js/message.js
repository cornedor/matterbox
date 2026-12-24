// One post as DOM: who and when, the text, then attachments, files, reactions and the thread under it.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { avatar as picture } from './lib/badge.js';
import api from './lib/api.js';
import look from './lib/look.js';
import { time, full, bytes, plural, shortTime, hue } from './lib/fmt.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { expectDialog } from './dialogs.js';
import { content } from './content.js';
import { channelTitle, personAvatar, liveDot, statusDot, customStatus, emoji, permalink } from './channels.js';
import { openFile, fileMenu, isVector, speed, FILE_ICONS } from './preview.js';
import { linkCard } from './links.js';
import { refChip } from './refchip.js';
import { react } from './actions.js';

const SNIPPET = 140;
// snippet is a message as one line of plain text, its spoilers covered.
export function snippet(p) {
  const doc = new DOMParser().parseFromString(p.html || '', 'text/html');
  for (const el of doc.querySelectorAll('.fx-spoiler')) el.textContent = '▒▒▒';
  for (const el of doc.querySelectorAll('img.emoji')) el.replaceWith(el.alt);
  return (doc.body.textContent.trim() || p.text || (p.files || []).map(f => f.name).join(', ') || 'a message').replace(/\s+/g, ' ').slice(0, SNIPPET);
}

// message builds a row. opts: grouped (same author, no head), quote (the post it answers), channel (show where it was
// said), thread (in the thread panel), compact (the time, the name and the text in columns), path (where a hit was found).
export function message(p, opts = {}) {
  const cls = [opts.grouped && 'grp', opts.compact && 'cols', opts.depth && !opts.thread && 'reply', p.kind === 'me' ? 'emote' : p.kind, p.bot && 'bot', p.user_id === store.me && 'me', p.delete_at && 'deleted', p.pending && 'pending', p.priority && 'prio-' + p.priority].filter(Boolean);
  const main = h('div.msg-main', opts.quote && quoteLine(opts.quote), !opts.grouped && !opts.compact && head(p, opts), body(p), !p.delete_at && extras(p, opts));
  return h('article.msg', { class: cls.join(' '), dataset: { id: p.id }, style: { '--hue': hue(p.user || ''), '--depth': opts.depth || 0 } },
    opts.compact ? [timeLink(p), nameCell(p), main, h('div.msg-marks', marks(p, opts))] : [gutter(p, opts), main, opts.grouped && h('div.msg-marks', marks(p, opts))]);
}

// folded is one row for a run of replies to the same thread. root is the message they answer, as far as it is known.
export function folded(run, root, opts) {
  const last = run[run.length - 1], people = [...new Map(run.map(p => [p.user, p])).values()], names = people.map(p => nameOf(p));
  const who = names.length > 3 ? [...names.slice(0, 2), h('b', plural(names.length - 2, 'other'))] : names;
  const main = h('div.msg-main', h('button.msg-fold', { type: 'button', tabindex: -1, title: 'Open the thread', onclick: () => app.openThread(run[0]) },
    h('span.fold-faces', people.slice(0, 3).map(p => portrait(p, 18))),
    h('span.fold-who', who.flatMap((n, i) => (i ? [i === who.length - 1 ? ' and ' : ', ', n] : [n])), root.user ? [' replied to ', nameOf(root, '@')] : ' replied in a thread'),
    h('span.fold-text', snippet(last)), run.length > 1 && h('span.fold-n', plural(run.length, 'reply'))));
  return h('article.msg.folded' + (opts.compact ? '.cols' : ''), { dataset: { id: run[0].id } },
    opts.compact ? [timeLink(last), h('span.msg-who', icon('messages-square')), main, h('div.msg-marks')] : [h('div.msg-gut', icon('messages-square')), main, timeLink(last)]);
}
const nameOf = (p, at = '') => h('b.tinted', { style: { '--hue': hue(p.user || '') } }, at + p.user);

const profile = p => app.panel.open('profile', { user: p.user_id }, { stack: app.panel.hasFocus() });
// portrait is the picture of who wrote a post: a webhook's own, or the person's.
function portrait(p, size) {
  if (p.icon) return picture(p.user, p.icon, size);
  return personAvatar(store.person(p.user_id) || { username: p.user, id: p.user_id }, size);
}
// presence is the dot of a person; integrations have none.
// A made-up post (look_preview.js) brings its own.
const presence = p => (p.presence ? statusDot(p.presence) : p.bot || p.icon || !p.user_id ? null : liveDot(p.user_id));

function gutter(p, opts) {
  if (opts.grouped) return h('div.msg-gut', h('time.msg-t', { title: full(p.create_at) }, time(p.create_at)));
  if (p.kind === 'system') return h('div.msg-gut', icon('info'));
  const who = store.person(p.user_id);
  return h('div.msg-gut', h('button.msg-ava', { type: 'button', tabindex: -1, title: who ? who.name || who.username : p.user, onclick: () => profile(p) },
    p.kind === 'ephemeral' && !who ? icon('bot') : portrait(p, 32), presence(p)));
}
const nameButton = p => h('button.msg-name', { type: 'button', tabindex: -1, title: (store.person(p.user_id) || {}).name, onclick: () => profile(p) }, p.user || 'Mattermost');
const nameCell = p => h('span.msg-who', p.kind === 'system' ? icon('info') : [presence(p), nameButton(p)]);
const timeLink = (p, text = time(p.create_at)) => h('a.msg-t', { href: permalink(p), title: full(p.create_at) }, text);

function head(p, opts) {
  const day = shortTime(p.create_at);
  return h('header.msg-head', presence(p), nameButton(p), customStatus(store.person(p.user_id)), opts.path && h('span.msg-path', opts.path),
    timeLink(p, opts.path && !day.includes(':') ? day + ' ' + time(p.create_at) : time(p.create_at)), marks(p, opts));
}
function marks(p, opts) {
  const c = opts.channel && store.channel(p.channel_id);
  return [
    p.bot && !opts.grouped && h('span.chip', 'bot'),
    c && h('a.chip.msg-ch', { href: '/c/' + p.channel_id, onclick: e => { e.preventDefault(); app.go('/c/' + p.channel_id); } }, channelTitle(c)),
    p.edit_at && h('button.msg-edited', { type: 'button', tabindex: -1, title: 'Edited ' + full(p.edit_at) + ' · show earlier versions', onclick: () => app.panel.open('history', { post: p }, { stack: app.panel.hasFocus() }) }, 'edited'),
    p.priority && h('span.chip.prio', p.priority),
    p.kind === 'ephemeral' && h('span.msg-only', 'only you see this'),
    p.pinned && h('span.msg-flag', { title: 'Pinned to this channel' }, icon('pin', true)),
    p.saved && h('span.msg-flag', { title: 'Saved' }, icon('bookmark', true)),
  ];
}

const quoteLine = q => h('button.msg-quote', { type: 'button', tabindex: -1, onclick: () => (q.jump ? q.jump() : app.openThread(q.post, q.reply)), title: q.jump ? 'Show it' : 'Open the thread' },
  icon('corner-down-right'), q.post.user ? nameOf(q.post, '@') : h('b', 'thread'), h('span', q.post.user ? snippet(q.post) : 'Open the thread'));

function body(p) {
  if (p.delete_at) return h('div.msg-body.gone', icon('trash-2'), ' This message was deleted');
  if (!p.html) return null;
  return content(p.html, 'div.msg-body.md');
}

function extras(p, opts) {
  return [
    (p.previews || []).map(linkCard),
    (p.attachments || []).map(a => attachment(p, a)),
    p.files && p.files.length > 0 && files(p.files, p.channel_id),
    p.refs && p.refs.length > 0 && h('div.msg-refs', p.refs.map(refChip)),
    p.reactions && p.reactions.length > 0 && reactions(p),
    !opts.thread && !p.root_id && p.replies > 0 && h('button.msg-replies', { type: 'button', tabindex: -1, onclick: () => app.openThread(p) }, icon('message-circle'), plural(p.replies, 'reply')),
  ];
}

function reactions(p) {
  return h('div.msg-reacts', p.reactions.map(r => h('button.react' + (r.mine ? '.mine' : ''), {
    type: 'button', tabindex: -1, title: r.users.map(u => '@' + u).join(', ') + ' · :' + r.emoji + ':', 'aria-pressed': String(!!r.mine), onclick: () => react(p, r.emoji, !r.mine),
  }, emoji(r.emoji, r.glyph), String(r.users.length))),
  h('button.react.add', { type: 'button', tabindex: -1, title: 'React', onclick: e => app.pickReaction(p, e.currentTarget) }, icon('smile')));
}

// ---- files
// The largest a thumbnail gets, in pixels; look.css has the heights too, for pictures whose size is not known.
const THUMBS = { small: [220, 160], normal: [460, 320], large: [720, 520] };
// files are the tiles of a message's files; channel is where it was sent, for a panel or a link to a moment.
// What shows a picture comes first; the rest gets a row of its own below, so no small card floats beside a tall video.
export function files(list, channel) {
  const tiles = list.filter(isTile), cards = list.filter(f => !isTile(f)), tile = f => fileTile(f, list, channel);
  return h('div.files', tiles.map(tile), cards.length > 0 && h('div.file-cards', cards.map(tile)));
}
const isTile = f => f.kind === 'video' || f.kind === 'model' || f.kind === 'image' && look.get('thumbs') !== 'off';
function fileTile(f, all, channel) {
  const open = e => { e.preventDefault(); openFile(f, all, { channel }); }, oncontextmenu = f.src ? null : e => fileMenu(e, f, all, channel);
  const url = f.src || '/api/files/' + f.id;
  if (f.kind === 'image' && isTile(f)) {
    const [maxW, maxH] = THUMBS[look.get('thumbs')];
    const scale = Math.min(1, maxW / (f.width || maxW), maxH / (f.height || maxH));
    const size = f.width ? { width: Math.round(f.width * scale) + 'px', aspectRatio: f.width + '/' + f.height } : {};
    const isSmall = f.preview && !/gif/.test(f.mime), drawn = !f.src && isVector(f), src = isSmall ? url + '/preview' : drawn ? url + '?image=1' : url;
    // Not every browser has every format: then it is a file like any other.
    const onerror = isSmall || f.src ? null : () => el.replaceWith(h('div.file-cards', fileCard(f, url, open, oncontextmenu)));
    const el = h('a.file-img' + (drawn ? '.vector' : ''), { href: src, onclick: open, oncontextmenu, title: f.name, tabindex: -1 }, h('img', { src, alt: f.name, loading: 'lazy', style: size, onerror }));
    return el;
  }
  if (f.kind === 'video') {
    // WebKit shows black until it is sent to a moment.
    const el = h('video', { src: url + '#t=0.001', controls: true, preload: 'metadata', style: f.width ? { aspectRatio: f.width + '/' + f.height } : {} });
    el.defaultPlaybackRate = el.playbackRate = speed();
    const large = () => { const isPaused = el.paused && el.currentTime > .1; el.pause(); openFile(f, all, { channel, time: isPaused || !el.paused ? el.currentTime : 0, isPaused, from: el }); };
    return h('figure.file-media', { oncontextmenu }, h('div.file-video', el, h('button.btn.sq.file-large', { type: 'button', tabindex: -1, title: 'Open large', 'aria-label': 'Open large', onclick: large }, icon('maximize-2'))), h('figcaption', f.name));
  }
  if (f.kind === 'audio') return h('figure.file-media', h('audio', { src: url, controls: true, preload: 'metadata' }), h('figcaption', f.name));
  return fileCard(f, url, open, oncontextmenu);
}
function fileCard(f, url, open, oncontextmenu) {
  const model = f.kind === 'model';
  return h('div.file-card' + (model ? '.model' : ''), { oncontextmenu },
    model && h('a', { href: url, onclick: open, tabindex: -1 }, h('img', { src: url + '/model', alt: '', loading: 'lazy' })),
    h('a.file-open', { href: url, onclick: open, tabindex: -1 }, icon(FILE_ICONS[f.kind] || 'file'), h('span.file-name', f.name), h('span.file-size', bytes(f.size))),
    h('a.btn.ghost.sq', { href: url + '?download=1', download: f.name, title: 'Download', 'aria-label': 'Download ' + f.name, tabindex: -1 }, icon('download')));
}

// ---- attachments: what integrations add under a post (a poll, a build)
const STYLES = { danger: 'danger', primary: 'primary', good: 'primary', success: 'primary' };
function attachment(p, a) {
  const box = h('div.attach', { style: /^#[0-9a-f]{3,8}$/i.test(a.color || '') ? { '--bar': a.color } : {} },
    a.author && h('div.attach-author', a.author_link ? h('a', { href: a.author_link, target: '_blank', rel: 'noopener noreferrer' }, a.author) : a.author),
    a.title && titleOf(a),
    a.text && content(a.text, 'div.attach-text.md'),
    a.fields && h('div.attach-fields', a.fields.map(f => h('div' + (f.short ? '.short' : ''), h('b', f.title), content(f.html, 'div.md')))),
    a.image && h('img.attach-img', { src: a.image, alt: '', loading: 'lazy' }),
    a.thumb && h('img.attach-thumb', { src: a.thumb, alt: '', loading: 'lazy' }),
    a.footer && h('div.attach-foot', a.footer),
    a.actions && h('div.attach-acts', a.actions.map(x => action(p, x))));
  return a.pretext ? h('div', content(a.pretext, 'div.md'), box) : box;
}
function titleOf(a) {
  const t = content(a.title, 'div.attach-title.md');
  return a.title_link ? h('a', { href: a.title_link, target: '_blank', rel: 'noopener noreferrer' }, t) : t;
}
function action(p, a) {
  const run = async (el, selected = '') => {
    el.disabled = true;
    expectDialog();
    try { await api.post('/posts/' + p.id + '/action', { action_id: a.id, selected, cookie: a.cookie || '' }); } catch (e) { app.ui.errToast(e); }
    el.disabled = false;
  };
  if (a.kind === 'select') {
    return h('select.input', { 'aria-label': a.name, disabled: a.disabled, onchange: e => run(e.target, e.target.value).then(() => { e.target.selectedIndex = 0; }) },
      h('option', { value: '' }, a.name), (a.options || []).map(o => h('option', { value: o.value }, o.text)));
  }
  return h('button.btn' + (STYLES[a.style] ? '.' + STYLES[a.style] : ''), { type: 'button', title: a.tooltip, disabled: a.disabled, onclick: e => run(e.currentTarget) }, a.name);
}
