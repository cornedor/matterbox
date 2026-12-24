// The panels for what messages point at: a Jira issue, and a merge or pull request of GitLab or GitHub.
import { h } from './lib/dom.js';
import { icon } from './lib/icons.js';
import { avatar } from './lib/badge.js';
import { keys, kbd, keyHint } from './lib/keys.js';
import { ago, duration, full } from './lib/fmt.js';
import api from './lib/api.js';
import { app } from './ctx.js';
import { content } from './content.js';
import { jiraDocs } from './lib/adf.js';
import { refPanel as asPanel } from './stage.js';
import { keyOf } from './layouts.js';
import { changeIcon, lookup, refPath, statusPill } from './refchip.js';

const CI_ICONS = { success: 'circle-check', passed: 'circle-check', failed: 'circle-x', failure: 'circle-x', running: 'loader-circle', pending: 'circle-dot', canceled: 'circle-minus', cancelled: 'circle-minus', skipped: 'circle-minus', warning: 'circle-alert' };
const CI_TONES = { success: 'ok', passed: 'ok', failed: 'err', failure: 'err', running: 'info', warning: 'warn' };
const ciIcon = s => h('span.ci.' + (CI_TONES[s] || 'dim') + (s === 'running' ? '.spin' : ''), { title: s }, icon(CI_ICONS[s] || 'circle'));
const link = url => h('a.btn.ghost.sq', { href: url, target: '_blank', rel: 'noopener noreferrer', title: 'Open in the browser' }, icon('external-link'));
const comment = (c, body, reply) => h('article.comment', h('header', avatar(c.author, '', 22), h('b', c.author), h('time', { title: full(c.at) }, ago(c.at)), h('span.spacer'), reply && h('button.btn.ghost.sq', { type: 'button', title: 'Reply', onclick: () => reply(c) }, icon('reply'))), body);
const row = (label, key, value, run) => [h('dt', label), h('dd', run ? h('button.edit', { type: 'button', onclick: run, title: key ? 'Change (' + kbd(keys.first(key)) + ')' : 'Change' }, value, icon('chevron-down')) : value)];

// refPanel is what both share: loading, redrawing after a change, the refresh button.
function refPanel(ref, scope, hasFocus, draw) {
  const el = h('div.pn-body', { tabindex: -1 }, h('div.empty', 'Loading…')), openLink = h('span');
  const st = { data: null, el };
  st.paint = () => { openLink.replaceChildren(link(st.data.url)); el.replaceChildren(...[].concat(draw(st.data)).filter(Boolean)); };
  st.load = async fresh => {
    try { st.data = await lookup(ref, fresh); if (el.isConnected) st.paint(); } catch (e) { el.replaceChildren(h('div.empty', e.message)); }
  };
  // change runs a write and shows what the server says after it.
  st.change = async (fn, done) => {
    try { const d = await fn(); if (d && d.url) { st.data = d; st.paint(); } else await st.load(true); app.ui.toast(done, { kind: 'ok' }); } catch (e) { app.ui.errToast(e); }
  };
  st.load(false);
  scope.act('refresh', () => st.load(true), { group: 'Reference', when: hasFocus, hidden: true });
  st.actions = [openLink, h('button.btn.ghost.sq', { type: 'button', title: 'Refresh', onclick: () => st.load(true) }, icon('refresh-cw'))];
  return st;
}

// ---- Jira
function jira({ key, scope, hasFocus }) {
  const ref = { kind: 'jira', key }, base = '/jira/' + key;
  let options = null;
  const docs = jiraDocs();
  const st = refPanel(ref, scope, hasFocus, d => (docs.clear(), [
    h('h2.ref-title', d.summary),
    h('dl.facts.ref-facts', row('Status', 'jira_status', statusPill(d.status), status), row('Priority', 'jira_priority', d.priority || 'None', priority), row('Assignee', 'jira_assignee', d.assignee ? h('span.row', avatar(d.assignee, '', 20), d.assignee) : 'Nobody', assignee), row('Points', 'jira_points', d.points || '–', points),
      row('Type', '', d.type), row('Reporter', '', d.reporter), d.labels && d.labels.length > 0 && row('Labels', '', d.labels.map(l => h('span.chip', l))), row('Updated', '', h('span', { title: full(d.updated) }, ago(d.updated)))),
    d.description && h('section.pn-sec', h('h3', 'Description'), docs.draw(d.description, d)),
    h('section.pn-sec', h('h3', 'Comments' + (d.comment_total ? ' (' + d.comment_total + ')' : '')), (d.comments || []).map(c => comment(c, docs.draw(c.doc, d), write)), h('button.btn', { type: 'button', onclick: () => write() }, icon('message-square'), 'Comment', keyHint(keys.first('jira_comment')))),
  ]));
  const choices = async () => { if (!options) options = await api.get(base + '/options'); return options; };
  const update = (body, done) => st.change(() => api.put(base, body), done);
  async function status() {
    const t = await app.ui.pick({ title: key + ': status', items: choices().then(o => o.transitions), label: x => x.name });
    if (t) { options = null; await update({ transition: t.id }, key + ' is now ' + t.name); }
  }
  async function priority() { const p = await app.ui.pick({ title: key + ': priority', items: choices().then(o => o.priorities), label: x => x.name }); if (p) await update({ priority: p.id }, 'Priority: ' + p.name); }
  async function assignee() {
    const users = q => api.get(base + '/users?q=' + encodeURIComponent(q)).then(l => [{ id: '', name: 'Nobody' }, ...l]);
    const u = await app.ui.pick({ title: key + ': assignee', items: users(''), label: x => x.name, search: users });
    if (u) await update({ assignee: u.id }, u.id ? 'Assigned to ' + u.name : 'Nobody is assigned');
  }
  async function points() {
    const v = await app.ui.prompt({ title: key + ': story points', value: st.data.points || '', placeholder: 'Empty clears them', ok: 'Set' });
    if (v !== null) await update({ points: v.trim() }, v.trim() ? v.trim() + ' points' : 'Points cleared');
  }
  async function write(to) {
    let d = null;
    const submit = async text => { if (text.trim()) d = await api.post(base + '/comments', { text, ...(to ? { mention: { id: to.author_id, name: to.author } } : {}) }); };
    const text = await app.ui.prompt({ title: to ? 'Reply to ' + to.author : 'Comment on ' + key, multiline: true, ok: 'Comment', submit });
    if (text && text.trim()) await st.change(async () => d, 'Comment added');
  }
  const lastComment = () => { const l = (st.data && st.data.comments) || []; if (l.length) write(l[l.length - 1]); else app.ui.toast('No comments to reply to'); };
  const o = { group: 'Jira', when: () => hasFocus() && !!st.data }, run = fn => () => fn().catch(app.ui.errToast);
  scope.act('jira_status', run(status), { ...o, bar: 'status' }).act('jira_priority', run(priority), { ...o, bar: 'priority' }).act('jira_points', run(points), o).act('jira_assignee', run(assignee), { ...o, bar: 'assignee' });
  scope.act('jira_comment', () => write(), { ...o, bar: 'comment' }).act('jira_reply', lastComment, o).act('open_attachment', () => app.openURL(st.data.url), { ...o, desc: 'open in Jira' });
  return { title: h('span.row', icon('ticket'), key), el: st.el, actions: st.actions, keep: () => asPanel(ref), focus: () => st.el.focus(), dispose: docs.clear };
}

// ---- merge and pull requests
const people = list => (list && list.length ? h('span.row.wrap', list.map(n => h('span.row', avatar(n, '', 20), n))) : 'Nobody');
const isBad = s => s === 'failed' || s === 'failure';
function change({ ref, scope, hasFocus }) {
  const base = refPath(ref).split('?')[0], q = '?repo=' + encodeURIComponent(ref.repo);
  let areAllShown = false;
  const st = refPanel(ref, scope, hasFocus, d => [
    h('h2.ref-title', d.title),
    h('div.ref-state', h('span.pill.st-' + d.state, changeIcon(d), d.draft ? 'draft' : d.state), d.source && h('span.branches', h('code', d.source), '→', h('code', d.target))),
    !d.issue && d.state === 'opened' && h('div.row.wrap.ref-acts',
      h('button.btn', { type: 'button', onclick: approve }, icon('check'), 'Approve', keyHint(keys.first('ref_approve'))), d.methods && d.methods.length > 0 && h('button.btn' + (d.mergeable ? '.primary' : ''), { type: 'button', disabled: !d.mergeable, title: d.merge_status, onclick: merge }, icon('git-merge'), 'Merge', keyHint(keys.first('ref_merge')))),
    d.reviewable && h('button.btn', { type: 'button', onclick: diff }, icon('file-text'), 'Review the changes', d.changes && h('span.dim', d.changes + (d.changes === '1' ? ' file' : ' files')), keyHint(keys.first('ref_diff'))),
    h('dl.facts.ref-facts', d.merge_status && !d.issue && row('Merge', '', h('span' + (d.conflicts ? '.err' : ''), d.conflicts ? 'Has conflicts' : d.merge_status)), d.approvals && row('Approvals', '', approvalText(d.approvals)), row('Author', '', people([d.author])), row('Assignees', '', people(d.assignees)), !d.issue && row('Reviewers', '', people(d.reviewers)),
      d.labels && d.labels.length > 0 && row('Labels', '', d.labels.map(l => h('span.chip', l))), row('Updated', '', h('span', { title: full(d.updated) }, ago(d.updated)))),
    d.checks && checks(d.checks),
    d.description && h('section.pn-sec', h('h3', 'Description'), content(d.description)),
  ]);
  function approvalText(a) {
    const by = (a.by || []).length ? ' by ' + a.by.join(', ') : '';
    const left = a.left > 0 ? a.left + ' more needed' + by : a.approved ? 'Approved' + by : 'None yet';
    return h('span', left, a.changes_requested && a.changes_requested.length > 0 && h('span.err', ' · changes asked by ' + a.changes_requested.join(', ')));
  }
  function checks(c) {
    const groups = areAllShown ? c.groups : (c.groups || []).filter(g => isBad(g.status) || g.status === 'running');
    return h('section.pn-sec', h('h3', ciIcon(c.status), ' ', c.heading || 'Checks', ' ', h('a', { href: c.url, target: '_blank', rel: 'noopener noreferrer' }, c.label), c.duration > 0 && h('span.dim', ' ' + duration(c.duration))),
      (groups || []).map(g => h('div.ci-group', h('b', ciIcon(g.status), g.name), h('div.ci-jobs', (g.jobs || []).filter(j => areAllShown || j.status !== 'success').map(j => h('span', ciIcon(j.status), j.name))))),
      c.groups && c.groups.length > 0 && h('button.btn.link', { type: 'button', onclick: jobs }, areAllShown ? 'Fewer checks' : 'All checks'));
  }
  function jobs() { areAllShown = !areAllShown; st.paint(); }
  async function approve() {
    if (!await app.ui.confirm({ title: 'Approve ' + ref.label + '?', text: st.data.title, ok: 'Approve' })) return;
    await st.change(() => api.post(base + '/approve' + q), ref.label + ' approved');
  }
  async function merge() {
    const m = st.data.methods.length === 1 ? st.data.methods[0] : await app.ui.pick({ title: 'Merge ' + ref.label, items: st.data.methods, label: x => x.label });
    if (!m || !await app.ui.confirm({ title: m.label + ' ' + ref.label + '?', text: st.data.title + ' → ' + st.data.target, ok: m.label })) return;
    await st.change(() => api.post(base + '/merge' + q, { method: m.id }), ref.label + ' merged');
  }
  const diff = () => app.go('/diff/' + (ref.forge || 0) + '/' + ref.number + q);
  const o = { group: 'Merge request', when: () => hasFocus() && !!st.data }, isOpen = () => o.when() && st.data.state === 'opened' && !st.data.issue;
  scope.act('ref_approve', () => approve(), { ...o, when: isOpen, bar: 'approve' }).act('ref_merge', () => merge(), { ...o, when: () => isOpen() && st.data.mergeable, bar: 'merge' });
  scope.act('ref_jobs', jobs, { ...o, bar: 'checks' }).act('ref_diff', diff, { ...o, when: () => o.when() && st.data.reviewable, bar: 'diff' }).act('open_attachment', () => app.openURL(st.data.url), { ...o, desc: 'open in the browser' });
  return { title: h('span.row', icon('git-pull-request'), ref.label), el: st.el, actions: st.actions, keep: () => asPanel(ref), focus: () => st.el.focus() };
}

export function registerRefs() {
  app.panel.register('jira', jira);
  app.panel.register('change', change);
  app.openRef = r => {
    const p = asPanel(r);
    if (app.stage && app.stage.has(keyOf(p))) { app.stage.reveal(keyOf(p)); return; }
    app.panel.open(r.kind === 'jira' ? 'jira' : 'change', r.kind === 'jira' ? { key: r.key } : { ref: r }, { stack: app.panel.hasFocus() });
  };
}
