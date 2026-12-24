// JSON API client. Identical GETs in flight share one request; stream() reads a line-by-line answer.
const inflight = new Map();

export class ApiError extends Error { constructor(msg, status) { super(msg); this.status = status; } }

// early are the requests boot.js sent before the modules were in. Each is used once.
const early = window.mbEarly || {};
function takeEarly(method, path) {
  const e = method === 'GET' && early[path];
  delete early[path];
  return e ? e.catch(() => null) : null;
}

async function call(method, path, body, { signal, keepalive } = {}) {
  let res = await takeEarly(method, path);
  try {
    if (!res || !res.ok) res = await fetch('/api' + path, {
      method, signal, keepalive,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new ApiError('matterbox is not running', 0);
  }
  const data = await res.json().catch(() => null);
  if (!res.ok) throw new ApiError((data && data.error) || res.statusText, res.status);
  return data;
}

export function get(path, opts) {
  if (opts) return call('GET', path, undefined, opts);
  if (inflight.has(path)) return inflight.get(path);
  const p = call('GET', path).finally(() => inflight.delete(path));
  inflight.set(path, p);
  return p;
}
export const post = (path, body = {}, opts) => call('POST', path, body, opts);
export const put = (path, body = {}, opts) => call('PUT', path, body, opts);
export const patch = (path, body = {}) => call('PATCH', path, body);
export const del = path => call('DELETE', path);

// stream posts body and hands every JSON line of the answer to onLine.
export async function stream(path, body, onLine, signal) {
  const res = await fetch('/api' + path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal });
  if (!res.ok) throw new ApiError(((await res.json().catch(() => null)) || {}).error || res.statusText, res.status);
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let rest = '';
  for (;;) {
    const { done, value } = await reader.read();
    const lines = (rest + (value || '')).split('\n');
    rest = done ? '' : lines.pop();
    for (const l of lines) if (l.trim()) onLine(JSON.parse(l));
    if (done) return;
  }
}

// upload sends a file as the raw body, with progress (0–1).
export function upload(path, file, onProgress) {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    x.open('POST', '/api' + path);
    x.setRequestHeader('Content-Type', 'application/octet-stream');
    x.responseType = 'json';
    x.upload.onprogress = e => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
    x.onerror = () => reject(new ApiError('matterbox is not running', 0));
    x.onload = () => (x.status < 300 ? resolve(x.response) : reject(new ApiError((x.response && x.response.error) || x.statusText, x.status)));
    x.send(file);
  });
}
export default { get, post, put, patch, del, stream, upload };
