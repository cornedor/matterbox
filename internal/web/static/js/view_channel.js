// A channel: its header in the bar of its panel, the transcript, who is typing, the composer.
import { h, $ } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { plural } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { channelMenu } from './nav.js';
import { Transcript } from './transcript.js';
import { Composer } from './composer.js';
import { bindActions } from './actions.js';
import { content } from './content.js';
import { channelIcon, channelLabel, channelTitle, isDirect, personAvatar, statusDot, statusName } from './channels.js';

let pendingSeq = 0;
// pendingPost shows a message in the lists while it is on its way.
export function pendingPost(lists, body) {
  const me = store.self();
  const p = {
    id: 'pending:' + ++pendingSeq, pending: true, channel_id: body.channel_id || lists[0].id, root_id: body.root_id, parent_id: body.parent_id, user_id: store.me, user: me.username,
    create_at: Date.now(), text: body.message, html: escaped(body.message), kind: '',
  };
  for (const l of lists) l.add(p);
  return p;
}
const escaped = t => { const el = h('p', { style: { whiteSpace: 'pre-wrap' } }, t); return el.outerHTML; };

// settle puts the server's copy of a message in the place of the pending one. When its event came first it is here already,
// and may have a reaction by now.
export function settle(channel, pending, p) {
  for (const l of store.listsFor(channel)) { if (pending) l.remove(pending.id); if (p && !l.find(p.id)) l.add(p); }
}

// typingLine says who is writing here.
export function typingLine(channel, root = '') {
  const el = h('div.typing', { 'aria-live': 'polite' });
  const paint = () => {
    const names = store.typists(channel, root).map(n => '@' + n);
    const who = names.length > 3 ? 'Several people are' : names.length > 1 ? names.slice(0, -1).join(', ') + ' and ' + names[names.length - 1] + ' are' : names.length ? names[0] + ' is' : '';
    el.replaceChildren(...(who ? [h('i.typing-dots', h('b'), h('b'), h('b')), who + ' typing'] : []));
  };
  const offs = [bus.on('typing', paint), bus.on('post', paint)];
  return { el, dispose: () => { for (const off of offs) off(); } };
}

// bindMoves gives a scope the keys that move through a transcript.
export function bindMoves(scope, tr, when) {
  const o = { group: 'Moving', when, hidden: false };
  scope.act('down', () => tr.move(1), o).act('up', () => tr.move(-1), o).act('page_down', () => tr.page(1), o).act('page_up', () => tr.page(-1), o);
  scope.act('top', () => tr.first(), o).act('bottom', () => tr.end(), o).act('prev_own_message', () => tr.previousOwn(), o);
  scope.act('goto_parent', () => { const p = tr.current; if (p && p.root_id) { const id = p.parent_id || p.root_id; if (tr.list.find(id)) tr.select(id); else tr.show(id).catch(app.ui.errToast); } }, { group: 'Message', when: () => when() && !!tr.current });
  scope.act('collapse_message', () => { if (tr.cursor) tr.fold(tr.cursor); }, { group: 'Message', when: () => when() && !!tr.current });
}

// mountChannel fills a panel of the stage: host and the bar over it. pane says whether it is the one in use: only that one
// has the keys, and only that one marks its messages as read.
export function mountChannel({ id, post, reply, thread }, host, bar, pane) {
  const c = store.channel(id);
  if (!c) { host.replaceChildren(h('div.empty', h('h2', 'You are not in this channel'), h('p', 'It may have been archived, or you left it.'))); return { title: 'Channel' }; }
  const list = store.list(id);
  if (c.type === 'combined') list.setMembers(c.members || []);
  if (!post) list.forget();
  let readTimer = 0, isGone = false;
  const tr = new Transcript(list, { onSeen: seen });
  const typing = typingLine(id);
  const composer = c.type === 'combined' ? null : new Composer({
    channel: id, placeholder: 'Message ' + channelTitle(c),
    onPending: body => { const p = pendingPost(store.listsFor(id), body); tr.present().catch(app.ui.errToast); return p; },
    onSent: (pending, p) => { settle(id, pending, p); if (!pending) tr.present().catch(app.ui.errToast); },
    onLeave: () => { tr.el.focus(); if (!tr.cursor) tr.move(-1); },
  });
  const jump = h('button.jump', { type: 'button', hidden: true, onclick: () => tr.present().catch(app.ui.errToast) }, icon('arrow-down'), h('span'));
  const newer = h('button.jump.up', { type: 'button', hidden: true, onclick: toNew }, icon('arrow-up'), h('span'));
  const offline = h('div.offline', { hidden: store.connected }, icon('loader-circle'), 'Reconnecting to Mattermost…');
  host.replaceChildren(h('div.chan', offline, h('div.chan-log', newer, tr.el, jump), typing.el,
    composer ? composer.el : h('div.cm-note', icon('layers'), 'A combined view of ' + (c.members || []).map(m => channelTitle(store.channel(m))).join(', ') + '. Open a thread to answer.')));

  // ---- read state
  function isWatching() { return document.visibilityState === 'visible' && document.hasFocus() && pane.isFocused() && !isGone; }
  function hasUnread() { const x = store.channel(id); return !!x && ((x.unread || 0) + (x.mentions || 0) > 0 || (c.type === 'combined' && c.members.some(m => { const s = store.channel(m); return s && s.unread + s.mentions > 0; }))); }
  function seen() {
    if (readTimer || !list.loaded || list.stale || !isWatching() || !hasUnread() || tr.keepUnread) return;
    readTimer = setTimeout(async () => {
      readTimer = 0;
      if (!list.loaded || list.stale || !isWatching() || !tr.stuck || !hasUnread() || tr.keepUnread) return;
      try { await api.post('/channels/' + encodeURIComponent(id) + '/view'); if (list.last) list.lastViewed = Math.max(list.lastViewed, list.last.create_at); } catch (e) { console.warn('mark read', e); }
    }, store.settings.mark_read_delay * 1000);
  }
  function firstNew() { return tr.newFrom ? list.posts.find(p => p.create_at > tr.newFrom && p.user_id !== store.me) : null; }
  function toNew() { const p = firstNew(); newer.hidden = true; if (p) tr.goTo(p.id); }
  function paintJump() {
    jump.hidden = tr.stuck;
    const n = list.missed;
    jump.lastChild.textContent = n ? plural(n, 'new message') : 'Latest messages';
  }
  tr.onStick = paintJump;
  tr.onMoved = () => { if (!newer.hidden && !isAbove(firstNew())) newer.hidden = true; };
  const isAbove = p => { const el = p && tr.element(p.id); return !!p && !(el && el.getBoundingClientRect().top >= tr.el.getBoundingClientRect().top); }; // one without a row is further up
  function offerNew() {
    if (!isAbove(firstNew())) return;
    newer.hidden = false;
    newer.lastChild.textContent = plural(list.posts.filter(x => x.create_at > tr.newFrom && x.user_id !== store.me).length, 'new message');
  }
  function onFocus() { tr.onScroll(); }
  function onBlur() { if (!hasUnread() && list.last && tr.stuck) tr.newFrom = list.last.create_at; }

  // ---- the bar above
  // heading is the channel's header on one line. Its pictures are small there, and a click shows them in the info.
  function heading(html) {
    const el = content(html, 'span.md');
    for (const img of el.querySelectorAll('img:not(.emoji)')) if (!img.closest('a')) Object.assign(img, { title: img.alt || 'Show the header', onclick: () => app.panel.open('info', { channel: id }) });
    return el;
  }
  function paintBar() {
    const x = store.channel(id);
    if (!x) return;
    const person = x.partner && store.person(x.partner);
    const about = person ? [statusDot(person.status), h('span', statusName(person.status)), person.name && h('span', '· ' + person.name), person.custom && person.custom.text && h('span', '· ' + person.custom.text)] : x.header ? heading(x.header) : x.purpose;
    const tool = (name, title, run) => h('button.btn.ghost.sq', { type: 'button', title, 'aria-label': title, onclick: run }, icon(name));
    bar.replaceChildren(h('button.chan-name', { type: 'button', title: 'Channel menu', onclick: e => { const r = e.currentTarget.getBoundingClientRect(); ctxMenu(channelMenu(id), r.left, r.bottom + 4); } },
      person ? personAvatar(person, 22) : channelIcon(x), channelLabel(x)),
    h('div.chan-about', about || ''),
    h('span.spacer'),
    ...(x.muted ? [h('span.chip', { title: 'No badges for ordinary messages' }, icon('bell-off'), ' muted')] : []),
    ...(store.settings.summary ? [tool('sparkles', 'Summarize', () => app.commands.run('summarize', id))] : []),
    tool('search', 'Search here (' + kbd(keys.first('search_here')) + ')', () => app.commands.run('search.here', id)),
    ...(x.type === 'combined' ? [] : [tool('info', (isDirect(x) ? 'Details' : 'Channel info') + ' (' + kbd(keys.first('channel_info')) + ')', () => (app.panel.kind === 'info' ? app.panel.close() : app.panel.open('info', { channel: id })))]));
  }

  const k = keys.scope('channel');
  const active = () => pane.hasFocus();
  bindMoves(k, tr, active);
  bindActions(k, () => tr.current, { when: active, element: () => tr.element() });
  k.act('compose', () => composer && composer.focus(), { group: 'Channel', bar: 'write', when: active });
  k.act('channel_info', () => app.panel.open('info', { channel: id }), { group: 'Channel', when: pane.isFocused });
  k.act('mark_read', () => app.commands.run('channel.read'), { group: 'Channel', when: pane.isFocused });
  k.act('search_here', () => app.commands.run('search.here'), { group: 'Channel', input: true, when: pane.isFocused });
  k.act('leave_input', () => { tr.cursor = ''; tr.present().catch(app.ui.errToast); if (composer) composer.focus(); }, { hidden: true, when: active });

  const offs = [
    ...['sidebar', 'channel', 'statuses', 'person'].map(ev => bus.on(ev, paintBar)),
    bus.on('connection', on => { offline.hidden = on; }),
    bus.on('resync', () => tr.reload().catch(app.ui.errToast)),
    bus.on('post', () => { paintJump(); seen(); }),
  ];
  window.addEventListener('focus', onFocus);
  window.addEventListener('blur', onBlur);
  paintBar();

  tr.open().then(async () => {
    if (isGone) return;
    if (post) { tr.newFrom = 0; await tr.show(post); } else if (hasUnread()) { tr.newFrom = list.lastViewed; tr.render(); offerNew(); }
    paintJump();
  }).catch(app.ui.errToast);
  tr.render();
  if (thread) openThread().catch(app.ui.errToast);
  // A combined channel's thread belongs to one of its conversations, and only the message says which.
  async function openThread() {
    const root = list.find(thread) || (list.combined ? await api.get('/posts/' + thread) : { channel_id: id });
    if (!isGone) app.panel.open('thread', { channel: root.channel_id, root: thread, focusPost: reply }, { focus: true });
  }

  return {
    title: channelTitle(c), transcript: tr, composer,
    onUse: onFocus, onAway: onBlur,
    focus: () => { if (composer && !matchMedia('(pointer: coarse)').matches) composer.focus(); else tr.el.focus(); },
    markUnread(p) { tr.newFrom = p.create_at - 1; tr.keepUnread = true; tr.paint(); },
    dispose() {
      isGone = true;
      clearTimeout(readTimer);
      for (const off of offs) off();
      window.removeEventListener('focus', onFocus);
      window.removeEventListener('blur', onBlur);
      k.dispose();
      typing.dispose();
      if (composer) composer.dispose();
      tr.dispose();
    },
  };
}
