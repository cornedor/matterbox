// config.yaml as the settings page has it: values by their dotted path ("jira.base_url"). A change is saved at once and
// the server puts it in use; a secret can be written but not read back.
import api from '../lib/api.js';
import bus from '../lib/bus.js';

const at = (tree, path) => path.split('.').reduce((v, name) => (v == null ? v : v[name]), tree);
const isSame = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

export const config = {
  view: null, // {path, values, defaults, secrets, remote, os, daemon}, null until it is loaded
  async load() { config.view = await api.get('/config'); return config.view; },
  get: path => at(config.view.values, path),
  usual: path => at(config.view.defaults, path),
  isChanged: path => !isSame(config.get(path), config.usual(path)),
  secret: path => config.view.secrets[path] || { set: false },
  // save writes settings by path; null puts a default back.
  async save(values) {
    config.view = await api.patch('/config', values);
    bus.emit('config.saved', Object.keys(values));
    return config.view;
  },
};
export default config;
