// Search over every message, and asking the model a question about them. A query that ends in ? is a question.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { keys } from './lib/keys.js';
import { plural } from './lib/fmt.js';
import api from './lib/api.js';
import { store } from './store.js';
import { app, outsideSide } from './ctx.js';
import { openPost } from './channels.js';
import { content, copyText } from './content.js';
import { cursorList, bindList, followRows, hitRow } from './view_lists.js';
import { bindActions } from './actions.js';

const PAGE = 40;
export const MODIFIERS = [['in:', 'a channel, or @person'], ['from:', 'who wrote it'], ['team:', 'a team'], ['before:', 'a date, 2026-01-31'], ['after:', 'a date'], ['on:', 'a day'], ['"exact words"', ''], ['-word', 'without it']];

// markTerms lights the found words up.
export function markTerms(root, terms) {
  const list = (terms || []).map(t => t.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).filter(t => t.length > 1);
  if (!list.length) return;
  const re = new RegExp('(' + list.join('|') + ')', 'gi'), walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT), nodes = [];
  while (walk.nextNode()) nodes.push(walk.currentNode);
  for (const n of nodes) {
    const parts = n.data.split(re);
    if (parts.length > 1) n.replaceWith(...parts.map((p, i) => (i % 2 ? h('mark.hitmark', p) : p)));
  }
}

function searchBox(value, placeholder, run) {
  const input = h('input.input', { type: 'search', value, placeholder, 'aria-label': placeholder, spellcheck: false, autocomplete: 'off' });
  const el = h('form.searchbox', { onsubmit: e => { e.preventDefault(); run(input.value.trim()); } }, icon('search'), input);
  return { el, input };
}

export function mountSearch({ q }, host, bar) {
  const k = keys.scope('search', { when: outsideSide }), box = h('div.page', { tabindex: -1 }), cur = cursorList(host), open = r => openPost(r.post).catch(app.ui.errToast);
  const live = followRows();
  let limit = PAGE, isGone = false;
  const go = v => { if (store.settings.ask && v.endsWith('?')) askQuestion(v); else app.go('/search?q=' + encodeURIComponent(v), { isFresh: v === q }); };
  const { el, input } = searchBox(q, 'Search every message', go);
  host.replaceChildren(box);
  bar.replaceChildren(el);

  const addWord = w => { input.value = (input.value.trimEnd() + ' ' + w).trimStart(); input.focus(); };
  const tips = () => h('div.tips', h('h2', 'Search'), h('p', 'Every message matterbox has seen, also when you are offline.'),
    h('div.tip-list', MODIFIERS.map(([m, what]) => h('button.tip', { type: 'button', onclick: () => addWord(m) }, h('code', m), h('span.dim', what)))),
    store.settings.semantic && h('p', 'Start with ', h('code', '~'), ' to search by meaning instead of words.'),
    store.settings.ask && h('p', 'End with ', h('code', '?'), ' to have the model look for the answer.'));
  async function run() {
    if (!q) { box.replaceChildren(tips()); return; }
    if (limit === PAGE) box.replaceChildren(h('div.empty', 'Searching…'));
    let d;
    try { d = await api.get('/search?q=' + encodeURIComponent(q) + '&limit=' + limit); } catch (e) { box.replaceChildren(h('div.empty', e.message)); return; }
    if (isGone) return;
    const rows = (d.hits || []).map(x => hitRow(x, open, el => { for (const b of el.querySelectorAll('.msg-body')) markTerms(b, d.terms); }));
    live.set(rows);
    box.replaceChildren(h('div.found.dim', d.note || (rows.length ? plural(rows.length, 'message') + (d.more ? ', and more' : '') + (d.mode === 'semantic' ? ' by meaning' : '') : 'Nothing found')), ...rows.map(r => r.el),
      ...(d.more ? [h('button.btn.more', { type: 'button', onclick: () => { limit += PAGE; run(); } }, 'Show more')] : []),
      ...(!rows.length ? [tips()] : []));
    cur.set(rows, (a, b) => a.post.id === b.post.id);
  }
  bindList(k, cur, open, 'Search');
  k.act('next_match', () => cur.move(1), { group: 'Search', bar: 'next' }).act('prev_match', () => cur.move(-1), { group: 'Search', bar: 'previous' }).act('compose', () => input.focus(), { group: 'Search', desc: 'change the search' });
  k.bind('Escape', () => box.focus(), '', { input: true, hidden: true, when: () => document.activeElement === input });
  bindActions(k, () => cur.row && cur.row.post, { skip: ['open_thread'], bar: false, element: () => cur.row && cur.row.el });
  box.onclick = e => cur.pick(e.target);
  run();
  return { title: q ? 'Search: ' + q : 'Search', focus: () => (q ? box : input).focus(), post: () => cur.row && cur.row.post, dispose() { isGone = true; live.dispose(); k.dispose(); } };
}

// askQuestion opens the page and asks. A question that only stands in the address waits for a press:
// coming back shouldn't ask again, and a link in a message can hold any question.
let wanted = '';
export function askQuestion(q) { wanted = q; app.go('/ask?q=' + encodeURIComponent(q), { isFresh: true }); }

export function mountAsk({ q }, host, bar) {
  const box = h('div.page.ask', { tabindex: -1 }), k = keys.scope('ask', { when: outsideSide }), cur = cursorList(host), open = r => openPost(r.post).catch(app.ui.errToast);
  const live = followRows();
  let stop = null, follow = '';
  bar.replaceChildren(h('div.vb-title', 'Ask'), h('span.dim', 'The model searches your messages for the answer.'));
  const input = h('input.input', { type: 'text', placeholder: 'What did we decide about…', 'aria-label': 'Your question', autocomplete: 'off' });
  const send = h('button.btn.primary', { type: 'submit' }, icon('sparkles'), 'Ask');
  const asker = h('form.searchbox.ask-form', { onsubmit: e => { e.preventDefault(); if (stop) stop.abort(); else if (input.value.trim()) ask(input.value.trim()); } }, icon('sparkles'), input, send);
  const turns = h('div.turns');
  host.replaceChildren(box);
  box.append(turns, asker);

  function running(on) { send.replaceChildren(icon(on ? 'x' : 'sparkles'), on ? 'Stop' : follow ? 'Ask on' : 'Ask'); }
  async function ask(question) {
    const steps = h('ol.ai-steps'), state = h('div.ai-state', icon('sparkles'), h('span', 'Looking…')), out = h('div.ai-out'), hits = h('div.ai-hits');
    turns.append(h('section.turn', h('h2', question), state, steps, out, hits));
    input.value = '';
    stop = new AbortController();
    running(true);
    turns.lastChild.scrollIntoView({ block: 'start' });
    try {
      await api.stream('/ask', { question, follow }, m => {
        if (m.error) throw new Error(m.error);
        if (m.step) steps.append(h('li', h('b', m.step), m.result && h('span.dim', ' ' + m.result)));
        if (!m.answer) return;
        follow = m.follow || '';
        state.classList.add('done');
        state.replaceChildren(icon(m.tentative ? 'circle-question-mark' : 'circle-check'), h('span', m.tentative ? 'Not certain: the evidence is thin' : 'Answer'), h('button.btn.ghost.sq', { type: 'button', title: 'Copy the answer', onclick: () => copyText(m.text, 'Answer copied') }, icon('copy')));
        out.replaceChildren(content(m.answer));
        const rows = (m.hits || []).map(x => hitRow(x, open));
        if (rows.length) hits.replaceChildren(h('h3', 'It rests on'), ...rows.map(r => r.el));
        live.set(rows);
        cur.set(rows);
      }, stop.signal);
    } catch (e) { state.classList.add('err'); state.lastChild.textContent = e.name === 'AbortError' ? 'Stopped' : e.message; }
    stop = null;
    running(false);
    input.placeholder = 'Ask on…';
    input.focus();
  }
  bindList(k, cur, open, 'Ask');
  k.act('compose', () => input.focus(), { group: 'Ask' });
  bindActions(k, () => cur.row && cur.row.post, { skip: ['open_thread'], bar: false, element: () => cur.row && cur.row.el });
  if (q && q === wanted) ask(q); else input.value = q || '';
  wanted = '';
  return { title: 'Ask', focus: () => input.focus(), post: () => cur.row && cur.row.post, dispose() { if (stop) stop.abort(); live.dispose(); k.dispose(); } };
}
