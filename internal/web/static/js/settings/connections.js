// Connections to other services: an overview with how each is doing, and a guide per service that says where to find what
// it needs, tries it, and only then saves it.
import { h, safe } from '../lib/dom.js';
import { icon } from '../lib/icons.js';
import api from '../lib/api.js';
import { store } from '../store.js';
import { app } from '../ctx.js';
import { config } from './config.js';
import { chipList, keepFocus, segments, toggle } from './rows.js';
import { command } from './config_pages.js';

const web = url => (/^https?:\/\//i.test(url) ? url : url && 'https://' + url).replace(/\/+$/, '');
const link = (url, ...kids) => (safe(url) ? h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, ...kids) : h('span', ...kids));
const button = (url, label) => (safe(url) ? h('a.btn', { href: url, target: '_blank', rel: 'noopener noreferrer' }, icon('external-link'), label) : h('span.btn', { 'aria-disabled': 'true', disabled: true }, icon('external-link'), label));
const steps = (...lines) => h('ol.gd-do', lines.filter(Boolean).map(l => h('li', l)));
const isHere = url => /^https?:\/\/(localhost|127\.|\[::1\])/i.test(web(url));
// glabCard tells that the sign-in of glab is enough, for the address that is filled in. That can come from a message, so
// only a plain host goes into the command.
function glabCard(g) {
  const url = web(g.value('gitlab.base_url') || ''), host = URL.canParse(url) ? new URL(url).host : '', isIn = config.secret('gitlab.token').from === 'glab' && url === web(config.get('gitlab.base_url') || '');
  if (isIn) return h('div.gd-glab.on', icon('circle-check'), h('div', h('b', 'You are signed in with glab'), h('p', 'matterbox uses that, so there is no token to make or paste. After a new sign-in with glab, restart matterbox. A token you paste below goes first.')));
  return h('div.gd-glab', icon('code'), h('div', h('b', 'You use glab? That works'), h('p', 'matterbox takes the sign-in of glab, the command line tool of GitLab, on the machine where matterbox runs. ' + (config.secret('gitlab.token').set ? 'The token you have now goes first; without it glab is used.' : 'Leave the token empty and try the connection.')),
    h('p', 'Not signed in there yet? Run this and choose ', h('b', 'Token'), ' when it asks how. A sign-in through the browser doesn’t work here.'), command('glab auth login' + (/^[\w.-]+(:\d+)?$/.test(host) ? ' --hostname ' + host : ''))));
}
const note = (sign, ...kids) => h('p.gd-note', icon(sign), h('span', ...kids));

// The ways to run a model. All of them speak the API of OpenAI.
const MODEL_SERVERS = {
  summary: [
    { id: 'llama', name: 'llama.cpp', desc: 'On this machine, one model per server', endpoint: 'http://127.0.0.1:8321', run: 'llama-server -m model.gguf --port 8321', how: 'Start it with a chat model you downloaded:' },
    { id: 'ollama', name: 'Ollama', desc: 'On this machine, fetches models by name', endpoint: 'http://localhost:11434', how: 'Ollama listens here once it is installed. Fetch a model with ollama pull and pick it below.' },
    { id: 'lmstudio', name: 'LM Studio', desc: 'On this machine, with a window', endpoint: 'http://localhost:1234', how: 'Load a model in LM Studio and start its server.' },
    { id: 'hosted', name: 'Another server', desc: 'A service, or a machine of your own', endpoint: '', how: 'Every server with an OpenAI-compatible API works. A service gives you the address and a key.' },
  ],
  embeddings: [
    { id: 'llama', name: 'llama.cpp', desc: 'On this machine, beside the chat model', endpoint: 'http://127.0.0.1:8322', run: 'llama-server -m embeddinggemma-300m-qat-Q8_0.gguf --embeddings --pooling mean --port 8322', how: 'It needs a server of its own, with an embedding model. How to pool depends on the model: mean for EmbeddingGemma, last for one like Qwen3-Embedding.' },
    { id: 'ollama', name: 'Ollama', desc: 'On this machine, fetches models by name', endpoint: 'http://localhost:11434', how: 'Fetch an embedding model with ollama pull and fill in its name below.' },
    { id: 'hosted', name: 'Another server', desc: 'A service, or a machine of your own', endpoint: '', how: 'Any server with the embeddings API of OpenAI works.' },
  ],
};

// A service: what it gives, when it is on, what turning it off writes, and its steps. g is the guide on screen (below).
const SERVICES = [
  {
    id: 'jira', name: 'Jira', icon: 'ticket', group: 'Tickets and code', what: 'See the ticket behind PROJ-123, and change its status, assignee or points without leaving the conversation.',
    test: true, isOn: () => !!(config.get('jira.base_url') && config.get('jira.email') && config.secret('jira.api_token').set), off: ['jira.base_url', 'jira.email', 'jira.api_token', 'jira.projects', 'jira.story_points_field'],
    steps: g => [
      { title: 'Where is your Jira?', isDone: () => !!g.value('jira.base_url'), body: [
        g.text('jira.base_url', 'Address', { placeholder: 'https://yourcompany.atlassian.net', url: true }), g.suggest('jira', 'jira.base_url', 'In your messages'), g.help('The first part of the address when you have a ticket open. It has to be Jira Cloud.')] },
      { title: 'Make a token', isDone: () => g.has('jira.api_token') && !!g.value('jira.email'), body: [
        steps(h('span', 'Open the page with your tokens at Atlassian.'), h('span', 'Choose ', h('b', 'Create API token'), ', not the one with scopes: that one goes to another address and doesn’t work here.'), 'Call it matterbox and pick how long it may last, a year at most.', 'Copy it and paste it here.'),
        button('https://id.atlassian.com/manage-profile/security/api-tokens', 'Your tokens at Atlassian'),
        g.text('jira.email', 'Email you sign in to Atlassian with', { placeholder: 'you@yourcompany.com', type: 'email' }), g.secret('jira.api_token', 'Token')] },
      { title: 'Try it', isDone: () => g.isOK(), body: [g.check()] },
      { title: 'Which projects?', isOptional: true, isDone: () => (g.value('jira.projects') || []).length > 0, body: [
        g.help('With a project here, a bare PROJ-123 in a message is a ticket too. Links to Jira always are.'),
        g.list('jira.projects', 'Projects', 'Add a project, like PROJ', async q => {
          const seen = g.found ? g.found.projects : [], all = (g.result && g.result.choices) || [];
          const rows = [...seen.map(p => ({ value: p.value, label: p.value, detail: [(all.find(c => c.id === p.value) || {}).name, 'in ' + p.count + ' messages'].filter(Boolean).join(', ') })), ...all.filter(c => !seen.some(p => p.value === c.id)).map(c => ({ value: c.id, label: c.id, detail: c.name }))];
          return rows.filter(r => (r.value + ' ' + r.detail).toLowerCase().includes(q.toLowerCase()));
        }, x => x.trim().toUpperCase()),
        h('details.gd-more', h('summary', 'Story points are missing or wrong'), g.text('jira.story_points_field', 'Field for story points', { placeholder: 'customfield_10016' }), g.help('matterbox finds the field by itself. Fill in its id only when it takes the wrong one.'))] },
    ],
  },
  {
    id: 'gitlab', name: 'GitLab', icon: 'git-merge', group: 'Tickets and code', what: 'See the state of a merge request in the message, read the diff, and comment, approve or merge from here.',
    test: true, isOn: () => !!(config.get('gitlab.base_url') && config.secret('gitlab.token').set), off: ['gitlab.base_url', 'gitlab.token'],
    steps: g => {
      let scope = 'api';
      const page = () => g.value('gitlab.base_url') && web(g.value('gitlab.base_url')) + '/-/user_settings/personal_access_tokens?name=matterbox&scopes=' + scope;
      return [
        { title: 'Where is your GitLab?', isDone: () => !!g.value('gitlab.base_url'), body: [
          g.text('gitlab.base_url', 'Address', { placeholder: 'https://gitlab.com', url: true }), g.suggest('gitlab', 'gitlab.base_url', 'In your messages'), g.help('Only the first part of the address, without a group or project.')] },
        { title: 'Sign in', isDone: () => g.has('gitlab.token') || g.isOK(), body: [
          g.live(() => glabCard(g)),
          h('div.gd-or', 'Or make a token for matterbox'),
          h('div.field', h('span.field-label', 'What should matterbox be able to do?'), g.live(() => segments('Scope', [['api', 'Read, comment, approve and merge'], ['read_api', 'Only read']], scope, v => { scope = v; g.paint(); }))),
          steps('Open the page with your tokens. The name and the scope are filled in.', 'Pick how long it may last and create the token.', 'Copy it and paste it here. GitLab shows it only once.'),
          g.live(() => button(page(), page() ? 'Your tokens at GitLab' : 'Fill in the address first')),
          g.secret('gitlab.token', 'Token')] },
        { title: 'Try it', isDone: () => g.isOK(), body: [g.check()] },
      ];
    },
  },
  {
    id: 'github', name: 'GitHub', icon: 'git-pull-request', group: 'Tickets and code', what: 'See the state and checks of a pull request in the message, and approve or merge it from here.',
    test: true, isOn: () => config.secret('github.token').set, off: ['github.base_url', 'github.token'], idle: 'Public repositories work without a token',
    steps: g => [
      { title: 'Make a token', isDone: () => g.has('github.token'), body: [
        g.help('Without one matterbox reads public repositories, sixty requests an hour. Signed in with gh on this machine? Then that is used and you are done.'),
        steps('Open the page with your classic tokens.', h('span', 'Choose ', h('b', 'Generate new token (classic)'), ', call it matterbox and tick ', h('b', 'repo'), '.'), 'Copy it and paste it here.'),
        g.live(() => button(web(g.value('github.base_url') || 'https://github.com') + '/settings/tokens', 'Your tokens at GitHub')), g.secret('github.token', 'Token'),
        h('details.gd-more', h('summary', 'Can it be a fine-grained token?'), h('p', 'Yes, with read and write on pull requests and contents, and read on commit statuses. GitHub doesn’t let such a token read the checks, so those can be missing.')),
        h('details.gd-more', h('summary', 'Your company has its own GitHub'), g.text('github.base_url', 'Address', { placeholder: 'https://github.com', url: true }))] },
      { title: 'Try it', isDone: () => g.isOK(), body: [g.check()] },
    ],
  },
  {
    id: 'telegram', name: 'Telegram', icon: 'send', group: 'On your phone', what: 'Notifications in a chat with a bot of your own. Answer there, and your answer is in Mattermost.',
    test: true, isOn: () => !!(config.secret('telegram.bot_token').set && config.get('telegram.chat_id')), off: ['telegram.bot_token', 'telegram.chat_id'], missing: g => !g.value('telegram.chat_id') && 'Pick the chat first, or the bot has nobody to write to.',
    steps: g => [
      { title: 'Make a bot', isDone: () => g.has('telegram.bot_token'), body: [
        steps(h('span', 'Open ', h('b', '@BotFather'), ' in Telegram, the bot that makes bots.'), h('span', 'Send ', h('code', '/newbot'), '.'), 'Give it a name, and a username that ends in bot.', 'It answers with a token. Paste it here.'),
        button('https://t.me/BotFather', 'Open BotFather'), g.secret('telegram.bot_token', 'Token')] },
      { title: 'Try it', isDone: () => g.isOK(), body: [g.check()] },
      { title: 'Which chat?', isDone: () => !!g.value('telegram.chat_id'), body: [
        g.live(() => {
          const bot = g.isOK() && /^@\w+$/.test(g.result.who) && g.result.who.slice(1), found = (g.result && g.result.choices) || [];
          return [h('p', 'A bot can only write to you after you wrote to it. Open the chat, press Start and look again.'),
            h('div.row', button(bot ? 'https://t.me/' + bot : '', bot ? 'Open @' + bot : 'Try the token first'), bot && h('button.btn', { type: 'button', onclick: () => g.test() }, icon('refresh-cw'), 'Look again')),
            found.length > 0 && h('div.gd-picks', { role: 'radiogroup', 'aria-label': 'Chat' }, found.map(c => h('button.gd-pick' + (String(g.value('telegram.chat_id')) === c.id ? '.on' : ''), { type: 'button', role: 'radio', 'aria-checked': String(String(g.value('telegram.chat_id')) === c.id), onclick: () => g.set('telegram.chat_id', c.id, true) }, icon('message-circle'), h('b', c.name || 'A chat'), h('small.mono', c.id))))];
        }),
        h('details.gd-more', h('summary', 'Fill it in yourself'), g.text('telegram.chat_id', 'Chat id, or @name of a public channel', { placeholder: '123456789' })),
        g.live(() => h('div.row', h('button.btn', { type: 'button', disabled: !(g.value('telegram.chat_id') && g.has('telegram.bot_token')), onclick: hello }, icon('send'), 'Send me a message'), said && h('span.' + (said.ok ? 'st-on' : 'st-err'), said.ok ? [icon('circle-check'), 'Sent. Is it on your phone?'] : said.error + '. ' + (said.hint || ''))))] },
    ],
  },
  {
    id: 'summary', name: 'Chat model', icon: 'wand-sparkles', group: 'AI', what: 'Summaries of what you missed, answers to questions about your messages, and short notifications.',
    test: true, isOn: () => config.isChanged('summary.endpoint') || config.secret('summary.api_key').set, off: ['summary.endpoint', 'summary.api_key', 'summary.model'], always: true, offWord: 'Back to the default',
    steps: g => model(g, 'summary'),
  },
  {
    id: 'embeddings', name: 'Search by meaning', icon: 'search', group: 'AI', what: 'Finds the message about an expired certificate when you search for a TLS problem.',
    test: true, isOn: () => config.isChanged('embeddings.endpoint') || config.secret('embeddings.api_key').set, off: ['embeddings.endpoint', 'embeddings.api_key', 'embeddings.model'], always: true, offWord: 'Back to the default',
    steps: g => [...model(g, 'embeddings'),
      { title: 'Index your messages', isOptional: true, body: [g.help('Each message is turned into numbers once. The terminal app does it while it is open; this does all of them now:'), command('matterbox embed'), g.help('With another model everything is indexed again.')] }],
  },
  {
    id: 'language_tool', name: 'LanguageTool', icon: 'check-check', group: 'Writing', what: 'Underlines spelling and grammar mistakes while you write, in many languages.',
    test: true, isOn: () => !!config.get('language_tool.enabled'), off: ['language_tool.enabled'], offWord: 'Turn off', save: { 'language_tool.enabled': true },
    steps: g => [
      { title: 'Run a server', isDone: () => g.isOK(), body: [
        g.help('LanguageTool is free and runs on your own machine, so what you write stays there. With Docker:'), command('docker run -d --restart unless-stopped -p 127.0.0.1:8010:8010 erikvl87/languagetool'),
        g.text('language_tool.server_url', 'Address', { placeholder: 'http://localhost:8010/v2', url: true }), g.help('It ends in /v2.'),
        g.live(() => !isHere(g.value('language_tool.server_url')) && note('triangle-alert', 'What you write is sent to this server as you type.')), g.check()] },
      { title: 'How strict?', isOptional: true, body: [
        h('label.field', h('span.field-label', 'Language'), h('select.input', { onchange: e => g.set('language_tool.language', e.target.value) }, languages(g.value('language_tool.language')).map(([v, name]) => h('option', { value: v, selected: v === g.value('language_tool.language') }, name)))),
        g.live(() => h('label.st-check', toggle('Picky', !!g.value('language_tool.picky'), on => g.set('language_tool.picky', on, true)), h('span', 'Picky: also style and typography')))] },
    ],
  },
  {
    id: 'giphy', name: 'Giphy', icon: 'smile', group: 'Writing', what: 'Paste a link to a GIF and it becomes the picture, with its title.',
    isOn: () => config.secret('giphy.api_key').set, off: ['giphy.api_key'], idle: 'Works without a key, only the title is missing',
    steps: g => [{ title: 'Get a key', isOptional: true, isDone: () => g.has('giphy.api_key'), body: [
      steps(h('span', 'Sign in at Giphy and choose ', h('b', 'Create an API Key'), '.'), 'Pick the API, not the SDK.', 'Copy the key and paste it here. The free one is good for a hundred GIFs an hour.'),
      button('https://developers.giphy.com/dashboard/', 'Your keys at Giphy'), g.secret('giphy.api_key', 'Key')] }],
  },
];

const LANGUAGES = [['auto', 'Find out per message'], ['en-US', 'English, American'], ['en-GB', 'English, British'], ['nl', 'Dutch'], ['de-DE', 'German'], ['fr', 'French'], ['es', 'Spanish']];
const languages = now => (LANGUAGES.some(([v]) => v === now) ? LANGUAGES : [...LANGUAGES, [now, now]]);

let said = null; // how sending the message to Telegram went
async function hello() {
  const g = guide;
  said = null;
  try { said = await api.post('/connections/telegram/hello', g.patch()); } catch (e) { said = { error: e.message }; }
  g.paint();
}

function model(g, id) {
  const at = id + '.endpoint', servers = MODEL_SERVERS[id];
  let pickedID = '';
  const picked = () => servers.find(s => s.id === pickedID) || servers.find(s => s.endpoint && web(g.value(at) || '').replace(/\/v1$/, '') === s.endpoint) || servers.at(-1);
  return [
    { title: 'Where does the model run?', isDone: () => !!g.value(at), body: [
      g.live(() => [h('div.gd-cards', servers.map(s => h('button.gd-card' + (s === picked() ? '.on' : ''), { type: 'button', 'aria-pressed': String(s === picked()), onclick: () => { pickedID = s.id; if (s.endpoint) g.set(at, s.endpoint, true); else { g.set(at, isHere(g.value(at)) ? '' : g.value(at), true); g.el.querySelector('[name="' + at + '"]').focus(); } } }, h('b', s.name), h('span', s.desc)))),
        h('p', picked().how), picked().run && command(picked().run)]),
      g.text(at, 'Address', { placeholder: 'https://api.example.com', url: true, onInput: () => { pickedID = ''; } }),
      g.live(() => g.value(at) && !isHere(g.value(at)) && note('triangle-alert', 'The messages you ' + (id === 'summary' ? 'summarize or ask about' : 'index') + ' are sent to this server.')),
      g.live(() => (picked().id === 'hosted' || g.value(id + '.api_key') || config.secret(id + '.api_key').set) && g.secret(id + '.api_key', 'Key', true))] },
    { title: 'Which model?', isDone: () => g.isOK() && !g.result.warnings, body: [
      id === 'summary' && g.live(() => g.isOK() && (g.result.choices || []).length > 0 && h('div.gd-picks', { role: 'radiogroup', 'aria-label': 'Model' }, g.result.choices.map(c => h('button.gd-pick' + (g.value('summary.model') === c.id ? '.on' : ''), { type: 'button', role: 'radio', 'aria-checked': String(g.value('summary.model') === c.id), onclick: () => { g.set('summary.model', c.id, true); g.test(); } }, icon('bot'), h('b', c.name))))),
      g.text(id + '.model', 'Name of the model', { placeholder: 'as the server calls it' }), g.check()] },
  ];
}

let guide = null; // the guide on screen

// guideFor is the form of a service. Nothing is saved until the end; a try sends what is typed.
function guideFor(service) {
  const form = {}, lives = [];
  let turn = 0, isStale = false;
  const g = {
    el: null, result: null, found: null, isBusy: false,
    value: path => (path in form ? form[path] : config.get(path) ?? ''),
    has: path => !!form[path] || config.secret(path).set,
    isOK: () => !!(g.result && g.result.ok) && !isStale,
    patch: () => Object.fromEntries(Object.entries(form).filter(([path, v]) => (path in config.view.secrets ? v !== '' : JSON.stringify(v) !== JSON.stringify(config.get(path) ?? '')))),
    // set changes a field; what was tried before no longer counts, unless it can't have changed the answer.
    set(path, v, isDrawn = false) {
      form[path] = v;
      if (!/projects|chat_id|story_points|language$|picky/.test(path)) isStale = true;
      const field = isDrawn && g.el.querySelector('[name="' + path + '"]');
      if (field) field.value = v;
      g.paint();
    },
    // live is a part that follows the form. The one with the cursor in it stays as it is.
    live(draw) {
      const el = h('div.gd-live');
      lives.push(() => {
        if (el.contains(document.activeElement) && document.activeElement.matches('input')) return;
        keepFocus(el, () => el.replaceChildren(...[draw()].flat().filter(Boolean)));
      });
      return el;
    },
    paint() { for (const l of lives) l(); },
    help: text => h('p.gd-help', text),
    text(path, label, { placeholder = '', url = false, type = url ? 'url' : 'text', onInput } = {}) {
      return h('label.field', h('span.field-label', label), h('input.input', { name: path, type: type === 'url' ? 'text' : type, inputmode: type === 'url' ? 'url' : null, value: g.value(path), placeholder, spellcheck: false, autocomplete: 'off', autocapitalize: 'none',
        oninput: e => { if (onInput) onInput(); g.set(path, e.target.value.trim()); }, onchange: e => { if (url && e.target.value.trim()) { e.target.value = web(e.target.value.trim()); if (e.target.value !== form[path]) g.set(path, e.target.value); } } }));
    },
    // secret is a field that never shows what is saved, only that it is there.
    secret(path, label, isInLive = false) {
      const s = config.secret(path), input = h('input.input.mono', { name: path, type: 'password', autocomplete: 'new-password', spellcheck: false, value: form[path] || '', placeholder: s.set && !s.from ? 'Saved. Paste another to replace it' : 'Paste it here', oninput: e => g.set(path, e.target.value.trim()) });
      const eye = h('button.btn.ghost.sq', { type: 'button', title: 'Show or hide', 'aria-label': 'Show or hide what you typed', onclick: () => { input.type = input.type === 'password' ? 'text' : 'password'; } }, icon('eye'));
      const from = s.set && s.from && s.from !== 'glab' && note('circle-check', 'There is one already, from ', h('b', s.from), '.', !/^[A-Z_]+$/.test(s.from) ? ' One you paste here goes first.' : ' That one always goes first, so change it there.');
      const field = h('label.field', h('span.field-label', label), h('span.gd-secret', input, eye));
      return isInLive ? h('div', from, field) : [from, field];
    },
    list: (path, name, placeholder, suggest, clean) => chipList({ name, values: g.value(path) || [], placeholder, suggest, clean, onChange: v => g.set(path, v) }),
    suggest: (kind, path, label) => g.live(() => {
      const list = ((g.found && g.found[kind]) || []).filter(x => x.value !== g.value(path)).slice(0, 3);
      return list.length > 0 && h('div.gd-found', h('span', label + ':'), list.map(x => h('button.btn', { type: 'button', onclick: () => g.set(path, x.value, true) }, x.value.replace(/^https:\/\//, ''), h('small', x.count + '×'))));
    }),
    check: () => h('div.gd-check', h('div.row', g.live(() => h('button.btn', { type: 'button', disabled: g.isBusy, onclick: () => g.test() }, icon(g.isBusy ? 'loader-circle' : 'refresh-cw'), g.isBusy ? 'Trying…' : g.result ? 'Try again' : 'Try the connection'))), g.live(() => !isStale && !g.isBusy && g.result && outcome(g.result))),
    async test() {
      const mine = ++turn;
      g.isBusy = true;
      isStale = false;
      g.paint();
      let r;
      try { r = await api.post('/connections/' + service.id + '/test', g.patch()); } catch (e) { r = { ok: false, error: e.message }; }
      if (mine !== turn) return null;
      g.isBusy = false;
      g.result = r;
      g.paint();
      return r;
    },
  };
  return g;
}

export const outcome = r => h('div.gd-result.' + (r.ok ? 'ok' : 'err'), { role: 'status' }, icon(r.ok ? 'circle-check' : 'circle-x'), h('div',
  h('b', r.ok ? (r.who ? 'It works: ' + r.who : 'It works') : r.error || 'It did not work'), r.ok && r.detail && h('p', r.detail), !r.ok && r.hint && h('p', r.hint), (r.warnings || []).map(w => h('p.st-warn', icon('triangle-alert'), w))));

function mountGuide(host, service) {
  const g = guide = guideFor(service);
  said = null;
  const isOn = service.isOn(), result = h('div');
  let isSaving = false;
  async function save(isForced) {
    if (isSaving) return;
    isSaving = true;
    try { await tryAndSave(isForced); } finally { isSaving = false; }
  }
  // Leaving the guide, or changing a field while it is tried, stops the save.
  async function tryAndSave(isForced) {
    result.replaceChildren();
    if (service.test && !isForced && !g.isOK()) {
      const r = await g.test();
      if (!r || guide !== g) return;
      if (r.ok && !g.isOK()) { result.replaceChildren(h('div.gd-stop', 'You changed something while it was tried. Save it again.')); return; }
      if (!r.ok) { result.replaceChildren(h('div.gd-stop', h('span', 'It isn’t saved: the connection didn’t work.'), h('button.btn.ghost', { type: 'button', onclick: () => save(true) }, 'Save it anyway'))); return; }
    }
    const missing = service.missing && !isForced && service.missing(g);
    if (missing) { result.replaceChildren(h('div.gd-stop', missing)); return; }
    try { await config.save({ ...g.patch(), ...(service.save || {}) }); } catch (e) { app.ui.errToast(e); return; }
    app.ui.toast(service.name + (service.isOn() ? ' is set up' : ' is saved'), { kind: 'ok' });
    if (guide === g) app.go(back());
  }
  async function disconnect() {
    const secret = service.off.find(p => p in config.view.secrets);
    if (secret && config.secret(secret).set && !config.secret(secret).from && !await app.ui.confirm({ title: (service.offWord || 'Disconnect ' + service.name) + '?', text: 'The saved token is forgotten. To connect again you paste a new one.', ok: service.offWord || 'Disconnect', danger: true })) return;
    try { await config.save(Object.fromEntries(service.off.map(p => [p, null]))); } catch (e) { app.ui.errToast(e); return; }
    app.ui.toast(service.name + (service.isOn() ? ': the token from ' + config.secret(secret).from + ' is still used' : ' is turned off'));
    app.go(back());
  }
  const list = service.steps(g).map((s, i) => h('section.gd-step', g.live(() => h('span.gd-no' + (s.isDone && s.isDone() ? '.done' : ''), s.isDone && s.isDone() ? icon('check') : String(i + 1))), h('div.gd-body', h('h3', s.title, s.isOptional && h('span.chip', 'optional')), s.body)));
  g.el = h('div.gd', h('button.btn.link.gd-back', { type: 'button', onclick: () => app.go(back()) }, icon('arrow-left'), 'All connections'),
    h('header.gd-head', h('span.cn-logo', icon(service.icon)), h('div', h('h2', service.name), h('p', service.what))),
    list, result, h('footer.gd-foot', (isOn || service.always && service.off.some(p => config.isChanged(p))) && h('button.btn.ghost', { type: 'button', onclick: disconnect }, service.offWord || 'Disconnect'), h('span.spacer'), h('button.btn', { type: 'button', onclick: () => app.go(back()) }, 'Cancel'), h('button.btn.primary', { type: 'button', onclick: () => save(false) }, 'Save')));
  host.replaceChildren(g.el);
  g.paint();
  if (service.id === 'jira' || service.id === 'gitlab') api.get('/connections/suggest').then(found => {
    if (guide !== g) return;
    g.found = found;
    if (service.id === 'jira' && !g.value('jira.email') && found.email) g.set('jira.email', found.email, true);
    g.paint();
  }).catch(() => {}); // only a help to fill in
  if (service.test && (isOn || service.always || service.off.some(p => config.secret(p).set))) g.test();
  return { dispose() { if (guide === g) guide = null; } };
}
const back = () => '/settings/connections';

function mountOverview(host) {
  let isGone = false;
  const card = s => {
    const state = h('span.cn-state'), isOn = s.isOn(), el = h('button.cn-card' + (isOn ? '.on' : ''), { type: 'button', dataset: { nav: '' }, onclick: () => app.go(back() + '/' + s.id) }, h('span.cn-logo', icon(s.icon)), h('span.cn-text', h('b', s.name), h('span', s.what), state), icon('chevron-right'));
    const say = (kind, sign, text) => { state.className = 'cn-state ' + kind; state.replaceChildren(icon(sign), text); };
    if (!isOn && !s.always) say('', 'plus', s.idle || 'Set up');
    else if (!s.test) say('ok', 'circle-check', 'Set up');
    else {
      say('', 'loader-circle', 'Trying…');
      api.post('/connections/' + s.id + '/test', {}).then(r => {
        if (isGone) return;
        if (r.ok) say((r.warnings || []).length ? 'warn' : 'ok', (r.warnings || []).length ? 'triangle-alert' : 'circle-check', (r.warnings || [])[0] || 'Works: ' + (r.who || s.name));
        else if (store.demo && / is not available here$/.test(r.error)) say('', 'info', 'Not in the demo'); else if (isOn) say('err', 'circle-alert', r.error); else say('', 'plus', 'Not found on this machine. Set up');
      }).catch(e => say('err', 'circle-alert', e.message));
    }
    return el;
  };
  host.replaceChildren(h('h2.st-title', 'Connections'), h('p.st-note', 'Services matterbox can work with. Each has a guide that tries what you fill in before it saves it.'), ...[...new Set(SERVICES.map(s => s.group))].flatMap(group => [h('h3.st-h', group), h('div.cn-cards', SERVICES.filter(s => s.group === group).map(card))]),
    h('p.st-note.cn-end', icon('lock'), h('span', 'Tokens are kept in ', h('code', config.view.path), store.demo ? ', here a copy for the demo.' : ', on this machine. They are not shown again and go only to the address they were saved with.')));
  return { dispose() { isGone = true; } };
}

export function mountConnections(host, id) {
  const service = SERVICES.find(s => s.id === id);
  return service ? mountGuide(host, service) : mountOverview(host);
}
// connectionItems are the services for the filter of the settings.
export const connectionItems = () => SERVICES.map(s => ({ name: s.name, desc: s.what, url: back() + '/' + s.id }));
