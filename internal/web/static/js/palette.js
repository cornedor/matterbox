// The command palette: go to a channel or person, run a command (or type >), search messages (or type /). Tab changes mode.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { kbd } from './lib/keys.js';
import { fuzzy, fuzzyConversation } from './lib/fuzzy.js';
import { shortTime } from './lib/fmt.js';
import api from './lib/api.js';
import { local } from './lib/local.js';
import { store } from './store.js';
import { askQuestion } from './view_search.js';
import { app } from './ctx.js';
import { conversation } from './layouts.js';
import { conversationID, split, splitPost } from './stage.js';
import { channelIcon, directMessage, openChannel, openPost, personAvatar, statusDot } from './channels.js';
import { commands } from './commands.js';
import { snippet } from './message.js';
import { markTerms } from './view_search.js';

const MODES = [['goto', 'Go to', 'Channel or person'], ['command', 'Commands', 'What do you want to do?'], ['search', 'Search', 'Search messages']];
const ROWS = 60, HITS = 12, WAIT_MS = 180, RECENT_KEY = 'mb:cmds', RECENTS = 5;
const recent = () => local.json(RECENT_KEY, []);

function lit(text, idx) {
  if (!idx || !idx.length) return text;
  const on = new Set(idx);
  let next = 0; // positions count an emoji as two
  return [...text].map(c => { const at = next; next += c.length; return on.has(at) ? h('mark', c) : c; });
}

// ---- rows: {el, run, group}
function places(q) {
  const s = q.replace(/^[@#~]/, ''), here = app.channel;
  const channels = Object.values(store.channels).map(c => {
    const m = fuzzyConversation(s, c, store.person(c.partner));
    if (!m) return null;
    const use = Math.log2(1 + (store.opens[c.id] || 0)), age = c.last_post_at ? Math.max(0, 3 - (Date.now() - c.last_post_at) / 86400000) : 0;
    return { score: m.score * 2 + use * 1.5 + age + (c.mentions ? 6 : c.unread && !c.muted ? 3 : 0) - (c.muted ? 3 : 0) - (c.id === here ? 100 : 0), c, idx: m.idx };
  }).filter(Boolean).sort((a, b) => b.score - a.score).slice(0, ROWS);
  return channels.map(({ c, idx }) => {
    const p = c.partner && store.person(c.partner), team = store.tabs.find(t => t.kind === 'team' && t.id === c.team_id);
    return { run: () => openChannel(c.id), panel: async () => conversation(await conversationID(c.id)), el: [p ? h('span.side-ava', personAvatar(p, 20), statusDot(p.status)) : channelIcon(c), h('span.pal-title', lit(c.label, idx), p && p.name && h('span.dim', '  ' + p.name)), c.mentions || c.unread ? h('span.nav-badge' + (c.mentions ? '.hot' : ''), String(c.mentions || c.unread)) : null, h('span.pal-sub', team ? team.name : c.type === 'combined' ? 'Combined' : 'Messages')] };
  });
}
async function strangers(q) {
  const s = q.replace(/^@/, '');
  if (s.length < 2) return [];
  const known = new Set(Object.values(store.channels).map(c => c.partner).filter(Boolean));
  return (await api.get('/users?q=' + encodeURIComponent(s))).filter(p => !known.has(p.id) && p.id !== store.me)
    .map(p => ({ group: 'People', run: () => directMessage('@' + p.username), panel: () => newConversation(p.username), el: [personAvatar(p, 20), h('span.pal-title', p.username, h('span.dim', '  ' + (p.name || ''))), h('span.pal-sub', 'New conversation')] }));
}
async function newConversation(username) {
  const { id } = await api.post('/dm', { users: '@' + username });
  if (!store.channel(id)) store.adopt(await api.get('/session'));
  return conversation(id);
}
function commandRows(q) {
  const all = [...commands.forPost(), ...commands.all()], last = recent();
  const found = all.map((c, i) => { const m = fuzzy(q, c.title); return m && { c, idx: m.idx, score: q ? m.score : (last.includes(c.id) ? 1000 - last.indexOf(c.id) : -i) }; }).filter(Boolean).sort((a, b) => b.score - a.score);
  return found.map(({ c, idx }) => ({
    group: q ? '' : last.includes(c.id) ? 'Recent' : c.group,
    run: () => { local.set(RECENT_KEY, [c.id, ...last.filter(x => x !== c.id)].slice(0, RECENTS)); return c.run(); },
    el: [h('span.pal-title', lit(c.title, idx)), q && h('span.pal-sub', c.group), c.spec && h('kbd', kbd(c.spec))],
  }));
}
const allOf = q => ({ run: () => (isQuestion(q) ? askQuestion(q) : app.go('/search?q=' + encodeURIComponent(q))), el: [icon(isQuestion(q) ? 'sparkles' : 'search'), h('span.pal-title', isQuestion(q) ? 'Ask: ' + q : 'All results for “' + q.trim() + '”')] });
async function hits(q) {
  if (isQuestion(q)) return [allOf(q)];
  const d = await api.get('/search?q=' + encodeURIComponent(q) + '&limit=' + HITS);
  return [allOf(q), ...(d.hits || []).map(x => {
    const t = h('span.pal-title', snippet(x.post));
    markTerms(t, d.terms);
    return { group: d.note || 'Messages', run: () => openPost(x.post), split: () => splitPost(x.post), el: [h('span.pal-key', '@' + x.post.user), t, h('span.pal-sub', x.path + ' · ' + shortTime(x.post.create_at))] };
  })];
}
const isQuestion = q => store.settings.ask && q.trim().endsWith('?');

// openPalette opens it in a mode. With onPick it only asks for a conversation, and gives that its panel.
export function openPalette(mode = 'goto', text = '', { onPick = null } = {}) {
  let rows = [], sel = 0, turn = 0, timer = 0;
  const badge = h('button.pal-mode', { type: 'button', tabindex: -1, title: 'Another mode (tab)', onclick: () => cycle(1) });
  const input = h('input.pal-input', { type: 'text', value: text, autofocus: true, spellcheck: false, autocomplete: 'off', 'aria-label': 'Command palette', oninput: () => { sigils(); sel = 0; fill(); } });
  const tabs = h('div.pal-tabs'), spin = h('span.pal-spin', { hidden: true }), list = h('div.pal-list', { role: 'listbox' });
  const foot = onPick ? h('div.pal-foot', h('kbd', '⏎'), ' open it beside this') : h('div.pal-foot', h('kbd', '⏎'), ' open  ', h('kbd', kbd('mod+Enter')), ' in split  ', h('kbd', 'tab'), ' next mode  ', h('kbd', '>'), ' commands  ', h('kbd', '/'), ' search', store.settings.ask && [' · end with ', h('kbd', '?'), ' to ask']);
  const m = app.ui.modal(h('div.pal', h('div.pal-head', badge, input, spin), tabs, list, foot), { className: 'palette-modal' });
  const opt = { input: true, hidden: true };
  m.scope.act('input_down', () => move(1), opt).act('input_up', () => move(-1), opt).bind('Enter', () => take(sel), '', opt).bind('mod+Enter', () => take(sel, true), '', opt).bind('Tab', () => cycle(1), '', opt).bind('shift+Tab', () => cycle(-1), '', opt);
  input.addEventListener('keydown', e => { if (e.key === 'Backspace' && !input.value && mode !== 'goto') { e.preventDefault(); setMode('goto'); } });

  // ">" and "/" typed first pick the mode, as in the terminal app and in Mattermost.
  function sigils() {
    const to = { '>': 'command', '/': 'search' }[input.value[0]];
    if (to && mode === 'goto' && !onPick) { input.value = input.value.slice(1); setMode(to); }
  }
  function setMode(next) { mode = next; sel = 0; rows = []; head(); fill(); }
  function cycle(d) { if (onPick) return; const i = MODES.findIndex(([id]) => id === mode); setMode(MODES[(i + d + MODES.length) % MODES.length][0]); input.focus(); }
  function head() {
    const [, name, hint] = MODES.find(([id]) => id === mode);
    badge.textContent = onPick ? 'Beside it' : name;
    input.placeholder = hint;
    if (!onPick) tabs.replaceChildren(...MODES.map(([id, label]) => h('button.pal-tab' + (id === mode ? '.on' : ''), { type: 'button', tabindex: -1, onclick: () => { setMode(id); input.focus(); } }, label)));
  }
  async function fill() {
    const q = input.value, mine = ++turn;
    clearTimeout(timer);
    spin.hidden = true;
    if (mode === 'command') { show(commandRows(q.trim())); return; }
    if (mode === 'goto') {
      const found = places(q.trim());
      show(found);
      timer = setTimeout(async () => { const more = await strangers(q.trim()).catch(() => []); if (mine === turn && more.length) show([...found, ...more]); }, WAIT_MS);
      return;
    }
    if (!q.trim()) { show([], 'Type words, or in: from: before: after: to narrow it down'); return; }
    show([allOf(q), ...rows.slice(1)]); // enter is for these words now, under it is what was found so far
    timer = setTimeout(async () => {
      spin.hidden = false;
      try { const r = await hits(q); if (mine === turn) show(r); } catch (e) { if (mine === turn) show([], e.message); }
      if (mine === turn) spin.hidden = true;
    }, WAIT_MS);
  }
  function show(next, empty = 'Nothing matches') {
    rows = next;
    sel = Math.min(sel, Math.max(0, rows.length - 1));
    const nodes = [];
    let group = '';
    rows.forEach((r, i) => {
      if (r.group && r.group !== group) nodes.push(h('div.pal-hdr', r.group));
      group = r.group || group;
      nodes.push(h('div.pal-row' + (i === sel ? '.sel' : ''), { role: 'option', onclick: e => take(i, e.ctrlKey || e.metaKey), onpointermove: () => { if (sel !== i) { sel = i; mark(false); } } }, r.el));
    });
    list.replaceChildren(...(nodes.length ? nodes : [h('div.pal-msg', empty)]));
    mark(true);
  }
  function mark(scroll) {
    const on = list.querySelectorAll('.pal-row')[sel], was = list.querySelector('.pal-row.sel');
    if (was && was !== on) was.classList.remove('sel');
    if (on) on.classList.add('sel');
    if (!scroll) return;
    if (sel === 0) list.scrollTop = 0; else if (on) on.scrollIntoView({ block: 'nearest' }); // the top needs no measuring
  }
  function move(d) { if (rows.length) { sel = (sel + d + rows.length) % rows.length; mark(true); } }
  function take(i, isSplit = false) {
    const r = rows[i], go = !r ? null : onPick ? async () => onPick(await r.panel()) : !isSplit ? r.run : r.panel ? async () => split(await r.panel()) : r.split || r.run;
    if (!go) return;
    m.close();
    Promise.resolve().then(go).catch(app.ui.errToast);
  }
  head();
  sigils();
  fill();
  input.setSelectionRange(input.value.length, input.value.length);
}
