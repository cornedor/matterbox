// A thread, in the side panel or a panel of its own: a tree of replies and a composer of its own.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import api from './lib/api.js';
import bus from './lib/bus.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { PostList } from './posts.js';
import { Transcript } from './transcript.js';
import { Composer } from './composer.js';
import { bindActions } from './actions.js';
import { bindMoves, pendingPost, typingLine } from './view_channel.js';
import { channelTitle } from './channels.js';
import { snippet } from './message.js';
import { threadPanel } from './stage.js';

export function thread({ channel, root, reply, focusPost, scope, hasFocus }) {
  const list = new PostList(channel, root), tr = new Transcript(list, { thread: true });
  store.lists.set('thread:' + root, list);
  list.holds = ch => ch === channel;
  const title = h('span', 'Thread'), follow = h('button.btn.ghost.sq', { onclick: toggleFollow });
  const composer = new Composer({
    channel, root, placeholder: 'Reply…',
    onPending: body => pendingPost([list, ...store.listsFor(channel).filter(l => l !== list)], body),
    onSent: (pending, p) => { settle(pending, p); tr.stuck = true; tr.paint(); },
    onLeave: () => tr.el.focus(),
  });
  const typing = typingLine(channel, root);
  const el = h('div.thread', tr.el, typing.el, composer.el);

  function settle(pending, p) { for (const l of store.listsFor(channel)) { if (pending) l.remove(pending.id); if (p) l.add(p); } }
  function refresh() {
    const c = store.channel(channel), n = Math.max(0, list.posts.filter(p => !p.delete_at).length - 1);
    title.replaceChildren('Thread ', h('span.dim', (c ? channelTitle(c) : '') + (n ? ' · ' + n + (n === 1 ? ' reply' : ' replies') : '')));
    follow.hidden = !list.followKnown;
    follow.title = list.following ? 'You get a badge for new replies. Click to stop following' : 'Follow this thread';
    follow.replaceChildren(icon(list.following ? 'bell' : 'bell-off'));
    follow.setAttribute('aria-pressed', String(list.following));
  }
  async function toggleFollow() {
    try {
      await api.post('/posts/' + root + '/follow', { on: !list.following });
      list.following = !list.following;
      refresh();
    } catch (e) { app.ui.errToast(e); }
  }

  const paint = list.watched;
  list.watched = () => { paint(); refresh(); };
  const active = hasFocus;
  bindMoves(scope, tr, active);
  bindActions(scope, () => tr.current, { when: active, skip: ['open_thread'], element: () => tr.element() });
  scope.act('compose', () => composer.focus(), { group: 'Thread', when: active, bar: 'write' });
  const offs = [bus.on('follow', d => { if (d.root_id === root) { list.following = d.following; refresh(); } }), bus.on('resync', () => list.open().catch(app.ui.errToast))];
  refresh();
  list.open().then(() => {
    refresh();
    const target = focusPost || (reply && reply.id);
    if (target && target !== root) tr.show(target).catch(app.ui.errToast);
    if (reply && !focusPost) composer.replyTo(reply);
  }).catch(e => { el.replaceChildren(h('div.empty', e.message)); });
  return {
    title, actions: follow, el, tr, composer, list, refresh,
    keep: () => { const p = list.find(root); return threadPanel(channel, root, p && snippet(p)); },
    focus: () => { if (matchMedia('(pointer: coarse)').matches) tr.el.focus(); else composer.focus(); },
    dispose() {
      for (const off of offs) off();
      typing.dispose();
      composer.dispose();
      tr.dispose();
      if (store.lists.get('thread:' + root) === list) store.lists.delete('thread:' + root);
    },
  };
}
// threadViews are the threads on screen: the side panel's first, then those that are panels. threadInUse has the focus.
export const threadViews = () => [...(app.panel.kind === 'thread' ? [app.panel.view] : []), ...(app.stage ? app.stage.panes : []).filter(p => p.panel.kind === 'thread').map(p => p.view)];
export function threadInUse() {
  if (app.panel.hasFocus()) return app.panel.kind === 'thread' ? app.panel.view : null;
  const p = app.stage && app.stage.focused;
  return p && p.panel.kind === 'thread' ? p.view : null;
}
