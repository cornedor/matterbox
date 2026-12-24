// The cheat sheet: the keys that work now, and what can be typed in a message.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys, kbd } from './lib/keys.js';
import { store } from './store.js';
import { app } from './ctx.js';
import { COMMANDS } from './complete.js';
import { MODIFIERS } from './view_search.js';
import { content } from './content.js';

const NAMES = { global: 'Everywhere', channel: 'Channel', side: 'Channels', panel: 'Panel', stage: 'Panels', lightbox: 'File' };
const SAMPLES = [['**bold**', '<strong>bold</strong>'], ['*italic*', '<em>italic</em>'], ['~~struck~~', '<del>struck</del>'], ['`code`', '<code>code</code>'], ['> quote', '<blockquote>quote</blockquote>'], ['[text](https://…)', '<a href="#">text</a>'], ['@name  ~channel  :emoji:', '']];

export function openHelp() {
  const active = keys.active(), groups = new Map();
  for (const b of active) { const g = NAMES[b.group] || b.group; groups.set(g, [...(groups.get(g) || []), b]); }
  const input = h('input.input', { type: 'search', placeholder: 'Find a key or command', 'aria-label': 'Find a key or command', autofocus: true, oninput: () => draw() }), out = h('div.help');
  const rows = (title, list) => ({ title, list });
  const all = () => [
    ...[...groups].map(([g, list]) => rows(g, list.map(b => [b.specs.slice(0, 3).map(s => h('kbd', kbd(s))), b.desc]))),
    rows('Slash commands', COMMANDS.map(c => [h('code', '/' + c.name + (c.args ? ' ' + c.args : '')), c.desc])),
    rows('Formatting', SAMPLES.map(([src, html]) => [h('code', src), html ? content(html, 'span.md') : 'mention, link, emoji'])),
    rows('Text effects', store.effects.map(e => [h('code', '\\' + e.name + '{text}'), h('span', h('span.fx.fx-' + e.name + '.open', e.name), h('span.dim', ' ' + e.desc))])),
    rows('Search', MODIFIERS.map(([m, what]) => [h('code', m), what || 'exactly this'])),
  ];
  function draw() {
    const q = input.value.trim().toLowerCase();
    const shown = all().map(g => ({ ...g, list: g.list.filter(([a, b]) => !q || h('div', a, b).textContent.toLowerCase().includes(q) || g.title.toLowerCase().includes(q)) })).filter(g => g.list.length);
    out.replaceChildren(...(shown.length ? shown.map(g => h('section', h('h3', g.title), h('dl', g.list.flatMap(([a, b]) => [h('dt', a), h('dd', b)])))) : [h('div.empty', 'Nothing matches')]));
  }
  draw();
  const m = app.ui.modal(h('div', h('div.row.help-head', icon('keyboard'), input), out), { title: 'Keys and commands', wide: true });
  m.scope.bind('?', () => m.close(), '', { hidden: true });
}
