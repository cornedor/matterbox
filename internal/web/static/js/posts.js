// A run of posts, oldest first: a channel's or a thread's. It loads pages from the server, takes live posts, and tells
// its watcher when it changed. Posts are never edited in place: a changed post is a new object, so views can compare.
import api from './lib/api.js';

const KEEP = 400, TRIM_TO = 200;

const byTime = (a, b) => a.create_at - b.create_at || (a.id < b.id ? -1 : 1);

export class PostList {
  constructor(id, rootId = '') {
    Object.assign(this, { id, rootId, posts: [], moreBefore: true, moreAfter: false, lastViewed: 0, loaded: false, stale: false, away: new Set(), following: false, followKnown: false, asked: 0, shown: 0, trims: 0, arrived: null });
    this.watched = null;
    this.members = id.startsWith('combined:') ? null : [id];
    this.loading = null;
  }
  get combined() { return this.id.startsWith('combined:'); }
  // missed is how many came in below an older stretch that is on screen.
  get missed() { return this.away.size; }
  setMembers(ids) { this.members = ids; }
  holds(channel) { return !this.rootId && (this.members || []).includes(channel); }
  holdsPost(p) { return !!this.rootId && (p.id === this.rootId || p.root_id === this.rootId); }
  find(id) { return this.posts.find(p => p.id === id); }
  get last() { return this.posts[this.posts.length - 1]; }
  changed() {
    if (!this.rootId) this.countReplies();
    if (this.watched) this.watched();
  }
  // countReplies makes up for the count Mattermost leaves out of a channel's page: a message has at least the replies here.
  countReplies() {
    const counts = new Map();
    for (const p of this.posts) if (p.root_id && !p.pending && !p.delete_at && p.kind !== 'ephemeral') counts.set(p.root_id, (counts.get(p.root_id) || 0) + 1);
    if (counts.size) this.posts = this.posts.map(p => ((counts.get(p.id) || 0) > (p.replies || 0) ? { ...p, replies: counts.get(p.id) } : p));
  }

  // forget drops an older stretch that was jumped to, so that open starts at the latest messages again.
  forget() {
    if (this.moreAfter) Object.assign(this, { posts: this.withPending([]), moreBefore: true, moreAfter: false, loaded: false, away: new Set() });
  }
  // open answers from the local cache first when there is nothing yet, then with the fresh page.
  async open() {
    if (this.rootId) { await this.loadThread(); return; }
    if (this.loaded && !this.stale) return;
    if (!this.posts.length) {
      const c = await api.get(this.path('cached=1')).catch(() => null);
      if (c && c.cached && !this.loaded && c.posts.length) { this.posts = c.posts; this.lastViewed = c.last_viewed; this.changed(); }
    }
    await this.latest();
  }
  async loadThread() {
    const t = await this.fetch('/posts/' + this.rootId + '/thread');
    if (!t) return;
    Object.assign(this, { posts: this.withPending(t.posts), following: t.following, followKnown: t.follow_known, moreBefore: false, loaded: true, stale: false });
    this.changed();
  }
  // fetch gets what replaces the list. Posts that arrive meanwhile are kept, for they may not be in it; an answer to an
  // earlier question than the one already shown is dropped (null).
  async fetch(path) {
    const turn = ++this.asked;
    if (!this.arrived) this.arrived = new Map();
    try {
      const got = await api.get(path);
      if (turn < this.shown) return null;
      this.shown = turn;
      return { ...got, posts: this.withArrived(got) };
    } finally { if (turn === this.asked) this.arrived = null; }
  }
  withArrived({ posts, more_after: isPast }) {
    const byId = new Map(posts.map(p => [p.id, p])), last = posts.length ? posts[posts.length - 1].create_at : 0;
    for (const { p, isNew } of this.arrived ? this.arrived.values() : []) if (byId.has(p.id) || (isNew && !isPast && p.create_at >= last)) byId.set(p.id, p);
    return [...byId.values()];
  }
  // note remembers a post that came in, or changed, while a page is under way.
  note(p, isNew) { if (this.arrived) this.arrived.set(p.id, { p, isNew: isNew || !!(this.arrived.get(p.id) || {}).isNew }); }
  async replaceWith(path) {
    const page = await this.fetch(path);
    if (page) this.reset(page);
  }
  reset(page) {
    Object.assign(this, { posts: this.withPending(page.posts), moreBefore: page.more_before, moreAfter: page.more_after, lastViewed: page.last_viewed, loaded: true, stale: false, away: new Set() });
    this.changed();
  }
  withPending(posts) { return [...posts, ...this.posts.filter(p => p.pending || p.kind === 'ephemeral')].sort(byTime); }
  path(q) { return '/channels/' + encodeURIComponent(this.id) + '/posts' + (q && '?' + q); }

  // The combined channel pages by an anchor per member, a plain one by a post.
  anchor(isOldest) {
    const real = this.posts.filter(p => !p.pending && p.kind !== 'ephemeral'), list = isOldest ? real : [...real].reverse();
    if (!this.combined) return list.length ? list[0].id : '';
    return this.members.map(ch => [ch, list.find(p => p.channel_id === ch)]).filter(([, p]) => p).map(([ch, p]) => ch + ':' + p.id).join(',');
  }
  once(fn) {
    if (!this.loading) this.loading = fn().finally(() => { this.loading = null; });
    return this.loading;
  }
  // page is what comes before or after the list; null when the list was replaced or trimmed meanwhile, for it doesn't join on.
  async page(side, isOldest) {
    const shown = this.shown, trims = this.trims, real = this.posts.filter(p => !p.pending && p.kind !== 'ephemeral'), edge = (real[isOldest ? 0 : real.length - 1] || this.posts[0]).create_at + (isOldest ? 1 : -1);
    const page = await api.get(this.path(side + '=' + encodeURIComponent(this.anchor(isOldest)) + (this.combined ? '&at=' + edge : '')));
    return shown === this.shown && trims === this.trims ? page : null;
  }
  older() {
    if (!this.moreBefore || !this.loaded || !this.posts.length) return Promise.resolve(false);
    return this.once(async () => {
      const page = await this.page('before', true);
      if (!page) return false;
      this.moreBefore = page.more_before;
      this.merge(page.posts);
      return true;
    });
  }
  newer() {
    if (!this.moreAfter || !this.loaded) return Promise.resolve(false);
    return this.once(async () => {
      const page = await this.page('after', false);
      if (!page) return false;
      this.moreAfter = page.more_after;
      this.merge(page.posts);
      return true;
    });
  }
  async around(id) { await this.replaceWith(this.path('around=' + id)); }
  async latest() { await this.replaceWith(this.path('')); }

  merge(posts) {
    const byId = new Map(this.posts.map(p => [p.id, p]));
    for (const p of posts) byId.set(p.id, p);
    this.posts = [...byId.values()].sort(byTime);
    this.changed();
  }
  add(p) {
    if (this.rootId && p.root_id !== this.rootId && p.id !== this.rootId) return;
    if (!p.pending) this.note(p, true);
    if (p.root_id) this.countReply(p);
    if (this.moreAfter && !p.pending) { this.away.add(p.id); this.changed(); return; }
    // My own message comes back over the socket before the request that sent it returns: it replaces the copy shown meanwhile.
    const sent = this.posts.find(x => x.pending && x.user_id === p.user_id && (x.root_id || '') === (p.root_id || ''));
    if (sent && !p.pending) this.posts = this.posts.filter(x => x !== sent);
    if (!this.scrolledUp) this.trim();
    this.merge([p]);
  }
  // trim lets go of what was scrolled back to; it comes from the server again.
  trim() { if (!this.rootId && !this.moreAfter && this.posts.length > KEEP) { this.posts = this.posts.slice(-TRIM_TO); this.moreBefore = true; this.trims++; } }
  countReply(p) {
    const root = this.find(p.root_id);
    if (root && !this.find(p.id) && !p.pending) this.swap({ ...root, replies: (root.replies || 0) + 1 });
  }
  swap(p) { this.posts = this.posts.map(x => (x.id === p.id ? p : x)); }
  replace(p) {
    this.note(p, false);
    const old = this.find(p.id), root = p.root_id && this.find(p.root_id);
    if (!old) return;
    if (root && root.replies && p.delete_at && !old.delete_at) this.swap({ ...root, replies: root.replies - 1 });
    if (p.delete_at && !p.root_id && !this.rootId) this.posts = this.posts.filter(x => x.root_id !== p.id); // they go with it
    this.swap((old.replies || 0) > (p.replies || 0) ? { ...p, replies: old.replies } : p); // an edit comes without the count
    this.changed();
  }
  patch(id, fields) {
    const p = this.find(id);
    if (p) this.replace({ ...p, ...fields });
  }
  remove(id) { this.posts = this.posts.filter(p => p.id !== id); this.changed(); }
  react({ post_id, emoji, glyph, user, mine, added }) {
    const p = this.find(post_id);
    if (!p) return;
    const list = (p.reactions || []).map(r => ({ ...r, users: r.users.slice() }));
    let r = list.find(x => x.emoji === emoji);
    if (!r && added) list.push(r = { emoji, glyph, users: [], mine: false });
    if (!r) return;
    r.users = r.users.filter(u => u !== user);
    if (added) r.users.push(user);
    if (mine) r.mine = added;
    this.patch(post_id, { reactions: list.filter(x => x.users.length) });
  }
}
