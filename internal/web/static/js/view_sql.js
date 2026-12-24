// SQL on the local message cache, read-only. Queries are kept in this browser.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, keyHint } from './lib/keys.js';
import { plural } from './lib/fmt.js';
import api from './lib/api.js';
import { store } from './store.js';
import { app, outsideSide } from './ctx.js';
import { copyText } from './content.js';
import { channelPath, openChannel, openPostID } from './channels.js';

const KEY = 'mb:sql', KEPT = 20;
const START = 'SELECT channel_id, count(*) AS messages\nFROM posts\nGROUP BY channel_id ORDER BY messages DESC LIMIT 20';
const saved = () => { try { return JSON.parse(localStorage.getItem(KEY)) || []; } catch (e) { return []; } };
const cellText = v => (v == null ? '' : typeof v === 'object' ? JSON.stringify(v) : String(v));
const csv = (columns, rows) => [columns, ...rows].map(r => r.map(v => { const t = cellText(v); return /[",\n]/.test(t) ? '"' + t.replace(/"/g, '""') + '"' : t; }).join(',')).join('\n');

export function mountSQL(_, host, bar) {
  const k = keys.scope('sql', { when: outsideSide }), past = saved();
  const field = h('textarea.input.mono.sql-in', { rows: 6, spellcheck: false, 'aria-label': 'SQL', value: past[0] || START });
  const out = h('div.sql-out', h('div.empty', 'Your messages are in the table posts')), info = h('span.dim');
  const box = h('div.page.sql', { tabindex: -1 }, field, h('div.row', h('button.btn.primary', { type: 'button', onclick: run }, icon('play'), 'Run', keyHint('mod+Enter')), h('button.btn', { type: 'button', onclick: older }, icon('history'), 'Earlier queries'), h('button.btn', { type: 'button', onclick: tables }, icon('table'), 'Tables'), h('span.spacer'), info), out);
  host.replaceChildren(box);
  bar.replaceChildren(h('div.vb-title', 'SQL'), h('span.dim', 'The message cache on this computer, read-only'));
  let last = null;
  async function run() {
    const query = field.value.trim();
    if (!query) return;
    info.textContent = 'Running…';
    const from = performance.now();
    try {
      last = await api.post('/sql', { query });
      localStorage.setItem(KEY, JSON.stringify([query, ...saved().filter(x => x !== query)].slice(0, KEPT)));
      const rows = last.rows || [];
      info.replaceChildren(plural(rows.length, 'row') + (last.truncated ? ' (cut off)' : '') + ' in ' + Math.round(performance.now() - from) + ' ms ', h('button.btn.link', { type: 'button', onclick: () => copyText(csv(last.columns, rows), 'Copied as CSV') }, 'Copy as CSV'));
      out.replaceChildren(h('table.grid', h('thead', h('tr', last.columns.map(c => h('th', c)))), h('tbody', rows.map(r => h('tr', r.map((v, i) => cell(last.columns[i], v)))))));
    } catch (e) { info.textContent = ''; out.replaceChildren(h('div.form-err', e.message)); }
  }
  // A post's id leads to the post, a channel's id shows its name.
  function cell(column, v) {
    const t = cellText(v), c = column === 'channel_id' && store.channel(t);
    if (c) return h('td', { title: t }, h('button.btn.link', { type: 'button', onclick: () => openChannel(t) }, channelPath(t)));
    const isPost = /^(post_)?id$/.test(column) && /^[a-z0-9]{26}$/.test(t) && /\bposts\b/i.test(field.value);
    return h('td' + (typeof v === 'number' ? '.num' : ''), { title: t.length > 80 ? t : null }, isPost ? h('button.btn.link.mono', { type: 'button', onclick: () => openPostID(t).catch(app.ui.errToast) }, t) : t);
  }
  async function older() { const q = await app.ui.pick({ title: 'Earlier queries', items: saved(), label: x => x.replace(/\s+/g, ' '), empty: 'No queries yet' }); if (q) { field.value = q; field.focus(); } }
  function tables() { field.value = "SELECT name, sql FROM sqlite_master WHERE type = 'table' AND sql IS NOT NULL ORDER BY name"; run(); }
  k.bind('mod+Enter', run, 'run the query', { input: true, group: 'SQL', bar: 'run' });
  k.bind('Escape', () => box.focus(), '', { input: true, hidden: true, when: () => document.activeElement === field });
  k.act('compose', () => field.focus(), { group: 'SQL', desc: 'edit the query' });
  return { title: 'SQL', focus: () => field.focus(), dispose: () => k.dispose() };
}
