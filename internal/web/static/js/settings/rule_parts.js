// The parts a rule of `matterbox listen` is made of: when it looks, what has to be true, how often, and what it does. Each
// has a form for the editor and words for the summary. The names are those of config.yaml (docs/rules.md).
import { h } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import { chipList, segments, toggle } from './rows.js';
import { findChannelNames, findChannels, findPeople, findTeams, username } from './people.js';

const or = list => (list.length < 2 ? list.join('') : list.slice(0, -1).join(', ') + ' or ' + list.at(-1));
const and = list => (list.length < 2 ? list.join('') : list.slice(0, -1).join(', ') + ' and ' + list.at(-1));
// arr is a value of the config that may be one or a list.
export const arr = v => (v == null || v === '' ? [] : [].concat(v));
const quote = s => '“' + s + '”';
const short = (s, n = 60) => (s.length > n ? s.slice(0, n - 1) + '…' : s);
export const emojiName = x => x.trim().replaceAll(':', '');

const field = (label, node, help) => h('div.field', h('span.field-label', label), node, help && h('span.field-help', help));
const input = (label, value, set, more = {}) => h('input.input' + (more.mono ? '.mono' : ''), { type: 'text', value: value ?? '', 'aria-label': label, autocomplete: 'off', spellcheck: false, ...more, mono: null, oninput: e => set(e.target.value) });
const choose = (label, options, value, set) => h('select.input', { 'aria-label': label, onchange: e => set(e.target.value) }, options.map(([v, name]) => h('option', { value: v, selected: v === value }, name)));

// ---- time
const UNITS = [['m', 'minutes'], ['h', 'hours'], ['d', 'days']];
// A length as the config has it ("1h30m") is a number and a unit here; null when it is none of those.
function readLength(text) {
  const m = /^(?:(\d+)h)?(?:(\d+)m)?(?:0s)?$/.exec(text || '');
  if (!m || (!m[1] && !m[2])) return null;
  const minutes = Number(m[1] || 0) * 60 + Number(m[2] || 0);
  return minutes % 1440 === 0 ? [minutes / 1440, 'd'] : minutes % 60 === 0 ? [minutes / 60, 'h'] : [minutes, 'm'];
}
const writeLength = (n, unit) => (unit === 'd' ? n * 24 + 'h' : n + unit);
const sayLength = text => { const l = readLength(text); return l ? (l[0] === 1 ? '' : l[0] + ' ') + UNITS.find(([u]) => u === l[1])[1].slice(0, l[0] === 1 ? -1 : undefined) : text; };
// length edits one; a length of another kind stays text.
export function length(label, value, set) {
  const now = readLength(value);
  if (!now) return input(label, value, set, { placeholder: '1h30m', mono: true });
  let [n, unit] = now;
  return h('span.ru-length', h('input.input.st-number', { type: 'number', min: 1, value: n, 'aria-label': label, oninput: e => { n = Math.max(1, Math.round(Number(e.target.value) || 1)); set(writeLength(n, unit)); } }), choose('Unit', UNITS, unit, v => { unit = v; set(writeLength(n, unit)); }));
}
const DAYS = [['mon', 'Mon'], ['tue', 'Tue'], ['wed', 'Wed'], ['thu', 'Thu'], ['fri', 'Fri'], ['sat', 'Sat'], ['sun', 'Sun']], WORK = 'mon,tue,wed,thu,fri';
const dayOf = d => { const n = Number(d); return Number.isInteger(n) && String(d) !== '' ? DAYS[(n + 6) % 7][0] : String(d).toLowerCase().slice(0, 3); };
const sayDays = days => { const d = DAYS.filter(([id]) => days.includes(id)); return !d.length || d.length === 7 ? 'every day' : d.map(([id]) => id).join() === WORK ? 'on weekdays' : 'on ' + and(d.map(([, name]) => name)); };
export const dayPicker = (days, set) => h('div.seg.ru-days', { role: 'group', 'aria-label': 'Days' }, DAYS.map(([id, name]) => h('button' + (days.includes(id) ? '.on' : ''), { type: 'button', 'aria-pressed': String(days.includes(id)), onclick: () => set(DAYS.map(([d]) => d).filter(d => (d === id ? !days.includes(d) : days.includes(d)))) }, name)));

// A crontab line that is a time on certain days; null for the others.
export function readCron(cron) {
  const m = /^(\d{1,2}) (\d{1,2}) \* \* (\*|[\d,a-z-]+)$/i.exec((cron || '').trim());
  if (!m || Number(m[1]) > 59 || Number(m[2]) > 23) return null;
  const days = m[3] === '*' ? [] : m[3].split(',').flatMap(p => { const [a, b] = p.split('-').map(dayOf), ids = DAYS.map(([d]) => d), i = ids.indexOf(a), j = b ? ids.indexOf(b) : i; return i < 0 || j < i ? [null] : ids.slice(i, j + 1); });
  return days.includes(null) ? null : { time: m[2].padStart(2, '0') + ':' + m[1].padStart(2, '0'), days };
}
export function writeCron({ time, days }) { const [hh, mm] = time.split(':').map(Number); return mm + ' ' + hh + ' * * ' + (!days.length || days.length === 7 ? '*' : days.join() === WORK ? '1-5' : days.join()); }
export function saySchedule(s) {
  if (!s || !(s.cron || s.every)) return 'at a time';
  if (s.every) return 'every ' + sayLength(s.every);
  const c = readCron(s.cron);
  return c ? sayDays(c.days) + ' at ' + c.time : 'at ' + s.cron;
}

// ---- when
export const EVENTS = [
  { id: 'message', name: 'A new message', icon: 'message-circle', say: 'a message' }, { id: 'reaction', name: 'A reaction', icon: 'smile', say: 'a reaction to a message' }, { id: 'schedule', name: 'At a time', icon: 'timer', say: '' },
  { id: 'edit', name: 'An edit', icon: 'pencil', say: 'an edited message' }, { id: 'delete', name: 'A deletion', icon: 'trash-2', say: 'a deleted message' }, { id: 'reaction_removed', name: 'A reaction taken back', icon: 'undo-2', say: 'a reaction taken back from a message' },
];
export const eventsOf = r => (arr(r.on).length ? arr(r.on) : ['message']);
export const isTimed = r => eventsOf(r).includes('schedule');
export const isReaction = r => eventsOf(r).some(e => e.startsWith('reaction'));

// ---- words to look for, as a pattern
const SPECIAL = /[.*+?^${}()|[\]\\]/g;
export const wordsToPattern = words => (words.length ? '(?i)' + words.map(w => w.replace(SPECIAL, '\\$&')).join('|') : '');
// patternToWords is the way back, null for a pattern that is more than words.
export function patternToWords(p) {
  if (!p) return [];
  if (!p.startsWith('(?i)')) return null;
  const words = p.slice(4).split(/(?<!\\)\|/), plain = words.map(w => w.replace(/\\([.*+?^${}()|[\]\\])/g, '$1'));
  return wordsToPattern(plain) === p && plain.every(Boolean) ? plain : null;
}
let asPattern = false; // the message condition shows as a pattern, also when it is words
function message(v, set, redraw) {
  const words = asPattern ? null : patternToWords(v);
  return h('div', h('div.row.ru-mode', segments('How', [[false, 'Any of these words'], [true, 'A pattern']], words === null, isPattern => {
    if (!isPattern && patternToWords(v) === null) return;
    asPattern = isPattern;
    redraw();
  }), words === null && patternToWords(v) === null && h('span.field-help', 'More than words, so it stays a pattern')),
  words === null ? [input('Pattern', v, set, { mono: true, placeholder: '(?i)deploy(ed|ing) to (?P<env>staging|prod)' }), h('span.field-help', 'A regular expression (RE2). (?i) ignores capitals; what a group catches can be used in the actions as {{ .match.1 }}, or by its name.')]
    : [chipList({ name: 'Words', values: words, placeholder: 'A word or a few', onChange: w => set(wordsToPattern(w)) }), h('span.field-help', 'Capitals make no difference. What bots put in an attachment is searched too.')]);
}

// ---- if. A condition: name, what the editor shows, and what the summary says. `yes` and `no` are the two sides of one
// that is on or off.
const list = (word, suggest, clean, help) => (v, set) => [chipList({ name: word, values: arr(v), placeholder: 'Add', suggest, clean, onChange: set }), help && h('span.field-help', help)];
const TYPES = [['public', 'Public'], ['private', 'Private'], ['dm', 'Direct message'], ['group', 'Group message']];
const OPS = [['exists', 'is there'], ['missing', 'is not there'], ['eq', 'is'], ['ne', 'is not'], ['gt', 'is more than'], ['gte', 'is at least'], ['lt', 'is less than'], ['lte', 'is at most']];
const opOf = c => (c.exists != null ? (c.exists ? 'exists' : 'missing') : (OPS.find(([op]) => c[op] != null) || ['exists'])[0]);
const sayState = c => { const op = opOf(c); return quote(c.key || '…') + ' ' + OPS.find(([o]) => o === op)[1] + (c[op] != null && op !== 'exists' ? ' ' + c[op] : ''); };
function state(v, set, redraw) {
  const all = arr(v), put = (i, c) => set(all.map((x, j) => (j === i ? c : x)));
  return h('div.ru-lines', all.map((c, i) => {
    const op = opOf(c), withOp = (o, value) => ({ key: c.key, ...(o === 'exists' ? { exists: true } : o === 'missing' ? { exists: false } : { [o]: ['eq', 'ne'].includes(o) ? String(value ?? '') : Number(value) || 0 }) });
    return h('div.ru-line', input('Name', c.key, key => { c.key = key; put(i, c); }, { placeholder: 'name', mono: true }), choose('Test', OPS, op, o => { put(i, withOp(o, c[op])); redraw(); }),
      !['exists', 'missing'].includes(op) && input('Value', c[op], x => { Object.assign(c, withOp(op, x)); put(i, c); }, { placeholder: 'value' }),
      all.length > 1 && h('button.btn.ghost.sq', { type: 'button', 'aria-label': 'Remove', onclick: () => { set(all.filter((_, j) => j !== i)); redraw(); } }, icon('x')));
  }), h('div', h('button.btn.ghost', { type: 'button', onclick: () => { set([...all, { key: '', exists: true }]); redraw(); } }, icon('plus'), 'And also')), h('span.field-help', 'Rules can keep notes for each other, with the actions Remember and Count.'));
}

export const CONDITIONS = [
  { id: 'mention', name: 'You are mentioned', group: 'Who', blank: true, fixed: true, say: () => 'that mentions you' },
  { id: 'author', name: 'Written by', group: 'Who', blank: [], edit: list('People', findPeople, username), say: v => 'from ' + or(arr(v).map(x => '@' + x)) },
  { id: 'from_me', name: 'Written by you', group: 'Who', blank: false, yes: 'you', no: 'somebody else', say: v => (v ? 'from you' : 'from somebody else') },
  { id: 'from_bot', name: 'Written by a bot', group: 'Who', blank: true, yes: 'a bot or integration', no: 'a person', say: v => (v ? 'from a bot' : 'from a person') },
  { id: 'channel', name: 'In a channel', group: 'Where', blank: [], edit: list('Channels', findChannelNames, undefined, 'The name as you see it. * stands for anything, as in Ops*.'), say: v => 'in ' + or(arr(v)) },
  { id: 'team', name: 'In a team', group: 'Where', blank: [], edit: list('Teams', findTeams, undefined, 'A direct message is in no team.'), say: v => 'in the team ' + or(arr(v)) },
  { id: 'dm', name: 'Direct message or channel', group: 'Where', blank: true, yes: 'a direct message', no: 'a channel', say: v => (v ? 'in a direct message' : 'in a channel') },
  { id: 'channel_type', name: 'Kind of channel', group: 'Where', blank: ['public'], say: v => 'in a ' + or(arr(v).map(t => (TYPES.find(([id]) => id === t) || [t, t])[1].toLowerCase())) + (arr(v).some(t => ['dm', 'group'].includes(t)) ? '' : ' channel'),
    edit: (v, set, redraw) => h('div.seg', { role: 'group', 'aria-label': 'Kind of channel' }, TYPES.map(([id, name]) => h('button' + (arr(v).includes(id) ? '.on' : ''), { type: 'button', 'aria-pressed': String(arr(v).includes(id)), onclick: () => { set(arr(v).includes(id) ? arr(v).filter(x => x !== id) : [...arr(v), id]); redraw(); } }, name))) },
  { id: 'is_thread', name: 'In a thread', group: 'Where', blank: true, yes: 'an answer in a thread', no: 'the start of something', say: v => (v ? 'in a thread' : 'outside a thread') },
  { id: 'following', name: 'In a thread you follow', group: 'Where', blank: true, yes: 'you follow it', no: 'you don’t', say: v => (v ? 'in a thread you follow' : 'in a thread you don’t follow') },
  { id: 'message', name: 'The text', group: 'What', blank: '', edit: message, say: v => { const w = patternToWords(v); return w ? 'with ' + or(w.map(quote)) : 'matching ' + short(v, 40); } },
  { id: 'has_file', name: 'With a file', group: 'What', blank: true, fixed: true, say: () => 'with a file' },
  { id: 'emoji', name: 'The emoji', group: 'What', reaction: true, blank: [], edit: list('Emoji', null, emojiName, 'The name, like eyes. * stands for anything.'), say: v => 'with ' + or(arr(v).map(e => ':' + e + ':')) },
  { id: 'reactor', name: 'Who reacted', group: 'Who', reaction: true, blank: [], edit: list('People', findPeople, username), say: v => 'by ' + or(arr(v).map(x => '@' + x)) },
  { id: 'time', name: 'Time and days', group: 'When', timed: true, blank: { after: '09:00', before: '17:30', days: WORK.split(',') },
    edit(v, set, redraw) {
      const days = arr(v.days).map(dayOf), put = more => set(Object.fromEntries(Object.entries({ ...v, days, ...more }).filter(([, x]) => x && x.length)));
      const time = (label, id) => h('input.input.st-time', { type: 'time', value: v[id] || '', 'aria-label': label, onchange: e => put({ [id]: e.target.value }) });
      return [h('div.row', time('From', 'after'), 'to', time('Until', 'before')), dayPicker(days, d => { put({ days: d }); redraw(); }), h('span.field-help', 'A time that ends before it starts is a night. No day picked is every day.')];
    },
    say: v => [v.after && v.before ? 'between ' + v.after + ' and ' + v.before : v.after ? 'after ' + v.after : v.before ? 'before ' + v.before : '', arr(v.days).length ? sayDays(arr(v.days).map(dayOf)) : ''].filter(Boolean).join(' ') },
  { id: 'viewing', name: 'While you are reading it', group: 'When', blank: false, yes: 'you have the channel open', no: 'you don’t', say: v => (v ? 'while you have the channel open' : 'while you are not in the channel'), help: 'Only matterbox in a terminal on the same machine tells this.' },
  { id: 'state', name: 'Something it remembers', group: 'When', timed: true, blank: [{ key: '', exists: true }], edit: state, say: v => 'if ' + and(arr(v).map(sayState)) },
  { id: 'not', name: 'Except when', group: 'Except', timed: true, blank: {}, say: v => (sayMatch(v) ? 'except one ' + sayMatch(v) : '') },
];
const byID = new Map(CONDITIONS.map(c => [c.id, c]));
export const condition = id => byID.get(id);
// conditionsFor are those that can go with what a rule reacts to.
export const conditionsFor = (rule, isIn) => CONDITIONS.filter(c => (isTimed(rule) ? c.timed : !c.reaction || isReaction(rule)) && !(isIn && ['not', 'state'].includes(c.id)));

// An exception with several conditions only holds when all of them do.
function sayMatch(m) { return CONDITIONS.filter(c => c.id !== 'not' && m[c.id] != null && !(Array.isArray(m[c.id]) && !m[c.id].length) && m[c.id] !== '').map(c => c.say(m[c.id])).filter(Boolean).join(' '); }

// onOff is the form of a condition with two sides.
export function edit(c, v, set, redraw) {
  if (c.fixed) return null;
  const body = c.yes ? segments(c.name, [[true, c.yes], [false, c.no]], !!v, x => { set(x); redraw(); }) : c.edit(v, set, redraw);
  return [body, c.help && h('span.field-help', c.help)];
}

// ---- how often
const BY = { frequency: [['global', 'together'], ['channel', 'per channel'], ['author', 'per person']], cooldown: [['global', 'in total'], ['channel', 'per channel'], ['author', 'per person'], ['team', 'per team']] };
const by = (kind, v, set) => choose('Counted', BY[kind], v.by || 'global', x => { const next = { ...v, by: x }; if (x === 'global') delete next.by; set(next); });
export const LIMITS = [
  { id: 'cooldown', name: 'Then leave me alone', desc: 'Once it did its work, it waits', blank: { every: '1h' }, say: v => 'at most once every ' + sayLength(v.every).replace(/^1 /, '') + ({ channel: ' per channel', author: ' per person', team: ' per team' }[v.by] || ''),
    edit: (v, set) => h('div.row.ru-wrap', 'At most once every', length('Every', v.every, every => set(v = { ...v, every })), by('cooldown', v, x => set(v = x))) },
  { id: 'frequency', name: 'Only when it piles up', desc: 'It waits until it happened a few times', blank: { count: 3, within: '10m' }, say: v => 'once it happened ' + v.count + ' times within ' + sayLength(v.within).replace(/^(minute|hour|day)$/, 'a $1').replace('a hour', 'an hour') + ({ channel: ' in one channel', author: ' by one person' }[v.by] || ''),
    edit: (v, set) => h('div.row.ru-wrap', h('input.input.st-number', { type: 'number', min: 1, value: v.count, 'aria-label': 'Times', oninput: e => set(v = { ...v, count: Math.max(1, Math.round(Number(e.target.value) || 1)) }) }), 'times within', length('Within', v.within, within => set(v = { ...v, within })), by('frequency', v, x => set(v = x))) },
];

// ---- then
const FILL = [['author', '{{ .author }}'], ['channel', '{{ .channel }}'], ['message', '{{ .message }}'], ['link', '{{ .permalink }}'], ['today', '{{ today }}'], ['time', '{{ now.Format "15:04" }}']], TIMED_FILL = FILL.slice(4);
// template is a field with buttons for what can be filled in from the message.
function template(label, value, set, { rows = 0, placeholder = '', isTimed: timed = false, help } = {}) {
  const el = rows ? h('textarea.input', { rows, placeholder, 'aria-label': label, oninput: () => set(el.value) }, value || '') : h('input.input', { type: 'text', value: value || '', placeholder, 'aria-label': label, autocomplete: 'off', oninput: () => set(el.value) });
  const put = text => { el.setRangeText(text, el.selectionStart, el.selectionEnd, 'end'); el.focus(); set(el.value); };
  return h('div.field', h('span.field-label', label), el, h('div.ru-fill', h('span', 'Fill in'), (timed ? TIMED_FILL : FILL).map(([name, text]) => h('button', { type: 'button', title: text, onclick: () => put(text) }, name))), help && h('span.field-help', help));
}
const triState = (label, v, set, usual) => choose(label, [['', usual], ['yes', 'Yes'], ['no', 'No']], v == null ? '' : v ? 'yes' : 'no', x => set(x === '' ? undefined : x === 'yes'));
function headers(v, set, redraw) {
  const all = Object.entries(v || {}), put = next => set(next.length ? Object.fromEntries(next) : undefined);
  return h('div.field', h('span.field-label', 'Headers'), all.map(([name, value], i) => h('div.ru-line', input('Header', name, x => { all[i] = [x, all[i][1]]; put(all); }, { placeholder: 'Authorization', mono: true }), input('Value', value, x => { all[i] = [all[i][0], x]; put(all); }, { placeholder: 'Bearer ${MY_TOKEN}', mono: true }),
    h('button.btn.ghost.sq', { type: 'button', 'aria-label': 'Remove ' + name, onclick: () => { put(all.filter((_, j) => j !== i)); redraw(); } }, icon('x')))),
  h('div', h('button.btn.ghost', { type: 'button', disabled: all.some(([n]) => !n), onclick: () => { put([...all, ['', '']]); redraw(); } }, icon('plus'), 'Add a header')), h('span.field-help', 'Write ${NAME} for a token: the daemon takes it from its environment, so it isn’t in the file.'));
}

export const ACTIONS = [
  { type: 'notify', name: 'Notify your phone', icon: 'bell', desc: 'Through Telegram', needsPost: true, blank: {},
    say: a => (a.urgent ? 'notify your phone, even in quiet hours' : 'notify your phone'),
    edit: (a, set) => [h('div.ru-two', field('Summarize', triState('Summarize', a.summarize, v => set({ summarize: v }), 'As under Your phone')), field('Another chat', input('Chat id', a.chat_id, v => set({ chat_id: v }), { placeholder: 'your own chat' }), 'The id of a Telegram chat')),
      h('label.st-check', h('input', { type: 'checkbox', checked: !!a.urgent, onchange: e => set({ urgent: e.target.checked }) }), h('span', 'Urgent: also in quiet hours, for muted channels and on Do not disturb'))] },
  { type: 'send', name: 'Send a message', icon: 'send', desc: 'As you, in Mattermost', blank: { text: '' },
    say: (a, timed) => (a.channel ? 'send a message to ' + a.channel : a.thread ? 'answer in the thread' : timed ? 'send a message' : 'answer in the channel') + (a.text ? ', ' + quote(short(a.text)) : ''),
    edit: (a, set, redraw, timed) => [template('Text', a.text, v => set({ text: v }), { rows: 3, isTimed: timed, placeholder: timed ? 'Standup in 15 minutes ⏰' : 'Thanks {{ .author }}, I’ll have a look' }),
      h('div.field', h('span.field-label', 'Where to'), timed ? null : segments('Where to', [['here', 'The same channel'], ['thread', 'The thread'], ['other', 'Somewhere else']], a.channel != null ? 'other' : a.thread ? 'thread' : 'here', v => { set({ channel: v === 'other' ? '' : undefined, thread: v === 'thread' || undefined }); redraw(); }),
        (timed || a.channel != null) && chipList({ name: 'Channel or person', values: arr(a.channel), placeholder: 'team/channel or @person', suggest: async q => [...findChannels(q), ...(q ? (await findPeople(q)).map(p => ({ ...p, value: '@' + p.value })) : [])], onChange: v => { set({ channel: v.at(-1) || '' }); redraw(); } })),
      h('span.field-help', 'Everybody sees this as a message from you. It doesn’t answer your own messages.')] },
  { type: 'react', name: 'Add a reaction', icon: 'smile', desc: 'An emoji from you', needsPost: true, blank: { emoji: 'eyes' }, say: a => 'react with :' + (a.emoji || '…') + ':', edit: (a, set) => field('Emoji', input('Emoji', a.emoji, v => set({ emoji: emojiName(v) }), { placeholder: 'eyes' }), 'The name, without colons') },
  { type: 'mark_read', name: 'Mark the channel as read', icon: 'check-check', desc: 'With everything in it', needsPost: true, blank: {}, say: () => 'mark the channel as read' },
  { type: 'exec', name: 'Run a program', icon: 'code', desc: 'On the machine of the daemon', outside: true, blank: { command: [] }, say: a => 'run ' + (arr(a.command)[0] || 'a program').split('/').at(-1),
    edit(a, set, redraw) {
      const all = arr(a.command).length ? arr(a.command) : [''], put = (i, v) => { all[i] = v; set({ command: [...all] }); };
      return field('Command', h('div.ru-lines', all.map((x, i) => h('div.ru-line', h('textarea.input.mono', { rows: x.split('\n').length, 'aria-label': i ? 'Argument ' + i : 'Program', spellcheck: false, placeholder: i ? 'An argument' : '/home/me/bin/page-me.sh', oninput: e => { e.target.rows = e.target.value.split('\n').length; put(i, e.target.value); } }, x),
        i > 0 && h('button.btn.ghost.sq', { type: 'button', 'aria-label': 'Remove argument ' + i, onclick: () => { set({ command: all.filter((_, j) => j !== i) }); redraw(); } }, icon('x')))),
      h('div', h('button.btn.ghost', { type: 'button', onclick: () => { set({ command: [...all, ''] }); redraw(); } }, icon('plus'), 'Add an argument'))),
      'The program, and each argument in a field of its own. No shell is between them, so spaces and quotes are safe. {{ .author }} and {{ .message }} are filled in. The program also gets the message as JSON on its input, and has 30 seconds.');
    } },
  { type: 'webhook', name: 'Call a webhook', icon: 'zap', desc: 'Send the message to another system', outside: true, blank: { url: '' }, say: a => { let host = 'a webhook'; try { host = new URL(a.url).host; } catch (e) { /* not typed yet */ } return 'send it to ' + host; },
    edit: (a, set, redraw) => [field('Address', input('Address', a.url, v => set({ url: v }), { placeholder: 'https://hooks.example.com/incidents', mono: true }), 'It gets the message as JSON, with a POST.'), headers(a.headers, v => set({ headers: v }), redraw)] },
  { type: 'state_set', name: 'Remember something', icon: 'database', desc: 'For another rule, or the next time', group: 'Notes between rules', blank: { key: '', value: '1' }, say: a => 'remember ' + quote(a.key || '…'),
    edit: (a, set, redraw, timed) => [template('Name', a.key, v => set({ key: v }), { placeholder: 'greeted:{{ today }}', isTimed: timed }), field('Value', input('Value', a.value, v => set({ value: v })))] },
  { type: 'state_incr', name: 'Count', icon: 'plus', desc: 'Adds one to a number it remembers', group: 'Notes between rules', blank: { key: '' }, say: a => 'count ' + quote(a.key || '…'),
    edit: (a, set) => h('div.ru-two', field('Name', input('Name', a.key, v => set({ key: v }), { placeholder: 'deploy_failures', mono: true })), field('Add', h('input.input', { type: 'number', value: a.by ?? 1, 'aria-label': 'Add', oninput: e => set({ by: Math.round(Number(e.target.value)) || undefined }) }))) },
  { type: 'state_del', name: 'Forget something', icon: 'x', desc: 'Takes a note away', group: 'Notes between rules', blank: { key: '' }, say: a => 'forget ' + quote(a.key || '…'), edit: (a, set) => field('Name', input('Name', a.key, v => set({ key: v }), { placeholder: 'deploy_failures', mono: true })) },
  { type: 'log', name: 'Write to the log', icon: 'file-text', desc: 'To see that it works', blank: { text: '' }, say: () => 'write to the log', edit: (a, set) => field('Text in front', input('Text', a.text, v => set({ text: v }))) },
];
export const action = type => ACTIONS.find(a => a.type === type) || { type, name: type, icon: 'circle-alert', say: () => type, blank: {} };

// describe tells in a sentence what a rule does: {when, then}.
export function describe(r) {
  const m = r.match || {}, limits = LIMITS.filter(l => m[l.id]).map(l => l.say(m[l.id])), what = sayMatch(m), not = m.not ? condition('not').say(m.not) : '';
  const start = isTimed(r) ? saySchedule(r.schedule) : 'when there is ' + or(eventsOf(r).map(id => (EVENTS.find(e => e.id === id) || { say: id }).say));
  const when = [start, what, not].filter(Boolean).join(' ') + (limits.length ? ', ' + limits.join(', ') : '');
  const then = and(arr(r.actions).map(a => action(a.type).say(a, isTimed(r))));
  return { when: when[0].toUpperCase() + when.slice(1), then: (then || 'do nothing yet') + (r.stop ? ', and skip the rules below' : '') };
}

// ---- to start from
export const NOTIFY = [
  { name: 'mentions', match: { mention: true }, actions: [{ type: 'notify' }] },
  { name: 'direct messages', match: { dm: true }, actions: [{ type: 'notify' }] },
];
export const TEMPLATES = [
  { name: 'Mentions on my phone', icon: 'at-sign', desc: 'Notify me when somebody writes my name', rule: NOTIFY[0] },
  { name: 'Wake me up', icon: 'triangle-alert', desc: 'Certain words in certain channels get through quiet hours', rule: { name: 'urgent', stop: true, match: { channel: [], message: wordsToPattern(['sev-1', 'outage']) }, actions: [{ type: 'notify', urgent: true, summarize: false }] } },
  { name: 'Quiet the bots', icon: 'bot', desc: 'Mark a channel as read when a bot writes there without naming you', rule: { name: 'quiet bots', match: { channel: [], from_bot: true, not: { mention: true } }, actions: [{ type: 'mark_read' }] } },
  { name: 'A build that fails', icon: 'git-merge', desc: 'What GitLab, Jira or a monitor posts, in office hours', rule: { name: 'failed builds', match: { from_bot: true, message: wordsToPattern(['pipeline failed', 'has failed']), time: { after: '08:00', before: '18:00', days: WORK.split(',') } }, actions: [{ type: 'notify', summarize: false }] } },
  { name: 'A daily message', icon: 'timer', desc: 'The standup, the lunch, the timesheets', rule: { name: 'standup', on: ['schedule'], schedule: { cron: '45 8 * * 1-5' }, match: {}, actions: [{ type: 'send', channel: '', text: 'Standup in 15 minutes ⏰' }] } },
  { name: 'Three times is a problem', icon: 'layers', desc: 'Only when errors pile up, and then once an hour', rule: { name: 'errors pile up', match: { channel: [], message: wordsToPattern(['error']), frequency: { count: 3, within: '10m', by: 'channel' }, cooldown: { every: '1h' } }, actions: [{ type: 'notify' }] } },
  { name: 'Desktop notification', icon: 'monitor-smartphone', desc: 'Runs notify-send on Linux when you are mentioned', outside: true, rule: { name: 'desktop', match: { mention: true, viewing: false }, actions: [{ type: 'exec', command: ['notify-send', '{{ .author }} mentioned you', '{{ .message }}'] }] } },
  { name: 'Done with an emoji', icon: 'smile', desc: 'React with eyes on your phone and the channel is read', rule: { name: 'eyes means read', on: ['reaction'], match: { emoji: ['eyes'], reactor: ['$me'] }, actions: [{ type: 'mark_read' }] } },
];
