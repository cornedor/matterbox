// Reviewing a merge request: the changed files at the left, their lines with the notes between them at the right.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { avatar } from './lib/badge.js';
import { keys } from './lib/keys.js';
import { ago, full, plural } from './lib/fmt.js';
import api from './lib/api.js';
import { app, outsideSide } from './ctx.js';
import { content } from './content.js';

const MARK = { '+': 'add', '-': 'del', '@': 'hunk', '\\': 'note' };

export function mountDiff({ forge, number, repo }, host, bar) {
  const base = '/forge/' + forge + '/' + number, q = '?repo=' + encodeURIComponent(repo), name = repo + '!' + number;
  const tree = h('nav.df-tree', { 'aria-label': 'Files', tabindex: -1 }), pane = h('div.df-pane', { tabindex: -1 }), box = h('div.diff', tree, pane), k = keys.scope('diff', { when: outsideSide });
  const folded = new Set(), opened = new Set();
  let d = null, rows = [], at = -1, isGone = false;
  host.replaceChildren(box);
  pane.append(h('div.empty', 'Loading the changes…'));

  async function load() {
    try { d = await api.get(base + '/diff' + q); } catch (e) { pane.replaceChildren(h('div.empty', e.message)); return; }
    if (isGone) return; // the header is another view's by now
    for (const f of d.files) if (f.generated && !opened.has(f.path)) folded.add(f.path);
    paint();
  }
  const threadsAt = (f, l) => d.threads.filter(t => t.inline && t.path === f.path && ((l.n && t.new_line === l.n && l.k !== '-') || (l.o && !t.new_line && t.old_line === l.o && l.k !== '+')));

  function paint() {
    const top = pane.scrollTop, keep = rows[at] && rows[at].id;
    rows = [];
    tree.replaceChildren(...fileTree());
    const general = d.threads.filter(t => !t.inline), open = d.threads.filter(t => !t.resolved && t.notes.length).length;
    pane.replaceChildren(...(d.truncated ? [h('div.df-warn', icon('triangle-alert'), 'This change is too large to show in full.')] : []), ...d.files.map(fileBlock),
      h('section.df-general', h('h3', 'Discussion'), general.map(threadBox), h('button.btn', { type: 'button', onclick: () => note(null) }, icon('message-square'), 'Comment on the merge request')));
    pane.scrollTop = top;
    at = keep ? rows.findIndex(r => r.id === keep) : rows.length ? 0 : -1;
    mark(false);
    const add = d.files.reduce((n, f) => n + f.added, 0), del = d.files.reduce((n, f) => n + f.removed, 0);
    bar.replaceChildren(h('button.btn.ghost', { type: 'button', onclick: () => history.back() }, icon('arrow-left'), 'Back'), h('div.vb-title', name), h('span.dim', plural(d.files.length, 'file')), h('span.plus', '+' + add), h('span.minus', '−' + del),
      open > 0 ? h('span.chip', plural(open, 'open thread')) : '', h('span.spacer'), h('button.btn.ghost', { type: 'button', onclick: load }, icon('refresh-cw'), 'Refresh'), h('button.btn', { type: 'button', onclick: details }, icon('git-pull-request'), 'Details'));
  }
  const details = () => app.openRef({ kind: 'forge', forge: Number(forge), number: Number(number), repo, item: 'pull', label: name });
  function fileTree() {
    const out = [];
    let dir = null;
    for (const f of d.files) {
      const i = f.path.lastIndexOf('/'), folder = f.path.slice(0, i + 1);
      if (folder !== dir) { out.push(h('div.df-dir', icon('folder'), folder || './')); dir = folder; }
      const open = d.threads.filter(t => t.path === f.path && !t.resolved).length;
      out.push(h('button.df-file', { type: 'button', dataset: { path: f.path }, title: f.path, onclick: () => goFile(f.path) }, h('span.df-kind.' + (f.new ? 'add' : f.deleted ? 'del' : 'mod'), f.new ? 'A' : f.deleted ? 'D' : f.renamed ? 'R' : 'M'), h('span.file-name', f.path.slice(i + 1)), open > 0 && h('span.nav-badge', String(open)), h('span.plus', '+' + f.added), h('span.minus', '−' + f.removed)));
    }
    return out;
  }
  function fileBlock(f) {
    const isFolded = folded.has(f.path), head = h('header.df-head', { onclick: () => fold(f.path) }, icon(isFolded ? 'chevron-right' : 'chevron-down'), h('b', f.renamed ? f.old_path + ' → ' + f.path : f.path), f.generated && h('span.chip', 'generated'), h('span.spacer'), h('span.plus', '+' + f.added), h('span.minus', '−' + f.removed));
    rows.push({ id: f.path, el: head, file: f });
    const block = h('section.df-block', { dataset: { path: f.path } }, head);
    if (isFolded) return block;
    if (f.binary || !f.lines || !f.lines.length) { block.append(h('div.df-none', f.binary ? 'A binary file' : 'No lines changed')); return block; }
    const lines = h('div.df-lines');
    f.lines.forEach((l, i) => {
      const el = h('div.df-line.' + (MARK[l.k] || 'same'), h('span.df-no', l.o || ''), h('span.df-no', l.n || ''), h('span.df-sign', l.k === '+' || l.k === '-' ? l.k : ''), codeCell(l));
      const r = { id: f.path + ':' + i, el, file: f, line: l };
      rows.push(r);
      if (l.o || l.n) el.append(h('button.df-add', { type: 'button', tabindex: -1, title: 'Comment on this line (c)', onclick: e => { e.stopPropagation(); note(r); } }, icon('plus')));
      el.onclick = () => { at = rows.indexOf(r); mark(false); };
      lines.append(el);
      for (const t of l.k === '@' ? [] : threadsAt(f, l)) { const b = threadBox(t); rows.push({ id: t.id, el: b, thread: t, file: f, line: l }); lines.append(b); }
    });
    block.append(lines);
    return block;
  }
  function codeCell(l) { const el = h('code.chroma'); if (l.k === '@') el.textContent = l.h; else el.innerHTML = l.h || ' '; return el; }
  function threadBox(t) {
    const isClosed = t.resolved && !opened.has(t.id);
    const el = h('div.df-thread' + (t.resolved ? '.resolved' : ''),
      isClosed ? h('button.btn.link', { type: 'button', onclick: () => { opened.add(t.id); paint(); } }, icon('circle-check'), 'Resolved · ' + plural(t.notes.length, 'note') + ' by ' + [...new Set(t.notes.map(n => n.author))].join(', '))
        : [t.notes.map(n => h('article.comment', h('header', avatar(n.author, '', 20), h('b', n.author), h('time', { title: full(n.at) }, ago(n.at))), content(n.html))),
          h('div.row', h('button.btn', { type: 'button', onclick: () => note({ thread: t }) }, icon('reply'), 'Reply'), h('button.btn', { type: 'button', onclick: () => resolve(t) }, icon(t.resolved ? 'message-circle' : 'check'), t.resolved ? 'Open again' : 'Resolve'))]);
    return el;
  }

  // ---- moving
  function mark(scroll) {
    for (const r of rows) r.el.classList.remove('sel');
    const r = rows[at];
    if (!r) return;
    r.el.classList.add('sel');
    if (scroll) r.el.scrollIntoView({ block: 'nearest' });
    for (const b of tree.querySelectorAll('.df-file')) b.classList.toggle('sel', b.dataset.path === r.file.path);
  }
  const move = n => { at = Math.max(0, Math.min(rows.length - 1, at + n)); mark(true); };
  function goFile(path) { at = rows.findIndex(r => r.id === path); mark(false); if (rows[at]) rows[at].el.parentNode.scrollIntoView({ block: 'start' }); }
  function nextFile(n) { if (!d) return; const i = d.files.findIndex(f => rows[at] && f.path === rows[at].file.path), f = d.files[Math.max(0, Math.min(d.files.length - 1, i + n))]; if (f) goFile(f.path); }
  function nextThread(n) { for (let i = at + n; i >= 0 && i < rows.length; i += n) if (rows[i].thread && !rows[i].thread.resolved) { at = i; mark(true); return; } app.ui.toast('No more open threads'); }
  function fold(path) { if (folded.has(path)) { folded.delete(path); opened.add(path); } else folded.add(path); paint(); at = rows.findIndex(r => r.id === path); mark(true); }
  function foldAll() { if (!d) return; const isAny = d.files.some(f => !folded.has(f.path)); for (const f of d.files) { if (isAny) folded.add(f.path); else { folded.delete(f.path); opened.add(f.path); } } paint(); }

  // ---- notes
  async function note(r) {
    if (!d) return;
    const line = r && r.line, t = r && r.thread;
    const title = t ? 'Reply to ' + t.notes[0].author : line ? r.file.path + ':' + (line.n || line.o) : 'Comment on ' + name;
    const place = line && !t ? { path: r.file.path, old_path: r.file.old_path, old_line: line.k === '+' ? 0 : line.o || 0, new_line: line.k === '-' ? 0 : line.n || 0 } : {};
    const submit = async body => { if (body.trim()) await api.post(base + '/notes' + q, { body, refs: d.refs, reply_to: t ? t.id : '', ...place }); };
    const body = await app.ui.prompt({ title, multiline: true, placeholder: 'Markdown works', ok: 'Comment', submit });
    if (!body || !body.trim()) return;
    app.ui.toast('Comment added', { kind: 'ok' });
    await load();
  }
  async function resolve(t) {
    try { await api.post(base + '/threads/' + t.id + '/resolve' + q, { on: !t.resolved }); app.ui.toast(t.resolved ? 'Opened again' : 'Resolved', { kind: 'ok' }); await load(); } catch (e) { app.ui.errToast(e); }
  }

  const o = { group: 'Review', when: () => !app.panel.hasFocus() }, on = fn => () => rows[at] && fn(rows[at]);
  k.act('down', () => move(1), o).act('up', () => move(-1), o).act('page_down', () => move(20), o).act('page_up', () => move(-20), o).act('top', () => { at = 0; mark(true); }, o).act('bottom', () => move(rows.length), o);
  k.bind(['J', ']'], () => nextFile(1), 'next file', { ...o, bar: 'file' }).bind(['K', '['], () => nextFile(-1), 'previous file', { ...o, bar: 'file' });
  k.act('next_match', () => nextThread(1), { ...o, desc: 'next open thread', bar: 'thread' }).act('prev_match', () => nextThread(-1), { ...o, desc: 'previous open thread' });
  k.bind('c', () => { const r = rows[at]; note(r && (r.line || r.thread) ? r : null); }, 'comment on this line', { ...o, bar: 'comment' }).bind('C', () => note(null), 'comment on the merge request', o).bind('R', on(r => r.thread && resolve(r.thread)), 'resolve or open the thread', { ...o, bar: 'resolve' });
  k.bind('z', on(r => fold(r.file.path)), 'fold this file', { ...o, bar: 'fold' }).bind('Z', foldAll, 'fold all files', o).bind('t', () => box.classList.toggle('no-tree'), 'show or hide the files', o);
  k.bind(['Escape', 'q'], () => history.back(), 'back', { ...o, hidden: true });
  bar.replaceChildren(h('div.vb-title', name));
  load();
  return { title: 'Review ' + name, focus: () => pane.focus(), dispose: () => { isGone = true; k.dispose(); } };
}
