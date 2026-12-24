// Message HTML as the server renders it, wherever it shows: a post, a preview, a ticket, an answer of the model. What can
// be clicked in it (mentions, channel links, tickets, effects, code) is handled here once, for the whole page.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { app } from './ctx.js';
import { store } from './store.js';
import { openNamed, openPostID } from './channels.js';
import { openMoment } from './preview.js';
import { refMenu } from './refchip.js';

// content is the HTML in a .md box; every code block gets its language and a copy button.
export function content(html, tag = 'div.md') {
  const el = h(tag);
  el.innerHTML = html || '';
  for (const block of el.querySelectorAll('.code')) {
    block.prepend(h('span.code-bar', h('span.code-lang', block.dataset.lang || ''), h('button.code-copy', { type: 'button', title: 'Copy code', 'aria-label': 'Copy code' }, icon('copy'))));
  }
  for (const fx of el.querySelectorAll('.fx-scroll')) {
    const run = h('span.fx-run', { dataset: { text: fx.textContent } });
    run.append(...fx.childNodes);
    fx.append(run);
  }
  for (const fx of el.querySelectorAll('.fx-spoiler, .fx-copy')) Object.assign(fx, { tabIndex: 0, role: 'button', title: fx.classList.contains('fx-copy') ? 'Click to copy' : 'Click to reveal' });
  for (const tex of el.querySelectorAll('.tex')) Object.assign(tex, { tabIndex: 0, role: 'button', title: 'Click to copy the LaTeX' });
  return el;
}

export async function copyText(text, what = 'Copied') {
  try {
    await navigator.clipboard.writeText(text);
    app.ui.toast(what, { kind: 'ok' });
  } catch (e) {
    app.ui.toast('The browser did not allow copying', { kind: 'err' });
  }
}

const permalinkID = href => {
  const own = [store.serverURL, location.origin].filter(Boolean).map(u => new URL(u).host);
  const u = new URL(href, location.origin), m = /\/pl\/([a-z0-9]{26})$/.exec(u.pathname);
  return m && own.includes(u.host) ? m[1] : '';
};

// permalinkOf is the post a plain click on a link of this server is for, '' when it is another one.
export const permalinkOf = e => {
  const a = e.target.closest('a[href]');
  return (a && !e.ctrlKey && !e.metaKey && permalinkID(a.href)) || '';
};

const CLICKS = [
  ['.code-copy', el => copyText(el.closest('.code').querySelector('code').textContent, 'Code copied')],
  ['.fx-spoiler:not(.open)', el => el.classList.add('open')],
  ['.fx-copy', el => copyText(el.textContent, 'Copied “' + el.textContent + '”')],
  ['.tex', el => copyText(el.dataset.tex, 'LaTeX copied')],
  ['a.mention', el => app.panel.open('profile', { user: el.dataset.user }, { stack: app.panel.hasFocus() })],
  ['a.chanlink', el => openNamed(el.dataset.channel, teamSlug())],
  ['a.hashtag', el => app.go('/search?q=' + encodeURIComponent('#' + el.dataset.tag))],
  ['a.ref[data-jira]', el => app.openRef(jiraRef(el))],
];
const jiraRef = el => ({ kind: 'jira', key: el.dataset.jira, label: el.dataset.jira, url: el.href });
function teamSlug() {
  const c = store.channel(app.channel), t = store.tabs.find(x => c && x.id === c.team_id) || store.tabs.find(x => x.kind === 'team');
  return t ? t.slug : '';
}

export function initContent() {
  document.addEventListener('click', async e => {
    if (!e.target.closest) return;
    const hit = CLICKS.map(([sel, fn]) => [e.target.closest(sel), fn]).find(([el]) => el);
    try {
      if (hit) { e.preventDefault(); await hit[1](hit[0]); return; }
      const id = permalinkOf(e);
      if (id) { const { hash } = new URL(e.target.closest('a[href]').href); e.preventDefault(); openMoment(await openPostID(id), hash); }
    } catch (err) { app.ui.errToast(err); }
  });
  document.addEventListener('contextmenu', e => { const el = e.target.closest && e.target.closest('a.ref[data-jira]'); if (el) refMenu(e, jiraRef(el)); }, true);
  // An <a> without href gets no key of its own.
  document.addEventListener('keydown', e => { if (e.key === 'Enter' && e.target.matches && e.target.matches('.fx-spoiler, .fx-copy, .tex')) e.target.click(); });
}
