// The rules of `matterbox listen`: what it does with a message while you do something else. A list, in the order they are
// tried, and an editor that tells in words what a rule does and what it would have done with the messages there are.
import { h } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import api from '../lib/api.js';
import bus from '../lib/bus.js';
import { ctxMenu } from '../lib/ctxmenu.js';
import { ago, dateTime, plural } from '../lib/fmt.js';
import { store } from '../store.js';
import { app } from '../ctx.js';
import { config } from './config.js';
import { daemonCard } from './config_pages.js';
import { keepFocus, segments, toggle } from './rows.js';
import { ACTIONS, EVENTS, LIMITS, NOTIFY, TEMPLATES, action, arr, condition, conditionsFor, dayPicker, describe, edit, emojiName, eventsOf, isTimed, length, readCron, writeCron } from './rule_parts.js';

const HOME = '/settings/rules', SOON = 350;
let view = null; // the rules as the server has them: {rules, was, state, daemon, remote, telegram}
const drafts = new Map(); // edits that aren't saved, by the rule they are of as it is saved, or 'new'
// textOf is what a rule says, whatever the order it says it in.
const textOf = x => JSON.stringify(x, (_, v) => (v && typeof v === 'object' && !Array.isArray(v) ? Object.fromEntries(Object.entries(v).sort(([a], [b]) => (a < b ? -1 : 1))) : v));
const draftKey = rule => (rule ? textOf(rule) : 'new');
const clone = x => JSON.parse(JSON.stringify(x));
const nameOf = (r, i) => r.name || 'rule ' + (i + 1);
const outsideOf = r => arr(r.actions).filter(a => action(a.type).outside), outside = r => outsideOf(r).length > 0;
const later = fn => { let t = 0; return () => { clearTimeout(t); t = setTimeout(fn, SOON); }; };
// The names of the conditions in an answer of the server.
const whyName = why => (why.startsWith('state') ? condition('state') : condition(why.split('/')[0]) || { name: why }).name.toLowerCase();

// A rule is known by what it says, so a change ends up at the right one when the list moved in the meantime.
const same = (a, b) => textOf(a) === textOf(b);
const placeOf = (all, rule, near = 0) => (all[near] && same(all[near], rule) ? near : all.findIndex(r => same(r, rule)));
let queue = Promise.resolve(true);
// save writes what change makes of the rules as they are by then, and once more when they were changed elsewhere. change
// gives null when it no longer can.
function save(change) {
  queue = queue.then(async () => {
    for (let isAgain = false; ; isAgain = true) {
      const rules = change(rulesNow());
      if (!rules) { app.ui.toast('That rule was changed or deleted in the meantime', { kind: 'err' }); return false; }
      try {
        view = await api.put('/rules', { was: view.was, rules });
        config.load().catch(() => {}); // it counts the rules
        return true;
      } catch (e) {
        if (e.status !== 409 || isAgain) { app.ui.errToast(e); return false; }
        view = await api.get('/rules').catch(() => view);
      }
    }
  });
  return queue;
}
const rulesNow = () => view.rules.map(v => v.rule);

export function mountRules(host, item) {
  let part = null, isGone = false;
  const show = () => { if (isGone) return; if (part) part.dispose(); part = item === undefined || item === '' ? list(host) : editor(host, item); };
  host.replaceChildren(h('div.empty', 'Loading…'));
  api.get('/rules').then(v => { view = v; show(); }, e => { if (!isGone) host.replaceChildren(h('div.empty', h('h2', 'The rules could not be read'), h('p', e.message))); });
  // The list follows the daemon and other windows; an edit is left alone.
  const stop = bus.on('config', () => { if (!item) api.get('/rules').then(v => { if (isGone || !part || same(v, view)) return; view = v; part.draw(); }).catch(() => {}); });
  return { dispose() { isGone = true; stop(); if (part) part.dispose(); } };
}

// ---- the list
function list(host) {
  const tryIt = tester();
  let isGone = false;
  // undo is the change that takes this one back, and leaves alone what came after it.
  const change = async (fn, said, undo) => { if (await save(fn) && said) app.ui.toast(said, { action: { label: 'Undo', run: async () => { await save(undo); draw(); } } }); draw(); };
  const start = rule => { drafts.set('new', { ...clone(rule), name: free(rule.name) }); app.go(HOME + '/new'); };
  const free = name => { let n = 1, s = name; while (rulesNow().some(r => r.name === s)) s = name + ' ' + ++n; return s; };

  // shift puts a rule in the place of another.
  const shift = (rule, other) => change(all => { const from = placeOf(all, rule), to = placeOf(all, other), next = [...all]; if (from < 0 || to < 0) return null; next.splice(to, 0, ...next.splice(from, 1)); return next; });
  // moveDraft keeps an unsaved edit with its rule when that is turned on or off.
  const moveDraft = (old, now) => { const d = drafts.get(draftKey(old)); if (!d || same(old, now)) return; drafts.delete(draftKey(old)); if (now.disabled) d.disabled = true; else delete d.disabled; drafts.set(draftKey(now), d); };
  function card(v, i) {
    const r = v.rule, count = view.rules.length, said = describe(r);
    const move = to => shift(r, view.rules[to].rule);
    const turn = on => change(all => { const at = placeOf(all, r, i); if (at < 0) return null; const next = { ...all[at] }; if (on) delete next.disabled; else next.disabled = true; moveDraft(r, next); return all.map((x, j) => (j === at ? next : x)); });
    const drop = () => { let at = i; change(all => { at = placeOf(all, r, i); return at < 0 ? null : all.filter((_, j) => j !== at); }, nameOf(r, i) + ' is deleted', all => [...all.slice(0, at), r, ...all.slice(at)]); };
    const more = e => { const at = e.currentTarget.getBoundingClientRect(); ctxMenu([
      { label: 'Edit', run: () => app.go(HOME + '/' + (i + 1)) }, { label: 'Make a copy', run: () => start(r) }, '-',
      ...(i > 0 ? [{ label: 'Try it earlier', run: () => move(i - 1) }] : []), ...(i < count - 1 ? [{ label: 'Try it later', run: () => move(i + 1) }] : []), '-',
      { label: 'Delete', danger: true, run: drop },
    ], at.right, at.bottom); };
    const el = h('div.ru-card' + (r.disabled ? '.off' : '') + (v.error ? '.bad' : ''), { draggable: 'true', dataset: { i } },
      h('span.ru-grip', { title: 'Drag to change the order' }, icon('grip-vertical')),
      h('button.ru-open', { type: 'button', dataset: { nav: '' }, 'aria-label': 'Edit ' + nameOf(r, i), onclick: () => app.go(HOME + '/' + (i + 1)) }, h('b', nameOf(r, i)), drafts.has(draftKey(r)) && h('span.chip', 'not saved yet'),
        h('span.ru-said', said.when, h('span.ru-then', icon('chevron-right'), said.then)),
        v.error ? h('span.ru-meta.st-err', icon('circle-alert'), v.error) : h('span.ru-meta', [r.disabled ? 'Off' : '', v.fired ? 'Did its work ' + plural(v.fired, 'time') + ', last ' + ago(v.last) : 'Not used yet', !r.disabled && v.next && 'next ' + dateTime(v.next)].filter(Boolean).join(' · '))),
      toggle(nameOf(r, i), !r.disabled, turn),
      h('button.btn.ghost.sq', { type: 'button', title: 'More', 'aria-label': 'More for ' + nameOf(r, i), onclick: more }, icon('ellipsis')));
    el.ondragstart = e => { e.dataTransfer.setData('text/x-rule', String(i)); e.dataTransfer.effectAllowed = 'move'; el.classList.add('drag'); };
    el.ondragend = () => el.classList.remove('drag');
    el.ondragover = e => { if (e.dataTransfer.types.includes('text/x-rule')) { e.preventDefault(); el.classList.add('over'); } };
    el.ondragleave = () => el.classList.remove('over');
    el.ondrop = e => { el.classList.remove('over'); const from = e.dataTransfer.getData('text/x-rule'); if (from === '' || Number(from) === i) return; e.preventDefault(); shift(view.rules[from].rule, r); };
    return el;
  }
  // What the daemon does by itself, which stops with the first rule of your own.
  const builtIn = () => NOTIFY.filter(r => (r.match.mention ? config.get('listen.notify_on_mention') !== false : config.get('listen.notify_dms')));
  const own = () => h('div.ru-builtin', icon('bell'), h('div', h('b', 'Now: the built-in rule'), h('p', !builtIn().length ? 'It does nothing: mentions are off under Your phone.' : 'Without rules of your own, matterbox notifies your phone about ' + (builtIn().length > 1 ? 'mentions and direct messages' : builtIn()[0].match.mention ? 'mentions' : 'direct messages') + '. The first rule you turn on takes its place.')));
  const missing = () => {
    const isOn = r => !r.disabled && arr(r.actions).some(a => a.type === 'notify'), gone = builtIn().filter(b => !rulesNow().some(r => isOn(r) && (JSON.stringify(b.match) === JSON.stringify(r.match) || !Object.keys(r.match || {}).length)));
    if (!view.telegram || !gone.length || rulesNow().every(r => r.disabled)) return null;
    return h('div.gd-note', icon('info'), h('span', 'You have rules of your own, so the built-in notification for ' + gone.map(r => r.name).join(' and ') + ' is off.'), h('button.btn', { type: 'button', onclick: () => change(all => [...all, ...clone(gone)], 'Added', all => all.filter(r => !gone.some(g => same(r, g)))) }, 'Add it as a rule'));
  };
  const usesPhone = () => rulesNow().some(r => !r.disabled && arr(r.actions).some(a => a.type === 'notify'));
  function ledger() {
    const all = Object.entries(view.state);
    if (!all.length) return null;
    const put = async (key, value) => { try { view.state = await api.put('/rules/state', { key, value }); draw(); } catch (e) { app.ui.errToast(e); } };
    return h('details.ru-state', h('summary', 'What the rules remember (' + all.length + ')'), h('p.st-note', 'Notes that rules leave for each other, with the actions Remember and Count.'), h('div.st-sec', all.map(([key, value]) => h('div.st-row', h('div.st-name.mono', key), h('span.st-val.mono', value),
      h('button.btn.ghost.sq', { type: 'button', title: 'Forget', 'aria-label': 'Forget ' + key, onclick: () => { put(key, null); app.ui.toast('Forgot ' + key, { action: { label: 'Undo', run: () => put(key, value) } }); } }, icon('x'))))));
  }
  function draw() {
    if (isGone || !host.isConnected) return;
    keepFocus(host, paint);
  }
  function paint() {
    const rules = view.rules, isOwn = rules.some(v => !v.rule.disabled);
    host.replaceChildren(...[h('div.ru-top', h('div', h('h2.st-title', 'Rules'), h('p.st-note', 'What matterbox does with a message while you do something else.')), h('button.btn.primary', { type: 'button', onclick: () => { drafts.delete('new'); app.go(HOME + '/new'); } }, icon('plus'), 'New rule')),
      daemonCard(view.daemon, { rules: true }), !isOwn && own(), missing(),
      usesPhone() && !view.telegram && h('div.gd-note', icon('triangle-alert'), h('span', 'A rule notifies your phone, but Telegram isn’t set up.'), h('button.btn', { type: 'button', onclick: () => app.go('/settings/connections/telegram') }, 'Set up Telegram')),
      rules.length > 0 && [h('h3.st-h', 'Your rules'), h('p.st-note', 'Tried from top to bottom, all of them, unless one says to skip the rest.'), h('div.ru-list', rules.map(card))],
      h('h3.st-h', 'Start from an example'), h('div.ru-examples', TEMPLATES.filter(t => !view.remote || !t.outside).map(t => h('button.ru-example', { type: 'button', dataset: { nav: '' }, onclick: () => start(mine(t.rule)) }, icon(t.icon), h('b', t.name), h('span', t.desc)))),
      rules.length > 0 && [h('h3.st-h', 'Try a message'), tryIt.el], ledger()].flat().filter(Boolean));
    tryIt.run();
  }
  draw();
  return { draw, dispose() { isGone = true; } };
}
const mine = rule => { const r = clone(rule); if (r.match && arr(r.match.reactor)[0] === '$me') r.match.reactor = [store.self().username]; return r; };

// tester shows what every rule would do with a message that is made up here. Nothing is sent.
function tester() {
  const probe = { kind: 'message', message: '@' + store.self().username + ' can you have a look?', author: '', channel: '', channel_type: 'public', team: '' }, out = h('div.ru-verdicts', { role: 'status' });
  let turn = 0;
  const run = later(async () => {
    const mineNow = ++turn;
    let all;
    try { all = await api.post('/rules/test', { probe: { ...probe, from_me: probe.author === store.self().username } }); } catch (e) { out.replaceChildren(h('p.st-err', e.message)); return; }
    if (mineNow !== turn) return;
    const says = v => (v.unreached ? ['', 'minus', 'An earlier rule skips this one'] : v.skipped ? ['', 'minus', 'Doesn’t look at this'] : !v.matched ? ['', 'x', 'No: ' + whyName(v.why)] : v.gate ? ['warn', 'timer', 'Yes, but it holds back: ' + v.gate] : ['ok', 'circle-check', arr(v.actions).map(t => action(t).name).join(', ')]);
    out.replaceChildren(...(all.length ? all.map(v => { const [kind, sign, text] = says(v); return h('div.ru-verdict.' + (kind || 'no'), icon(sign), h('b', v.rule), h('span', text)); }) : [h('p.st-none', 'Every rule is off.')]));
  });
  const set = (id, v) => { probe[id] = v; run(); };
  const where = h('button.btn', { type: 'button', onclick: async () => {
    const teams = store.tabs.filter(t => t.kind === 'team'), channels = Object.values(store.channels).filter(c => ['O', 'P', 'G', 'D'].includes(c.type));
    const c = await app.ui.pick({ title: 'Where is it?', items: channels, label: x => (x.type === 'D' ? '@' : x.type === 'G' ? '' : '#') + x.label, detail: x => (teams.find(t => t.id === x.team_id) || {}).name || '' });
    if (!c) return;
    Object.assign(probe, { channel: c.type === 'D' ? '' : c.label, channel_type: { O: 'public', P: 'private', G: 'group', D: 'dm' }[c.type], team: (teams.find(t => t.id === c.team_id) || {}).slug || '' });
    where.lastChild.textContent = (c.type === 'D' ? 'A direct message' : c.label);
    run();
  } }, icon('hash'), 'In a channel');
  const who = h('input.input', { type: 'text', placeholder: 'somebody', 'aria-label': 'From', autocomplete: 'off', spellcheck: false, oninput: e => set('author', e.target.value.trim().replace(/^@/, '')) });
  const reaction = h('span.row', { hidden: true }, h('input.input', { type: 'text', placeholder: 'emoji, like eyes', 'aria-label': 'Emoji', oninput: e => set('emoji', emojiName(e.target.value)) }), 'by', h('input.input', { type: 'text', placeholder: 'somebody', 'aria-label': 'Who reacts', oninput: e => set('reactor', e.target.value.trim().replace(/^@/, '')) }));
  const check = (id, label) => h('label.st-check', h('input', { type: 'checkbox', onchange: e => set(id, e.target.checked) }), h('span', label));
  const el = h('div.ru-try', h('textarea.input', { rows: 2, 'aria-label': 'Message', oninput: e => set('message', e.target.value) }, probe.message),
    h('div.row.ru-wrap', h('select.input', { 'aria-label': 'What happens', onchange: e => { reaction.hidden = !e.target.value.startsWith('reaction'); set('kind', e.target.value); } }, EVENTS.filter(e => e.id !== 'schedule').map(e => h('option', { value: e.id }, e.name))), 'from', who, where, check('bot', 'by a bot'), check('has_file', 'with a file'), check('thread', 'in a thread')), reaction, out);
  return { el, run };
}

// ---- the editor
const blank = () => ({ name: '', match: {}, actions: [] });
function editor(host, item) {
  const at = item === 'new' ? -1 : Number(item) - 1, saved = at >= 0 && view.rules[at];
  if (at !== -1 && !saved) { app.go(HOME, { replace: true }); return { draw() {}, dispose() {} }; }
  const key = draftKey(saved && saved.rule), isEdited = drafts.has(key), rule = drafts.get(key) || (saved ? clone(saved.rule) : blank());
  rule.match = rule.match || {};
  rule.actions = arr(rule.actions);
  let turn = 0, isGone = false;

  // ---- what stands beside it
  const words = h('div.ru-words'), state = h('div'), past = h('div.ru-past');
  // sent leaves out what is still empty, so that a list without names isn't a condition.
  const sent = () => {
    const isEmpty = v => v === undefined || v === '' || (Array.isArray(v) && !v.length) || (v && typeof v === 'object' && !Array.isArray(v) && !Object.keys(v).length);
    const tidy = o => Object.fromEntries(Object.entries(o).filter(([, v]) => !isEmpty(v)));
    const r = tidy({ ...rule, match: tidy({ ...rule.match, not: rule.match.not && tidy(rule.match.not) }), actions: undefined });
    return { ...r, match: r.match || {}, actions: rule.actions.map(a => tidy(a.command && !a.command[0] ? { ...a, command: [] } : a)) };
  };
  const look = later(async () => {
    const mineNow = ++turn, r = sent();
    let c;
    try { c = await api.post('/rules/check', r); } catch (e) { c = { error: e.message }; }
    if (mineNow !== turn || isGone) return;
    const isNew = !rule.actions.length;
    state.replaceChildren(c.error ? h('div.ru-check.' + (isNew ? 'no' : 'err'), icon(isNew ? 'info' : 'circle-alert'), h('span', isNew ? 'Say below what it should do.' : plain(c.error))) : h('div.ru-check.ok', icon('circle-check'), h('span', c.next ? 'It runs ' + dateTime(c.next) + ' for the first time.' : 'This rule can run.')));
    if (c.error && !isNew || !eventsOf(rule).includes('message')) { past.replaceChildren(); return; }
    if (usesFollowing(r.match)) { past.replaceChildren(h('button.btn', { type: 'button', onclick: () => history(mineNow, r) }, icon('history'), 'Try it on your messages')); return; }
    history(mineNow, r);
  });
  const usesFollowing = m => m.following != null || !!m.not && usesFollowing(m.not);
  const PLAIN = [[/no trigger channel/, 'Say where the message goes.'], [/send action needs text/, 'Write the text of the message.'], [/exec action needs/, 'Say which program it runs.'], [/webhook action needs/, 'Fill in the address of the webhook.'], [/react action needs/, 'Pick an emoji.'], [/needs a key/, 'Give the note a name.'], [/needs a post/, 'One of the actions needs a message, and there is none at a time of the day.']];
  const plain = e => (PLAIN.find(([re]) => re.test(e)) || ['', e.replace(/^rule "[^"]*": /, '')])[1];
  async function history(mineNow, r) {
    let v;
    try { v = await api.post('/rules/history', { ...r, on: undefined, schedule: undefined, actions: [{ type: 'log' }] }); } catch (e) { if (mineNow === turn) past.replaceChildren(h('p.field-help', e.message)); return; }
    if (mineNow !== turn || isGone) return;
    const most = Object.entries(v.why).sort((a, b) => b[1] - a[1])[0], hasLimit = LIMITS.some(l => rule.match[l.id]);
    past.replaceChildren(h('h3', 'On your last ' + plural(v.tried, 'message')), h('p', v.count ? [h('b', v.count === v.tried ? 'All of them' : plural(v.count, 'message')), v.count === 1 ? ' fits.' : ' fit.', hasLimit ? ' How often it may is not counted here.' : ''] : ['None fits.', most ? ' Most stop at: ' + whyName(most[0]) + '.' : '']),
      h('div.ru-hits', v.matches.slice(0, 8).map(p => h('a.ru-hit', { href: '/pl/' + p.id, title: 'Open the message', onclick: e => { e.preventDefault(); app.go('/pl/' + p.id); } }, h('span', h('b', p.author), ' in ' + p.channel, h('small', ago(p.at))), h('span', p.text || 'a file or an attachment')))));
  }
  function changed() {
    drafts.set(key, rule);
    const s = describe(rule);
    const m = rule.match, empty = Object.keys(m).filter(id => condition(id) && (m[id] === '' || (Array.isArray(m[id]) && !m[id].length) || (id === 'not' && !Object.keys(m.not).length))).map(id => condition(id).name);
    words.replaceChildren(h('p', s.when), h('p.ru-then', icon('chevron-right'), s.then + '.'), empty.length ? h('p.st-warn', icon('triangle-alert'), h('span', 'Still empty, so it doesn’t count: ' + empty.join(', '))) : '');
    look();
  }

  // ---- the form. A part is drawn again when its shape changes; typing only changes the rule.
  const parts = [];
  const section = (title, desc, draw) => {
    const body = h('div.ru-body');
    const paint = () => {
      keepFocus(body, () => body.replaceChildren(...[draw(paint)].flat(3).filter(Boolean)));
    };
    parts.push(paint);
    return h('section.ru-part', h('header', h('h3', title), desc && h('span', desc)), body);
  };
  const paintAll = () => { for (const p of parts) p(); changed(); };
  const remove = (name, run) => h('button.btn.ghost.sq', { type: 'button', title: 'Remove', 'aria-label': 'Remove ' + name, onclick: run }, icon('x'));

  function when() {
    const now = eventsOf(rule);
    const set = id => {
      const isOn = now.includes(id), next = id === 'schedule' || now.includes('schedule') ? [id] : isOn ? now.filter(e => e !== id) : [...now, id];
      if (!next.length) return;
      if (next.length === 1 && next[0] === 'message') delete rule.on; else rule.on = next;
      if (isTimed(rule)) rule.schedule = rule.schedule || { cron: '0 9 * * 1-5' }; else delete rule.schedule;
      const keep = new Set(conditionsFor(rule).map(c => c.id)), gone = Object.keys(rule.match).filter(c => condition(c) && !keep.has(c));
      for (const c of gone) delete rule.match[c];
      if (gone.length) app.ui.toast('Took out what can’t go with this: ' + gone.map(c => condition(c).name.toLowerCase()).join(', '));
      paintAll();
    };
    return [h('div.ru-events', { role: 'group', 'aria-label': 'What it reacts to' }, EVENTS.map(e => h('button' + (now.includes(e.id) ? '.on' : ''), { type: 'button', 'aria-pressed': String(now.includes(e.id)), onclick: () => set(e.id) }, icon(e.icon), e.name))), isTimed(rule) && schedule()];
  }
  let asCron = false;
  function schedule() {
    const s = rule.schedule, c = readCron(s.cron), mode = s.every ? 'every' : asCron || !c ? 'cron' : 'time', put = next => { rule.schedule = next; changed(); };
    const ALL = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
    return h('div.ru-schedule', segments('How', [['time', 'On days, at a time'], ['every', 'Every so often'], ['cron', 'As in crontab']], mode, m => { asCron = m === 'cron'; put(m === 'every' ? { every: '1h' } : { cron: s.cron && (c || asCron) ? s.cron : '0 9 * * 1-5' }); parts[0](); }),
      mode === 'time' && h('div.row.ru-wrap', dayPicker(c.days.length ? c.days : ALL, days => { if (days.length) { put({ cron: writeCron({ ...c, days }) }); parts[0](); } }), 'at',
        h('input.input.st-time', { type: 'time', value: c.time, 'aria-label': 'Time', oninput: e => { if (e.target.value) put({ cron: writeCron({ time: e.target.value, days: (readCron(rule.schedule.cron) || c).days }) }); } })),
      mode === 'every' && h('div.row.ru-wrap', 'Every', length('Every', s.every, every => put({ every })), 'after the last time'),
      mode === 'cron' && h('div.field', h('input.input.mono', { type: 'text', value: s.cron || '', 'aria-label': 'Crontab line', spellcheck: false, placeholder: '0 9 * * 1-5', oninput: e => put({ cron: e.target.value }) }), h('span.field-help', 'Minute, hour, day of the month, month, day of the week. */15 is every fifteen, 1-5 is Monday to Friday.')),
      h('span.field-help', 'In the time of the machine the daemon runs on. A time that passed while it was off is skipped.'));
  }

  // conditions edits a match; the exception is one inside the other.
  function conditions(match, paint, isIn) {
    const now = Object.keys(match).filter(id => condition(id) && match[id] != null);
    const add = async () => {
      const c = await app.ui.pick({ title: isIn ? 'Except when' : 'Only when', items: conditionsFor(rule, isIn).filter(x => !now.includes(x.id)), label: x => x.name, detail: x => x.group });
      if (!c) return;
      match[c.id] = clone(c.blank);
      paint();
      changed();
    };
    return [now.map(id => {
      const c = condition(id), set = v => { match[id] = v; changed(); };
      return h('div.ru-cond', h('div.ru-cond-head', h('b', c.name), remove(c.name, () => { delete match[id]; paint(); changed(); })), id === 'not' ? h('div.ru-not', conditions(match.not, paint, true)) : edit(c, match[id], set, paint));
    }), h('div', h('button.btn', { type: 'button', onclick: add }, icon('plus'), isIn ? 'Add an exception' : now.length ? 'And…' : 'Only when…'))];
  }
  const limits = paint => LIMITS.map(l => h('div.ru-limit', h('label.st-check', toggle(l.name, !!rule.match[l.id], on => { if (on) rule.match[l.id] = clone(l.blank); else delete rule.match[l.id]; paint(); changed(); }), h('span', l.name, h('small', l.desc))), rule.match[l.id] && l.edit(rule.match[l.id], v => { rule.match[l.id] = v; changed(); })));

  function actions(paint) {
    const all = rule.actions, move = (i, d) => { all.splice(i + d, 0, ...all.splice(i, 1)); paint(); changed(); };
    const add = async () => {
      const t = await app.ui.pick({ title: 'What should it do?', items: ACTIONS.filter(a => !(isTimed(rule) && a.needsPost) && !(a.outside && view.remote)), label: a => a.name, detail: a => a.desc });
      if (!t) return;
      all.push({ type: t.type, ...clone(t.blank) });
      paint();
      changed();
    };
    return [all.map((a, i) => {
      const t = action(a.type), set = more => { Object.assign(a, more); for (const id of Object.keys(a)) if (a[id] === undefined || a[id] === false && id !== 'summarize') delete a[id]; changed(); };
      return h('div.ru-act', h('div.ru-cond-head', icon(t.icon), h('b', t.name), i > 0 && h('button.btn.ghost.sq', { type: 'button', title: 'Do it earlier', 'aria-label': 'Do it earlier', onclick: () => move(i, -1) }, icon('arrow-up')), remove(t.name, () => { all.splice(i, 1); paint(); changed(); })),
        isTimed(rule) && t.needsPost && h('p.st-warn', icon('triangle-alert'), 'This needs a message, and there is none at a time of the day.'), a.type === 'notify' && !view.telegram && h('p.st-warn', icon('triangle-alert'), 'Telegram isn’t set up yet.', h('a', { href: '/settings/connections/telegram', onclick: e => { e.preventDefault(); app.go('/settings/connections/telegram'); } }, 'Set it up')),
        t.edit && t.edit(a, set, paint, isTimed(rule)));
    }), h('div', h('button.btn' + (all.length ? '' : '.primary'), { type: 'button', onclick: add }, icon('plus'), all.length ? 'And then…' : 'Add an action')),
    view.remote && h('span.field-help', 'This page is open to other machines, so a rule that runs a program or calls a webhook can only be written in config.yaml.')];
  }

  let isSaving = false;
  async function store() {
    if (isSaving) return;
    isSaving = true;
    try { await keep(); } finally { isSaving = false; }
  }
  async function keep() {
    const r = sent(), others = rulesNow().filter(x => !saved || !same(x, saved.rule));
    r.name = (rule.name || '').trim() || suggested(others);
    if (others.some(x => x.name === r.name)) { app.ui.toast('There is a rule with that name already', { kind: 'err' }); name.focus(); return; }
    if (outside(r) && !(saved && same(outsideOf(r), outsideOf(saved.rule))) && !await app.ui.confirm({ title: 'Let this rule work outside matterbox?', text: 'From now on it ' + outsideOf(r).map(a => (a.type === 'exec' ? 'runs ' + arr(a.command)[0] + ' on this machine' : 'sends the message to ' + a.url)).join(' and ') + ', each time it fits.', ok: 'Save the rule' })) return;
    if (!await save(all => { if (!saved) return [...all, r]; const i = placeOf(all, saved.rule, at); return i < 0 ? null : all.map((x, j) => (j === i ? r : x)); })) return;
    drafts.delete(key);
    app.ui.toast(r.name + (r.disabled ? ' is saved, and off' : view.daemon.running && !view.daemon.error ? ' works from now on' : ' is saved'), { kind: 'ok' });
    if (!isGone) app.go(HOME);
  }
  const suggested = all => { const base = action((rule.actions[0] || {}).type || 'rule').name.toLowerCase(); let n = 1, s = base; while (all.some(x => x.name === s)) s = base + ' ' + ++n; return s; };
  const leave = () => { drafts.delete(key); app.go(HOME); };
  const name = h('input.input.ru-name', { type: 'text', value: rule.name || '', placeholder: 'Name of the rule', 'aria-label': 'Name of the rule', autocomplete: 'off', oninput: e => { rule.name = e.target.value; changed(); } });
  host.replaceChildren(h('button.btn.link.gd-back', { type: 'button', onclick: () => app.go(HOME) }, icon('arrow-left'), 'All rules'), h('div.ru-edit',
    h('div.ru-form', name, section('When', '', when), section('Only when', 'all of these are true', paint => conditions(rule.match, paint, false)), section('Then', 'in this order', actions),
      section('How often', '', limits), section('After that', '', paint => h('label.st-check', toggle('Skip the rules below', !!rule.stop, on => { if (on) rule.stop = true; else delete rule.stop; paint(); changed(); }), h('span', 'Skip the rules below this one', h('small', 'For a rule that settles it'))))),
    h('aside.ru-side', h('div.ru-aside', h('h3', 'In words'), words, state, past))),
  h('footer.gd-foot', h('span.spacer'), h('button.btn', { type: 'button', onclick: leave }, saved ? 'Undo the changes' : 'Cancel'), h('button.btn.primary', { type: 'button', onclick: store }, 'Save')));
  paintAll();
  if (!isEdited && saved) drafts.delete(key);
  if (!saved && !rule.name) name.focus();
  return { draw() {}, dispose() { isGone = true; } };
}

// ruleFrom opens the editor with a rule for messages like this one: the same person, the same place.
export function ruleFrom(p) {
  const c = store.channel(p.channel_id), name = store.person(p.user_id).username || p.user, match = { author: [name] };
  if (c && c.type === 'D') match.dm = true; else if (c && c.label) match.channel = [c.label];
  drafts.set('new', { name: 'from ' + name, match, actions: [] });
  app.go(HOME + '/new', { isFresh: true });
}
