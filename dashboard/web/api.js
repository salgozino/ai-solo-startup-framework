// The dashboard server's API. The session cookie travels on its own (same origin).

async function call(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
  });
  let data = {};
  try { data = await res.json(); } catch { /* empty body */ }
  if (!res.ok) {
    const err = new Error(data.error || res.statusText);
    err.status = res.status;
    throw err;
  }
  return data;
}

export const api = {
  overview: () => call('GET', '/api/overview'),
  run: (key) => call('GET', `/api/runs/${key}`),
  events: (key, after = 0) => call('GET', `/api/runs/${key}/events?after=${after}`),
  transcript: (key, task, turn) => call('GET', `/api/runs/${key}/turns/${task}/${turn}`),
  control: (key, req) => call('POST', `/api/runs/${key}/control`, req),
  stream: (key, after) => new EventSource(`/api/runs/${key}/stream?after=${after}`),
};
