// A scrolling list of posts with a cursor: the channel's, or a thread's as a tree. It keeps its place when posts come in
// above, follows new ones at the bottom, and loads older and newer pages when the scroll nears them.
import { h, frame } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { beforeChange, onChange as onMetrics } from './lib/metrics.js';
import look from './lib/look.js';
import { dayKey, dayName } from './lib/fmt.js';
import api from './lib/api.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { message, folded } from './message.js';
import { ACTIONS, allowed, run, postMenu, labelOf } from './actions.js';

const NEAR = 700, BOTTOM = 40, FLASH_MS = 1600, MAX_DEPTH = 6;
const TOOLS = ['react', 'reply_in_thread', 'edit_post'];

export class Transcript {
  constructor(list, { thread = false, onSeen } = {}) {
    Object.assign(this, { list, thread, onSeen, cursor: '', top: 0, rows: new Map(), expanded: new Set(), folded: new Set(), stuck: true, newFrom: 0, roots: new Map(), tools: null, folds: new Map(), held: null });
    this.inner = h('div.tr-in');
    this.el = h('div.tr', { tabindex: -1, role: 'log', 'aria-label': thread ? 'Thread' : 'Messages', onscroll: () => this.onScroll(), onclick: e => this.onClick(e), oncontextmenu: e => this.onMenu(e), onpointerover: e => this.onHover(e), ondblclick: e => this.onDouble(e) }, this.inner);
    this.paint = frame(() => this.render());
    list.watched = this.paint;
    this.resize = new ResizeObserver(() => { if (this.stuck) this.toBottom(); });
    this.resize.observe(this.inner);
    this.resize.observe(this.el);
    const offs = [beforeChange(() => { if (!this.stuck) this.held = this.held || this.anchor(); }), onMetrics(() => { this.rows.clear(); this.paint(); })];
    this.offMetrics = () => { for (const off of offs) off(); };
  }
  dispose() {
    this.list.watched = null;
    this.list.scrolledUp = false;
    this.resize.disconnect();
    this.offMetrics();
    this.gone = true;
  }

  // ---- what to show
  // entries are the rows in order: {p, depth, day, isNew}, where a run of folded replies is one, {fold: [posts]}.
  entries() { return this.thread ? this.replies() : this.messages(); }
  messages() {
    const isFolding = look.get('replies') === 'fold', out = [];
    let before = null, isNewShown = false;
    for (const p of this.list.posts) {
      const day = store.settings.date_separators && (!before || dayKey(before.create_at) !== dayKey(p.create_at));
      const isNew = !isNewShown && this.newFrom > 0 && p.create_at > this.newFrom && p.user_id !== store.me && !p.pending;
      const folds = isFolding && p.root_id && !p.kind && !p.delete_at, last = out[out.length - 1];
      if (isNew) isNewShown = true;
      before = p;
      if (folds && last && last.fold && last.p.root_id === p.root_id && !day && !isNew) last.fold.push(p);
      else out.push({ p, depth: 0, day, isNew, fold: folds ? [p] : null });
    }
    return out;
  }
  // replies are a thread's: a tree, or all in the order they came.
  replies() {
    const posts = this.list.posts;
    if (look.get('threads') === 'time') return posts.map(p => ({ p, depth: 0 }));
    const ids = new Set(posts.map(p => p.id)), kids = new Map(), out = [];
    for (const p of posts) {
      if (p.id === this.list.rootId) continue;
      const parent = p.parent_id && ids.has(p.parent_id) ? p.parent_id : this.list.rootId;
      if (!kids.has(parent)) kids.set(parent, []);
      kids.get(parent).push(p);
    }
    const walk = (p, depth) => { out.push({ p, depth }); for (const k of kids.get(p.id) || []) walk(k, depth + 1); };
    const root = this.list.find(this.list.rootId);
    if (root) walk(root, 0); else for (const p of kids.get(this.list.rootId) || []) walk(p, 0);
    return out;
  }
  // options says how a post shows after the one before it.
  options({ p, depth, day, isNew }, before) {
    const s = store.settings, prev = before && !before.fold && before.p, breaks = day || isNew, compact = look.get('layout') === 'compact';
    const together = !!prev && !breaks && !p.kind && !prev.kind && prev.user_id === p.user_id && prev.user === p.user && !prev.delete_at && !p.priority
      && p.create_at - prev.create_at < s.group_seconds * 1000 && prev.channel_id === p.channel_id;
    if (this.thread) {
      const isAway = look.get('threads') === 'time' && p.parent_id && p.parent_id !== this.list.rootId && (!prev || prev.id !== p.parent_id);
      const quote = isAway ? { post: this.quoted(p.parent_id, p), reply: p, jump: () => this.goTo(p.parent_id) } : null;
      return { thread: true, compact, quote, depth: Math.min(MAX_DEPTH, Math.max(0, depth - 1)), grouped: together && !quote && before.depth === depth && prev.id !== this.list.rootId && prev.parent_id === p.parent_id };
    }
    const answers = p.root_id ? p.parent_id || p.root_id : '';
    const follows = !!prev && answers && (prev.id === answers || (prev.root_id === p.root_id && prev.parent_id === p.parent_id));
    const quote = answers && (!follows || breaks) ? { post: this.quoted(answers, p), reply: p } : null;
    const channel = this.list.combined && (!prev || prev.channel_id !== p.channel_id || !together);
    return { quote, channel, compact, depth: answers && look.get('replies') === 'indent' ? 1 : 0, grouped: together && !quote && (prev.root_id || '') === (p.root_id || '') };
  }
  // quoted is the post a reply answers; one that is not loaded is fetched once.
  quoted(id, reply) {
    const p = this.list.find(id) || this.roots.get(id);
    if (p) return p;
    const stub = { id, root_id: reply.root_id === id ? '' : reply.root_id, channel_id: reply.channel_id };
    this.roots.set(id, stub);
    api.get('/posts/' + id).then(x => { this.roots.set(id, x); this.paint(); }).catch(() => {});
    return stub;
  }

  render() {
    if (this.gone) return;
    const keep = this.stuck ? null : this.held || this.anchor(), items = [], entries = this.entries(), used = new Set(), fresh = [];
    let before = null;
    this.held = null;
    this.folds.clear();
    if (!this.thread) items.push(this.topLine());
    for (const e of entries) {
      if (e.day) items.push(this.line('day', dayKey(e.p.create_at), dayName(e.p.create_at)));
      if (e.isNew) items.push(this.line('new', 'new', 'New'));
      items.push(e.fold ? this.foldRow(e.fold, used) : this.row(e.p, this.options(e, before), used, fresh));
      before = e;
    }
    if (this.list.moreAfter) items.push(this.line('more', 'after', 'Loading newer messages…'));
    if (!entries.length && this.list.loaded) items.push(h('div.tr-empty', icon('message-circle'), h('p', 'No messages here yet. Say something!')));
    this.place(items);
    for (const k of this.rows.keys()) if (!used.has(k) && !k.startsWith('line:')) this.rows.delete(k);
    this.clip(fresh);
    if (this.folds.has(this.cursor)) this.cursor = this.folds.get(this.cursor).p.id;
    this.mark();
    if (keep) this.restore(keep); else this.toBottom();
    if (this.wanted) this.goTo(this.wanted);
    this.onScroll();
  }
  topLine() {
    if (this.list.moreBefore) return this.line('more', 'before', this.list.loaded ? 'Loading older messages…' : 'Loading…');
    const c = store.channel(this.list.id);
    return this.line('start', 'start', c && c.purpose ? 'The beginning · ' + c.purpose : 'The beginning of this conversation');
  }
  line(kind, key, text) {
    const k = 'line:' + kind + ':' + key + ':' + text;
    if (!this.rows.has(k)) this.rows.set(k, { el: h('div.tr-line.' + kind, h('span', text)) });
    return this.rows.get(k).el;
  }
  row(p, opts, used, fresh) {
    used.add(p.id);
    const q = opts.quote && opts.quote.post, sig = [opts.grouped, opts.depth, opts.channel, q && q.id, q && q.text, q && q.user].join('|');
    const old = this.rows.get(p.id);
    if (old && old.p === p && old.sig === sig) return old.el;
    const el = message(p, opts);
    this.rows.set(p.id, { p, sig, el });
    fresh.push([p, el]);
    return el;
  }
  // foldRow is the row of a run of replies. It goes by the id of the first, which stays when more follow.
  foldRow(run, used) {
    const { id, root_id: rootId } = run[0], root = this.quoted(rootId, run[0]), old = this.rows.get(id);
    used.add(id);
    const stand = old && old.run && old.root === root && old.run.length === run.length && old.run.every((p, i) => p === run[i]) ? old
      : { run, root, p: { ...run[0], folded: true }, el: folded(run, root, { compact: look.get('layout') === 'compact' }) };
    this.rows.set(id, stand);
    for (const p of run) this.folds.set(p.id, stand);
    return stand.el;
  }
  // at is the row a post is in: its own, or that of the run it is folded in.
  at(id) { return this.folds.get(id) || this.rows.get(id); }
  post(id) { const f = this.folds.get(id); return f ? f.p : this.list.find(id) || null; }
  // place puts the rows in order, touching only what moved.
  place(items) {
    const kept = new Set(items), hadFocus = this.inner.contains(document.activeElement);
    let at = this.inner.firstChild;
    for (const el of items) {
      while (at && !kept.has(at)) { const next = at.nextSibling; at.remove(); at = next; }
      if (el === at) { at = at.nextSibling; continue; }
      this.inner.insertBefore(el, at);
    }
    while (at) { const next = at.nextSibling; at.remove(); at = next; }
    if (hadFocus && !this.inner.contains(document.activeElement)) this.el.focus({ preventScroll: true });
  }
  // clip folds messages longer than the config's collapse_long_messages. All are measured before any changes.
  clip(fresh) {
    const max = store.settings.collapse_lines;
    if (!max || !fresh.length) return;
    const line = parseFloat(getComputedStyle(this.el).lineHeight) || 20, tall = [];
    let pad = -1; // of a bubble
    for (const [p, el] of fresh) {
      const b = el.querySelector('.msg-body');
      if (!b || this.expanded.has(p.id)) continue;
      if (pad < 0) { const cs = getComputedStyle(b); pad = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom); }
      const lines = (b.scrollHeight - pad) / line;
      if (lines > max + 1 || this.folded.has(p.id)) tall.push([p, el, b, Math.round(lines)]);
    }
    for (const [p, el, b, lines] of tall) {
      const shown = store.settings.collapse_preview || max;
      b.classList.add('clipped');
      b.style.maxHeight = shown * line + pad + 'px';
      b.after(h('button.msg-more', { type: 'button', tabindex: -1, onclick: () => this.fold(p.id) }, icon('chevron-down'), 'Show all ' + lines + ' lines'));
      el.classList.add('is-clipped');
    }
  }
  fold(id) {
    const row = this.rows.get(id);
    if (!row) return;
    const isClipped = row.el.classList.contains('is-clipped');
    (isClipped ? this.expanded : this.folded).add(id);
    (isClipped ? this.folded : this.expanded).delete(id);
    this.rows.delete(id);
    if (!isClipped) this.stuck = false;
    this.render();
  }

  // ---- scrolling
  get atBottom() { const e = this.el; return e.scrollHeight - e.scrollTop - e.clientHeight < BOTTOM; }
  toBottom() { this.el.scrollTop = this.el.scrollHeight; this.top = this.el.scrollTop; }
  onScroll() {
    if (this.gone) return;
    // Only going up is scrolling away from the bottom. This event comes a moment after the scroll, and by then a picture may
    // have loaded, or the field below may have grown.
    if (this.stuck && (this.height !== this.el.clientHeight || this.el.scrollTop >= this.top)) { this.height = this.el.clientHeight; this.toBottom(); }
    this.top = this.el.scrollTop;
    this.stuck = this.atBottom && !this.list.moreAfter;
    this.list.scrolledUp = !this.stuck;
    if (this.stuck !== this.told && this.onStick) { this.told = this.stuck; this.onStick(this.stuck); }
    if (this.stuck && this.onSeen) this.onSeen();
    if (this.thread || !this.list.loaded) return;
    if (this.el.scrollTop < NEAR && this.list.moreBefore) this.list.older().catch(app.ui.errToast);
    if (this.list.moreAfter && this.el.scrollHeight - this.el.scrollTop - this.el.clientHeight < NEAR) this.list.newer().catch(app.ui.errToast);
  }
  anchor() {
    const top = this.el.getBoundingClientRect().top;
    for (const el of this.inner.children) {
      const r = el.getBoundingClientRect();
      if (el.dataset.id && r.bottom > top) return { id: el.dataset.id, offset: r.top - top };
    }
    return null;
  }
  restore({ id, offset }) {
    const row = this.at(id);
    if (row && row.el.isConnected) this.el.scrollTop += row.el.getBoundingClientRect().top - this.el.getBoundingClientRect().top - offset;
  }
  async present() {
    if (this.list.moreAfter) await this.list.latest();
    this.stuck = true;
    this.cursor = '';
    this.render();
  }
  // reload fetches what is on screen again: the latest messages, or those around the place scrolled to.
  async reload() {
    const at = this.stuck ? null : this.anchor(), p = at && this.list.find(at.id);
    if (p && !p.pending && p.kind !== 'ephemeral') await this.list.around(p.id); else await this.list.open();
  }
  // show brings a post on screen, loading the run around it when it is not here.
  async show(id) {
    this.wanted = id;
    if (!this.list.find(id) && !this.thread) await this.list.around(id);
    this.render();
    this.wanted = ''; // a post that is not there after all
  }
  goTo(id) {
    const row = this.at(id);
    if (!row || !row.el.isConnected) return;
    this.wanted = '';
    this.cursor = row.p.id;
    this.stuck = false;
    this.mark();
    row.el.scrollIntoView({ block: 'center' });
    row.el.classList.add('flash');
    setTimeout(() => row.el.classList.remove('flash'), FLASH_MS);
  }

  // ---- the cursor
  get current() { return this.post(this.cursor); }
  ids() { return this.entries().map(x => x.p.id); }
  mark() { for (const el of this.inner.querySelectorAll('.msg.sel')) el.classList.remove('sel'); const r = this.rows.get(this.cursor); if (r) r.el.classList.add('sel'); }
  select(id, block = 'nearest') {
    this.cursor = id;
    this.mark();
    const r = this.rows.get(id);
    if (r) r.el.scrollIntoView({ block });
    if (this.onSelect) this.onSelect(id);
  }
  move(d) {
    const ids = this.ids(), i = ids.indexOf(this.cursor);
    if (!ids.length) return;
    if (i < 0) { this.select(this.lastVisible(ids)); return; }
    if (i + d >= ids.length) { this.toBottom(); return; }
    this.select(ids[Math.max(0, i + d)]);
  }
  lastVisible(ids) {
    const bottom = this.el.getBoundingClientRect().bottom;
    return [...ids].reverse().find(id => this.rows.get(id) && this.rows.get(id).el.getBoundingClientRect().bottom <= bottom + 2) || ids[ids.length - 1];
  }
  page(d) {
    this.el.scrollBy({ top: d * this.el.clientHeight * 0.85 });
    const r = this.el.getBoundingClientRect();
    const seen = this.ids().filter(id => { const b = this.rows.get(id).el.getBoundingClientRect(); return b.top >= r.top - 2 && b.bottom <= r.bottom + 2; });
    if (seen.length) { this.cursor = d < 0 ? seen[0] : seen[seen.length - 1]; this.mark(); }
  }
  first() { const ids = this.ids(); if (ids.length) { this.stuck = false; this.select(ids[0]); } }
  end() { const ids = this.ids(); if (ids.length) this.select(ids[ids.length - 1]); this.toBottom(); }
  previousOwn() {
    const ids = this.entries().filter(x => !x.fold).map(x => x.p), i = ids.findIndex(p => p.id === this.cursor);
    const mine = ids.slice(0, i < 0 ? undefined : i).reverse().find(p => p.user_id === store.me);
    if (mine) this.select(mine.id); else app.ui.toast('No earlier message of yours here');
  }
  element(id = this.cursor) { const r = this.rows.get(id); return r ? r.el : null; }

  // ---- the mouse
  postAt(e) { const el = e.target.closest && e.target.closest('.msg'); return el && this.inner.contains(el) ? this.post(el.dataset.id) : null; }
  onClick(e) {
    const p = this.postAt(e);
    if (!p || String(window.getSelection())) return;
    this.cursor = p.id;
    this.mark();
    if (e.pointerType === 'touch') this.showTools(p);
  }
  onDouble(e) {
    const p = this.postAt(e);
    if (p && !e.target.closest('button, a, .md, input, select, video') && allowed(ACTIONS.find(a => a.id === 'reply_in_thread'), p)) app.reply(p);
  }
  onMenu(e) {
    const p = this.postAt(e);
    if (!p || e.target.closest('a[href], img, video') || String(window.getSelection())) return;
    e.preventDefault();
    this.cursor = p.id;
    this.mark();
    ctxMenu(postMenu(p, this.element(p.id)), e.clientX, e.clientY);
  }
  // The toolbar is one element that moves to the row under the pointer, or the row last touched.
  onHover(e) {
    if (e.pointerType !== 'touch') this.showTools(this.postAt(e));
  }
  showTools(p) {
    const row = p && this.element(p.id);
    if (!row || (this.tools && this.tools.post === p && this.tools.isConnected)) return;
    if (this.tools) this.tools.remove();
    this.tools = this.toolbar(p);
    if (this.tools) row.append(this.tools);
  }
  toolbar(p) {
    const list = ACTIONS.filter(a => TOOLS.includes(a.id) && allowed(a, p));
    if (!list.length) return null;
    const quick = (store.settings.reactions || []).slice(0, 3);
    const bar = h('div.msg-tools', { role: 'toolbar' }, quick.map(name => app.quickReaction(p, name)),
      list.map(a => h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: labelOf(a, p), onclick: e => run(a, p, e.currentTarget) }, icon(a.icon))),
      h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: 'More', onclick: e => { const r = e.currentTarget.getBoundingClientRect(); ctxMenu(postMenu(p, this.element(p.id)), r.left, r.bottom + 2); } }, icon('ellipsis')));
    bar.post = p;
    return bar;
  }
}
