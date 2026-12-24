// Event bus: the server's live events by their type, plus route, prefs and panel.
const h = new Map();
export const bus = {
  on(ev, fn) { (h.get(ev) || h.set(ev, new Set()).get(ev)).add(fn); return () => h.get(ev).delete(fn); },
  emit(ev, data) { for (const fn of [...(h.get(ev) || [])]) { try { fn(data); } catch (e) { console.error(e); } } },
};
export default bus;
