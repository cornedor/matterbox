// The chip of a Jira issue or merge request under a message. When it may, it looks up the status once it is on screen.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import api from './lib/api.js';
import { ctxMenu } from './lib/ctxmenu.js';
import { app } from './ctx.js';
import { copyText } from './content.js';
import { refPanel, split } from './stage.js';

const CACHE_MS = 60000;
const seen = new Map(); // api path → {at, data}
const DONE = /done|closed|resolved|released|merged/i, BUSY = /progress|review|test|doing/i;

export const statusTone = s => (DONE.test(s) ? 'done' : BUSY.test(s) ? 'busy' : 'new');
export const statusPill = s => h('span.pill.' + statusTone(s), s);
export const CHANGE_ICONS = { opened: 'git-pull-request', open: 'git-pull-request', merged: 'git-merge', closed: 'git-pull-request-closed' };
export const changeIcon = c => icon(c.issue ? 'circle-dot' : c.draft ? 'git-pull-request-draft' : CHANGE_ICONS[c.state] || 'git-pull-request');
export const refPath = r => (r.kind === 'jira' ? '/jira/' + r.key : '/forge/' + (r.forge || 0) + '/' + r.number + '?repo=' + encodeURIComponent(r.repo) + (r.item ? '&kind=' + r.item : ''));

export async function lookup(r, fresh = false) {
  const path = refPath(r), hit = seen.get(path);
  if (hit && !fresh && Date.now() - hit.at < CACHE_MS) return hit.data;
  const data = await api.get(path + (fresh ? (path.includes('?') ? '&' : '?') + 'fresh=1' : ''));
  seen.set(path, { at: Date.now(), data });
  return data;
}

const watcher = new IntersectionObserver(entries => {
  for (const e of entries) {
    if (!e.isIntersecting) continue;
    watcher.unobserve(e.target);
    fill(e.target);
  }
});
async function fill(el) {
  try {
    const d = await lookup(el.ref);
    el.replaceChildren(...(el.ref.kind === 'jira'
      ? [icon('ticket'), statusPill(d.status), h('span.ref-key', d.key), h('span.ref-sum', d.summary)]
      : [h('span.st-' + d.state, changeIcon(d)), h('span.ref-key', el.ref.label), h('span.ref-sum', d.title)]));
  } catch (e) { el.title = e.message; }
}

// refMenu is the right-click menu of a ticket or merge request.
export function refMenu(e, r) {
  e.preventDefault();
  e.stopPropagation();
  ctxMenu([
    { label: 'Open', run: () => app.openRef(r) }, { label: 'Open in split', run: () => split(refPanel(r)).catch(app.ui.errToast) },
    ...(r.url ? ['-', { label: 'Open in a new tab', run: () => app.openURL(r.url) }, { label: 'Copy link', run: () => copyText(r.url, 'Link copied') }] : []),
  ], e.clientX, e.clientY);
}

export function refChip(r) {
  const el = h('button.refchip', { type: 'button', tabindex: -1, onclick: () => app.openRef(r), oncontextmenu: e => refMenu(e, r) }, icon(r.kind === 'jira' ? 'ticket' : 'git-pull-request'), h('span.ref-key', r.label));
  el.ref = r;
  if (r.auto) watcher.observe(el);
  return el;
}
