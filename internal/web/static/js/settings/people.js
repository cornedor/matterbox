// What a list in the settings can be filled with: people, channels and teams, by the names the config uses.
import api from '../lib/api.js';
import { store } from '../store.js';

const has = (q, ...texts) => texts.some(t => (t || '').toLowerCase().includes(q.toLowerCase()));
const real = () => Object.values(store.channels).filter(c => c.type === 'O' || c.type === 'P');
const teams = () => store.tabs.filter(t => t.kind === 'team');
const teamOf = c => teams().find(t => t.id === c.team_id);

export const username = x => x.trim().replace(/^@/, '');
export async function findPeople(q) {
  const found = q ? await api.get('/users?q=' + encodeURIComponent(username(q))) : Object.values(store.people).filter(p => p.username && p.id !== store.me);
  return found.map(p => ({ value: p.username, label: '@' + p.username, detail: p.name || '' }));
}
// findChannels gives a channel by its place in the address, team/channel; findChannelNames by the name it shows.
export const findChannels = q => real().filter(c => has(q, c.name, c.label)).map(c => { const t = teamOf(c); return { value: (t ? t.slug : '') + '/' + c.name, label: '#' + c.label, detail: t ? t.name : '' }; }).filter(c => c.value[0] !== '/');
export const findChannelNames = q => real().filter(c => has(q, c.label)).map(c => { const t = teamOf(c); return { value: c.label, label: '#' + c.label, detail: t ? t.name : '' }; });
export const findTeams = q => teams().filter(t => has(q, t.name, t.slug)).map(t => ({ value: t.slug, label: t.name, detail: t.slug }));
export const findCombined = q => store.tabs.filter(t => t.kind === 'dm').flatMap(t => t.channels).map(store.channel).filter(c => c && c.type === 'combined' && has(q, c.label)).map(c => ({ value: c.name, label: c.label }));
