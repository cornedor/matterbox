// The feed: everything unread, to read, answer and tick off without leaving it. A card per conversation.
import { h, frame } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { plural, time, full } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { store, prefs } from './store.js';
import { app, outsideSide } from './ctx.js';
import { channelIcon, openChannel, openPost, personAvatar } from './channels.js';
import { message, snippet } from './message.js';
import { bindActions, postMenu } from './actions.js';
import { clip, postTools } from './post_tools.js';
import { Composer } from './composer.js';
import { pendingPost } from './view_channel.js';
import { bindList, cursorList, follow, head } from './view_lists.js';

// Of a long card the last SHOWN messages are there, and those that mention you; HIDE is the least that is worth folding.
const SHOWN = 6, HIDE = 3, LINES = 16;
const REFRESH_MS = 250, UNDO_MS = 10000;
const SECTIONS = ['For you', 'Channels', 'Muted'];
// OWN_CLICK is what does something itself when it is clicked. Anywhere else on a message opens it.
const OWN_CLICK = 'a, button, input, select, textarea, label, summary, video, audio, iframe, [role="button"], .msg-tools, .feed-write, .code-copy, .fx-spoiler, .fx-copy, .tex';

// kept is the feed as it was left, so that coming back to it goes on in the same place.
let kept = null;

const byTime = (a, b) => a.create_at - b.create_at;
const sectionOf = g => (g.muted ? 2 : g.mention ? 0 : 1);
const isUnread = g => { const c = store.channel(g.channel_id); return !!c && c.unread + c.mentions > 0; };

export function mountFeed(_, host, bar) {
  const k = keys.scope('feed', { when: outsideSide }), list = h('div.feed-list'), above = h('button.btn.feed-above', { type: 'button', hidden: true, onclick: toNew });
  const box = h('div.page.feed', { tabindex: -1 }, h('div.feed-top', above), list), cur = cursorList(host), cards = new Map(), heads = SECTIONS.map(name => h('h2.feed-sec', name));
  // known is the number of the last question a conversation was answered by, or read after: older answers don't count.
  const known = new Map(), dirty = new Set(), fresh = new Set();
  const undos = [];
  let groups = [], isMutedShown = prefs.get('feed.muted', store.settings.feed_show_muted ? 'on' : 'off') === 'on', isGone = false, isLoaded = false, failed = '', asked = 0, allKnown = 0, timer = 0, isPointing = false;
  host.replaceChildren(box);
  app.showMuted = isMutedShown;

  // ---- what is in it
  async function load(only = []) {
    const turn = ++asked, q = new URLSearchParams(only.map(id => ['channel', id]));
    if (isMutedShown) q.set('muted', '1');
    try {
      const got = await api.get('/feed' + (q.size ? '?' + q : ''), {}); // not shared: what came in since the same question was asked counts
      if (isGone) return;
      failed = '';
      take(got, only, turn);
    } catch (e) {
      if (isGone) return;
      if (isLoaded) app.ui.errToast(e); else { failed = e.message; paint(); }
    }
  }
  // take puts the server's answer in place. A card stays where it is, and a new one goes on top of its section.
  function take(got, only, turn) {
    const isOld = id => Math.max(allKnown, known.get(id) || 0) > turn, asksAll = !only.length, isFirst = !isLoaded;
    const now = new Map(got.filter(g => !isOld(g.channel_id)).map(g => [g.channel_id, g]));
    const old = groups.flatMap(g => {
      const next = now.get(g.channel_id);
      now.delete(g.channel_id);
      if (next) return [merged(g, next)];
      if (isOld(g.channel_id) || !(asksAll || only.includes(g.channel_id)) || g.isRead) return [g];
      return isBusy(g) ? [asRead(g)] : [];
    });
    if (asksAll) allKnown = Math.max(allKnown, turn); else for (const id of only) if (!isOld(id)) known.set(id, turn);
    const added = [...now.values()].map(g => ({ ...g, section: sectionOf(g) }));
    if (!isFirst) for (const g of added) fresh.add(g.channel_id);
    groups = [...added, ...old].map((g, i) => [g, i]).sort(([a, i], [b, j]) => a.section - b.section || i - j).map(([g]) => g);
    isLoaded = true;
    watch();
    paint();
  }
  // merged keeps what was written here, and what was read and answered.
  function merged(old, next) {
    if (next.failed) return { ...old, unread: next.unread, mention: next.mention, isRead: false };
    const has = new Set(next.posts.map(p => p.id)), stays = old.posts.filter(p => !has.has(p.id) && !p.delete_at && (p.pending || p.kind === 'ephemeral' || p.user_id === store.me || old.isRead));
    return { ...next, section: old.section, context: old.isRead ? old.context : next.context, roots: [...new Map([...(old.roots || []), ...(next.roots || [])].map(p => [p.id, p])).values()], posts: [...stays, ...next.posts].sort(byTime) };
  }
  const asRead = g => ({ ...g, isRead: true, unread: 0, mention: false });
  const isBusy = g => { const c = cards.get(g.channel_id); return !!c && !!c.writer && !c.writer.isIdle(); };
  const live = follow(posts => {
    const now = new Map(posts.map(p => [p.id, p])), swap = l => (l || []).map(p => now.get(p.id) || p);
    groups = groups.map(g => ({ ...g, context: swap(g.context), posts: swap(g.posts), roots: swap(g.roots) }));
    paint();
  });
  const watch = () => live.set(groups.flatMap(g => [...(g.context || []), ...(g.roots || []), ...g.posts]));
  const change = (id, to) => { groups = groups.map(g => (g.channel_id === id ? { ...g, ...to(g) } : g)); watch(); paint(); };

  // touch asks again for one conversation, a moment later: a message brings more than one event.
  function touch(id) {
    const c = store.channel(id);
    if (!c || c.type === 'combined' || (c.muted && !isMutedShown && !groups.some(g => g.channel_id === id))) return;
    dirty.add(id);
    if (!timer) timer = setTimeout(() => { timer = 0; const ids = [...dirty]; dirty.clear(); if (ids.length) load(ids); }, REFRESH_MS);
  }
  function onState(c) {
    const g = groups.find(x => x.channel_id === c.id);
    if (c.unread + c.mentions > 0) { touch(c.id); return; }
    known.set(c.id, ++asked);
    if (!g || g.isRead) return;
    // Answering in a conversation reads it: the card stays, with the answer in it.
    if (g.posts.some(p => p.pending || p.isSent) || isBusy(g)) change(c.id, asRead); else drop([g]);
  }

  // onSidebar finds conversations that are new here: those have no event of their own.
  function onSidebar() { for (const c of Object.values(store.channels)) if (c.unread + c.mentions > 0 && !groups.some(g => g.channel_id === c.id)) touch(c.id); }

  // ---- ticking off
  const next = g => { const i = groups.indexOf(g); return groups[i + 1] || groups[i - 1]; };
  // drop takes cards away. What comes after moves to where they were, and gets the cursor.
  function drop(gone) {
    const at = cur.row && gone.includes(cur.row.group) ? next(cur.row.group) : null, card = at && cards.get(at.channel_id), was = gone.length === 1 && cards.get(gone[0].channel_id);
    const top = was && Math.max(was.el.getBoundingClientRect().top, host.getBoundingClientRect().top + 8);
    const hadFocus = gone.some(g => { const c = cards.get(g.channel_id); return !!c && c.el.contains(document.activeElement); });
    groups = groups.filter(g => !gone.includes(g));
    for (const g of gone) fresh.delete(g.channel_id);
    watch();
    paint(!card);
    if (hadFocus) box.focus({ preventScroll: true });
    if (!card || !card.el.isConnected) return;
    const row = card.el.querySelector('.msg');
    if (row) cur.pick(row);
    host.scrollTop += card.el.getBoundingClientRect().top - top;
  }
  function read(g) {
    if (!g) return;
    if (g.isRead) { drop([g]); return; }
    tick([g], () => api.post('/channels/' + encodeURIComponent(g.channel_id) + '/view'), nameOf(g) + ' marked as read');
  }
  function all() {
    const unread = groups.filter(g => !g.isRead);
    if (unread.length) tick(groups, () => api.post('/channels/view-all', { muted: isMutedShown }), plural(unread.length, 'conversation') + ' marked as read');
  }
  async function tick(gone, send, text) {
    const was = groups, note = () => { for (const g of gone) known.set(g.channel_id, ++asked); };
    const back = () => {
      const isBack = new Set(gone.filter(g => !groups.some(x => x.channel_id === g.channel_id)));
      groups = [...was.map(g => groups.find(x => x.channel_id === g.channel_id) || (isBack.has(g) ? g : null)).filter(Boolean), ...groups.filter(g => !was.some(x => x.channel_id === g.channel_id))];
      watch();
      paint();
      const row = gone[0] && cards.get(gone[0].channel_id) && cards.get(gone[0].channel_id).el.querySelector('.msg');
      if (row) { cur.pick(row); row.scrollIntoView({ block: 'nearest' }); }
    };
    note();
    drop(gone);
    const sent = send();
    let close = () => {};
    const forget = () => { const i = undos.indexOf(mine); if (i >= 0) undos.splice(i, 1); return i >= 0; };
    const mine = async () => {
      if (!forget()) return;
      close();
      if (!isGone) back();
      const unread = gone.filter(g => g.first && !g.isRead);
      try { await sent; await Promise.all(unread.map(g => api.post('/posts/' + g.first + '/unread'))); } catch (e) { app.ui.errToast(e); }
      if (!isGone && unread.length) load(unread.map(g => g.channel_id));
    };
    undos.push(mine);
    close = app.ui.toast(text, { kind: 'ok', ms: UNDO_MS, action: { label: 'Undo', run: mine } });
    setTimeout(forget, UNDO_MS);
    // What came in meanwhile was asked for too early to count.
    try { await sent; note(); if (!isGone) for (const g of gone) if (isUnread(g)) touch(g.channel_id); } catch (e) { close(); if (forget() && !isGone) back(); app.ui.errToast(e); }
  }

  // ---- writing
  // write opens a field: under the message that is answered, or for the conversation itself at the end of its card.
  function write(g, { under = null, edit = null } = {}) {
    const card = cards.get(g.channel_id), root = under ? under.root_id || under.id : '';
    if (!card) return;
    if (!card.writer || card.writer.root !== root || (under && card.writer.under !== under.id)) {
      if (card.writer) card.writer.close();
      const id = g.channel_id, to = under && under.user_id !== store.me ? under.user : '';
      const composer = new Composer({ channel: id, root, placeholder: root ? 'Reply' + (to ? ' to ' + to : '') + ' in the thread…' : 'Message ' + nameOf(g) + '…',
        onPending: body => { const p = pendingPost([], { ...body, channel_id: id }); change(id, x => ({ posts: [...x.posts, p] })); el.scrollIntoView({ block: 'nearest' }); return p; },
        onSent: (pending, p) => { if (!isGone) change(id, x => ({ posts: [...x.posts.filter(y => !(pending && y.id === pending.id) && !(p && y.id === p.id)), ...(p ? [{ ...p, isSent: true }] : [])].sort(byTime) })); },
        onLeave: () => { card.writer.close(); box.focus({ preventScroll: true }); } });
      // The messages above the field: for the up arrow, and for what only you get to see.
      composer.list = { get posts() { return (groups.find(x => x.channel_id === id) || { posts: [] }).posts.filter(p => !root || p.root_id === root || p.id === root); }, merge: more => change(id, x => ({ posts: [...x.posts, ...more] })) };
      const el = h('div.feed-write', composer.el);
      card.writer = { root, composer, el, under: under ? under.id : '', isIdle: () => !el.contains(document.activeElement) && !composer.isRunning && !composer.busy && !composer.text.trim() && !composer.files.length && !composer.editing,
        close() { if (card.writer && card.writer.el === el) card.writer = null; const hadFocus = el.contains(document.activeElement); composer.dispose(); el.remove(); if (isGone || cards.get(id) !== card) return; paint(); if (hadFocus) box.focus({ preventScroll: true }); } };
      paint();
      if (under && !edit && under.root_id) composer.replyTo(under);
    }
    if (edit) card.writer.composer.edit(edit); else { if (card.writer.composer.editing) card.writer.composer.cancel(); card.writer.composer.focus(); }
    card.writer.el.scrollIntoView({ block: 'nearest' });
  }
  const groupOf = p => groups.find(g => g.channel_id === p.channel_id);
  const own = {
    reply_in_thread: p => write(groupOf(p), { under: p }),
    edit_post: p => write(groupOf(p), { under: p, edit: p }),
    open_thread: p => openPost(p, { thread: true }),
  };

  // ---- drawing
  function nameOf(g) { return g.path.split(' / ').pop(); }
  const openCard = g => (g.posts.length ? openPost(g.posts.find(p => p.user_id !== store.me) || g.posts[0]) : openChannel(g.channel_id)).catch(app.ui.errToast);
  function newCard(id) {
    const now = () => groups.find(g => g.channel_id === id);
    const card = { rows: new Map(), long: new Set(), isAll: false, writer: null, top: h('header'), body: h('div.feed-body'), foot: h('footer') };
    card.el = h('section.feed-card', { dataset: { channel: id } }, card.top, card.body, card.foot);
    card.top.onclick = e => { if (!e.target.closest('.btn')) openCard(now()); };
    return card;
  }
  const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
  // row keeps the element of a message that didn't change: its pictures, a playing video, a selection.
  function row(card, p, opts, made) {
    const old = card.rows.get(p.id), sig = [opts.grouped, opts.quote && [opts.quote.post.id, opts.quote.post.html], card.long.has(p.id)];
    if (old && (old.post === p || same(old.post, p)) && same(old.sig, sig)) { old.post = p; return old; }
    const r = { post: p, sig, el: message(p, opts) };
    made.push([p, r.el]);
    return r;
  }
  function paintCard(g, made) {
    let card = cards.get(g.channel_id);
    if (!card) cards.set(g.channel_id, card = newCard(g.channel_id));
    const c = store.channel(g.channel_id), who = c && c.partner && store.person(c.partner), parts = g.path.split(' / '), old = g.posts.length && g.posts[0].root_id ? [] : g.context || [];
    card.el.classList.toggle('hot', !!g.mention);
    card.el.classList.toggle('read', !!g.isRead);
    const title = [g.path, g.unread, g.mention, g.muted, g.isRead, who && who.status];
    if (!same(card.title, title)) {
      card.title = title;
      card.top.replaceChildren(h('button.feed-name', { type: 'button', title: 'Open the conversation' }, who ? personAvatar(who, 20) : c && channelIcon(c), h('span', parts.length > 1 && h('span.dim', parts.slice(0, -1).join(' / ') + ' / '), parts[parts.length - 1])),
        g.isRead ? h('span.feed-done', icon('check'), 'Read') : h('span.nav-badge' + (g.mention ? '.hot' : ''), { title: plural(g.unread, 'unread message') }, String(g.unread)), g.muted ? icon('bell-off') : '', h('span.spacer'),
        h('button.btn.ghost', { type: 'button', title: (g.isRead ? 'Take it off the feed' : 'Mark as read') + ' (' + kbd(keys.first('mark_read')) + ')', onclick: () => read(groups.find(x => x.channel_id === g.channel_id)) }, icon(g.isRead ? 'x' : 'check'), g.isRead ? 'Done' : 'Mark read'));
    }
    const known = new Map([...(g.roots || []), ...g.posts].map(p => [p.id, p])), rows = new Map(), items = [];
    if (!same(card.old, old)) { card.old = old; card.oldRows = old.map(p => h('button.feed-old', { type: 'button', title: 'Read before · ' + full(p.create_at), onclick: () => openPost(p).catch(app.ui.errToast) }, h('b', p.user), h('span', snippet(p)), h('time', time(p.create_at)))); }
    items.push(...card.oldRows);
    const last = g.posts.length - SHOWN, isHidden = (p, i) => !card.isAll && last >= HIDE && i < last && !p.pending && !/class="[^"]*\bmention me\b/.test(p.html || '') && !(card.writer && card.writer.under === p.id);
    const hidden = g.posts.filter(isHidden).length;
    const isPart = !g.isRead && !!g.first && g.posts.length > 0 && !g.posts.some(p => p.id === g.first);
    if (hidden || isPart) items.push(more(g, card, hidden));
    let before = null;
    g.posts.forEach((p, i) => {
      if (isHidden(p, i)) { before = null; return; }
      const answers = p.root_id ? p.parent_id || p.root_id : '', follows = before && answers && (before.id === answers || (before.root_id === p.root_id && before.parent_id === p.parent_id));
      const quote = answers && !follows ? { post: known.get(answers) || known.get(p.root_id) || { id: p.root_id, channel_id: p.channel_id, user: '' }, reply: p } : null;
      const grouped = !!before && !quote && before.user_id === p.user_id && before.user === p.user && (before.root_id || '') === (p.root_id || '') && !p.kind && !before.kind && !p.priority && !before.delete_at && p.create_at - before.create_at < store.settings.group_seconds * 1000;
      const r = row(card, p, { quote, grouped }, made);
      r.group = g;
      rows.set(p.id, r);
      items.push(r.el);
      if (card.writer && card.writer.under === p.id) items.push(card.writer.el);
      before = p;
    });
    if (!g.posts.length) items.push(h('button.feed-more', { type: 'button', onclick: () => (g.failed ? load([g.channel_id]) : openCard(g)) }, g.failed ? 'The messages could not be loaded. Try again' : 'Open the conversation to see what is new'));
    if (card.writer && !items.includes(card.writer.el)) items.push(...(card.writer.root ? [card.writer.el] : []));
    card.rows = rows;
    sync(card.body, items);
    const isOpen = card.writer && !card.writer.root, draft = isOpen ? '' : store.draft(g.channel_id, '');
    if (isOpen) sync(card.foot, [card.writer.el]);
    else if (!card.field || card.draft !== draft || !card.field.isConnected) {
      card.draft = draft;
      card.field = h('button.feed-field', { type: 'button', onclick: () => write(groups.find(x => x.channel_id === g.channel_id)) }, draft ? [h('b', 'Draft'), ' ' + draft] : 'Message ' + nameOf(g) + '…');
      sync(card.foot, [card.field]);
    }
    return card;
  }
  function more(g, card, hidden) {
    // What the server left out as well is only in the conversation itself.
    const rest = Math.max(1, g.unread - g.posts.filter(p => p.user_id !== store.me && p.kind !== 'ephemeral').length), run = hidden ? () => { card.isAll = true; paint(); } : () => (g.first ? api.get('/posts/' + g.first).then(openPost) : openChannel(g.channel_id)).catch(app.ui.errToast);
    if (!card.more || card.more.n !== hidden + '/' + rest) Object.assign(card, { more: { n: hidden + '/' + rest, el: h('button.feed-more', { type: 'button', onclick: run }, icon(hidden ? 'chevron-down' : 'corner-down-right'), hidden ? 'Show ' + plural(hidden, 'earlier message') : plural(rest, 'earlier message') + ' in the conversation') } });
    return card.more.el;
  }
  // sync makes nodes the children of el, and leaves those already in place alone: moving a field takes its focus away.
  function sync(el, nodes) {
    const keep = new Set(nodes);
    for (const n of [...el.childNodes]) if (!keep.has(n)) n.remove();
    let at = el.firstChild;
    for (const n of nodes) { if (n === at) at = at.nextSibling; else el.insertBefore(n, at); }
  }

  // anchor is what must not move while the page changes: the card under the pointer, else the first on screen.
  function anchor() {
    if (!host.scrollTop && !isPointing) return null;
    const top = host.getBoundingClientRect().top, els = [...cards.values()].map(c => c.el).filter(el => el.isConnected);
    const el = els.find(x => x.matches(':hover')) || els.filter(x => x.getBoundingClientRect().bottom > top).sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top)[0];
    // Within a card the message counts, for one may come in above it.
    const inner = el && ([...el.querySelectorAll('.msg:hover')][0] || [...el.querySelectorAll('.msg')].find(x => x.getBoundingClientRect().bottom > top)), at = inner || el;
    return at ? { el: at, card: el, y: at.getBoundingClientRect().top, cardY: el.getBoundingClientRect().top } : null;
  }
  function paint(holds = true) {
    if (isGone) return;
    const still = holds && isLoaded ? anchor() : null, made = [], items = [], rows = [], sections = new Set(groups.map(g => g.section));
    let section = -1;
    for (const g of groups) {
      if (g.section !== section) { section = g.section; if (sections.size > 1) items.push(heads[section]); }
      const card = paintCard(g, made);
      items.push(card.el);
      rows.push(...card.rows.values());
    }
    for (const [id, card] of cards) if (!groups.some(g => g.channel_id === id)) { cards.delete(id); if (card.writer) card.writer.close(); }
    if (!groups.length) items.push(nothing());
    sync(list, items);
    const card = p => cards.get(p.channel_id);
    clip(box, made, { max: store.settings.collapse_lines || LINES, isOpen: p => card(p).long.has(p.id), onFold: p => { card(p).long.add(p.id); paint(); } });
    cur.set(rows, (a, b) => a.post.id === b.post.id);
    if (still) host.scrollTop += still.el.isConnected ? still.el.getBoundingClientRect().top - still.y : still.card.isConnected ? still.card.getBoundingClientRect().top - still.cardY : 0;
    paintAbove();
    paintBar();
  }
  function nothing() {
    if (failed) return h('div.empty', icon('triangle-alert'), h('h2', 'The feed could not be loaded'), h('p', failed), h('button.btn', { type: 'button', onclick: () => load() }, 'Try again'));
    if (!isLoaded) return h('div.feed-wait', { 'aria-label': 'Loading' }, [0, 1, 2].map(() => h('div.feed-card', h('i'), h('i'), h('i'))));
    return h('div.empty.done', icon('check-check'), h('h2', 'You are all caught up'), h('p', 'New messages from every channel and conversation show up here.'));
  }
  function paintBar() {
    const n = groups.reduce((s, g) => s + g.unread, 0), some = groups.filter(g => !g.isRead).length, wide = text => h('span.wide', text);
    bar.replaceChildren(...head(['Feed', n > 0 && h('span.dim', ' ' + plural(n, 'unread message'), wide(' in ' + plural(some, 'conversation')))],
      h('button.btn.ghost' + (isMutedShown ? '.on' : ''), { type: 'button', 'aria-pressed': String(isMutedShown), title: 'Muted channels (' + kbd(keys.first('feed_toggle_muted')) + ')', onclick: toggleMuted }, icon('bell-off'), wide('Muted')),
      store.settings.summary && h('button.btn.ghost', { type: 'button', disabled: !n, title: 'Summarize', onclick: () => app.commands.run('summarize.feed') }, icon('sparkles'), wide('Summarize')),
      h('button.btn', { type: 'button', disabled: !some, title: 'Mark all as read (' + kbd(keys.first('feed_mark_all_read')) + ')', onclick: all }, icon('check-check'), wide('Mark all read'))));
  }
  // What came in above the screen is offered, for the page doesn't move to show it.
  function paintAbove() {
    const top = host.getBoundingClientRect().top;
    for (const id of [...fresh]) { const c = cards.get(id); if (!c || c.el.getBoundingClientRect().bottom > top + 40) fresh.delete(id); }
    const names = groups.filter(g => fresh.has(g.channel_id)).map(nameOf);
    above.hidden = !names.length;
    if (names.length) above.replaceChildren(icon('arrow-up'), 'New in ' + (names.length > 2 ? plural(names.length, 'conversation') : names.join(' and ')));
  }
  function toNew() {
    const g = groups.find(x => fresh.has(x.channel_id)), card = g && cards.get(g.channel_id);
    if (!card) return;
    fresh.clear();
    host.scrollTop += card.el.getBoundingClientRect().top - host.getBoundingClientRect().top - 8;
    const first = card.el.querySelector('.msg');
    if (first) cur.pick(first);
    paintAbove();
  }
  function toggleMuted() { isMutedShown = app.showMuted = !isMutedShown; prefs.set('feed.muted', isMutedShown ? 'on' : 'off'); if (!isMutedShown) drop(groups.filter(g => g.section === 2)); load(); }

  // ---- the mouse
  const find = e => { const el = e.target.closest && e.target.closest('.msg'), card = el && cards.get((el.closest('.feed-card') || { dataset: {} }).dataset.channel), r = card && card.rows.get(el.dataset.id); return r ? { post: r.post, el } : null; };
  box.onclick = e => {
    const at = find(e);
    if (!at) return;
    cur.pick(at.el);
    if (e.defaultPrevented || String(window.getSelection()) || e.target.closest(OWN_CLICK) || at.post.pending || at.post.kind === 'ephemeral') return;
    openPost(at.post).catch(app.ui.errToast);
  };
  box.oncontextmenu = e => {
    const at = find(e);
    if (!at || e.target.closest('a[href], img, video, textarea') || String(window.getSelection())) return;
    e.preventDefault();
    cur.pick(at.el);
    ctxMenu(postMenu(at.post, at.el, own), e.clientX, e.clientY);
  };
  postTools(box, find, own);
  box.onpointermove = e => { isPointing = e.pointerType !== 'touch'; };
  box.onpointerleave = () => { isPointing = false; };

  // ---- the keys
  const opts = { group: 'Feed' }, post = () => cur.row && cur.row.post;
  // step goes to the conversation before or after this one.
  function step(d) {
    const full = groups.filter(g => g.posts.length), i = cur.row ? full.findIndex(g => g.channel_id === cur.row.group.channel_id) : -1, g = full[Math.max(0, Math.min(full.length - 1, i + d))], card = g && cards.get(g.channel_id), first = card && card.el.querySelector('.msg');
    if (!first) return;
    cur.pick(first);
    host.scrollTop += card.el.getBoundingClientRect().top - host.getBoundingClientRect().top - 8;
  }
  bindList(k, cur, r => openPost(r.post).catch(app.ui.errToast), 'Feed', { page: step });
  k.act('mark_read', () => cur.row && read(groups.find(g => g.channel_id === cur.row.group.channel_id)), { ...opts, bar: 'mark read' });
  k.act('feed_reply', () => post() && own.reply_in_thread(post()), { ...opts, bar: 'reply' });
  k.act('compose', () => post() && write(groupOf(post())), { ...opts, bar: 'write', desc: 'write in the conversation' });
  k.act('feed_mark_all_read', all, { ...opts, bar: 'all read' });
  k.act('undo', () => undos.length && undos[undos.length - 1](), { ...opts, desc: 'undo marking as read', when: () => undos.length > 0, bar: 'undo' });
  k.act('feed_toggle_muted', toggleMuted, opts).act('refresh', () => load(), { ...opts, hidden: true });
  bindActions(k, post, { skip: ['open_thread', 'reply_in_thread', 'react'], bar: false, own, element: () => cur.row && cur.row.el });

  const onScroll = frame(() => { if (!isGone) paintAbove(); });
  host.addEventListener('scroll', onScroll, { passive: true });
  const offs = [bus.on('post', d => touch(d.post.channel_id)), bus.on('post_deleted', p => touch(p.channel_id)), bus.on('channel', onState), bus.on('sidebar', onSidebar), bus.on('resync', () => load())];
  // cardComposer is the field of a card, for what is not its own doing: a file dropped on it, a message that was not sent.
  app.cardComposer = (id, opens) => { const g = groups.find(x => x.channel_id === id), c = g && cards.get(id); if (c && !c.writer && opens) write(g); return c && c.writer ? c.writer.composer : null; };

  if (kept && kept.isMutedShown === isMutedShown) {
    groups = kept.groups.filter(isUnread);
    isLoaded = groups.length > 0;
    for (const g of groups) { const old = kept.cards.get(g.channel_id); if (old) cards.set(g.channel_id, Object.assign(newCard(g.channel_id), old)); }
    watch();
  }
  paint(false);
  if (kept && isLoaded) { const at = cards.get(kept.channel), el = at && at.rows.get(kept.post); host.scrollTop = kept.scroll; if (el) cur.pick(el.el); }
  load();
  return {
    title: 'Feed', focus: () => box.focus({ preventScroll: true }), post,
    dispose() {
      const r = cur.row;
      kept = { groups: groups.filter(g => !g.isRead).map(g => ({ ...g, posts: g.posts.filter(p => !p.pending) })), isMutedShown, scroll: host.scrollTop, channel: r && r.group.channel_id, post: r && r.post.id, cards: new Map([...cards].map(([id, c]) => [id, { isAll: c.isAll, long: c.long }])) };
      isGone = true;
      app.cardComposer = null;
      clearTimeout(timer);
      for (const c of cards.values()) if (c.writer) c.writer.close();
      host.removeEventListener('scroll', onScroll);
      live.dispose();
      k.dispose();
      for (const off of offs) off();
    },
  };
}
