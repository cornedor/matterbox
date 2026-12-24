// The conversation in Settings that shows what a setting does: a real transcript over made-up messages, so it can't differ
// from the channel. It can't be clicked, and nothing in it exists on the server.
import { h } from './lib/dom.js';
import { store } from './store.js';
import { PostList } from './posts.js';
import { Transcript } from './transcript.js';

const MINUTE = 60000, HARBOUR = 'data:image/svg+xml,' + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 180"><path fill="#7fb7d9" d="M0 0h320v110H0z"/><circle cx="250" cy="42" r="18" fill="#ffe08a"/><path fill="#2f6f95" d="M0 110h320v70H0z"/><path fill="#c8553d" d="M90 96h120l-18 34h-86z"/><path fill="#f3efe6" d="M118 72h48v24h-48z"/><path fill="#33424d" d="M176 60h10v36h-10z"/></svg>');

const PRESENCE = { mira: 'online', jonas: 'away', sofia: 'dnd' };

function posts() {
  const now = Date.now(), me = store.self(), html = s => '<p>' + s + '</p>';
  const say = (id, ago, user, text, more = {}) => ({ id: 'preview-' + id, channel_id: 'preview', user, user_id: user === me.username ? store.me : '', create_at: now - ago * MINUTE, text: text.replace(/<[^>]+>/g, ''), html: html(text), presence: PRESENCE[user], ...more });
  const mine = me.username || 'you';
  return [
    say('root', 42, 'mira', 'The new berth planner is on staging. Can somebody check the <strong>colours</strong>?', { replies: 4, reactions: [{ emoji: 'eyes', glyph: '👀', users: ['jonas', 'sofia'], mine: false }] }),
    say('more', 41, 'mira', 'It is the page with <code>?view=week</code>.'),
    say('pic', 36, 'jonas', 'Looks good on my screen:', { files: [{ id: 'preview', name: 'harbour.svg', kind: 'image', mime: 'image/svg+xml', width: 640, height: 360, size: 12400, src: HARBOUR }] }),
    say('mine', 30, mine, 'Nice! I’ll go through it this afternoon.'),
    say('r1', 22, 'sofia', 'The contrast of the week numbers is a bit low.', { root_id: 'preview-root' }),
    say('r2', 20, 'jonas', 'On which theme?', { root_id: 'preview-root', parent_id: 'preview-r1' }),
    say('r3', 18, 'sofia', 'Only the light one.', { root_id: 'preview-root', parent_id: 'preview-r2' }),
    say('r4', 12, mine, 'I can take that one along.', { root_id: 'preview-root', parent_id: 'preview-r1', edit_at: now - 11 * MINUTE }),
    say('last', 4, 'jonas', 'Then we can ship it tomorrow 🎉'),
  ];
}

export function lookPreview() {
  const seg = h('div.seg', { role: 'radiogroup', 'aria-label': 'Preview' }), stage = h('div.lk-stage', { 'aria-hidden': 'true' });
  const el = h('div.lk-preview', h('div.lk-bar', h('span.lk-title', 'Preview'), seg), stage);
  let tr = null, shown = '';
  function show(kind) {
    if (kind === shown) return; // it follows the settings by itself, and keeps its place
    shown = kind;
    if (tr) tr.dispose();
    const isThread = kind === 'Thread', all = posts(), list = new PostList('preview', isThread ? 'preview-root' : '');
    Object.assign(list, { posts: isThread ? all.filter(p => p.id === list.rootId || p.root_id === list.rootId) : all, loaded: true, moreBefore: false });
    tr = new Transcript(list, { thread: isThread });
    tr.inner.inert = true; // the messages, not the scrolling around them
    stage.replaceChildren(h(isThread ? 'div.thread' : 'div.chan', tr.el));
    tr.render();
    seg.replaceChildren(...['Channel', 'Thread'].map(k => h('button' + (k === kind ? '.on' : ''), { type: 'button', tabindex: -1, role: 'radio', 'aria-checked': String(k === kind), onclick: () => show(k) }, k)));
  }
  show('Channel');
  return { el, show, dispose: () => tr.dispose() };
}
