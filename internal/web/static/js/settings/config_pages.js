// The settings that live in config.yaml, which the terminal and the daemon read too.
import { h } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import { ago, plural } from '../lib/fmt.js';
import { store } from '../store.js';
import { app } from '../ctx.js';
import { copyText } from '../content.js';
import { config } from './config.js';
import { chipList, put, toggle } from './rows.js';
import { findChannels, findCombined, findPeople, username } from './people.js';

const AUTO_OFF = [['auto', 'when it can'], ['off', 'off']];
const isLocal = url => { try { return ['localhost', '127.0.0.1', '[::1]'].includes(new URL(url).hostname); } catch (e) { return false; } };

// command is a shell command to copy.
export const command = text => h('span.st-command', h('code', text), h('button.btn.ghost.sq', { type: 'button', title: 'Copy', 'aria-label': 'Copy the command', onclick: () => copyText(text, 'Copied') }, icon('copy')));

// daemonCard tells whether `matterbox listen` runs, and what to do when it doesn't or is behind.
export function daemonCard(d, { rules = null } = {}) {
  const say = (kind, sign, title, ...kids) => h('div.st-daemon.' + kind, icon(sign), h('div', h('b', title), ...kids));
  if (store.demo) return say('info', 'info', 'The demo has no daemon', h('p', 'With your own account, matterbox listen runs in the background here and does this work.'));
  if (!d.running) return say('warn', 'triangle-alert', 'matterbox listen is not running', h('p', 'It is the part that watches your messages when no window is open: it sends the notifications to your phone and runs the rules. Start it in a terminal:'), command(d.start));
  const facts = ['Running for ' + ago(d.started).replace(' ago', ''), rules === null || !d.rules ? '' : plural(d.rules, 'rule') + ' active'].filter(Boolean).join(', ');
  if (d.error) return say('err', 'circle-alert', 'matterbox listen kept its old rules', h('p', d.error));
  if (d.stale) return say('warn', 'refresh-cw', 'matterbox listen has older settings', h('p', facts + '. It reads its rules again by itself, but these settings only when it starts:'), command(d.restart));
  return say('ok', 'circle-check', 'matterbox listen is running', h('p', facts + '.'), d.log && h('details', h('summary', 'Follow its log'), command(d.log)));
}

const block = (section, name, desc, render) => ({ name, desc, section, wide: true, render });

export function configPages({ redraw, make }) {
  const { onOff, choice, select, number, text, list, save } = make;

  // ---- the sidebar: combined channels and local teams
  function groupCard(path, all, i, fields) {
    const g = all[i], change = more => save(path, now => (now || []).map((x, j) => (j === i ? { ...x, ...more } : x)));
    const rename = h('input.input.st-gname', { type: 'text', value: g.name, 'aria-label': 'Name', autocomplete: 'off', onchange: () => {
      const name = rename.value.trim();
      if (!name || all.some((x, j) => j !== i && x.name === name)) { app.ui.toast(name ? 'There is one with that name already' : 'It needs a name', { kind: 'err' }); rename.value = g.name; return; }
      change({ name });
    } });
    return h('div.st-group', h('div.row', rename, h('button.btn.ghost.sq', { type: 'button', title: 'Delete', 'aria-label': 'Delete ' + g.name, onclick: async () => {
      let gone = g;
      if (!await put({ [path]: now => { gone = now[i]; return now.filter((_, j) => j !== i); } })) return;
      redraw(path);
      app.ui.toast(gone.name + ' is gone from the sidebar', { action: { label: 'Undo', run: () => save(path, now => [...(now || []).slice(0, i), gone, ...(now || []).slice(i)]) } });
    } }, icon('trash-2'))), fields(g, change));
  }
  const field = (label, help, node) => h('div.field', h('span.field-label', label), node, help && h('span.field-help', help));
  const people = (g, change) => field('People', '', chipList({ name: 'People', values: g.members || [], placeholder: 'Add a person', clean: username, suggest: findPeople, onChange: members => change({ members }) }));
  const hide = (label, on, set) => h('label.st-check', toggle(label, on, set), h('span', label));
  const fresh = (all, name) => { let n = 1, s = name; while (all.some(x => x.name === s)) s = name + ' ' + ++n; return s; };
  const groups = (path, word, empty, fields, blank) => {
    const all = config.get(path) || [];
    return h('div.st-groups', all.map((_, i) => groupCard(path, all, i, fields)), !all.length && h('p.st-none', empty),
      h('div', h('button.btn', { type: 'button', onclick: () => save(path, now => [...(now || []), { name: fresh(now || [], word), ...blank }]) }, icon('plus'), 'New ' + word.toLowerCase())));
  };
  const sidebar = () => [
    { path: 'combined_channels', ...block('Combined channels', 'Several conversations read as one', 'Good for the direct messages of bots, or the channels of one project. It is on top of your direct messages; an answer goes to the conversation the message came from', () =>
      groups('combined_channels', 'Combined', 'None yet.', (g, change) => [
        people(g, change), field('Channels', '', chipList({ name: 'Channels', values: g.channels || [], placeholder: 'Add a channel', suggest: findChannels, onChange: channels => change({ channels }) })),
        hide('Leave these direct messages out of the list itself', !!g.hide_members, hide_members => change({ hide_members })),
      ], { members: [], channels: [], hide_members: false })) },
    { path: 'local_teams', ...block('Teams of your own', 'A tab with what belongs together', 'For a project that runs over several teams, or the people you work with most. Only you see it', () =>
      groups('local_teams', 'Team', 'None yet.', (g, change) => [
        people(g, change),
        field('Channels', '', chipList({ name: 'Channels', values: (g.channels || []).map(c => c.channel), placeholder: 'Add a channel', suggest: findChannels, onChange: names => change({ channels: names.map(channel => (g.channels || []).find(c => c.channel === channel) || { channel, name: '' }) }) })),
        (g.channels || []).length > 0 && h('div.st-aliases', h('span.field-help', 'Names in this tab, when you want shorter ones'), g.channels.map(c => h('label', h('span.mono', c.channel), h('input.input', { type: 'text', value: c.name || '', placeholder: 'as it is', 'aria-label': 'Name for ' + c.channel, onchange: e => change({ channels: g.channels.map(x => (x === c ? { ...c, name: e.target.value.trim() } : x)) }) })))),
        field('Combined channels', '', chipList({ name: 'Combined channels', values: g.combined || [], placeholder: 'Add one', suggest: findCombined, onChange: combined => change({ combined }) })),
        hide('Leave them out of their usual tabs', !!g.hide, on => change({ hide: on })),
      ], { members: [], channels: [], combined: [], hide: false })) },
  ];

  // ---- notifications on the phone
  const quiet = {
    path: 'listen.quiet_hours', name: 'Quiet hours', desc: 'Nothing is sent in these hours. The messages wait in the feed', section: 'When', isChanged: () => config.isChanged('listen.quiet_hours'), reset: () => save('listen.quiet_hours', null), change: () => {},
    render() {
      const [from = '', until = ''] = (config.get('listen.quiet_hours') || '').split('-');
      const time = (value, label) => h('input.input.st-time', { type: 'time', value, 'aria-label': label, onchange: both });
      const a = time(from, 'From'), b = time(until, 'Until');
      function both() { if (a.value && b.value) save('listen.quiet_hours', a.value + '-' + b.value); else if (!a.value && !b.value) save('listen.quiet_hours', ''); }
      return h('span.st-val', from ? '' : h('button.btn.ghost', { type: 'button', onclick: () => save('listen.quiet_hours', '22:00-08:00') }, 'At night'), a, 'to', b, from && h('button.btn.ghost.sq', { type: 'button', title: 'No quiet hours', 'aria-label': 'No quiet hours', onclick: () => save('listen.quiet_hours', '') }, icon('x')));
    },
  };
  const ownRules = () => config.view.rules > 0;
  const phone = () => [
    { path: 'daemon', ...block('Background', 'The daemon', '', () => daemonCard(config.view.daemon)) },
    { ...block('Background', 'Telegram', 'Notifications arrive as messages of a bot of your own. Answer one and your answer is in the channel', () => {
      const isOn = config.secret('telegram.bot_token').set && config.get('telegram.chat_id');
      return h('div.row', isOn ? h('span.st-on', icon('circle-check'), 'Connected') : h('span.dim', 'Not set up yet'), h('button.btn' + (isOn ? '' : '.primary'), { type: 'button', onclick: () => app.go('/settings/connections/telegram') }, isOn ? 'Change' : 'Set up Telegram'));
    }) },
    ownRules() ? { ...block('What', 'Your own rules decide what is sent', '', () => h('div.row', h('span.dim', 'The two switches for mentions and direct messages work while you have no rules.'), h('button.btn', { type: 'button', onclick: () => app.go('/settings/rules') }, 'Open the rules'))) }
      : onOff('listen.notify_on_mention', 'Mentions', 'When somebody writes your name', 'What'),
    onOff('listen.notify_dms', 'Direct messages', ownRules() ? 'A rule also stays silent on a direct message while this is off' : 'Every direct message', 'What', false),
    onOff('listen.summarize', 'Summarize', 'The model tells in one or two sentences what it is about. Without a model you get the message itself', 'What'),
    number('listen.notify_delay_seconds', 'Wait first', 'Read it on your computer in this time and your phone stays silent', 'When', { step: 10, unit: 'seconds', zero: 'send at once' }),
    quiet,
    onOff('listen.respect_mutes', 'Leave muted channels out', '', 'When'), onOff('listen.respect_dnd', 'Not while you are on Do not disturb', '', 'When'),
    onOff('listen.two_way', 'Answer from Telegram', 'Reply to a notification, tap a button, or send /search, /unread or /digest', 'Telegram'),
    text('listen.notify_prompt', 'Instructions for the summary', 'What the model is told before it sees the messages', 'Telegram', { area: 5 }),
  ];

  // ---- the model
  const connected = (name, desc, id, detail) => block('Servers', name, desc, () => h('div.row', h('span.st-server.mono', detail), h('button.btn', { type: 'button', onclick: () => app.go('/settings/connections/' + id) }, 'Set up and test')));
  const ai = () => [
    connected('Chat model', 'Writes the summaries, answers questions, shortens notifications', 'summary', config.get('summary.model') + ' at ' + config.get('summary.endpoint')),
    connected('Search by meaning', 'Finds “the certificate expired” when you search for “TLS problem”', 'embeddings', config.get('embeddings.model') + ' at ' + config.get('embeddings.endpoint')),
    !isLocal(config.get('summary.endpoint')) && { ...block('Servers', 'Your messages leave this machine', '', () => h('p.st-warn', icon('triangle-alert'), 'What you summarize or ask about is sent to ' + config.get('summary.endpoint') + '.')) },
    text('summary.prompt', 'Instructions for summaries', '', 'Summaries', { area: 7 }),
    text('ai_search.prompt', 'Instructions for questions', 'How the model searches. Left as it is, it improves with every update of matterbox', 'Questions', { area: 9 }),
    number('ai_search.max_steps', 'Searches per question', 'After this many the model has to answer with what it has', 'Questions', { min: 1, unit: 'at most' }),
    number('ai_search.timeout_minutes', 'Time per question', 'Raise it for a slow model', 'Questions', { min: 1, unit: 'minutes' }),
    number('search.recency_half_life_days', 'Newer first', 'After this many days a message counts half as much in the results. Takes effect after a restart', 'Search', { min: 1, step: 10, unit: 'days' }),
    number('embeddings.dim', 'Numbers per message', 'Fewer take less room on disk. After a change every message is indexed again', 'Search by meaning', { step: 64, unit: 'numbers', zero: 'as the model gives them' }),
    onOff('embeddings.auto_index', 'Index in the background', 'The terminal app does it while it is open. Without it, run matterbox embed', 'Search by meaning'),
  ].filter(Boolean);

  // ---- reading and writing
  const reading = () => [
    number('mark_read_delay_seconds', 'Mark a channel as read after', 'A quick look leaves it unread', 'Reading', { unit: 'seconds', zero: 'at once' }),
    number('group_message_seconds', 'Group messages of one person', 'Within this time the name and picture show once', 'Reading', { step: 30, unit: 'seconds', zero: 'never' }),
    number('collapse_long_messages', 'Fold a message longer than', '', 'Reading', { unit: 'lines', zero: 'never' }),
    number('collapse_preview_lines', 'Lines that stay when folded', '', 'Reading', { min: 1, unit: 'lines' }),
    onOff('date_separators', 'A line between days', '', 'Reading'), onOff('custom_status', 'What people say they are doing', 'The status text and emoji next to a name', 'Reading'),
    onOff('feed_show_muted', 'Muted channels in the feed', '', 'Reading', false),
    list('reactions', 'Quick reactions', 'The first three are on the bar over a message, all of them in the picker', 'Writing', { placeholder: 'An emoji, like tada', clean: x => x.trim().replaceAll(':', '') }),
    list('kaomoji_options', 'Your own kaomoji', 'For /kaomoji, after the ones that come with matterbox', 'Writing', { placeholder: '(＾▽＾)' }),
    select('giphy.rendition', 'Size of a Giphy picture', 'For a pasted link', 'Writing', [['fixed_height', '200 pixels high'], ['fixed_height_small', '100 pixels high'], ['fixed_width', '200 pixels wide'], ['downsized', 'its own size, up to 2 MB'], ['downsized_medium', 'its own size, up to 5 MB'], ['original', 'the original']]),
    onOff('sql_tab', 'SQL on the message cache', 'A page to query your messages with, read only', 'Extra', false),
  ];

  // ---- the terminal app
  const terminal = () => [
    onOff('mouse', 'Mouse', 'Off gives you back the selection of the terminal itself', 'Terminal'), onOff('attach_on_drop', 'Attach a dropped file', 'A terminal pastes the path of it', 'Terminal'),
    text('download_dir', 'Folder for downloads', '', 'Terminal', { mono: true }),
    select('code_theme', 'Colours of code', '', 'Terminal', codeThemes()),
    choice('emoji_images', 'Custom emoji as pictures', 'In Kitty, Ghostty and terminals like it', 'Pictures', AUTO_OFF), choice('image_thumbnails', 'Pictures between the messages', '', 'Pictures', AUTO_OFF), choice('file_previews', 'The first lines of a file', '', 'Pictures', AUTO_OFF),
    choice('image_click', 'A click on a picture', '', 'Pictures', [['preview', 'shows it large'], ['open', 'opens it outside'], ['download', 'saves it'], ['off', 'nothing']]),
    onOff('animations.custom_emoji', 'Moving emoji', '', 'Motion'), onOff('animations.inline_images', 'Moving pictures', '', 'Motion'), onOff('animations.image_preview', 'Moving pictures, shown large', '', 'Motion'),
    onOff('animations.native_animation', 'Let the terminal do the moving', 'An experiment: some terminals show a still or empty picture', 'Motion', false),
  ];
  const codeThemes = () => { const now = config.get('code_theme'), names = ['monokai', 'dracula', 'github-dark', 'github', 'gruvbox', 'nord', 'catppuccin-mocha', 'catppuccin-latte', 'tokyonight-night', 'everforest-dark']; return [...new Set([now, ...names])].map(n => [n, n]); };

  // ---- about
  const info = (name, value, section, desc) => ({ name, desc, section, render: () => h('span.st-val', value) });
  const about = () => [
    info('Version', store.version || 'dev', 'matterbox'), info('Mattermost', store.serverURL || (store.demo ? 'the demo company' : '–'), 'matterbox'), info('Signed in as', '@' + store.self().username, 'matterbox'),
    { name: 'Settings file', desc: 'Everything here that the terminal has too. You can edit it by hand; your comments stay', section: 'matterbox', render: () => command(config.view.path) },
    onOff('update_check.enabled', 'Look for a new version', 'Once a day. It asks for a file and sends nothing about you', 'What leaves this machine'),
    onOff('telemetry.enabled', 'Usage and error reports', 'Anonymous: which features are used and what went wrong, never a message or a name', 'What leaves this machine', false),
  ];
  return { sidebar, phone, ai, reading, terminal, about };
}
