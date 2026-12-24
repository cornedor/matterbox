// What every list of messages does around them: the toolbar under the pointer, and folding long ones.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { ACTIONS, allowed, labelOf, postMenu, run } from './actions.js';

const TOOLS = ['react', 'reply_in_thread', 'edit_post'];

// postTools is one toolbar that moves to the message under the pointer, or the one last touched, and goes when the pointer
// leaves. find gives {post, el} of what is under an event. own replaces what an action does here, by its id.
export function postTools(host, find, own = {}) {
  let bar = null;
  const hide = () => { if (bar) bar.remove(); bar = null; };
  function show(at) {
    if (at && bar && bar.post === at.post && bar.isConnected) return;
    hide();
    const list = at ? ACTIONS.filter(a => TOOLS.includes(a.id) && allowed(a, at.post)) : [];
    if (!list.length) return;
    const p = at.post, quick = (store.settings.reactions || []).slice(0, 3);
    const more = e => { const r = e.currentTarget.getBoundingClientRect(); ctxMenu(postMenu(p, at.el, own), r.left, r.bottom + 2); };
    bar = h('div.msg-tools', { role: 'toolbar' }, quick.map(name => app.quickReaction(p, name)),
      list.map(a => h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: labelOf(a, p), onclick: e => run(a, p, e.currentTarget, own) }, icon(a.icon))),
      h('button.btn.ghost.sq', { type: 'button', tabindex: -1, title: 'More', onclick: more }, icon('ellipsis')));
    bar.post = p;
    at.el.append(bar);
  }
  host.addEventListener('pointerover', e => { if (e.pointerType !== 'touch') show(find(e)); });
  host.addEventListener('pointerleave', e => { if (e.pointerType !== 'touch') hide(); });
  return { show, hide };
}

// clip folds the messages longer than the config's collapse_long_messages. All are measured before any changes. rows are
// [post, element]; isOpen and isFolded say what somebody chose for one, onFold is for the button under it.
export function clip(host, rows, { max = store.settings.collapse_lines, isOpen, isFolded = () => false, onFold }) {
  if (!max || !rows.length) return;
  const line = parseFloat(getComputedStyle(host).lineHeight) || 20, tall = [];
  let pad = -1; // of a bubble
  for (const [p, el] of rows) {
    const b = el.querySelector('.msg-body');
    if (!b || isOpen(p)) continue;
    if (pad < 0) { const cs = getComputedStyle(b); pad = parseFloat(cs.paddingTop) + parseFloat(cs.paddingBottom); }
    const lines = (b.scrollHeight - pad) / line;
    if (lines > max + 1 || isFolded(p)) tall.push([p, el, b, Math.round(lines)]);
  }
  for (const [p, el, b, lines] of tall) {
    b.classList.add('clipped');
    b.style.maxHeight = (store.settings.collapse_preview || max) * line + pad + 'px';
    b.after(h('button.msg-more', { type: 'button', tabindex: -1, onclick: () => onFold(p) }, icon('chevron-down'), 'Show all ' + lines + ' lines'));
    el.classList.add('is-clipped');
  }
}
