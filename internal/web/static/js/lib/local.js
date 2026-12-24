// localStorage that never throws: it can be full, or closed in a private window. What it holds is then forgotten, the page works on.
export const local = {
  get(k) { try { return localStorage.getItem(k) || ''; } catch (e) { return ''; } },
  json(k, d) { try { return JSON.parse(localStorage.getItem(k)) || d; } catch (e) { return d; } },
  set(k, v) { try { localStorage.setItem(k, typeof v === 'string' ? v : JSON.stringify(v)); } catch (e) { /* not kept */ } },
};
