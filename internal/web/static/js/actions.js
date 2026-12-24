// What can be done with a post, for its keys, its toolbar, its menu and the command palette alike.
import api from './lib/api.js';
import { keys, kbd } from './lib/keys.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { copyText } from './content.js';
import { permalink, openPost } from './channels.js';
import { openFile } from './preview.js';
import { threadViews } from './thread.js';
import { split, threadPanel } from './stage.js';
import { snippet } from './message.js';
import { ruleFrom } from './settings/rules.js';

const each = (p, fn) => { for (const l of store.listsFor(p.channel_id)) fn(l); };
const patch = (p, fields) => each(p, l => l.patch(p.id, fields));

export async function react(p, name, on) {
  try { await api.post('/posts/' + p.id + '/reactions', { emoji: name, on }); } catch (e) { app.ui.errToast(e); }
}
export async function toggle(p, field, path) {
  const on = !p[field];
  await api.post('/posts/' + p.id + '/' + path, { on });
  patch(p, { [field]: on });
  return on;
}
export const isMine = p => p.user_id === store.me;
// A folded run of replies stands for its thread: only what is about the thread applies to it.
const isReal = p => !p.pending && p.kind !== 'ephemeral' && !p.delete_at;

export function codeBlocks(p) {
  const out = [], re = /^(`{3,}|~{3,})[^\n]*\n([\s\S]*?)\n?\1\s*$/gm;
  let m;
  while ((m = re.exec(p.text || ''))) out.push(m[2]);
  return out;
}
export function links(p) {
  const el = document.createElement('div');
  el.innerHTML = p.html || '';
  return [...new Set([...el.querySelectorAll('a[href]')].map(a => a.href).concat((p.previews || []).map(v => v.url)))];
}

async function open(p) {
  const files = p.files || [], urls = links(p);
  if (!files.length && !urls.length) { app.ui.toast('Nothing to open in this message'); return; }
  if (files.length + urls.length === 1) { files.length ? openFile(files[0], files, { channel: p.channel_id }) : app.openURL(urls[0]); return; }
  const it = await app.ui.pick({ title: 'Open', items: [...files, ...urls], label: x => x.name || x });
  if (it) it.name ? openFile(it, files, { channel: p.channel_id }) : app.openURL(it);
}
function download(p) {
  if (!p.files || !p.files.length) { app.ui.toast('No files in this message'); return; }
  for (const f of p.files) {
    const a = document.createElement('a');
    a.href = '/api/files/' + f.id + '?download=1';
    a.download = f.name;
    a.click();
  }
}
async function reference(p) {
  const refs = p.refs || [];
  if (!refs.length) { app.ui.toast('No ticket or merge request in this message'); return; }
  const r = refs.length === 1 ? refs[0] : await app.ui.pick({ title: 'Open reference', items: refs, label: x => x.label });
  if (r) app.openRef(r);
}
async function copyCode(p) {
  const blocks = codeBlocks(p);
  if (!blocks.length) { app.ui.toast('No code block in this message'); return; }
  const b = blocks.length === 1 ? blocks[0] : await app.ui.pick({ title: 'Copy code block', items: blocks, label: x => x.split('\n')[0] });
  if (b) await copyText(b, 'Code copied');
}
async function remove(p) {
  if (!await app.ui.confirm({ title: 'Delete this message?', text: p.replies ? 'Its replies go with it.' : 'This can’t be undone.', ok: 'Delete', danger: true })) return;
  await api.del('/posts/' + p.id);
}
async function follow(p) {
  const root = p.root_id || p.id, view = threadViews().find(t => t.list.rootId === root), list = view && view.list;
  const on = list && list.followKnown ? !list.following : true;
  await api.post('/posts/' + root + '/follow', { on });
  if (list) { Object.assign(list, { following: on, followKnown: true }); view.refresh(); }
  app.ui.toast(on ? 'Following this thread' : 'No longer following this thread', { kind: 'ok' });
}
async function unread(p) {
  await api.post('/posts/' + p.id + '/unread');
  if (app.markUnreadFrom) app.markUnreadFrom(p);
  app.ui.toast('Unread from here', { kind: 'ok' });
}

// ACTIONS: id is the TUI's action where it has one, so its key works here.
export const ACTIONS = [
  { id: 'open_thread', label: 'Open thread', icon: 'message-circle', bar: 'thread', fold: true, run: p => app.openThread(p) },
  { id: 'reply_in_thread', label: 'Reply', icon: 'reply', bar: 'reply', run: p => app.reply(p) },
  { name: 'post.split', label: 'Open thread in split', icon: 'columns-2', fold: true, run: p => split(threadPanel(p.channel_id, p.root_id || p.id, p.root_id ? '' : snippet(p))) },
  { id: 'react', label: 'React…', icon: 'smile', bar: 'react', run: (p, at) => app.pickReaction(p, at) },
  { id: 'edit_post', label: 'Edit', icon: 'pencil', bar: 'edit', when: isMine, run: p => app.edit(p) },
  { id: 'open_reference', label: 'Open ticket or merge request', icon: 'ticket', when: p => p.refs && p.refs.length, run: reference },
  { id: 'open_attachment', label: 'Open link or file', icon: 'external-link', when: p => (p.files && p.files.length) || links(p).length, run: open },
  { id: 'preview_image', label: 'Preview', icon: 'image', hidden: true, run: p => (p.files && p.files.length ? openFile(p.files[0], p.files, { channel: p.channel_id }) : open(p)) },
  { id: 'download_attachment', label: 'Download files', icon: 'download', when: p => p.files && p.files.length, run: download },
  { id: 'copy_markdown', label: 'Copy as markdown', icon: 'copy', run: p => copyText(p.source || p.text, 'Message copied') },
  { id: 'copy_code_block', label: 'Copy code block', icon: 'code', when: p => codeBlocks(p).length, run: copyCode },
  { name: 'post.link', label: 'Copy link', icon: 'link', run: p => copyText(permalink(p), 'Link copied') },
  { name: 'post.id', label: 'Copy ID', icon: 'hash', palette: true, run: p => copyText(p.id, 'ID copied') },
  { name: 'post.pin', label: p => (p.pinned ? 'Unpin' : 'Pin to channel'), icon: 'pin', run: async p => app.ui.toast(await toggle(p, 'pinned', 'pin') ? 'Pinned' : 'Unpinned', { kind: 'ok' }) },
  { name: 'post.save', label: p => (p.saved ? 'Remove from saved' : 'Save for later'), icon: 'bookmark', run: async p => app.ui.toast(await toggle(p, 'saved', 'save') ? 'Saved' : 'Removed from saved', { kind: 'ok' }) },
  { name: 'post.follow', label: 'Follow or unfollow thread', icon: 'bell', fold: true, run: follow },
  { name: 'post.rule', label: 'Make a rule for messages like this…', icon: 'list-filter', palette: true, run: ruleFrom },
  { name: 'post.unread', label: 'Mark unread from here', icon: 'mail-open', fold: true, run: unread },
  { id: 'edit_history', label: 'Earlier versions', icon: 'history', when: p => p.edit_at, run: p => app.panel.open('history', { post: p }, { stack: app.panel.hasFocus() }) },
  { name: 'post.jump', label: 'Show in channel', icon: 'corner-down-right', palette: true, run: p => openPost(p) },
  { id: 'delete_post', label: 'Delete…', icon: 'trash-2', danger: true, when: isMine, run: remove },
];
const labelOf = (a, p) => (typeof a.label === 'function' ? a.label(p) : a.label);
export const allowed = (a, p) => !!p && isReal(p) && (!p.folded || !!a.fold) && (!a.when || a.when(p));
// own is what a list of messages does itself for some actions, by their id.
export const run = (a, p, at, own = {}) => Promise.resolve().then(() => (own[a.id] || a.run)(p, at)).catch(app.ui.errToast);

// postMenu is the right-click menu of a post.
export function postMenu(p, at, own) {
  return ACTIONS.filter(a => !a.hidden && allowed(a, p)).flatMap(a => {
    const it = { label: labelOf(a, p), hint: a.id ? kbd(keys.first(a.id)) : '', run: () => run(a, p, at, own) };
    return a.danger ? ['-', it] : [it];
  });
}
// bindActions gives a scope the post keys, for the post under its cursor.
export function bindActions(scope, current, opts = {}) {
  for (const a of ACTIONS) {
    if (!a.id || (opts.skip && opts.skip.includes(a.id))) continue;
    scope.act(a.id, () => {
      const p = current();
      if (allowed(a, p)) run(a, p, opts.element && opts.element(), opts.own);
      else if (p && p.folded) app.openThread(p);
      else if (p && a.when && isReal(p)) app.ui.toast(a.when === isMine ? 'That is not your message' : 'Nothing here to ' + labelOf(a, p).toLowerCase());
    }, { group: 'Message', bar: opts.bar === false ? '' : () => (allowed(a, current()) ? a.bar : ''), when: () => (!opts.when || opts.when()) && !!current() });
  }
}
export { labelOf };
