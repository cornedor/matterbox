// Completion in the composer: @people, ~channels, :emoji:, /commands, \effects and the language of a ``` block.
import { h } from './lib/dom.js';
import { keys } from './lib/keys.js';
import { fuzzy } from './lib/fuzzy.js';
import api from './lib/api.js';
import { store } from './store.js';
import { emoji, personAvatar, channelIcon, statusDot } from './channels.js';
import { templates } from './commands.js';
import { load as loadEmoji, search as searchEmoji, used } from './emojis.js';

const MAX = 8, MIN_EMOJI = 2;
const LANGS = 'bash c cpp css diff docker go graphql html ini java javascript json jsx kotlin lua make markdown nginx php python ruby rust scss sql swift toml tsx typescript vim xml yaml zig'.split(' ');
const EVERYONE = [['channel', 'Everybody in this channel'], ['here', 'Everybody who is online here'], ['all', 'Everybody in this channel']];
// The commands this app answers itself; the server's own are added to them.
export const COMMANDS = [
  { name: 'me', args: '<action>', desc: 'send an action' }, { name: 'shrug', args: '[message]', desc: 'append ¯\\_(ツ)_/¯' }, { name: 'kaomoji', args: '<name> [message]', desc: 'send a kaomoji' },
  { name: 'tmpl', args: '[name]', desc: 'insert a saved template' }, { name: 'dm', args: '@user[,@user…] [message]', desc: 'open a direct message' },
  { name: 'search', args: '<query>', desc: 'search every message' }, { name: 'help', desc: 'the commands and keys' },
];
const commandCache = new Map();

async function commands(channel) {
  if (!commandCache.has(channel)) commandCache.set(channel, api.get('/channels/' + encodeURIComponent(channel) + '/commands').catch(() => []));
  const effects = store.effects.map(e => ({ name: e.name, args: '<text>', desc: e.desc }));
  const seen = new Set();
  return [...COMMANDS, ...(await commandCache.get(channel)), ...effects].filter(c => !seen.has(c.name) && seen.add(c.name));
}
const scoreOf = (q, s) => (s.toLowerCase().startsWith(q.toLowerCase()) ? 100 : (fuzzy(q, s) || { score: -1 }).score);
const byPrefix = (list, q, names = x => [x.name]) => list.map(x => [Math.max(...names(x).map(n => scoreOf(q, n))), x])
  .filter(([v]) => v >= 0).sort((a, b) => b[0] - a[0]).map(([, x]) => x);

// SOURCES: re finds the token before the caret (group 1 is what was typed); find gives rows {text, el, after, back}.
const SOURCES = [
  { re: /^\/([\w-]*)$/, find: async (q, ch) => byPrefix(await commands(ch), q).map(c => ({ text: '/' + c.name + ' ', el: [h('b', '/' + c.name), h('span.dim', c.args || ''), h('span.cp-desc', c.desc || '')] })) },
  { re: /^\/kaomoji ([\w-]*)$/, find: q => byPrefix(store.kaomoji, q).map(k => ({ text: k.name + ' ', el: [h('b', k.name), h('span.cp-desc', k.text)] })) },
  { re: /^\/(?:tmpl|template) (\S*)$/, find: async q => byPrefix(await templates(), q).map(t => ({ template: t, text: t.body, whole: true, el: [h('b', t.name), h('span.cp-desc', t.body.split('\n')[0])] })) },
  { re: /(?:^|[\s(])@([\w.-]*)$/, sigil: 1, find: people },
  { re: /(?:^|[\s(])~([\w-]*)$/, sigil: 1, find: q => byPrefix(Object.values(store.channels).filter(c => c.type === 'O' || c.type === 'P'), q, c => [c.name, c.label]).map(c => ({ text: '~' + c.name + ' ', el: [channelIcon(c), h('b', c.label), h('span.cp-desc', '~' + c.name)] })) },
  { re: /(?:^|[\s(]):([\w+-]+)$/, sigil: 1, min: MIN_EMOJI, find: async q => searchEmoji(await loadEmoji(), q).map(e => ({ text: ':' + e.name + ': ', emoji: e.name, el: [emoji(e.name, e.glyph), h('b', ':' + e.name + ':')] })) },
  // A path or a regex has backslashes too: by the first letters only, and enter takes none until there are two.
  { re: /\\(\w*)$/, sigil: 1, sure: 2, find: q => store.effects.filter(e => e.name.startsWith(q.toLowerCase())).map(e => ({ text: '\\' + e.name + '{}', back: 1, el: [h('span.fx.fx-' + e.name, { class: e.name === 'spoiler' ? 'open' : '' }, e.name), h('span.cp-desc', e.desc)] })) },
  { re: /(?:^|\n)```(\w+)$/, find: q => (LANGS.includes(q) ? [] : byPrefix(LANGS, q, x => [x]).map(l => ({ text: l + '\n\n```', back: 4, el: [h('b', l)] }))) },
];
async function people(q, channel) {
  const everyone = EVERYONE.filter(([n]) => q && n.startsWith(q)).map(([n, desc]) => ({ text: '@' + n + ' ', el: [h('b', '@' + n), h('span.cp-desc', desc)] }));
  const c = store.channel(channel), found = await api.get('/users?q=' + encodeURIComponent(q) + (c && c.type !== 'combined' ? '&channel=' + encodeURIComponent(channel) : ''));
  return [...found.map(p => ({ text: '@' + p.username + ' ', el: [personAvatar(p, 20), h('b', '@' + p.username), h('span.dim', p.name || ''), statusDot(p.status), h('span.cp-desc', p.position || '')] })), ...everyone];
}

// attach watches a composer. insert(from, to, row) puts the choice in the text; enter on a word already typed in full sends.
export function attach({ field, host, channel, insert, send }) {
  let rows = [], sel = 0, box = null, scope = null, turn = 0, start = 0, dismissed = '', waiting = null;
  const opt = { input: true, hidden: true };

  async function update() {
    const upto = field.value.slice(0, field.selectionStart);
    if (field.selectionStart !== field.selectionEnd || upto === dismissed) { close(); return; }
    dismissed = '';
    const mine = ++turn;
    for (const s of SOURCES) {
      const m = s.re.exec(upto);
      if (!m || m[1].length < (s.min || 0)) continue;
      waiting = Promise.resolve().then(() => s.find(m[1], channel())).catch(e => { console.warn('completion', e); return []; });
      const found = await waiting;
      if (mine !== turn) return;
      waiting = null;
      rows = found.slice(0, MAX);
      start = rows.some(r => r.whole) ? 0 : upto.length - m[1].length - (s.sigil || (s.re === SOURCES[0].re ? 1 : 0));
      sel = m[1].length < (s.sure || 0) ? -1 : 0;
      if (rows.length) open(); else close();
      return;
    }
    close();
  }
  function open() {
    if (!box) {
      box = h('div.cp', { role: 'listbox', onmousedown: e => e.preventDefault() });
      host.append(box);
      scope = keys.scope('popup');
      scope.act('input_down', () => move(1), opt).act('input_up', () => move(-1), opt);
      scope.bind('Enter', () => settled(() => { if (!rows[sel] || isTyped(rows[sel])) { close(); send(); } else take(sel); }, send), '', opt).bind('Tab', () => settled(() => take(Math.max(0, sel))), '', opt).bind('Escape', () => { dismissed = field.value.slice(0, field.selectionStart); close(); }, '', opt);
    }
    box.replaceChildren(...rows.map((r, i) => h('div.cp-row' + (i === sel ? '.sel' : ''), { role: 'option', onclick: () => take(i), onpointermove: () => { if (sel !== i) { sel = i; mark(); } } }, r.el)));
  }
  // settled runs fn when the rows are those of what is typed: until the server answered they are of a letter less. Without
  // any, it is none().
  async function settled(fn, none = () => {}) {
    const typed = field.value;
    if (!waiting) { fn(); return; }
    await waiting;
    await null; // update goes first
    if (field.value !== typed) return;
    if (box) fn(); else none();
  }
  const mark = () => [...box.children].forEach((el, i) => el.classList.toggle('sel', i === sel));
  const move = d => { sel = sel < 0 ? (d > 0 ? 0 : rows.length - 1) : (sel + d + rows.length) % rows.length; mark(); };
  const isTyped = r => field.value.slice(start) === r.text.trim();
  function take(i) {
    const r = rows[i];
    close();
    if (r.emoji) used(r.emoji);
    insert(start, field.selectionStart, r);
    dismissed = field.value.slice(0, field.selectionStart);
  }
  function close() {
    turn++;
    waiting = null;
    if (!box) return;
    box.remove();
    scope.dispose();
    box = scope = null;
  }
  field.addEventListener('input', update);
  field.addEventListener('click', update);
  field.addEventListener('blur', close);
  return { close, get isOpen() { return !!box; } };
}
