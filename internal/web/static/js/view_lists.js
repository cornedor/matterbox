// The pages that list messages from everywhere: saved ones, and the statistics. The feed has a file of its own.
import { h, debounce } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { plural } from './lib/fmt.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store, prefs } from './store.js';
import { app, outsideSide } from './ctx.js';
import { channelIcon, openChannel, openPost, permalink } from './channels.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { copyText } from './content.js';
import { splitPost } from './stage.js';
import { PostList } from './posts.js';
import { message, snippet } from './message.js';
import { bindActions } from './actions.js';

// cursorList moves a cursor over rows ({el, post?, …}); the views below share it.
export function cursorList(host) {
  const st = { rows: [], at: -1 };
  const mark = scroll => { st.rows.forEach((r, i) => r.el.classList.toggle('sel', i === st.at)); if (scroll && st.rows[st.at]) st.rows[st.at].el.scrollIntoView({ block: 'nearest' }); };
  return {
    get row() { return st.rows[st.at] || null; },
    // set keeps the cursor on the same row, or in its place when that is gone; without `same` it starts at the top.
    set(rows, same) {
      const old = same && st.rows[st.at], i = old ? rows.findIndex(r => same(r, old)) : 0;
      st.rows = rows;
      st.at = Math.min(rows.length - 1, i < 0 ? st.at : i);
      mark(false);
    },
    move(d) { if (st.rows.length) { st.at = Math.max(0, Math.min(st.rows.length - 1, st.at + d)); mark(true); } },
    first() { st.at = 0; mark(true); host.scrollTop = 0; },
    last() { st.at = st.rows.length - 1; mark(true); },
    pick(el) { const i = st.rows.findIndex(r => r.el === el || r.el.contains(el)); if (i >= 0) { st.at = i; mark(false); } },
  };
}
// page is what the page keys do, a few rows further by default.
export function bindList(k, cur, open, group, { page = d => cur.move(d * 8) } = {}) {
  const o = { group };
  k.act('down', () => cur.move(1), o).act('up', () => cur.move(-1), o).act('top', () => cur.first(), o).act('bottom', () => cur.last(), o);
  k.act('page_down', () => page(1), o).act('page_up', () => page(-1), o);
  k.act('open_thread', () => cur.row && open(cur.row), { group, bar: 'open', desc: 'open' });
}
export const head = (title, ...tools) => [h('div.vb-title', title), h('span.spacer'), ...tools.filter(Boolean)];

// follow keeps found messages current: the store gives reactions, edits and what is saved or deleted to every list that has
// the message. onChange gets the messages that changed.
let follows = 0;
export function follow(onChange) {
  const list = new PostList('found:' + ++follows);
  Object.assign(list, { holds: () => true, add: () => {}, countReplies: () => {} });
  let was = new Map();
  list.watched = () => { const now = list.posts.filter(p => was.get(p.id) !== p); was = new Map(list.posts.map(p => [p.id, p])); if (now.length) onChange(now); };
  store.lists.set(list.id, list);
  return { set(posts) { list.posts = posts; was = new Map(posts.map(p => [p.id, p])); }, dispose: () => store.lists.delete(list.id) };
}
// followRows does that for rows of hitRow.
export function followRows() {
  let rows = [];
  const f = follow(posts => { for (const p of posts) for (const r of rows) if (r.post.id === p.id) r.update(p); });
  return { set(next) { rows = next; f.set(rows.map(r => r.post)); }, dispose: f.dispose };
}

// hitRow is a message found somewhere else than where it is shown.
export function hitRow(hit, open, onDraw = () => {}) {
  const draw = p => { const m = message(p, { path: hit.path, plain: true }); onDraw(m); return m; };
  let shown = draw(hit.post);
  const el = h('div.hit', hit.before && hit.before.length > 0 && h('div.hit-near', hit.before.map(near)), shown, hit.after && hit.after.length > 0 && h('div.hit-near', hit.after.map(near)));
  const row = { el, post: hit.post, update(p) { row.post = p; const next = draw(p); shown.replaceWith(next); shown = next; } };
  el.oncontextmenu = e => {
    if (e.target.closest('a[href]') || String(window.getSelection())) return;
    e.preventDefault();
    ctxMenu([{ label: 'Show in channel', run: () => open(row) }, { label: 'Open in split', run: () => splitPost(row.post).catch(app.ui.errToast) }, { label: 'Copy link', run: () => copyText(permalink(row.post), 'Link copied') }], e.clientX, e.clientY);
  };
  el.ondblclick = () => open(row);
  el.append(h('button.btn.hit-open', { type: 'button', tabindex: -1, onclick: () => open(row) }, 'Show in channel'));
  return row;
}
const near = p => h('div.near', h('b', '@' + p.user), ' ', snippet(p));

export function mountSaved(_, host, bar) {
  const k = keys.scope('saved', { when: outsideSide }), box = h('div.page', { tabindex: -1 }), cur = cursorList(host), open = r => openPost(r.post).catch(app.ui.errToast);
  let rows = [], page = 0;
  const live = followRows();
  host.replaceChildren(box);
  bar.replaceChildren(...head('Saved messages'));
  async function more() {
    try {
      const d = await api.get('/saved?page=' + page);
      page++;
      const fresh = d.hits.map(x => hitRow(x, open));
      rows = [...rows, ...fresh];
      live.set(rows);
      box.replaceChildren(...rows.map(r => r.el), ...(d.more ? [h('button.btn.more', { type: 'button', onclick: more }, 'Show more')] : []));
      if (!rows.length) box.replaceChildren(h('div.empty', icon('bookmark'), h('h2', 'Nothing saved'), h('p', 'Save a message from its menu to find it back here.')));
      cur.set(rows, (a, b) => a.post.id === b.post.id);
    } catch (e) { if (rows.length) app.ui.errToast(e); else box.replaceChildren(h('div.empty', e.message)); }
  }
  async function remove() {
    const r = cur.row;
    if (!r) return;
    await api.post('/posts/' + r.post.id + '/save', { on: false });
    rows = rows.filter(x => x !== r);
    live.set(rows);
    r.el.remove();
    cur.set(rows, () => false); // on to the next
  }
  bindList(k, cur, open, 'Saved');
  k.act('sheet_remove', () => remove().catch(app.ui.errToast), { group: 'Saved', bar: 'remove' });
  bindActions(k, () => cur.row && cur.row.post, { skip: ['open_thread', 'delete_post'], bar: false, element: () => cur.row && cur.row.el });
  box.onclick = e => cur.pick(e.target);
  more();
  return { title: 'Saved messages', focus: () => box.focus(), post: () => cur.row && cur.row.post, dispose() { live.dispose(); k.dispose(); } };
}

export function mountStats(_, host, bar) {
  const box = h('div.page', { tabindex: -1 }, h('div.empty', 'Counting…'));
  host.replaceChildren(box);
  bar.replaceChildren(...head('Message statistics'));
  api.get('/stats').then(list => {
    const total = list.reduce((n, x) => n + x.count, 0), max = Math.max(1, ...list.map(x => x.count));
    box.replaceChildren(h('p.dim', 'You wrote ' + plural(total, 'message') + ' in the last week, in ' + plural(list.length, 'channel') + '.'),
      h('div.bars', list.map(x => h('button.bar-row', { type: 'button', onclick: () => openChannel(x.channel_id).catch(app.ui.errToast) }, h('span.bar-name', x.path), h('span.bar', h('i', { style: { width: x.count / max * 100 + '%' } })), h('span.bar-n', x.count.toLocaleString())))));
  }, e => box.replaceChildren(h('div.empty', e.message)));
  return { title: 'Message statistics', focus: () => box.focus() };
}
