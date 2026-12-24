// How messages look: the layout, replies, threads, names, pictures… Each setting is a data-<key> attribute on <html> that
// css/look.css styles; what needs other elements is read by message.js and transcript.js. A look sets them all at once.
// Like the theme, the picks follow the user (prefs, as look.<key>) and are kept here for boot.js's first paint.
import { changing, changed } from './metrics.js';
import theme from './theme.js';

// SETTINGS: options in the order they are offered, [value, label]; `standard` is what applies unless picked otherwise.
export const SETTINGS = {
  layout: { name: 'Message layout', desc: 'How a message is laid out', standard: 'cosy', options: [['cosy', 'cosy'], ['compact', 'compact'], ['bubbles', 'bubbles']] },
  replies: { name: 'Replies in the channel', desc: 'How an answer shows between the other messages', standard: 'quote', options: [['quote', 'quote line'], ['indent', 'indented'], ['fold', 'folded']] },
  threads: { name: 'Threads', desc: 'How answers to answers are drawn', standard: 'lines', options: [['lines', 'lines'], ['colour', 'coloured lines'], ['indent', 'indent only'], ['time', 'by time']] },
  names: { name: 'Name colours', desc: 'Everybody gets a colour of their own', standard: 'off', options: [['off', 'off'], ['on', 'on']] },
  own: { name: 'Your messages', desc: 'How your own stand out; in threads and the compact layout, right becomes tinted', standard: 'name', options: [['name', 'coloured name'], ['tint', 'tinted'], ['right', 'on the right']] },
  pictures: { name: 'Pictures', desc: 'The shape of profile pictures; off hides them beside messages', standard: 'round', options: [['round', 'round'], ['rounded', 'rounded'], ['square', 'square'], ['off', 'off']] },
  times: { name: 'Times', desc: 'When a message was sent', standard: 'head', options: [['head', 'by the name'], ['all', 'every message'], ['hover', 'on hover']] },
  width: { name: 'Message width', desc: 'Shorter lines read easier on a wide screen', standard: 'wide', options: [['wide', 'wide'], ['reading', 'reading'], ['centred', 'centred']] },
  thumbs: { name: 'Image thumbnails', desc: 'The size of pictures in the conversation', standard: 'normal', options: [['off', 'off'], ['small', 'small'], ['normal', 'normal'], ['large', 'large']] },
  corners: { name: 'Corners', desc: 'Of buttons, cards and fields', standard: 'soft', options: [['sharp', 'sharp'], ['soft', 'soft'], ['round', 'round']] },
  frame: { name: 'Frame', desc: 'The colour of the sidebar and the bars', standard: 'theme', options: [['theme', 'the theme’s'], ['tinted', 'tinted by the accent']] },
};
// LOOKS leave the theme, the accent and the fonts alone. What one doesn't name gets its standard value.
export const LOOKS = [
  { id: 'matterbox', name: 'Matterbox', desc: 'The standard look', set: {} },
  { id: 'terminal', name: 'Terminal', desc: 'Dense rows, a colour per person', density: 'compact', formats: 'hide', set: { layout: 'compact', threads: 'colour', names: 'on', pictures: 'off', times: 'all', thumbs: 'small', corners: 'sharp' } },
  { id: 'messenger', name: 'Messenger', desc: 'Bubbles, your own on the right', density: 'roomy', formats: 'hide', set: { layout: 'bubbles', threads: 'time', names: 'on', own: 'right', width: 'centred', thumbs: 'large', corners: 'round', frame: 'tinted' } },
  { id: 'reader', name: 'Reader', desc: 'One calm column, replies folded', density: 'roomy', formats: 'hide', set: { replies: 'fold', pictures: 'rounded', width: 'centred', times: 'hover' } },
];
const STORE = 'mb:look', FORMATS = 'format.bar'; // the preference composer.js reads
const root = document.documentElement;
let prefs = null, picked = {}; // only what differs from the standard

const isOption = (k, v) => !!SETTINGS[k] && SETTINGS[k].options.some(([id]) => id === v);
const paint = () => { for (const k in SETTINGS) root.dataset[k] = look.get(k); };
const read = () => { try { return JSON.parse(localStorage.getItem(STORE)) || {}; } catch (e) { return {}; } };
function keep(next) {
  const was = picked;
  picked = {};
  for (const [k, v] of Object.entries(next)) if (k === 'id' ? LOOKS.some(l => l.id === v) : isOption(k, v) && v !== SETTINGS[k].standard) picked[k] = v;
  try { localStorage.setItem(STORE, JSON.stringify(picked)); } catch (e) { /* private window: kept on the server only */ }
  if (prefs) for (const k of new Set([...Object.keys(was), ...Object.keys(picked)])) prefs.set('look.' + k, picked[k] || '');
}

export const look = {
  get: k => picked[k] || SETTINGS[k].standard,
  set(k, v) {
    changing();
    keep({ ...picked, [k]: v });
    paint();
    changed('look');
  },
  // current is the look last applied; isChanged when something in it was changed since.
  get current() {
    const l = LOOKS.find(x => x.id === picked.id) || LOOKS[0];
    const isSame = Object.keys(SETTINGS).every(k => look.get(k) === (l.set[k] || SETTINGS[k].standard)) && theme.density === (l.density || 'normal') && formats() === (l.formats || '');
    return { ...l, isChanged: !isSame };
  },
  // state is all a look sets, to go back to with restore.
  state: () => ({ picked, density: theme.density, formats: formats() }),
  restore(s) {
    changing();
    keep(s.picked);
    paint();
    if (prefs) prefs.set(FORMATS, s.formats);
    if (theme.density === s.density) changed('look'); else theme.setDensity(s.density);
  },
  apply(id) {
    const l = LOOKS.find(x => x.id === id);
    look.restore({ picked: { ...l.set, id }, density: l.density || 'normal', formats: l.formats || '' });
  },
  // attach adopts what another browser picked, as theme.attach does.
  attach(pf) {
    const saved = {};
    for (const k of ['id', ...Object.keys(SETTINGS)]) if (pf.data['look.' + k]) saved[k] = pf.data['look.' + k];
    keep(saved);
    paint();
    prefs = pf;
  },
};
const formats = () => (prefs ? prefs.get(FORMATS) : '');
keep(read());
paint();
export default look;
