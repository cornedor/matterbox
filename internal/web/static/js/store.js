// What the app knows: the session (tabs, channels, people, settings), the posts of the channels opened so far, and who
// is typing. The server's events (GET /api/events) keep it current; views listen on the bus for the same event names.
import api from './lib/api.js';
import bus from './lib/bus.js';
import { keys } from './lib/keys.js';
import { insist } from './lib/insist.js';
import { PostList } from './posts.js';

const LISTS_KEPT = 16;       // channels whose posts stay in memory
const TYPING_MS = 6000;      // Mattermost repeats a typing event every few seconds
const PREFS_DELAY_MS = 400;
const RECONNECT_MS = 2000;

export const store = {
  me: '', tabs: [], channels: {}, people: {}, settings: {}, prefs: {}, effects: [], kaomoji: [], opens: {}, demo: false, version: '', serverURL: '',
  drafts: new Map(), files: new Map(), typing: new Map(), lists: new Map(), connected: true, indexing: null,

  async load() {
    const s = await api.get('/session');
    Object.assign(store, { me: s.me, settings: s.settings, prefs: s.prefs || {}, effects: s.effects || [], kaomoji: s.kaomoji || [], opens: s.opens || {}, demo: !!s.demo, version: s.version, serverURL: s.server_url || '' });
    store.adopt(s);
    store.adoptDrafts(s.drafts);
    return s;
  },
  adopt(s) {
    store.tabs = s.tabs || [];
    store.channels = s.channels || {};
    Object.assign(store.people, s.people || {});
  },

  // Without a list the server could not say: what is known stays.
  adoptDrafts(drafts) {
    if (!drafts) return;
    const gone = new Set(store.drafts.keys());
    for (const d of drafts) { gone.delete(draftKey(d.channel_id, d.root_id)); takeDraft(d); }
    for (const k of gone) { const [channel_id, root_id] = k.split('|'); takeDraft({ channel_id, root_id, message: '' }); }
  },

  channel: id => store.channels[id],
  person: id => store.people[id],
  personNamed: name => Object.values(store.people).find(p => p.username === name),
  self: () => store.people[store.me] || { id: store.me, username: '' },
  // teamTabs are the tabs of the teams, real and local: alt+1 is the first of them.
  teamTabs: () => store.tabs.filter(t => t.kind !== 'dm'),
  tabOf: id => store.tabs.find(t => t.kind !== 'local' && t.channels.includes(id)) || store.tabs.find(t => t.channels.includes(id)),
  isCombined: id => id.startsWith('combined:'),

  draft: (channel, root = '') => store.drafts.get(draftKey(channel, root)) || '',
  setDraft(channel, root, message) {
    const k = draftKey(channel, root), had = store.drafts.get(k) || '';
    if (had === message) return false;
    if (message) store.drafts.set(k, message); else store.drafts.delete(k);
    if (!had !== !message) bus.emit('drafts');
    return true;
  },

  // Files added but not sent wait here for their field to open again.
  keepFiles(channel, root, files) { if (files.length) store.files.set(draftKey(channel, root), [...(store.files.get(draftKey(channel, root)) || []), ...files]); },
  takeFiles(channel, root) {
    const k = draftKey(channel, root), files = store.files.get(k) || [];
    store.files.delete(k);
    return files;
  },

  // list is a channel's posts, kept between visits so going back is instant.
  list(id) {
    let l = store.lists.get(id);
    if (l) store.lists.delete(id);
    else l = new PostList(id);
    store.lists.set(id, l);
    for (const [old, x] of store.lists) {
      if (store.lists.size <= LISTS_KEPT) break;
      if (!x.watched) store.lists.delete(old);
    }
    return l;
  },
  // The lists a post belongs in: its channel's, and those of the combined channels over it.
  listsFor: channel => [...store.lists.values()].filter(l => l.holds(channel)),

  typists(channel, root = '') {
    const now = Date.now(), all = store.typing.get(channel + '|' + root);
    return all ? [...all].filter(([, until]) => until > now).map(([name]) => name) : [];
  },
  unreadTotals(ids) {
    let unread = 0, mentions = 0;
    for (const id of ids) {
      const c = store.channels[id];
      if (!c || c.type === 'combined') continue;
      mentions += c.mentions;
      if (!c.muted) unread += c.unread;
    }
    return { unread, mentions };
  },
};

const draftKey = (channel, root) => channel + '|' + (root || '');
// takeDraft stores a draft from the server and tells the field it belongs in.
function takeDraft({ channel_id, root_id, message }) {
  if (store.setDraft(channel_id, root_id, message)) bus.emit('draft', { channel_id, root_id, message, fresh: true });
}

// prefs are display choices kept on the server, so every browser has them; '' resets one.
let dirty = {}, timer = 0;
export const prefs = {
  get data() { return store.prefs; },
  get: (k, d = '') => store.prefs[k] || d,
  set(k, v) {
    const value = v == null ? '' : String(v);
    if ((store.prefs[k] || '') === value) return;
    if (value) store.prefs[k] = value; else delete store.prefs[k];
    dirty[k] = value;
    clearTimeout(timer);
    timer = setTimeout(prefs.flush, PREFS_DELAY_MS);
    bus.emit('prefs', { key: k, value });
  },
  flush() {
    if (!Object.keys(dirty).length) return;
    const body = dirty;
    dirty = {};
    api.put('/prefs', body, { keepalive: true }).catch(e => console.error('save preferences', e));
  },
};

// sortDMs keeps the conversations with the latest message on top, below the combined channels.
function sortDMs() {
  const at = id => (store.channels[id].type === 'combined' ? Infinity : store.channels[id].last_post_at);
  for (const t of store.tabs) if (t.kind === 'dm') t.channels.sort((a, b) => (at(a) === at(b) ? 0 : at(b) - at(a)));
}

const handlers = {
  sidebar: d => store.adopt(d),
  config(d) { store.settings = d.settings; store.kaomoji = d.kaomoji || []; keys.configure(d.keys); },
  channel(d) {
    const c = store.channels[d.id], list = store.lists.get(d.id);
    if (!c) return;
    const isNewer = d.last_post_at > c.last_post_at;
    Object.assign(c, d);
    if (list) list.lastViewed = d.last_viewed;
    if (isNewer) sortDMs();
  },
  post(d) {
    const p = d.post, room = store.typing.get(p.channel_id + '|' + (p.root_id || ''));
    if (room) room.delete(p.user);
    for (const l of store.listsFor(p.channel_id)) l.add(p);
  },
  post_edited: p => { for (const l of store.listsFor(p.channel_id)) l.replace(p); },
  post_deleted: p => { for (const l of store.listsFor(p.channel_id)) l.replace(p); },
  reaction: d => { for (const l of store.lists.values()) l.react(d); },
  saved(d) { for (const [id, on] of Object.entries(d)) for (const l of store.lists.values()) l.patch(id, { saved: on }); },
  typing(d) {
    const k = d.channel_id + '|' + (d.root_id || '');
    if (!store.typing.has(k)) store.typing.set(k, new Map());
    store.typing.get(k).set(d.user, Date.now() + TYPING_MS);
    setTimeout(() => bus.emit('typing', null), TYPING_MS + 50);
  },
  statuses(d) { for (const [id, status] of Object.entries(d)) if (store.people[id]) store.people[id].status = status; },
  // Not merged: what the server left out (a cleared custom status) is gone.
  person: d => { const old = store.people[d.id]; store.people[d.id] = { ...d, status: d.status || (old && old.status) }; },
  people(list) {
    for (const p of list) handlers.person(p);
    // A message from the cache may have come before the name of its author: it has the start of the id then.
    const now = new Map(list.map(p => [p.id, p])), named = p => (now.has(p.user_id) && p.user === p.user_id.slice(0, 8) ? { ...p, user: now.get(p.user_id).username } : p);
    for (const l of store.lists.values()) {
      if (!l.posts.some(p => named(p) !== p)) continue;
      l.posts = l.posts.map(named);
      l.changed();
    }
  },
  drafts: list => list.forEach(takeDraft), // late, or not of every team: it says nothing about the others
  draft: d => { d.fresh = store.setDraft(d.channel_id, d.root_id, d.message); },
  index: d => { store.indexing = d.done || d.error ? null : d; },
};

// listen follows the server's events. After a gap everything on screen reloads: 'resync'.
// Over a WebSocket: a stream of server-sent events holds one of the six connections a browser has for all tabs of this page
// together. That is only for when a proxy in between lets no socket through.
const SOCKET_TRIES = 3;
let lost = false, wasOpen = false, tries = 0;
export function listen() {
  const isSocket = wasOpen || tries < SOCKET_TRIES;
  const source = isSocket ? new WebSocket(location.origin.replace(/^http/, 'ws') + '/api/events') : new EventSource('/api/events');
  if (isSocket) source.onopen = () => { wasOpen = true; };
  source.onmessage = e => {
    const { type, data } = JSON.parse(e.data);
    if (type === 'hello' || type === 'connection') {
      setConnected(data.connected);
      if (type === 'hello' && lost) { lost = false; resync(); }
      return;
    }
    if (type === 'resync') { resync(); return; }
    if (handlers[type]) handlers[type](data);
    bus.emit(type, data);
  };
  const onLost = () => {
    lost = true;
    setConnected(false);
    if (source.readyState !== source.CLOSED) return; // an EventSource goes on by itself
    tries++;
    setTimeout(listen, RECONNECT_MS);
  };
  if (isSocket) source.onclose = onLost; else source.onerror = onLost;
}
function setConnected(on) {
  if (store.connected === on) return;
  store.connected = on;
  bus.emit('connection', on);
}
let syncing = 0;
async function resync() {
  const mine = ++syncing;
  const s = await insist(() => api.get('/session'), () => mine !== syncing, e => console.warn('reload the session', e)).catch(e => { console.error('reload the session', e); });
  if (!s || mine !== syncing) return;
  store.adopt(s);
  store.adoptDrafts(s.drafts);
  for (const l of store.lists.values()) l.stale = true;
  bus.emit('session', s);
  bus.emit('sidebar');
  bus.emit('resync');
}
